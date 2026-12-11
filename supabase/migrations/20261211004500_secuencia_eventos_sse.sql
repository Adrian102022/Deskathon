-- Migración aditiva (Fase 2.1C): ordenamiento por confirmación por expediente para SSE.
-- No altera políticas RLS existentes ni tablas públicas de negocio fuera de añadir stream_seq
-- en public.activity_events y un contador interno por expediente en expedia_private.

create table expedia_private.case_event_counters (
  case_id uuid primary key references public.cases(id) on delete cascade,
  last_seq bigint not null default 0 check (last_seq >= 0)
);

alter table expedia_private.case_event_counters enable row level security;
revoke all on table expedia_private.case_event_counters from public, anon, authenticated, service_role;
grant select, insert, update, delete on table expedia_private.case_event_counters to service_role;

alter table public.activity_events
  add column stream_seq bigint;

with ordered as (
  select
    id,
    row_number() over (partition by case_id order by occurred_at asc, id asc) as seq
  from public.activity_events
)
update public.activity_events e
set stream_seq = ordered.seq
from ordered
where e.id = ordered.id;

insert into expedia_private.case_event_counters (case_id, last_seq)
select case_id, coalesce(max(stream_seq), 0)
from public.activity_events
group by case_id
on conflict (case_id) do update
  set last_seq = greatest(expedia_private.case_event_counters.last_seq, excluded.last_seq);

alter table public.activity_events
  alter column stream_seq set not null,
  add constraint activity_events_stream_seq_positive check (stream_seq > 0),
  add constraint activity_events_case_stream_seq_key unique (case_id, stream_seq);

-- Asigna un consecutivo estricto por expediente serializado mediante bloqueo de fila
-- en expedia_private.case_event_counters, garantizando que el orden de stream_seq
-- coincida con el orden real de confirmación (commit) visible bajo MVCC.
create function expedia_private.assign_activity_stream_seq() returns trigger
language plpgsql set search_path = '' as $$
declare next_seq bigint;
begin
  if new.stream_seq is not null then
    raise exception 'activity_stream_seq_is_managed' using errcode = '23514';
  end if;

  insert into expedia_private.case_event_counters (case_id, last_seq)
  values (new.case_id, 1)
  on conflict (case_id) do update
    set last_seq = expedia_private.case_event_counters.last_seq + 1
  returning last_seq into next_seq;

  new.stream_seq := next_seq;
  return new;
end;
$$;

create trigger assign_activity_stream_seq
  before insert on public.activity_events
  for each row execute function expedia_private.assign_activity_stream_seq();

revoke execute on function expedia_private.assign_activity_stream_seq() from public, anon, authenticated;
grant execute on function expedia_private.assign_activity_stream_seq() to service_role;
