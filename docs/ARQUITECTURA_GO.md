# ExpedIA — Arquitectura del Backend Autónomo en Go

> **Estado:** Auditoría técnica de solo lectura y diseño arquitectónico previo a la implementación.  
> **Principio rector:** Conservar el frontend en Next.js y la base de datos/seguridad en Supabase tal como existen hoy; introducir un backend independiente en **Go (Golang)** únicamente para la orquestación autónoma, la ejecución duradera de tareas, las herramientas externas y la futura integración con OpenRouter.

---

## 1. Diagnóstico técnico del repositorio actual

### 1.1 Mapa de componentes existentes

| Capa | Ubicación actual | Qué hace hoy | Decisión arquitectónica |
| --- | --- | --- | --- |
| **Frontend y rutas UI** | `src/app/` (`/`, `/acceso`, `/ejecucion`, `/datos-faltantes`, `/autorizacion`, `/completado`) | Interfaz oscura escritorio/móvil en Next.js 16.5 (App Router) + React 19 + Tailwind CSS 4. Soporta modo vista previa (sin env de Supabase) y modo persistido. | **Conservar intacto.** Solo conectar notificaciones a Go en acciones de usuario y lectura de estado/stream. |
| **Autenticación y sesión** | `src/proxy.ts`, `src/lib/supabase/session.ts`, `src/app/acceso/actions.ts` | `@supabase/ssr` con cookies `httpOnly: true, sameSite: "lax"`. `proxy.ts` refresca sesión vía `getClaims()` y marca `Cache-Control: private, no-store`. `getSession()` valida con `auth.getUser()`. | **Conservar en Next.js.** Go valida los JWT de Supabase sin duplicar autenticación. |
| **Server Actions de negocio** | `src/app/expediente-actions.ts` | `saveCase` (crea borrador idempotente por UUID), `decideApproval` (valida `resolveApprovalReview` + RPC `record_case_approval`), `saveInformation` (RPC `save_case_information`). | **Conservar y extender mínimamente** para disparar comandos asíncronos a Go (`start` / `resume`) tras confirmar en Postgres. |
| **API de archivos** | `src/app/api/expedientes/[id]/documentos/route.ts`, `src/app/api/expedientes/[id]/archivos/[kind]/[fileId]/route.ts`, `src/lib/documents/*` | Subida privada con validación de extensión, MIME, magic bytes (PDF/JPG/PNG), límite duro de 15 MB sin confiar en `Content-Length`, SHA-256 y protocolo de 3 pasos (`pending` → upload → `ready`) con compensación compare-and-delete. Descarga protegida por RLS de sesión. | **Conservar en Next.js** para archivos del usuario. Go reutiliza exactamente el mismo bucket `expedia-files` y el mismo protocolo de 3 pasos para `artifacts`. |
| **Lectura y presentación de casos** | `src/features/cases/persistence.ts`, `overview.ts`, `presentation.ts`, `approval-review.ts`, `result.ts`, `status.ts` | Consultas por propietario protegidas por RLS, catálogo de 13 estados (`CASE_STATUSES`), validación de alcance de aprobación y evaluación de cierre verificado. | **Conservar en Next.js.** Sus invariantes pasan a ser contratos compartidos con Go. |
| **Contratos de agentes y ejecución (solo interfaces)** | `src/features/agents/contracts.ts`, `src/lib/ai/provider.ts`, `src/lib/execution/contracts.ts`, `src/lib/orchestrator/authorization.ts`, `src/types/*` | Definen los 6 roles (`planner`, `researcher`, `document_analyst`, `executor`, `auditor`, `follow_up`), `ToolAdapter`, `AiProvider`, `canStartExternalAction` y tipos de dominio. Sin implementación ejecutable aún. | **Portar como especificación del motor en Go.** Mantener los contratos TS en Next.js para no romper `tests/contracts.types.ts` ni `tests/authorization.test.ts`. |
| **Base de datos y seguridad** | `supabase/migrations/*.sql` (3 migraciones), `supabase/config.jsonc` | 10 tablas en `public`, esquema interno `expedia_private`, 5 RPCs transaccionales, triggers de máquina de estados e inmutabilidad, RLS estricto y bucket privado `expedia-files`. | **Fuente única de verdad.** No duplicar tablas ni relajar políticas RLS. |
| **Pruebas automatizadas** | `tests/*.test.ts` (20 pruebas con `node --test` y PGlite) | Verifican los 13 estados, política de autorización, alcance de aprobación, comprobantes, validación de archivos y las 3 migraciones SQL + RLS sin Docker. | **Conservar** y complementar con pruebas equivalentes en Go contra PostgreSQL real con las mismas migraciones. |

### 1.2 Inventario de base de datos existente (reutilización 100%)

Todas las tablas de negocio ya existen y tienen **RLS habilitado**, `REVOKE ALL` a `public/anon/authenticated` y escritura restringida exclusivamente a `service_role`:

