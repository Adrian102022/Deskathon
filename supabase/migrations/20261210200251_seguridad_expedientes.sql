-- Only the verified server boundary writes to these tables. Authenticated clients
-- can read their own records through RLS, including when they call Supabase directly.
grant usage on schema expedia_private to service_role;

create function expedia_private.touch_updated() returns trigger
language plpgsql set search_path = '' as $$
begin
  new.updated_at := clock_timestamp();
  return new;
end;
$$;

do $$
declare relation text;
begin
  foreach relation in array array[
    'cases','case_documents','agent_tasks','agent_runs','sources',
    'external_actions','approvals','artifacts','activity_events'
  ] loop
    execute format('alter table public.%I enable row level security', relation);
    execute format('revoke all on table public.%I from public, anon, authenticated, service_role', relation);
    execute format('grant select on table public.%I to authenticated, service_role', relation);
    if relation <> 'cases' then
      execute format(
        'create policy read_owned on public.%I for select to authenticated using
        (exists (select 1 from public.cases c where c.id = case_id and c.owner_id = (select auth.uid())))',
        relation
      );
    end if;
    if relation not in ('activity_events', 'cases', 'approvals') then
      execute format('grant update, insert on table public.%I to service_role', relation);
    end if;
    if relation <> 'activity_events' then
      execute format('create trigger touch_updated before update on public.%I
        for each row execute function expedia_private.touch_updated()', relation);
    end if;
  end loop;
end;
$$;

create policy read_owned on public.cases for select to authenticated
  using (owner_id = (select auth.uid()));
create policy read_ready on public.case_documents as restrictive for select to authenticated
  using (storage_state = 'ready');
create policy read_ready on public.artifacts as restrictive for select to authenticated
  using (storage_state = 'ready');

grant insert, update on public.cases, public.approvals to service_role;
grant insert on public.activity_events to service_role;
grant delete on public.case_documents, public.artifacts to service_role;

insert into storage.buckets (id, name, public, file_size_limit, allowed_mime_types)
values ('expedia-files','expedia-files',false,15000000,array['application/pdf','image/jpeg','image/png']);

create policy expedia_read_owned_files on storage.objects for select to authenticated
using (
  bucket_id = 'expedia-files'
  and (
    exists (select 1 from public.case_documents d where d.object_key = name and d.storage_state = 'ready')
    or exists (select 1 from public.artifacts a where a.object_key = name and a.storage_state = 'ready')
  )
);

-- A second policy cannot widen access to this bucket, including if other buckets are added later.
create policy expedia_private_file_scope on storage.objects as restrictive to authenticated
using (
  bucket_id <> 'expedia-files'
  or (
    exists (select 1 from public.case_documents d where d.object_key = name and d.storage_state = 'ready')
    or exists (select 1 from public.artifacts a where a.object_key = name and a.storage_state = 'ready')
  )
)
with check (bucket_id <> 'expedia-files');
create policy expedia_anonymous_file_scope on storage.objects as restrictive to anon
using (bucket_id <> 'expedia-files') with check (bucket_id <> 'expedia-files');
create policy expedia_no_client_file_removal on storage.objects as restrictive for delete to authenticated
using (bucket_id <> 'expedia-files');
create policy expedia_no_client_file_moves on storage.objects as restrictive for update to authenticated
using (bucket_id <> 'expedia-files') with check (bucket_id <> 'expedia-files');

create function expedia_private.guard_case() returns trigger
language plpgsql set search_path = '' as $$
begin
  if tg_op = 'INSERT' then
    if new.status <> 'draft' then
      raise exception 'new_case_must_be_draft' using errcode = '23514';
    end if;
    return new;
  end if;
  if (new.id, new.owner_id, new.request) is distinct from (old.id, old.owner_id, old.request) then
    raise exception 'case_identity_is_immutable' using errcode = '23514';
  end if;
  if new.status = old.status then
    if (new.completion_source_id, new.completed_at) is distinct from (old.completion_source_id, old.completed_at) then
      raise exception 'completion_is_immutable' using errcode = '23514';
    end if;
    return new;
  end if;

  if not (case old.status
    when 'draft' then new.status in ('planning','blocked','failed')
    when 'planning' then new.status in ('researching','analyzing','awaiting_input','preparing','blocked','failed')
    when 'researching' then new.status in ('analyzing','awaiting_input','preparing','blocked','failed')
    when 'analyzing' then new.status in ('researching','awaiting_input','preparing','blocked','failed')
    when 'awaiting_input' then new.status in ('planning','researching','analyzing','preparing','blocked','failed')
    when 'preparing' then new.status in ('awaiting_input','awaiting_approval','executing','verifying','blocked','failed')
    when 'awaiting_approval' then new.status in ('preparing','approved','blocked','failed')
    when 'approved' then new.status in ('preparing','awaiting_approval','executing','blocked','failed')
    when 'executing' then new.status in ('awaiting_input','verifying','blocked','failed')
    when 'verifying' then new.status in ('preparing','completed','blocked','failed')
    when 'blocked' then new.status in ('planning','researching','analyzing','awaiting_input','preparing','awaiting_approval','verifying','failed')
    else false
  end) then
    raise exception 'invalid_case_transition' using errcode = '23514';
  end if;

  if new.status = 'approved' and (
    not exists (select 1 from public.approvals p join public.external_actions a
      on (a.case_id, a.id, a.revision) = (p.case_id, p.action_id, p.action_revision)
      where p.case_id = new.id and p.status = 'approved' and p.expires_at > clock_timestamp()
        and a.status = 'awaiting_approval')
    or exists (select 1 from public.external_actions a
      where a.case_id = new.id and a.status = 'awaiting_approval' and a.required and not exists (
        select 1 from public.approvals p where (p.case_id,p.action_id,p.action_revision) = (a.case_id,a.id,a.revision)
          and p.status = 'approved' and p.expires_at > clock_timestamp()
      ))
  ) then
    raise exception 'approval_required_for_case' using errcode = '23514';
  end if;

  if new.status = 'completed' then
    if not exists (
      select 1 from public.sources e where e.case_id = new.id and e.id = new.completion_source_id
      and e.purpose = 'completion' and e.consulted_at >= old.created_at and e.verified_at <= clock_timestamp()
    ) or exists (
      select 1 from public.agent_tasks t where t.case_id = new.id and t.required and t.status <> 'completed'
    ) or exists (
      select 1 from public.external_actions a where a.case_id = new.id and a.required and a.status <> 'confirmed'
        and not exists (select 1 from public.external_actions replacement
          where replacement.case_id = a.case_id and replacement.replaces_action_id = a.id)
    ) then
      raise exception 'verified_completion_required' using errcode = '23514';
    end if;
    new.completed_at := clock_timestamp();
  end if;
  return new;
end;
$$;
create trigger guard_case before insert or update on public.cases
  for each row execute function expedia_private.guard_case();

create function expedia_private.guard_source() returns trigger
language plpgsql set search_path = '' as $$
begin
  if old.verified_at is not null and (to_jsonb(new) - 'updated_at') <> (to_jsonb(old) - 'updated_at') then
    raise exception 'verified_evidence_is_immutable' using errcode = '23514';
  end if;
  return new;
end;
$$;
create trigger guard_source before update on public.sources
  for each row execute function expedia_private.guard_source();

create function expedia_private.guard_task() returns trigger
language plpgsql set search_path = '' as $$
declare current_status public.case_status;
begin
  select status into current_status from public.cases where id = new.case_id for update;
  if current_status in ('completed','failed') or (tg_op = 'UPDATE'
    and (new.id, new.case_id) is distinct from (old.id, old.case_id)) then
    raise exception 'invalid_task_change' using errcode = '23514';
  end if;
  return new;
end;
$$;
create trigger guard_task before insert or update on public.agent_tasks
  for each row execute function expedia_private.guard_task();

create function expedia_private.guard_action() returns trigger
language plpgsql set search_path = '' as $$
declare current_status public.case_status;
declare checked_at timestamptz;
begin
  select status into current_status from public.cases where id = new.case_id for update;
  if current_status in ('completed','failed') then
    raise exception 'closed_case_action' using errcode = '23514';
  end if;
  if tg_op = 'INSERT' then
    if new.status <> 'pending' or new.started_at is not null then
      raise exception 'new_action_must_be_pending' using errcode = '23514';
    end if;
    if (new.replaces_action_id is null and new.revision <> 1) or (new.replaces_action_id is not null and not exists (
      select 1 from public.external_actions previous where previous.case_id = new.case_id
        and previous.id = new.replaces_action_id and previous.task_id = new.task_id and previous.status = 'cancelled'
        and previous.required = new.required and new.revision > 1 and previous.revision = new.revision - 1
    )) then
      raise exception 'invalid_action_revision' using errcode = '23514';
    end if;
    return new;
  end if;
  if (new.id,new.case_id,new.task_id,new.revision,new.replaces_action_id,new.tool_id,new.target,new.description,new.input,new.effect,new.requires_approval,new.required)
      is distinct from
     (old.id,old.case_id,old.task_id,old.revision,old.replaces_action_id,old.tool_id,old.target,old.description,old.input,old.effect,old.requires_approval,old.required) then
    raise exception 'action_scope_is_immutable' using errcode = '23514';
  end if;

  if new.status <> old.status and not (case old.status
    when 'pending' then new.status in ('awaiting_approval','executing','cancelled')
    when 'awaiting_approval' then new.status in ('executing','cancelled')
    when 'executing' then new.status in ('confirmed','uncertain','failed')
    when 'uncertain' then new.status in ('confirmed','failed')
    else false end) then
    raise exception 'invalid_action_transition' using errcode = '23514';
  end if;

  if new.status = 'executing' and old.status <> 'executing' then
    checked_at := clock_timestamp();
    if (new.requires_approval or old.status = 'awaiting_approval') and not exists (
      select 1 from public.approvals p
      where (p.case_id,p.action_id,p.action_revision) = (new.case_id,new.id,new.revision)
        and p.status = 'approved' and p.decided_at <= checked_at and p.expires_at > checked_at
    ) then
      raise exception 'valid_action_approval_required' using errcode = '23514';
    end if;
    if current_status <> 'executing' then
      raise exception 'case_not_executing' using errcode = '23514';
    end if;
    new.started_at := checked_at;
  elsif new.started_at is distinct from old.started_at then
    raise exception 'action_start_is_immutable' using errcode = '23514';
  end if;

  if new.status = 'confirmed' and old.status <> 'confirmed' then
    if not exists (
      select 1 from public.sources e where e.case_id = new.case_id and e.id = new.confirmation_source_id
        and e.purpose in ('action_confirmation','completion')
        and e.consulted_at >= new.started_at and e.verified_at <= clock_timestamp()
    ) then
      raise exception 'action_confirmation_evidence_required' using errcode = '23514';
    end if;
    new.confirmed_at := clock_timestamp();
  elsif (new.confirmed_at,new.confirmation_source_id) is distinct from (old.confirmed_at,old.confirmation_source_id) then
    raise exception 'action_confirmation_is_immutable' using errcode = '23514';
  end if;
  return new;
end;
$$;
create trigger guard_action before insert or update on public.external_actions
  for each row execute function expedia_private.guard_action();

create function expedia_private.guard_approval() returns trigger
language plpgsql set search_path = '' as $$
begin
  if tg_op = 'INSERT' then
    if new.status <> 'pending' then
      raise exception 'new_approval_must_be_pending' using errcode = '23514';
    end if;
  elsif old.status <> 'pending' or new.status = 'pending'
    or (new.id,new.case_id,new.action_id,new.action_revision,new.requested_from_user_id,new.requested_at,new.expires_at)
      is distinct from (old.id,old.case_id,old.action_id,old.action_revision,old.requested_from_user_id,old.requested_at,old.expires_at) then
    raise exception 'approval_is_immutable' using errcode = '23514';
  end if;
  return new;
end;
$$;
create trigger guard_approval before insert or update on public.approvals
  for each row execute function expedia_private.guard_approval();

create function expedia_private.audit_case() returns trigger
language plpgsql set search_path = '' as $$
begin
  if tg_op = 'INSERT' then
    insert into public.activity_events (case_id,kind,actor_user_id)
    values (new.id,'case.created',new.owner_id);
  elsif new.status is distinct from old.status then
    insert into public.activity_events (case_id,kind,detail)
    values (new.id,'case.status_changed',jsonb_build_object('from',old.status,'to',new.status));
  end if;
  return new;
end;
$$;
create trigger audit_case after insert or update on public.cases
  for each row execute function expedia_private.audit_case();

create function expedia_private.audit_action() returns trigger
language plpgsql set search_path = '' as $$
begin
  if tg_op = 'INSERT' or new.status is distinct from old.status then
    insert into public.activity_events (case_id,kind,detail)
    values (new.case_id,'action.status_recorded',jsonb_build_object(
      'action_id',new.id,'revision',new.revision,'status',new.status,'source_id',new.confirmation_source_id));
  end if;
  return new;
end;
$$;
create trigger audit_action after insert or update on public.external_actions
  for each row execute function expedia_private.audit_action();

create function expedia_private.guard_file() returns trigger
language plpgsql set search_path = '' as $$
begin
  if tg_op = 'INSERT' then
    if new.storage_state <> 'pending' then
      raise exception 'new_file_must_be_pending' using errcode = '23514';
    end if;
    return new;
  end if;
  if old.storage_state <> 'pending' or new.storage_state <> 'ready'
    or (to_jsonb(new) - 'storage_state' - 'updated_at' - 'object_key')
      <> (to_jsonb(old) - 'storage_state' - 'updated_at' - 'object_key') then
    raise exception 'file_metadata_is_immutable' using errcode = '23514';
  end if;

  if tg_table_name = 'artifacts' and to_jsonb(new)->>'kind' = 'receipt' and not exists (
    select 1 from public.sources s where s.id = (to_jsonb(new)->>'source_id')::uuid
      and s.case_id = new.case_id and s.verified_at <= clock_timestamp()
      and s.purpose in ('action_confirmation','completion')
  ) then
    raise exception 'receipt_requires_verified_source' using errcode = '23514';
  end if;
  return new;
end;
$$;

create function expedia_private.audit_file() returns trigger
language plpgsql set search_path = '' as $$
begin
  insert into public.activity_events (case_id,kind,detail)
  values (new.case_id,case tg_table_name when 'artifacts' then 'artifact.ready' else 'document.ready' end,
    jsonb_build_object('file_id',new.id));
  return new;
end;
$$;
create trigger guard_document before insert or update on public.case_documents
  for each row execute function expedia_private.guard_file();
create trigger guard_artifact before insert or update on public.artifacts
  for each row execute function expedia_private.guard_file();
create trigger audit_document after update on public.case_documents
  for each row execute function expedia_private.audit_file();
create trigger audit_artifact after update on public.artifacts
  for each row execute function expedia_private.audit_file();

create function public.request_case_approval(p_case uuid, p_action uuid, p_revision integer, p_expires_at timestamptz)
returns uuid language plpgsql set search_path = '' as $$
declare owner uuid;
declare item uuid;
begin
  select owner_id into owner from public.cases where id = p_case and status in ('preparing','awaiting_approval') for update;
  if owner is null then raise exception 'case_not_ready_for_approval' using errcode = '23514'; end if;

  update public.external_actions set status = 'awaiting_approval'
    where case_id = p_case and id = p_action and revision = p_revision
      and requires_approval and status = 'pending';
  if not found then raise exception 'action_not_eligible' using errcode = '23514'; end if;
  insert into public.approvals (case_id,action_id,action_revision,requested_from_user_id,expires_at)
    values (p_case,p_action,p_revision,owner,p_expires_at) returning id into item;
  update public.cases set status = 'awaiting_approval' where id = p_case and status = 'preparing';
  insert into public.activity_events (case_id,kind,detail)
    values (p_case,'approval.requested',jsonb_build_object('approval_id',item));
  return item;
end;
$$;

create function public.record_case_approval(
  p_owner uuid, p_case uuid, p_action uuid, p_revision integer, p_approval uuid, p_decision text
) returns uuid language plpgsql set search_path = '' as $$
declare item uuid;
declare checked_at timestamptz;
begin
  if p_decision is null or p_decision not in ('approved','rejected') then
    raise exception 'invalid_decision' using errcode = '23514';
  end if;
  perform 1 from public.cases where id = p_case and owner_id = p_owner and status = 'awaiting_approval' for update;
  if not found then raise exception 'case_not_awaiting_approval' using errcode = '23514'; end if;
  perform 1 from public.external_actions where case_id = p_case and id = p_action and revision = p_revision
    and requires_approval and status = 'awaiting_approval' for update;
  if not found then raise exception 'action_not_awaiting_approval' using errcode = '23514'; end if;
  checked_at := clock_timestamp();

  update public.approvals set status = p_decision, decided_by_user_id = p_owner, decided_at = checked_at
    where id = p_approval and (case_id,action_id,action_revision) = (p_case,p_action,p_revision)
      and requested_from_user_id = p_owner and status = 'pending' and expires_at > checked_at
    returning id into item;
  if item is null then raise exception 'approval_not_pending_or_expired' using errcode = '23514'; end if;

  insert into public.activity_events (case_id,kind,actor_user_id,detail)
    values (p_case,'approval.status_recorded',p_owner,jsonb_build_object('approval_id',item,'status',p_decision));
  if p_decision = 'rejected' then
    update public.external_actions set status = 'cancelled' where id = p_action;
    update public.cases set status = 'preparing' where id = p_case;
  elsif not exists (select 1 from public.external_actions a
    where a.case_id = p_case and a.status = 'awaiting_approval' and a.required and not exists (
      select 1 from public.approvals p where (p.case_id,p.action_id,p.action_revision) = (a.case_id,a.id,a.revision)
        and p.status = 'approved' and p.expires_at > checked_at
    )) then
    update public.cases set status = 'approved' where id = p_case;
  end if;
  return item;
end;
$$;

create function public.claim_external_action(p_case uuid, p_action uuid, p_revision integer)
returns boolean language plpgsql set search_path = '' as $$
begin
  perform 1 from public.cases where id = p_case and status = 'executing' for update;
  if not found then return false; end if;
  update public.external_actions set status = 'executing'
    where case_id = p_case and id = p_action and revision = p_revision
      and status in ('pending','awaiting_approval');
  return found;
end;
$$;

revoke execute on all functions in schema expedia_private from public, anon, authenticated;
grant execute on all functions in schema expedia_private to service_role;
revoke execute on function public.request_case_approval(uuid,uuid,integer,timestamptz),
  public.record_case_approval(uuid,uuid,uuid,integer,uuid,text),
  public.claim_external_action(uuid,uuid,integer) from public, anon, authenticated;
grant execute on function public.request_case_approval(uuid,uuid,integer,timestamptz),
  public.record_case_approval(uuid,uuid,uuid,integer,uuid,text),
  public.claim_external_action(uuid,uuid,integer) to service_role;
