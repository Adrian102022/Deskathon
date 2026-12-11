# ExpedIA Engine (Backend Go — Fases 1, 2 y 3A)

Servicio independiente en Go (Golang) que implementa:
- **Fase 1:** Servidor HTTP, autenticación Supabase JWT/JWKS, propiedad por `owner_id` y PostgreSQL.
- **Fase 2 / 2.1A–C:** Motor autónomo durable (`FOR UPDATE SKIP LOCKED`, *fencing*, recuperación ante caídas, consistencia transaccional y SSE confiable con `stream_seq`).
- **Fase 3A:** Primer cerebro autónomo con **OpenRouter** (Chat Completions + *tool calling*), registro centralizado de 6 herramientas autorizadas, lectura/generación segura de PDFs en `expedia-files` y controles estrictos de consumo.

Por defecto (`LLM_PROVIDER=stub`), el servicio ejecuta el proveedor determinista simulado sin consumir créditos. Las pruebas automatizadas **nunca** llaman a OpenRouter.

## Requisitos

- Go `1.24+` (o Docker con `golang:1.25-alpine`).
- Instancia de Supabase local (`npx --yes supabase@3.6.0 start`) con las 4 migraciones aplicadas (`20261211004500_secuencia_eventos_sse.sql` incluida).

## Variables de entorno

Copia `.env.example` a `.env` dentro de `backend/` (nunca subas `.env` a Git ni coloques claves en Next.js/`NEXT_PUBLIC_*`):

| Variable | Obligatoria | Descripción |
| --- | --- | --- |
| `PORT` | No (`8080`) | Puerto HTTP del servicio. |
| `ENGINE_MODE` | No (`api`) | Modo de proceso: `api`, `worker` o `all`. |
| `LOG_LEVEL` | No (`info`) | Nivel de `log/slog`: `debug`, `info`, `warn`, `error`. |
| `SHUTDOWN_TIMEOUT` | No (`15s`) | Ventana máxima de apagado controlado ante `SIGINT`/`SIGTERM`. |
| `DATABASE_URL` | Sí | DSN de PostgreSQL de Supabase (en local: puerto `55322`). |
| `DB_POOL_MODE` | No (`transaction`) | `transaction` o `session`. |
| `DB_MAX_CONNS` / `DB_MIN_CONNS` | No (`10` / `1`) | Límites del pool `pgxpool`. |
| `WORKER_CONCURRENCY` | No (`2`) | Goroutines trabajadoras simultáneas. |
| `WORKER_POLL_INTERVAL` / `WORKER_LEASE_DURATION` / `WORKER_HEARTBEAT_INTERVAL` / `WORKER_SWEEP_INTERVAL` / `WORKER_MAX_ATTEMPTS` | No | Parámetros de arrendamiento, latidos y recuperación del `WorkerPool`. |
| `STUB_STAGE_DELAY` | No (`150ms`) | Pausa simulada por etapa en modo `stub`. |
| `SSE_POLL_INTERVAL` / `SSE_HEARTBEAT_INTERVAL` | No (`1s` / `15s`) | Intervalos de consulta y keep-alive SSE. |
| `SUPABASE_URL` | Sí | URL base de Supabase (en local: `http://127.0.0.1:55321`). |
| `SUPABASE_SERVICE_ROLE_KEY` | Para Storage privado en Fase 3A | Clave de servidor para leer `case_documents` y subir PDFs a `expedia-files`. Nunca se registra en logs. |
| `SUPABASE_PUBLISHABLE_KEY` | Solo si `AUTH_VERIFY_ACTIVE_SESSION=true` | Verificación de sesión activa en `/auth/v1/user`. |
| `LLM_PROVIDER` | No (`stub`) | `stub` (cero créditos) o `openrouter`. |
| `OPENROUTER_API_KEY` | Si `LLM_PROVIDER=openrouter` | Clave de API de OpenRouter (exclusiva del backend Go, redactada en logs). |
| `OPENROUTER_MODEL` | Si `LLM_PROVIDER=openrouter` | Modelo configurable (candidato actual: `qwen/qwen4-35b-a3b`). |
| `OPENROUTER_BASE_URL` | No (`https://openrouter.ai/api/v1`) | URL base compatible con Chat Completions. |
| `OPENROUTER_MAX_OUTPUT_TOKENS` | No (`800`) | Límite de tokens de salida por llamada al modelo. |
| `OPENROUTER_MAX_RETRIES` | No (`0`) | Reintentos HTTP ante errores transitorios. `0` significa exactamente **un solo intento HTTP** (sin reintentos ocultos). |
| `OPENROUTER_REASONING_EFFORT` | No (`low`) | Control del parámetro oficial `reasoning` de OpenRouter: `none` (`enabled: false, exclude: true`), `minimal`, `low`, `medium` o `high` (siempre con `exclude: true`). |
| `AGENT_MAX_STEPS` | No (`5`) | Máximo de iteraciones del ciclo autónomo por ejecución. |
| `AGENT_MAX_MODEL_CALLS` | No (`AGENT_MAX_STEPS`) | Máximo de llamadas al modelo por ejecución. |
| `AGENT_MAX_INPUT_CHARS` | No (`30000`) | Presupuesto global de caracteres acumulados (sistema, usuario, contexto, resultados de herramientas, documentos e historial de *tool calls*). Si se supera, no se envía la solicitud ni se trunca silenciosamente. |
| `AGENT_TIMEOUT` | No (`25s`) | Timeout por llamada al modelo. |