1. `public.cases` — Expediente raíz con enum `public.case_status` (13 estados), `completion_source_id`, `completed_at`, identidad inmutable (`guard_case`) y auditoría automática (`audit_case`).
2. `public.agent_tasks` — Tareas por rol (`planner`, `researcher`, `document_analyst`, `executor`, `auditor`, `follow_up`), `objective`, `status` (`pending`, `running`, `blocked`, `completed`, `failed`), `required`.
3. `public.agent_runs` — Intentos de ejecución de cada tarea (`case_id`, `task_id`, `status`: `running`, `completed`, `failed`, `cancelled`, `started_at`, `finished_at`).
4. `public.sources` — Fuentes consultadas y verificadas (`reference`, `action_confirmation`, `completion`), inmutables tras verificarse (`guard_source`).
5. `public.case_documents` — Documentos del usuario (`object_key` generado `<case_id>/documents/<id>`, `storage_state`: `pending` → `ready`, `sha256`).
6. `public.artifacts` — Resultados generados por agentes (`receipt`, `report`, `export`, `evidence`, ligados a `source_id` y `task_id`; los `receipt` exigen fuente verificada en `guard_file`).
7. `public.external_actions` — Acciones externas con alcance inmutable (`revision`, `replaces_action_id`, `tool_id`, `target`, `description`, `input`, `effect`, `requires_approval`, `required`, `status`, `started_at`, `confirmed_at`, `confirmation_source_id`) y auditoría automática (`audit_action`).
8. `public.approvals` — Solicitudes y decisiones de autorización vinculadas a `(case_id, action_id, action_revision)` y `owner_id`, con expiración e inmutabilidad (`guard_approval`).
9. `public.activity_events` — Bitácora append-only visible para el propietario.
10. `public.information_requests` — Preguntas o solicitudes de documentos (`text` | `document`) con control de concurrencia optimista (`revision`) e idempotencia en reintentos.

**RPCs transaccionales existentes (solo `service_role`):**
- `public.request_case_approval(p_case, p_action, p_revision, p_expires_at)`
- `public.record_case_approval(p_owner, p_case, p_action, p_revision, p_approval, p_decision)`
- `public.claim_external_action(p_case, p_action, p_revision)`
- `public.request_case_information(p_case, p_question, p_reason, p_kind)`
- `public.save_case_information(p_owner, p_case, p_request, p_revision, p_text, p_document, p_submit)`

### 1.3 Hallazgos clave de la auditoría que condicionan el diseño en Go

1. **Cookies `httpOnly` y ausencia de variables `NEXT_PUBLIC_`:** Actualmente Next.js no expone `SUPABASE_URL` ni `SUPABASE_PUBLISHABLE_KEY` al navegador; toda la interacción con Supabase ocurre del lado del servidor con cookies `httpOnly`. Esto favorece usar **Next.js como BFF (Backend-for-Frontend)** hacia Go, evitando exponer tokens o endpoints internos al navegador.
2. **Contrato estricto de `external_actions.input`:** `src/features/cases/approval-review.ts` exige exactamente dos claves (`fields` y `attachments`, sin claves extra, máximo 20 campos y 30 adjuntos con UUIDs en minúsculas de archivos `ready` del mismo expediente). Si Go guarda un JSON con otra forma, la UI y `decideApproval` bloquearán la autorización.
3. **Resolución de `information_requests`:** `save_case_information` registra `information.submitted` pero **no** cambia `cases.status` desde `awaiting_input`. Go debe ser el responsable de evaluar si todas las solicitudes pendientes fueron entregadas y mover el expediente a `analyzing` o `preparing`.
4. **Reglas de transición en `guard_case`:**
   - Un caso nuevo siempre nace en `draft`.
   - Desde `blocked` (pausa) se puede volver a `planning`, `researching`, `analyzing`, `awaiting_input`, `preparing`, `awaiting_approval`, `verifying` o `failed`, pero **no** directamente a `executing` ni a `approved`. Pausar y reanudar durante una ejecución debe volver a `preparing` o `verifying` para revalidar aprobaciones y acciones inciertas.
   - El cierre (`completed`) exige pasar por `verifying`, tener `completion_source_id` verificada (`purpose = 'completion'`), todas las `agent_tasks` obligatorias en `completed` y todas las `external_actions` obligatorias en `confirmed` (o reemplazadas).
5. **Reloj autoritativo de PostgreSQL:** `guard_case` y `guard_action` validan `consulted_at >= created_at/started_at` y `verified_at <= clock_timestamp()`. Go nunca debe depender del reloj local del contenedor para marcas verificadas; debe usar `now()`/`clock_timestamp()` en SQL.
6. **Brechas mínimas para ejecución duradera en Go:**
   - `agent_runs` todavía no tiene columnas de arrendamiento (*lease*), *heartbeat*, `worker_id` ni `checkpoint` para recuperar trabajos si un proceso Go muere a mitad de ejecución.
   - `supabase/migrations/` no configura todavía `ALTER PUBLICATION supabase_realtime` para suscripciones en vivo desde el cliente.
   - El botón `Pausar ejecución` en `src/components/execution-monitor.tsx` actualmente solo pausa el estado visual local; con Go pasará a invocar una pausa real persistida.

---

## 2. Arquitectura propuesta

### 2.1 Vista general y separación de responsabilidades

```mermaid
flowchart LR
    User["Usuario (Web / Móvil)"] --> Next["Next.js Frontend y BFF"]
    Next -->|"Lecturas RLS (Session Cookie)"| SupaAuth["Supabase Auth + PostgREST"]
    Next -->|"Upload/Download privado"| SupaStorage["Supabase Storage (expedia-files)"]
    Next -->|"Comandos autenticados (Bearer JWT)"| GoAPI["Backend Go: HTTP API"]
    GoAPI -->|"Valida JWT (JWKS / Auth API)"| SupaAuth
    GoAPI -->|"Encola / pausa / reanuda"| PG["Supabase PostgreSQL (public + expedia_private)"]
    GoWorker["Backend Go: Worker Pool"] -->|"Claim con SKIP LOCKED + RPCs"| PG
    GoWorker -->|"Lee docs / guarda artifacts"| SupaStorage
    GoWorker -->|"Fase futura: Tool Calling"| OpenRouter["OpenRouter API"]
    GoWorker -->|"Adaptadores autorizados"| External["Portales / APIs / MCP externos"]
    PG -.->|"Fase 2: Realtime / SSE"| Next
```

