# ExpedIA — Correcciones Arquitectónicas para Fase 3B.2 (Browser Worker)

Este documento registra las decisiones de arquitectura y endurecimiento que regirán la implementación del servicio **Browser Worker (TypeScript + Playwright)** en la subfase 3B.2, complementando la política web/SSRF ya implementada en [backend/internal/web/policy.go](../backend/internal/web/policy.go).

---

## 1. Red privada Docker y DNS del servicio (sin puertos públicos)

- **Red privada dedicada:** `expedia-engine` (Go) y `browser-worker` (TypeScript/Playwright) se comunicarán exclusivamente mediante una red Docker interna (`expedia_internal`) resolviendo por DNS interno del servicio (ej. `http://browser-worker:8090`), sin depender de `localhost` compartido ni de `host.docker.internal` en producción.
- **Sin puertos publicados:** `browser-worker` **no** publicará `ports:` hacia el host ni hacia internet (solo `expose: ["8090"]` dentro de la red interna), además de requerir `X-Internal-Token` validado en tiempo constante.

## 2. Protección SSRF también en tráfico secundario

- No basta con validar la URL principal de `browser_navigate`.
- `browser-worker` aplicará la misma política de `DomainPolicy` + bloqueo de IPs privadas/metadatos (`127.0.0.0/8`, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `169.254.169.254`, `::1`, `fc00::/7`, `fe80::/10`) en **todo el tráfico secundario** interceptado vía `page.route("**/*", ...)`: sub-peticiones `fetch`/`XHR`, `iframe`, imágenes, hojas de estilo, fuentes, redirecciones HTTP y descargas.

## 3. Bloqueo de Service Workers

- Todos los `BrowserContext` se crearán con `serviceWorkers: "block"` en Playwright para evitar persistencia encubierta, caché maliciosa entre navegaciones o interceptación de red fuera del control de `page.route`.

## 4. Límites de memoria, CPU, concurrencia y sesiones

- **Contenedor:** límites explícitos de recursos (ej. `mem_limit: 1g`, `cpus: "1.0"`, `shm_size: 256m`).
- **Concurrencia y sesiones activas:** tope estricto de sesiones simultáneas (`BROWSER_MAX_SESSIONS`, inicialmente `2`), timeout máximo por operación (`15s`) y TTL absoluto por sesión (`90s`) con recolector automático para liberar Chromium ante cualquier corte del cliente Go.

## 5. Transferencia binaria para documentos y capturas

- En lugar de serializar archivos binarios grandes (PDFs hasta 15 MB o capturas PNG) en Base64 dentro de JSON (que incrementa ~33 % el consumo de RAM y CPU), los endpoints `/capture` y `/download` del Browser Worker transferirán el cuerpo en **binario crudo** (`application/octet-stream`, `image/png` o `application/pdf`) con metadatos en cabeceras HTTP (`X-Source-URL`, `X-Content-SHA256`, `X-File-Name`, `X-Media-Type`).
- Go validará *magic bytes*, tamaño (`<= 15 MB`) y `sha256` antes de subir a Supabase Storage (`expedia-files`) y registrar en `public.artifacts` con deduplicación atómica `(case_id, sha256)`.

## 6. Contextos independientes por expediente

- Cada `case_id` / `run_id` abrirá un `BrowserContext` completamente aislado (`storageState` vacío, sin cookies ni `localStorage` compartidos entre expedientes ni usuarios) y lo destruirá al concluir la etapa.
- No se enviarán credenciales de Supabase, PostgreSQL ni OpenRouter al Browser Worker.
