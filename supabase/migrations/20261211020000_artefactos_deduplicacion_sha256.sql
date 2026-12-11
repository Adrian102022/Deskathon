-- Garantiza deduplicación atómica de artefactos por (case_id, sha256)
-- evitando filas y cargas duplicadas ante ejecuciones concurrentes.
-- No altera políticas RLS ni permisos existentes.

with ranked as (
  select
    id,
    row_number() over (
      partition by case_id, sha256
      order by (storage_state = 'ready') desc, created_at asc, id asc
    ) as rn
  from public.artifacts
)
delete from public.artifacts a
using ranked r
where a.id = r.id
  and r.rn > 1;

create unique index if not exists artifacts_case_sha256_uidx
  on public.artifacts (case_id, sha256);