### 2.2 Responsabilidades claras por componente

- **Next.js (Frontend + BFF):**
  - Renderiza la UI de escritorio y móvil (sin eliminar el modo vista previa cuando no hay Supabase).
  - Mantiene inicio/cierre de sesión con Supabase Auth (`@supabase/ssr`), lecturas directas protegidas por RLS (`listCases`, `getCaseOverview`), subida/descarga de documentos de usuario (`/api/expedientes/...`) y registro de decisiones humanas (`decideApproval`, `saveInformation`).
  - Actúa como proxy autenticado hacia Go para comandos del flujo autónomo (`iniciar`, `pausar`, `reanudar`, `estado del motor`, `stream SSE`).
- **Supabase (Auth + PostgreSQL + Storage + Realtime):**
  - **Auth:** Única fuente de identidad de usuarios y emisión de JWTs.
  - **PostgreSQL:** Única fuente de verdad del estado del trámite, auditoría, autorizaciones, solicitudes de información, evidencias y cola duradera de tareas.
  - **Storage:** Almacenamiento cifrado y privado en `expedia-files`.
  - **Realtime (Fase posterior):** Difusión de cambios de `cases`, `agent_tasks`, `activity_events`, `approvals` e `information_requests` hacia clientes autorizados por RLS.
- **Backend en Go (`expedia-engine`):**
  - **Un solo binario desplegable** (con modos opcionales `all`, `api`, `worker` vía bandera/env) para mantener el despliegue simple en Fase 1 y escalar horizontalmente API y workers por separado cuando crezca la carga.
  - **API HTTP interna/externa:** Recibe comandos de control de ciclo de vida del expediente, valida la sesión de Supabase y persiste intenciones de trabajo en Postgres.
  - **Orquestador y Worker Pool:** Ejecuta la máquina de estados del expediente, coordina los 6 roles de agente, controla presupuestos y reintentos, reclama acciones externas con `claim_external_action`, guarda evidencias/artefactos y recupera tareas interrumpidas por *leases*.

---

## 3. Flujo de datos de punta a punta

```mermaid
sequenceDiagram
    participant U as Usuario
    participant N as Next.js (BFF)
    participant P as Supabase Postgres
    participant G as Backend Go (API + Worker)
    participant S as Supabase Storage

    U->>N: Crea solicitud (+ adjuntos opcionales)
    N->>P: saveCase (status='draft') + uploadDocument ('ready')
    N->>G: POST /v1/cases/{id}/start (Bearer Supabase JWT)
    G->>P: Valida owner_id + transiciona draft -> planning + crea tarea 'planner'
    G-->>N: 202 Accepted (run encolado)

    Note over G,P: Worker reclama agent_task con FOR UPDATE SKIP LOCKED
    G->>S: Descarga documentos 'ready' y verifica SHA-256
    G->>P: Ejecuta planner/researcher/analyst -> actualiza tasks y sources

    alt Falta información del usuario
        G->>P: status -> awaiting_input + RPC request_case_information
        U->>N: Responde en UI (saveInformation submit=true)
        N->>P: RPC save_case_information
        N->>G: POST /v1/cases/{id}/resume (Bearer JWT)
        G->>P: Verifica pendientes=0 -> awaiting_input -> preparing
    end

    alt Acción externa requiere autorización
        G->>P: Inserta external_action (input={fields,attachments}) + RPC request_case_approval
        U->>N: Revisa alcance y autoriza (decideApproval)
        N->>P: RPC record_case_approval (cases.status -> approved)
        N->>G: POST /v1/cases/{id}/resume (Bearer JWT)
        G->>P: approved -> executing + RPC claim_external_action (una sola vez)
        G->>P: Ejecuta adaptador + guarda source verificada + artifact ('ready')
        G->>P: external_action -> confirmed -> case verifying -> completed
    end
```

---

## 4. Comunicación Next.js ↔ Go y validación de sesiones

### 4.1 Patrón de comunicación (BFF primero)

1. El navegador **nunca** habla directamente con el backend Go con credenciales propias en la fase inicial; invoca Server Actions o Route Handlers de Next.js (`/api/motor/...` o extensiones dentro de `expediente-actions.ts`).
2. En el servidor de Next.js:
   - Se valida al usuario con `getSession()` (que llama a `auth.getUser()`).
   - Se obtiene el `access_token` de la sesión actual desde las cookies del servidor (`supabase.auth.getSession()` solo después de haber verificado identidad con `getUser()`).
   - Next.js llama a Go vía `GO_BACKEND_URL` enviando:
     - `Authorization: Bearer <supabase_access_token>`
     - `X-Request-Id: <uuid>` (trazabilidad)
     - `Idempotency-Key: <uuid>` (en comandos mutadores `start`, `pause`, `resume`)
     - Opcionalmente en red privada/mTLS o header HMAC de servicio (`X-Internal-Gateway`) si Go no se expone públicamente.

### 4.2 Validación de sesiones de Supabase en Go

Go **nunca confía en un `user_id` enviado por cabecera**. Implementa un middleware de autenticación en dos niveles:

