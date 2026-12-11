# Migración propuesta (Fase 2.1C): Cursor SSE por orden de confirmación (`stream_seq`)

Archivo de migración aditiva: [20261211004500_secuencia_eventos_sse.sql](file:///d:/Deshakcathon/supabase/migrations/20261211004500_secuencia_eventos_sse.sql)

## 1. Por qué es necesaria esta migración

En el esquema original de `public.activity_events`:
- `id` es UUIDv4 aleatorio (`gen_random_uuid()`).
- `occurred_at` usa `DEFAULT now()`, que en PostgreSQL equivale al **inicio de la transacción** y no al momento de confirmación (*commit*).

Incluso si se usara `BIGSERIAL` / `IDENTITY` o `clock_timestamp()`:
- Las secuencias (`nextval`) son **no transaccionales**: si `Tx1` obtiene `seq = 1`, `Tx2` obtiene `seq = 2` y confirma primero, un lector SSE avanza su cursor a `2` y omite permanentemente `seq = 1` cuando `Tx1` confirma después.
- `clock_timestamp()` se evalúa al ejecutar el `INSERT`, no al confirmar la transacción, por lo que sufre exactamente la misma inversión MVCC.

## 2. Cómo garantiza el orden de confirmación

La migración introduce:
1. **`expedia_private.case_event_counters(case_id, last_seq)`** en el esquema interno no expuesto a PostgREST (`RLS` habilitado, sin permisos para `public`, `anon` ni `authenticated`).
2. **`public.activity_events.stream_seq bigint NOT NULL`** con restricción `UNIQUE (case_id, stream_seq)` (índice B-tree óptimo para `WHERE case_id = $1 AND stream_seq > $2 ORDER BY stream_seq ASC`).
3. **Trigger `BEFORE INSERT` (`expedia_private.assign_activity_stream_seq`)** que ejecuta `INSERT ... ON CONFLICT (case_id) DO UPDATE SET last_seq = last_seq + 1 RETURNING last_seq`.

Al adquirir un bloqueo de fila exclusivo sobre `case_event_counters(case_id)` hasta el `COMMIT`/`ROLLBACK`:
- Dos transacciones concurrentes sobre el **mismo expediente** se serializan únicamente en el contador de ese expediente (expedientes distintos nunca se bloquean entre sí).
- Si `Tx1` obtiene `stream_seq = N`, ninguna `Tx2` del mismo expediente puede obtener `N + 1` hasta que `Tx1` haya confirmado (o revertido).
- Por tanto, es **imposible bajo MVCC** que `stream_seq = N + 1` sea visible para un lector SSE antes de que `stream_seq = N` esté confirmado y visible.
- Si `Tx1` revierte (`ROLLBACK`), el incremento del contador también revierte sin dejar huecos.

## 3. Impacto y compatibilidad

- **Políticas RLS existentes:** **Sin cambios.** `public.activity_events` conserva su política `read_owned` intacta; `authenticated` sigue sin permisos de escritura.
- **Compatibilidad con Next.js:** **100% retrocompatible.** Todos los `INSERT INTO public.activity_events` existentes (triggers `audit_case`, `audit_action`, `audit_document`, `audit_artifact` y RPCs `request_case_approval`, `record_case_approval`, `request_case_information`, `save_case_information`) siguen funcionando sin cambios porque el trigger asigna `stream_seq` automáticamente.
- **Compatibilidad con el backend Go antes de aplicarla:** El backend detecta automáticamente en el arranque (`DetectEventStreamSeq`) si `public.activity_events.stream_seq` existe. Si aún no se aplica en el entorno, el backend sigue operando en modo degradado con cursor `(occurred_at, id)` y registra la advertencia en los logs; al aplicar la migración, cambia automáticamente al cursor estricto `<stream_seq>:<event_uuid>`.
- **Riesgo de bloqueo/deadlock:** Todo el código de negocio (SQL y Go) adquiere bloqueos en orden estricto `public.cases` → `expedia_private.case_event_counters` (o solo `case_event_counters` en inserciones aisladas de auditoría de archivos). No existe ningún flujo que bloquee `case_event_counters` antes que `public.cases`.
- **Reversibilidad:** Aditiva. Si se necesitara revertir antes de producción, basta eliminar el trigger, la función, la columna `stream_seq` y `expedia_private.case_event_counters`.

## 4. Cómo aplicarla en local cuando se apruebe

```sh
npx --yes supabase@3.6.0 migration up --local
```