## Herramientas autorizadas (Fase 3A)

El registro centralizado (`internal/tools`) valida rol, nivel de permiso, esquema de argumentos y propiedad (`owner_id` obtenido exclusivamente de PostgreSQL/JWT):

1. `get_case_context` (`read_only`): lee estado, tareas, documentos listos, solicitudes de información y artefactos del expediente.
2. `list_case_documents` (`read_only`): lista documentos privados en estado `ready`.
3. `read_document` (`read_only`): descarga y extrae texto acotado de PDFs autorizados, marcado explícitamente como dato no confiable (anti prompt-injection).
4. `request_information` (`user_interaction`): crea una solicitud en `public.information_requests`, mueve el expediente a `awaiting_input` y pausa la tarea en espera del usuario.
5. `create_artifact` (`case_write`): genera un PDF real de trabajo (`report`/`export`), lo sube a `expedia-files` y lo marca `ready` siguiendo el protocolo *reserve -> upload -> ready*.
6. `finish_task` (`case_write`): cierra la etapa actual con evidencia verificada y un resumen en español cotidiano.

Las herramientas externas sensibles (navegación web, pagos, firmas, envíos) permanecen bloqueadas en Fase 3A.

## Motor y navegador en Docker Compose

Desde la raíz, ejecuta `docker compose --env-file backend/.env -f docker-compose.browser.yml --profile engine up -d --build --wait`. El motor escucha en `127.0.0.1:8080` y llama al Browser Worker en `http://browser-worker:8090` por la red interna. Los tres contenedores reciben la misma variable `WEB_ALLOWED_DOMAINS`.

Para Supabase local en Docker Desktop, usa `host.docker.internal` en `SUPABASE_URL` y `DATABASE_URL`. Configura `SUPABASE_JWT_ISSUER` con el emisor que aparece en los JWT de Supabase, que puede usar la dirección del host. Si la prueba parte de una URL oficial conocida, `SEARCH_PROVIDER=disabled` deshabilita la búsqueda externa. Para bloquear y detener la sesión cuando una petición o redirección salga de la lista de dominios, activa `BROWSER_STOP_ON_UNAUTHORIZED_DOMAIN=true`.

Para comprobar el navegador antes de iniciar una investigación, usa su `/healthz` desde el motor y verifica `active_sessions`. Si abres una sesión autenticada de diagnóstico, ciérrala antes de iniciar la investigación. Con `BROWSER_MAX_SESSIONS=1`, una sesión de diagnóstico activa ocupa la plaza de la investigación.

Para mostrar el historial por SSE en la interfaz, configura `EXPEDIA_ENGINE_URL` en el servidor Next.js.

## Comandos locales (sin consumir OpenRouter)

```sh
cd backend
go vet ./...
go test -count=1 ./...
go build -o ./bin/expedia-engine ./cmd/expedia-engine
```

Con Docker (sin instalar Go en el host):

```powershell
docker run --rm --add-host=host.docker.internal:host-gateway -e "DATABASE_URL=postgres://postgres:postgres@host.docker.internal:55322/postgres?sslmode=disable" -e "SUPABASE_URL=http://host.docker.internal:55321" -v "${PWD}\backend:/src" -w /src golang:1.25-alpine sh -c "go vet ./... && go test -count=1 ./... && go build -o /tmp/expedia-engine ./cmd/expedia-engine"
```

## Guía para una única prueba real controlada con OpenRouter

1. Asegúrate de tener corriendo Supabase local (`npx --yes supabase@3.6.0 status`) y obtén tu `service_role` key local.
2. Define en tu sesión o `backend/.env` (ignorado por Git) el modelo candidato y límites conservadores:
   - `LLM_PROVIDER=openrouter`
   - `OPENROUTER_API_KEY=<tu_clave_openrouter>`
   - `OPENROUTER_MODEL=qwen/qwen4-35b-a3b`
   - `OPENROUTER_MAX_OUTPUT_TOKENS=800`
   - `OPENROUTER_MAX_RETRIES=0` (un solo intento HTTP, sin reintentos ocultos)
   - `OPENROUTER_REASONING_EFFORT=low` (o `none` para desactivar el razonamiento)
   - `AGENT_MAX_STEPS=5`
   - `AGENT_MAX_MODEL_CALLS=5`
   - `AGENT_MAX_INPUT_CHARS=30000`
   - `AGENT_TIMEOUT=25s`
   - `WORKER_CONCURRENCY=1`
   - `WORKER_MAX_ATTEMPTS=1` (un solo intento de ejecución)
3. Inicia el backend en modo `ENGINE_MODE=all`.
4. Crea un expediente de prueba (por ejemplo: *"Necesito solicitar una beca de posgrado. Tengo mi CURP y constancia de estudios."*) y sube opcionalmente un PDF de prueba desde la interfaz o API.
5. Llama una sola vez a `POST /v1/cases/{id}/start` con el JWT del usuario propietario y observa el progreso en vivo en `GET /v1/cases/{id}/events` (SSE) y el consumo exacto (`prompt_tokens`, `completion_tokens`, `cost_usd`) en el log `agent_run_usage`.
6. Si el agente solicita información faltante (`awaiting_input`), responde la solicitud y llama a `POST /v1/cases/{id}/resume` para verificar la continuidad sin duplicar tareas.