1. **Verificación criptográfica del JWT (rápida, para todas las rutas `/v1/*`):**
   - Descarga y cachea las llaves públicas JWKS de `${SUPABASE_URL}/auth/v1/.well-known/jwks.json` con refresco periódico y recarga ante `kid` desconocido (soportando las llaves asimétricas modernas de Supabase Auth; opcionalmente fallback HS256 solo si el proyecto local/heredado usa secreto simétrico).
   - Verifica estrictamente: firma válida, `exp` vigente (con *leeway* <= 30s), `iss` igual a `${SUPABASE_URL}/auth/v1`, `aud == "authenticated"`, `role == "authenticated"`, y `sub` UUID válido.
   - **Regla de seguridad:** Nunca tomar decisiones de autorización usando `user_metadata` del JWT (es editable por el usuario). Solo usar `sub` y verificar propiedad real contra `public.cases.owner_id = sub` en PostgreSQL.
2. **Verificación de sesión activa para comandos sensibles (`start`, `pause`, `resume`):**
   - Porque revocar una sesión o eliminar un usuario en Supabase Auth no invalida automáticamente un JWT antes de su `exp`, Go puede validar el token contra `GET ${SUPABASE_URL}/auth/v1/user` (enviando `apikey: SUPABASE_PUBLISHABLE_KEY` y `Authorization: Bearer <token>`) con timeout corto (2–3s) y caché en memoria muy acotado (ej. 15–30s por `session_id`) o verificación directa por comando de control.
3. **Control de propiedad (anti-BOLA / anti-IDOR):**
   - Todo handler que reciba `{caseId}` consulta `SELECT owner_id, status FROM public.cases WHERE id = $1 AND owner_id = $2`. Si no existe fila, responde `404 Not Found` (sin filtrar si el UUID pertenece a otro usuario).

### 4.3 Estrategia de actualización en tiempo real hacia la UI

- **Fase 1 (inmediata, sin cambiar el modelo de cookies `httpOnly`):**
  - El backend Go expone `GET /v1/cases/{id}/events` como **Server-Sent Events (SSE)** (o *long-polling* ligero) reenviado por un Route Handler en Next.js (`/api/expedientes/[id]/eventos`), que emite actualizaciones cuando cambian `cases.status`, `agent_tasks`, `activity_events`, `approvals` o `information_requests`.
  - Si la conexión SSE cae, el cliente hace *fallback* a `router.refresh()` periódico solo mientras el caso está en un estado activo (`planning`, `researching`, `analyzing`, `preparing`, `approved`, `executing`, `verifying`) y no está pausado.
- **Fase 2 (Supabase Realtime nativo):**
  - Requiere añadir las tablas de lectura (`cases`, `agent_tasks`, `activity_events`, `approvals`, `information_requests`) a la publicación `supabase_realtime` en una migración futura y decidir la estrategia segura de token efímero en cliente sin debilitar las cookies `httpOnly` de SSR. Al estar ya cubiertas todas estas tablas con políticas RLS `SELECT TO authenticated`, Realtime heredará automáticamente el aislamiento por propietario.

---

## 5. Contratos de endpoints del backend Go

Todos los endpoints viven bajo `/v1`, devuelven JSON (`application/json`) con errores homogéneos `{ "code": "...", "message": "...", "request_id": "..." }` y textos comprensibles para el usuario en español cuando apliquen.

| Método y Ruta | Auth | Propósito | Comportamiento e idempotencia |
| --- | --- | --- | --- |
| `GET /healthz` | Pública (red interna) | *Liveness* del proceso Go | Responde `200 OK` sin tocar DB. |
| `GET /readyz` | Pública (red interna) | *Readiness* | Verifica ping a PostgreSQL y disponibilidad de JWKS. |
| `POST /v1/cases/{id}/start` | Bearer Supabase JWT | Inicia ejecución autónoma de un borrador (`draft`) | Valida propiedad (`owner_id = sub`). Si el caso está en `draft`, transiciona a `planning`, crea tarea inicial `planner` y despierta al worker pool (`202 Accepted`). Si ya fue iniciado, es idempotente (`200 OK` con estado actual). |
| `POST /v1/cases/{id}/pause` | Bearer Supabase JWT | Pausa real del expediente (conecta el botón `Pausar ejecución`) | Valida propiedad. Señaliza cancelación cooperativa al *run* activo, marca `agent_runs` en curso como `cancelled` al detenerse y transiciona `cases.status` a `blocked` (registrando evento claro en `activity_events`). Si el caso ya está `completed`/`failed`, devuelve `409 Conflict`. |
| `POST /v1/cases/{id}/resume` | Bearer Supabase JWT | Reanuda tras `blocked`, `awaiting_input` (cuando ya se entregaron respuestas) o `approved` | Valida propiedad y precondiciones reales en Postgres: en `awaiting_input` exige 0 solicitudes sin `submitted_at`; en `approved` verifica aprobación vigente; en `blocked` reingresa a la etapa segura (`preparing` o `planning`). Encola el siguiente paso y responde `202 Accepted`. |
| `GET /v1/cases/{id}/runtime` | Bearer Supabase JWT | Estado operativo resumido del motor para el expediente | Devuelve estado del caso, etapa actual, si hay un *run* activo, si está pausado y marcas de tiempo; **nunca** expone *prompts*, tokens, RAM ni cadenas internas de razonamiento. |
| `GET /v1/cases/{id}/events` | Bearer Supabase JWT | Flujo SSE de cambios de estado y actividades del expediente | Emite eventos sanitizados (`case.updated`, `task.updated`, `activity.created`, `approval.requested`, `information.requested`, `heartbeat`) con `Last-Event-ID` para reconexión sin pérdida. |

