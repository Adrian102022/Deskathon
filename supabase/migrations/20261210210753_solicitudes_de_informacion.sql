create table public.information_requests (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null references public.cases(id),
  question text not null check (char_length(btrim(question)) between 1 and 240),
  reason text not null check (char_length(btrim(reason)) between 1 and 1000),
  response_kind text not null check (response_kind in ('text', 'document')),
  response_text text check (char_length(btrim(response_text)) between 1 and 2000),
  document_id uuid references public.case_documents(id),
  revision integer not null default 0 check (revision >= 0),
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  submitted_at timestamptz,
  check (response_kind = 'text' or response_text is null),
  check (response_kind = 'document' or document_id is null),
  check (submitted_at is null or response_text is not null or document_id is not null)
);

create index information_requests_case_idx on public.information_requests (case_id, created_at, id);
create index information_requests_document_idx on public.information_requests (document_id) where document_id is not null;
alter table public.information_requests enable row level security;
revoke all on public.information_requests from public, anon, authenticated, service_role;
grant select on public.information_requests to authenticated;
grant select, insert, update on public.information_requests to service_role;

create policy read_owned_information_requests on public.information_requests
  for select to authenticated using (
    exists (select 1 from public.cases c where c.id = case_id and c.owner_id = (select auth.uid()))
  );

-- Called by a trusted operator or future worker after moving the case to awaiting_input.
create function public.request_case_information(p_case uuid, p_question text, p_reason text, p_kind text)
returns uuid language plpgsql set search_path = '' as $$
declare item uuid;
begin
  perform 1 from public.cases where id = p_case and status = 'awaiting_input' for update;
  if not found then raise exception 'case_not_awaiting_information' using errcode = '23514'; end if;

  insert into public.information_requests(case_id,question,reason,response_kind)
    values (p_case,btrim(p_question),btrim(p_reason),p_kind) returning id into item;
  insert into public.activity_events(case_id,kind,detail)
    values (p_case,'information.requested',jsonb_build_object('request_id',item));
  return item;
end;
$$;

create function public.save_case_information(
  p_owner uuid, p_case uuid, p_request uuid, p_revision integer, p_text text, p_document uuid, p_submit boolean
) returns integer language plpgsql set search_path = '' as $$
declare item public.information_requests%rowtype;
declare answer text := nullif(btrim(p_text), '');
declare next_revision integer;
declare case_state public.case_status;
begin
  select status into case_state from public.cases where id = p_case and owner_id = p_owner for update;
  if not found then raise exception 'case_not_awaiting_information' using errcode = '23514'; end if;

  select * into item from public.information_requests where case_id = p_case and id = p_request for update;
  if not found then raise exception 'information_request_not_found' using errcode = '23514'; end if;
  -- A retry after a lost response returns the same revision for identical content.
  if (item.submitted_at is not null) = p_submit
    and (item.response_text,item.document_id) is not distinct from (answer,p_document)
    and item.revision - 1 = p_revision then
    return item.revision;
  end if;
  if case_state <> 'awaiting_input' then
    raise exception 'case_not_awaiting_information' using errcode = '23514';
  end if;
  if item.submitted_at is not null or item.revision is distinct from p_revision then
    raise exception 'information_request_changed' using errcode = '23514';
  end if;

  if p_submit is null or (item.response_kind = 'document' and answer is not null)
    or (item.response_kind = 'text' and p_document is not null)
    or char_length(answer) > 2000
    or (p_submit and answer is null and p_document is null) then
    raise exception 'invalid_information_response' using errcode = '23514';
  end if;
  if p_document is not null and not exists (
    select 1 from public.case_documents where id = p_document and case_id = p_case and storage_state = 'ready'
  ) then raise exception 'invalid_information_document' using errcode = '23514'; end if;

  update public.information_requests set response_text = answer, document_id = p_document,
    revision = revision + 1, updated_at = clock_timestamp(),
    submitted_at = case when p_submit then clock_timestamp() else null end
    where id = item.id returning revision into next_revision;
  if p_submit then
    insert into public.activity_events(case_id,kind,actor_user_id,detail)
      values (p_case,'information.submitted',p_owner,jsonb_build_object('request_id',item.id));
  end if;
  return next_revision;
end;
$$;

revoke execute on function public.request_case_information(uuid,text,text,text),
  public.save_case_information(uuid,uuid,uuid,integer,text,uuid,boolean) from public, anon, authenticated;
grant execute on function public.request_case_information(uuid,text,text,text),
  public.save_case_information(uuid,uuid,uuid,integer,text,uuid,boolean) to service_role;
