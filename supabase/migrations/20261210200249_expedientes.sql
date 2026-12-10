create schema if not exists expedia_private;
revoke all on schema expedia_private from public, anon, authenticated;

create type public.case_status as enum (
  'draft', 'planning', 'researching', 'analyzing', 'awaiting_input', 'preparing',
  'awaiting_approval', 'approved', 'executing', 'verifying', 'completed', 'blocked', 'failed'
);

create table public.cases (
  id uuid primary key default gen_random_uuid(),
  owner_id uuid not null references auth.users(id),
  request text not null check (char_length(btrim(request)) between 1 and 2000),
  status public.case_status not null default 'draft',
  completion_source_id uuid,
  completed_at timestamptz,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  check ((status = 'completed') = (completion_source_id is not null)),
  check ((status = 'completed') = (completed_at is not null)),
  unique (id, owner_id)
);
create index cases_owner_recent on public.cases (owner_id, updated_at desc, id);

create table public.agent_tasks (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null references public.cases(id),
  agent_role text not null check (agent_role in ('planner','researcher','document_analyst','executor','auditor','follow_up')),
  objective text not null check (btrim(objective) <> ''),
  status text not null default 'pending' check (status in ('pending','running','blocked','completed','failed')),
  required boolean not null default true,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  unique (case_id, id)
);

create table public.agent_runs (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null,
  task_id uuid not null,
  status text not null default 'running' check (status in ('running','completed','failed','cancelled')),
  started_at timestamptz not null default now(),
  finished_at timestamptz,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  foreign key (case_id, task_id) references public.agent_tasks(case_id, id),
  check ((status = 'running') = (finished_at is null)),
  check (finished_at >= started_at)
);
create index agent_runs_by_task on public.agent_runs (case_id, task_id, started_at desc);

create table public.sources (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null references public.cases(id),
  url text not null check (url ~ '^https?://[^[:space:]]+$'),
  title text not null check (btrim(title) <> ''),
  publisher text not null check (btrim(publisher) <> ''),
  purpose text not null default 'reference' check (purpose in ('reference','action_confirmation','completion')),
  consulted_at timestamptz not null default now(),
  verified_at timestamptz,
  verification_note text,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  unique (case_id, id),
  check (
    (verified_at is null and verification_note is null)
    or (verified_at is not null and verified_at >= consulted_at
      and verification_note is not null and btrim(verification_note) <> '')
  )
);
alter table public.cases add foreign key (id, completion_source_id) references public.sources(case_id, id);

create table public.case_documents (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null,
  uploaded_by uuid not null,
  object_key text generated always as (case_id::text || '/documents/' || id::text) stored unique,
  file_name text not null check (char_length(btrim(file_name)) between 1 and 180),
  media_type text not null check (media_type in ('application/pdf','image/jpeg','image/png')),
  byte_size integer not null check (byte_size between 1 and 15000000),
  sha256 text not null check (sha256 ~ '^[0-9a-f]{64}$'),
  storage_state text not null default 'pending' check (storage_state in ('pending','ready')),
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  foreign key (case_id, uploaded_by) references public.cases(id, owner_id)
);
create index case_documents_by_case on public.case_documents (case_id, created_at, id);

create table public.artifacts (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null references public.cases(id),
  task_id uuid,
  source_id uuid not null,
  kind text not null check (kind in ('receipt','report','export','evidence')),
  object_key text generated always as (case_id::text || '/artifacts/' || id::text) stored unique,
  file_name text not null check (char_length(btrim(file_name)) between 1 and 180),
  media_type text not null check (media_type in ('application/pdf','image/jpeg','image/png')),
  byte_size integer not null check (byte_size between 1 and 15000000),
  sha256 text not null check (sha256 ~ '^[0-9a-f]{64}$'),
  storage_state text not null default 'pending' check (storage_state in ('pending','ready')),
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  foreign key (case_id, task_id) references public.agent_tasks(case_id, id),
  foreign key (case_id, source_id) references public.sources(case_id, id)
);
create index artifacts_by_case on public.artifacts (case_id, created_at, id);
create index artifacts_by_task on public.artifacts (case_id, task_id);
create index artifacts_by_source on public.artifacts (case_id, source_id);

create table public.external_actions (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null,
  task_id uuid not null,
  revision integer not null default 1 check (revision > 0),
  replaces_action_id uuid,
  tool_id text not null check (btrim(tool_id) <> ''),
  target text not null check (btrim(target) <> ''),
  description text not null check (btrim(description) <> ''),
  input jsonb not null default '{}'::jsonb check (jsonb_typeof(input) = 'object'),
  effect text not null check (effect in ('read_only','reversible','irreversible')),
  requires_approval boolean not null,
  required boolean not null default true,
  status text not null default 'pending' check (status in ('pending','awaiting_approval','executing','confirmed','failed','uncertain','cancelled')),
  started_at timestamptz,
  confirmed_at timestamptz,
  confirmation_source_id uuid,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  foreign key (case_id, task_id) references public.agent_tasks(case_id, id),
  foreign key (case_id, replaces_action_id) references public.external_actions(case_id, id),
  foreign key (case_id, confirmation_source_id) references public.sources(case_id, id),
  unique (case_id, id, revision),
  unique (case_id, id),
  unique (case_id, replaces_action_id),
  check (effect <> 'irreversible' or requires_approval),
  check ((status = 'confirmed') = (confirmed_at is not null)),
  check ((status = 'confirmed') = (confirmation_source_id is not null)),
  check (status not in ('executing','confirmed','uncertain') or started_at is not null)
);
create index external_actions_by_task on public.external_actions (case_id, task_id);
create index external_actions_by_source on public.external_actions (case_id, confirmation_source_id);

create table public.approvals (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null,
  action_id uuid not null,
  action_revision integer not null,
  requested_from_user_id uuid not null,
  status text not null default 'pending' check (status in ('pending','approved','rejected')),
  requested_at timestamptz not null default now(),
  expires_at timestamptz not null,
  decided_by_user_id uuid references auth.users(id),
  decided_at timestamptz,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  foreign key (case_id, action_id, action_revision) references public.external_actions(case_id, id, revision),
  foreign key (case_id, requested_from_user_id) references public.cases(id, owner_id),
  unique (case_id, action_id, action_revision),
  check (expires_at > requested_at),
  check (
    (status = 'pending' and decided_by_user_id is null and decided_at is null)
    or (status <> 'pending' and decided_by_user_id is not null and decided_by_user_id = requested_from_user_id
      and decided_at is not null and decided_at >= requested_at and decided_at < expires_at)
  )
);
create index approvals_by_decider on public.approvals (decided_by_user_id) where decided_by_user_id is not null;

create table public.activity_events (
  id uuid primary key default gen_random_uuid(),
  case_id uuid not null references public.cases(id),
  kind text not null check (btrim(kind) <> ''),
  actor_user_id uuid,
  detail jsonb not null default '{}'::jsonb check (jsonb_typeof(detail) = 'object'),
  occurred_at timestamptz not null default now(),
  foreign key (case_id, actor_user_id) references public.cases(id, owner_id)
);
create index activity_events_timeline on public.activity_events (case_id, occurred_at desc, id);