> **Nota intencional:** No se crean endpoints en Go para crear casos, subir/descargar documentos de usuario, guardar respuestas de información ni registrar aprobaciones, porque esas rutas/Server Actions **ya existen, están probadas y funcionan en Next.js**. Solo después de confirmar en Postgres, Next.js llama a `/start` o `/resume` en Go.

---

## 6. Motor de ejecución autónoma, persistencia y recuperación

### 6.1 Diseño del motor sin duplicar tablas

El motor opera como una **máquina de estados dirigida por tareas persistidas en PostgreSQL**, reutilizando exactamente las 10 tablas actuales:

1. **Unidad de trabajo:** cada fila `pending` en `public.agent_tasks` pertenece a un `case_id` y a uno de los 6 roles (`planner`, `researcher`, `document_analyst`, `executor`, `auditor`, `follow_up`).
2. **Intento de ejecución:** cada vez que un worker toma una tarea, abre una fila `running` en `public.agent_runs` y marca la tarea como `running`.
3. **Progresión determinista por fases:**
   - `draft` → `planning` (`planner` descompone la solicitud y crea tareas de investigación/análisis).
   - `planning` → `researching` / `analyzing` (`researcher` consulta fuentes y registra `sources`; `document_analyst` lee `case_documents` `ready` y extrae datos).
   - Si faltan datos o archivos: `cases.status` → `awaiting_input` + RPC `request_case_information(...)`. El worker termina el *run* como `completed` y **no consume recursos** mientras espera al usuario.
   - `preparing`: consolida datos y archivos para la acción propuesta. Si requiere consentimiento (`effect == 'irreversible'` o `requires_approval == true`), construye `external_actions.input` con el esquema exacto `{ "fields": {...}, "attachments": [...] }`, inserta la fila en `external_actions` y llama a `request_case_approval(...)`. El worker se detiene hasta que el usuario decida.
   - `approved` → `executing`: tras la decisión humana y la llamada a `/resume`, el worker verifica `canStartExternalAction` en Go (doble defensa), mueve el caso a `executing` y reclama la acción **una sola vez** con `SELECT public.claim_external_action(case_id, action_id, revision)`. Solo si devuelve `true` invoca al `ToolAdapter`.
   - Resultado de acción externa:
     - **Confirmado:** guarda `source` verificada (`action_confirmation`), sube `artifact` con protocolo 3 pasos (`pending` → upload → `ready`), marca `external_actions.status = 'confirmed'`.
     - **Incierto (`uncertain`):** timeout o error de red tras haber enviado la petición externa. **Prohibido reintentar automáticamente una acción irreversible.** Marca `external_actions.status = 'uncertain'`, pasa el caso a `verifying` o `blocked` y registra actividad clara para conciliación (`auditor` / revisión humana).
     - **Fallido verificable antes de envío:** marca `failed`, decide si crea una revisión sucesora (`revision + 1`, `replaces_action_id`) o pausa el trámite.
   - `verifying` → `completed`: `auditor` verifica evidencia de cierre (`sources.purpose = 'completion'`, `verified_at` asignado por Postgres), verifica que todas las tareas y acciones obligatorias estén concluidas, y transiciona `cases` a `completed` con `completion_source_id`.

### 6.2 Persistencia de estado, arrendamientos (*leases*) y recuperación tras caídas

Para sobrevivir reinicios, despliegues o caídas de contenedores Go sin ejecutar dos veces una misma tarea ni dejar trabajos colgados:

- **Adición mínima de esquema (una sola migración futura, en `expedia_private` o columnas aditivas en `agent_runs`, sin duplicar tablas de negocio):**
  - En `expedia_private.task_leases` (preferido para no tocar tablas `public` expuestas a PostgREST):
    - `run_id uuid primary key references public.agent_runs(id)`
    - `case_id uuid not null`
    - `task_id uuid not null unique` *(garantiza a nivel SQL que nunca haya dos workers activos sobre la misma tarea)*
    - `worker_id text not null`
    - `leased_until timestamptz not null`
    - `attempt integer not null default 1`
    - `max_attempts integer not null default 3`
    - `checkpoint jsonb not null default '{}'::jsonb` *(estado interno reanudable del paso, nunca expuesto al usuario)*
    - `pause_requested boolean not null default false`
  - Un índice parcial en `public.agent_tasks (created_at, id) WHERE status = 'pending'` para selección O(1) de trabajo pendiente.
- **Reclamo seguro con múltiples réplicas Go:**
  - Los workers reclaman tareas con `SELECT ... FROM public.agent_tasks ... WHERE status = 'pending' ... FOR UPDATE SKIP LOCKED LIMIT 1` dentro de una transacción que valida que `cases.status` esté en un estado ejecutable, cambia la tarea a `running`, inserta `agent_runs` (`running`) y crea el *lease* en `expedia_private.task_leases` con `leased_until = now() + interval '45 seconds'`.
- **Latido (*heartbeat*) y cancelación cooperativa:**
  - Mientras una tarea corre, una goroutine ligera renueva `leased_until` cada 15 segundos y lee `pause_requested` (y verifica que `cases.status <> 'blocked'`). Si se solicitó pausa, cancela el `context.Context` del *run* de forma limpia.
- **Reconciliador de trabajos huérfanos (*Sweeper*):**
  - Cada 30 segundos, un proceso de recuperación busca *leases* vencidos (`leased_until < now()`):
    - Si la tarea tiene una `external_action` en estado `executing`, **NO** la reejecuta ciegamente: marca la acción como `uncertain`, cierra el `agent_run` como `failed` y mueve el caso a `verifying`/`blocked` para verificación antes de cualquier reintento.
    - Si es una tarea idempotente (`planner`, `researcher`, `document_analyst`, `auditor`) y `attempt < max_attempts`, cierra el `agent_run` anterior como `failed`, libera el *lease* y regresa `agent_tasks.status` a `pending` (con *backoff* exponencial) conservando el `checkpoint` en `expedia_private`.
    - Si supera `max_attempts`, marca `agent_tasks.status = 'failed'`, registra evento en `activity_events` y transiciona el caso a `blocked` o `failed`.

---

## 7. Integración futura con OpenRouter (Tool Calling)

> **Nota:** En esta fase **no** se conecta OpenRouter. El diseño define las interfaces y salvaguardas para integrarlo en la fase correspondiente sin reescribir el motor.

### 7.1 Abstracción del proveedor en Go

```go
type Provider interface {
    ID() string
    Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
}
```

- `CompletionRequest` incluye `Model`, `SystemPrompt`, `Messages`, `Tools []ToolSpec`, `MaxTokens`, `Temperature`, `Metadata` (sin PII innecesaria).
- `CompletionResponse` devuelve `Content`, `ToolCalls []ToolCall`, `FinishReason`, `Usage`, `ProviderRequestID`.
- En Fase 1 se usa un `DeterministicStubProvider` para pruebas y recorrido completo de punta a punta; en Fase 3 se implementa `openrouter.Client` contra el endpoint compatible con OpenAI Chat Completions (`/api/v1/chat/completions`) usando `OPENROUTER_API_KEY` y `OPENROUTER_MODEL` únicamente en el entorno del servidor Go.

### 7.2 Bucle controlado de Tool Calling

1. **Lista blanca por rol:** Cada rol de agente (`AGENT_ROLES`) tiene un subconjunto explícito de herramientas permitidas (espejo de `Agent.allowedToolIds` en `src/features/agents/contracts.ts`). El modelo nunca recibe definiciones de herramientas fuera de su rol.
2. **Clasificación obligatoria de herramientas (`ToolDefinition`):**
   - `read_only`: consulta fuentes oficiales, lee texto extraído de documentos, busca requisitos. Se ejecuta directamente dentro del bucle del agente y registra `sources`.
   - `internal_workflow`: herramientas del propio dominio (`create_task`, `request_user_information`, `propose_external_action`, `save_artifact`, `verify_completion`). Siempre pasan por validadores Go y RPCs/triggers de PostgreSQL.
   - `reversible` / `irreversible` (externas): **el LLM nunca ejecuta directamente una acción externa mutadora.** La llamada de herramienta del modelo solo produce una **propuesta estructurada** (`propose_external_action`) que:
     1. Valida los argumentos con JSON Schema estricto.
     2. Construye `external_actions.input = { "fields": ..., "attachments": ... }` verificando que todos los adjuntos sean archivos `ready` del mismo expediente.
     3. Inserta `external_actions` (`pending`) y llama a `request_case_approval(...)`.
     4. Termina el turno del LLM y cede control al usuario.
3. **Presupuestos y defensas:**
   - Límite duro de iteraciones por `agent_run` (ej. máx. 8 llamadas a herramientas), timeout por llamada (30s) y timeout global por tarea (3 min).
   - Validación estricta de argumentos JSON devueltos por el modelo; los errores de validación se devuelven como resultado de herramienta para autocorrección (máx. 2 intentos).
   - **Privacidad en UI:** Los mensajes internos del LLM, *tool calls* crudos, consumo de tokens y *prompts* nunca se guardan en `activity_events` ni se devuelven al frontend; solo se registran hitos comprensibles en español cotidiano.

---

## 8. Estructura de carpetas propuesta para el backend Go

Se propone alojar el servicio en `backend/` (dentro del mismo repositorio para mantener sincronizadas las migraciones SQL, contratos y CI, con su propio `go.mod` independiente de `package.json`):

```text
backend/
├── go.mod
├── go.sum
├── Dockerfile
├── cmd/
│   └── expedia-engine/
│       └── main.go                  # Punto de entrada único (modos: all | api | worker)
└── internal/
    ├── config/
    │   └── config.go                # Carga/validación de env (sin imprimir secretos)
    ├── auth/
    │   ├── jwks.go                  # Verificador JWT de Supabase vía JWKS + caché
    │   └── middleware.go            # Middleware HTTP + verificación opcional /auth/v1/user
    ├── domain/
    │   ├── case.go                  # Los 13 CaseStatus, transiciones y tipos de dominio
    │   ├── approval.go              # Espejo de resolveApprovalReview y canStartExternalAction
    │   └── errors.go                # Errores tipados del dominio (mapeo a HTTP)
    ├── store/
    │   ├── postgres.go              # Pool pgxpool compatible con Supavisor
    │   ├── cases_repo.go            # Lecturas/transiciones sobre public.cases
    │   ├── tasks_repo.go            # agent_tasks, agent_runs, expedia_private.task_leases
    │   ├── actions_repo.go          # external_actions + RPC claim_external_action / approval
    │   ├── info_repo.go             # information_requests + RPC request_case_information
    │   └── evidence_repo.go         # sources, artifacts y activity_events
    ├── storage/
    │   └── supabase_storage.go      # Cliente REST a expedia-files (download + SHA-256, upload 3 pasos)
    ├── engine/
    │   ├── runner.go                # Worker pool, polling SKIP LOCKED, heartbeat y sweeper
    │   ├── orchestrator.go          # Máquina de estados por rol (planner..auditor)
    │   └── roles/
    │       ├── planner.go
    │       ├── researcher.go
    │       ├── analyst.go
    │       ├── executor.go
    │       └── auditor.go
    ├── tools/
    │   ├── registry.go              # Registro tipado de herramientas por rol y efecto
    │   └── adapters/
    │       └── noop_sandbox.go      # Adaptador seguro de prueba para el primer recorrido E2E
    ├── llm/
    │   ├── provider.go              # Interfaz agnóstica de modelos con tool calling
    │   ├── stub.go                  # Proveedor determinista para Fase 1-2
    │   └── openrouter/              # Reservado para Fase 3 (sin conectar todavía)
    └── httpapi/
        ├── server.go                # Router chi/net/http (Go 1.22+ ServeMux), timeouts, graceful shutdown
        ├── cases_handler.go         # /v1/cases/{id}/start, /pause, /resume, /runtime
        └── sse_handler.go           # /v1/cases/{id}/events
```

**Criterio de simplicidad:** usar la biblioteca estándar de Go (`net/http` con el enrutador mejorado de Go 1.22+, `log/slog`, `context`) más el mínimo indispensable de dependencias maduras: `jackc/pgx/v5` para PostgreSQL y una librería estándar de JWT/JWKS (`lestrrat-go/jwx` o `golang-jwt/jwt/v5` + `MicahParks/keyfunc/v3`). Sin frameworks pesados ni ORMs.

---

## 9. Riesgos de seguridad, duplicación y despliegue

| Categoría | Riesgo identificado | Mitigación concreta |
| --- | --- | --- |
| **Seguridad / Auth** | **BOLA/IDOR** si Go confía en cabeceras `X-User-Id` o consulta sin filtrar `owner_id`. | Validar siempre JWT de Supabase en Go y exigir `WHERE id = $1 AND owner_id = $2` en toda operación iniciada por usuario. |
| **Seguridad / Auth** | **Tokens revocados o `user_metadata` manipulable.** | Ignorar `user_metadata` en autorización; validar sesiones en `/auth/v1/user` para comandos de control (`start`, `pause`, `resume`). |
| **Seguridad / DB** | **Uso de `service_role` o superusuario `postgres` sin contención.** | Usar un rol dedicado en Postgres con solo los permisos de `service_role` necesarios, nunca exponer la clave/DSN fuera del servidor Go, y dejar que los triggers (`guard_case`, `guard_action`, `guard_file`) actúen como barrera obligatoria. |
| **Seguridad / Agentes** | **Prompt injection en PDFs/imágenes subidos o páginas externas** intentando disparar acciones externas no autorizadas. | Separar estrictamente datos no confiables de instrucciones; prohibir que el LLM ejecute acciones `irreversible`/`reversible` sin aprobación humana previa; validar `external_actions.input` contra esquema fijo antes de persistir. |
| **Seguridad / Red** | **SSRF** cuando `researcher` o adaptadores web consulten URLs. | Validar esquema `https://`, resolver DNS antes de conectar y bloquear rangos privados/loopback/link-local (`127.0.0.0/8`, `10.0.0.0/8`, `169.254.169.254`, `::1`, etc.) con `net.Dialer.Control`. |
| **Integridad / Doble ejecución** | **Ejecución duplicada de trámites irreversibles** ante caídas o múltiples réplicas Go. | Reclamo atómico único vía `public.claim_external_action`; *lease* único por tarea; marcar `uncertain` si el proceso cae tras iniciar el envío y nunca reintentar sin verificación. |
| **Duplicación de datos** | **Crear tablas paralelas** (`jobs`, `workflows`, `messages`) que diverjan de `cases`, `agent_tasks` y `activity_events`. | Prohibir tablas de negocio nuevas en `public`; toda la coordinación interna adicional vive en una única tabla técnica `expedia_private.task_leases`. |
| **Duplicación de lógica** | **Divergencia en validación de archivos o `resolveApprovalReview`** entre TS y Go. | Mantener subida/descarga de usuario y `decideApproval` en Next.js; incluir vectores de prueba compartidos (fixtures JSON) verificados tanto por `npm test` como por `go test`. |
| **Despliegue / Supavisor** | **Incompatibilidad con Transaction Pooler** (prepared statements rotos o `LISTEN/NOTIFY` silenciosamente perdido en puerto 6543). | Configurar `pgxpool` con `QueryExecModeExec` / caché de statements desactivada en Transaction Mode, y basar el motor en *polling* ligero + `FOR UPDATE SKIP LOCKED` (sin depender de `LISTEN/NOTIFY`). |
| **Despliegue / Relojes** | **Desfase horario (clock skew)** entre el contenedor Go y Postgres rompiendo `verified_at <= clock_timestamp()` o `consulted_at >= started_at`. | Generar las marcas de tiempo críticas dentro de PostgreSQL (`clock_timestamp()` / `now()`). |
| **Despliegue / Storage** | **Archivos huérfanos en `expedia-files`** si Go cae entre subir bytes y marcar `storage_state = 'ready'`. | Aplicar exactamente el patrón compare-and-delete de `src/lib/documents/storage.ts` y añadir una tarea periódica de limpieza en Go para filas `pending` con más de 1 hora de antigüedad. |
| **Despliegue / Conectividad** | **Latencia o fallos transitorios Next.js → Go** durante acciones de usuario. | Next.js siempre confirma primero en Postgres (fuente de verdad) y luego notifica a Go con `Idempotency-Key` y timeout corto (3–5s). Si Go no responde al instante, el *poller* de Go detecta los casos elegibles al recuperarse (consistencia eventual garantizada). |

---

## 10. Estrategia de pruebas

1. **Pruebas unitarias en Go (`internal/domain`, `internal/engine`, `internal/auth`):**
   - Máquina de estados de los 13 `CaseStatus`, validación de `external_actions.input` (mismos casos positivos y negativos que `tests/approval-review.test.ts`), política `canStartExternalAction` (espejo de `tests/authorization.test.ts`) y validación JWT/JWKS (expirado, `iss` inválido, `aud` incorrecto, llave rotada).
2. **Pruebas de integración SQL en Go (`internal/store`):**
   - Levantan un PostgreSQL de pruebas (local/Docker o contenedor en CI) aplicando **exactamente** los archivos de `supabase/migrations/*.sql` en orden.
   - Verifican: reclamo concurrente de tareas por múltiples goroutines (`SKIP LOCKED`), unicidad de `claim_external_action`, expiración y recuperación de *leases* por el *sweeper*, transición a `uncertain` cuando un worker muere en `executing`, y cierre bloqueado sin evidencia verificada.
3. **Pruebas de contrato cruzado (Next.js ↔ Go):**
   - Verificar que un expediente creado por Next.js (`saveCase`), procesado por Go con `DeterministicStubProvider`, respondido en Next.js (`saveInformation`), autorizado en Next.js (`decideApproval`), ejecutado por Go con el adaptador *sandbox* y cerrado con `source` + `artifact` verificados renderice correctamente en `/ejecucion`, `/autorizacion` y `/completado` y permita descargar el comprobante vía `/api/expedientes/[id]/archivos/artifacts/[fileId]`.
4. **Regresión existente sin romper:**
   - `npm run lint`, `npm run typecheck`, `npm test` y `npm run build` deben seguir en verde en todo momento; el modo vista previa sin Supabase debe seguir funcionando sin requerir que Go esté levantado.

---

## 11. Plan de implementación por fases

Prioridad explícita: **completar primero un recorrido completo de punta a punta** con un proveedor determinista antes de conectar OpenRouter, Realtime o adaptadores reales de gobierno.

### Fase 0 — Contratos y preparación mínima (sin conectar LLM)
- Crear el módulo `backend/` en Go (`cmd/expedia-engine`, `config`, `store/postgres`, `/healthz`, `/readyz`).
- Añadir una migración SQL aditiva mínima (cuando se apruebe el paso a implementación) para `expedia_private.task_leases` e índice parcial de tareas pendientes.
- Implementar middleware de validación JWT de Supabase (JWKS + `owner_id`).
- **Criterio de salida:** Go arranca contra Supabase local, responde `/readyz`, valida un JWT real emitido por `/acceso` y rechaza tokens ajenos/inválidos.

### Fase 1 — Recorrido completo E2E con adaptador *sandbox* (Vertical Slice)
- Implementar el worker pool en Go (`SKIP LOCKED`, *heartbeat*, *sweeper* de recuperación) y los endpoints `/v1/cases/{id}/start`, `/pause`, `/resume`, `/runtime`.
- Implementar el flujo completo con `DeterministicStubProvider` y un adaptador seguro *sandbox* (sin llamadas externas reales):
  1. Usuario crea caso en Next.js → Next.js llama a `POST /v1/cases/{id}/start`.
  2. Go planifica, solicita un dato (`request_case_information`), pasa a `awaiting_input`.
  3. Usuario responde en Next.js → Next.js llama a `POST /v1/cases/{id}/resume`.
  4. Go propone acción con `input = { fields, attachments }` y llama a `request_case_approval`.
  5. Usuario autoriza en Next.js → Next.js llama a `POST /v1/cases/{id}/resume`.
  6. Go reclama acción (`claim_external_action`), ejecuta adaptador *sandbox*, guarda `source` verificada y `artifact` PDF en `expedia-files`, y cierra el caso en `completed`.
- Conectar el botón `Pausar ejecución` / `Reanudar` de `ExecutionMonitor` a `/pause` y `/resume` a través del BFF de Next.js.
- **Criterio de salida:** Un usuario autenticado completa todo el ciclo en la UI real de ExpedIA, puede pausar/reanudar, reinicia el proceso Go a mitad de una tarea y el trabajo se recupera sin duplicados, y descarga el comprobante final verificado.

### Fase 2 — Actualización en vivo y endurecimiento operativo
- Añadir `GET /v1/cases/{id}/events` (SSE en Go + proxy BFF en Next.js) para reflejar en vivo progreso, tareas y bitácora sin recargar la página.
- Añadir reconciliación periódica de archivos `pending` antiguos en Storage y métricas estructuradas (`slog` + contadores operativos sin exponerlos a la UI del usuario).
- Evaluar migración a Supabase Realtime nativo si se necesita fan-out masivo.
- **Criterio de salida:** La vista `/ejecucion` se actualiza en tiempo real en escritorio y móvil; las pruebas de caos (matar worker en curso) confirman cero ejecuciones duplicadas.

### Fase 3 — Integración con OpenRouter y herramientas reales
- Implementar `internal/llm/openrouter` detrás de la interfaz `llm.Provider` con *tool calling*, presupuestos por *run* y filtros anti-SSRF.
- Reemplazar gradualmente el proveedor determinista en `planner`, `researcher` y `document_analyst` (lectura de PDF/imágenes desde `expedia-files`), manteniendo las acciones externas mutadoras estrictamente sujetas a autorización explícita.
- Incorporar adaptadores reales (API / web / MCP) uno por uno, cada uno con su contrato de evidencia verificable.
- **Criterio de salida:** Un trámite real con OpenRouter genera preguntas pertinentes, propone acciones revisables válidas para `resolveApprovalReview` y jamás ejecuta envíos irreversibles sin aprobación vigente.
