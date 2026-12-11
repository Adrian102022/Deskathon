import http, { type IncomingMessage, type ServerResponse } from "node:http";
import { z } from "zod";
import { verifyInternalToken } from "./auth.js";
import { MAX_EXTRACT_CHARS, MAX_URL_LENGTH, WebPolicyError } from "./policy.js";
import { SessionError, type SessionManager } from "./session-manager.js";

const MAX_JSON_BODY_BYTES = 64 * 1024; // 64 KiB strict limit for control payloads

const createSessionSchema = z
  .object({
    run_id: z.string().uuid(),
    allowed_domains: z.array(z.string().min(3).max(253)).max(10).optional(),
    timeout_ms: z.number().int().min(1000).max(30_000).optional(),
  })
  .strict();

const navigateSchema = z
  .object({
    url: z.string().min(8).max(MAX_URL_LENGTH),
    wait_until: z.enum(["domcontentloaded", "load"]).optional().default("domcontentloaded"),
  })
  .strict();

const inspectSchema = z
  .object({
    include_links: z.boolean().optional().default(true),
    include_forms: z.boolean().optional().default(true),
    max_links: z.number().int().min(1).max(50).optional().default(30),
    max_headings: z.number().int().min(1).max(50).optional().default(30),
  })
  .strict();

const extractSchema = z
  .object({
    section: z.enum(["main", "full_body", "tables", "lists"]).optional().default("main"),
    max_chars: z.number().int().min(200).max(MAX_EXTRACT_CHARS).optional().default(MAX_EXTRACT_CHARS),
  })
  .strict();

const captureSchema = z
  .object({
    full_page: z.boolean().optional().default(false),
  })
  .strict();

const downloadSchema = z
  .object({
    url: z.string().min(8).max(MAX_URL_LENGTH),
  })
  .strict();

const sessionIdParamSchema = z.string().uuid();

export function createBrowserWorkerServer(opts: {
  internalToken: string;
  sessions: SessionManager;
}): http.Server {
  return http.createServer((req, res) => {
    void handleRequest(req, res, opts.internalToken, opts.sessions);
  });
}

async function handleRequest(
  req: IncomingMessage,
  res: ServerResponse,
  internalToken: string,
  sessions: SessionManager,
): Promise<void> {
  const method = req.method ?? "GET";
  const urlPath = (req.url ?? "/").split("?")[0] ?? "/";

  try {
    // Public internal healthcheck (exempt from X-Internal-Token).
    if (method === "GET" && urlPath === "/healthz") {
      const h = sessions.health();
      sendJSON(res, h.ok ? 200 : 503, h);
      return;
    }

    // All /v1/* endpoints strictly require constant-time X-Internal-Token.
    if (!verifyInternalToken(req, internalToken)) {
      sendJSON(res, 401, {
        error: { code: "unauthorized", message: "Token interno ausente o inválido." },
      });
      return;
    }

    // POST /v1/sessions
    if (method === "POST" && urlPath === "/v1/sessions") {
      const body = await readJSONBody(req);
      const parsed = createSessionSchema.parse(body);
      const created = await sessions.createSession({
        runId: parsed.run_id,
        allowedDomains: parsed.allowed_domains,
        timeoutMs: parsed.timeout_ms,
      });
      sendJSON(res, 201, created);
      return;
    }

    // Match /v1/sessions/:id and /v1/sessions/:id/:action
    const match = /^\/v1\/sessions\/([^/]+)(?:\/([a-z]+))?$/.exec(urlPath);
    if (!match) {
      sendJSON(res, 404, { error: { code: "not_found", message: "Ruta no encontrada." } });
      return;
    }

    const sessionId = sessionIdParamSchema.parse(match[1]);
    const action = match[2];

    if (method === "DELETE" && !action) {
      const closed = await sessions.closeSession(sessionId);
      if (!closed) {
        sendJSON(res, 404, { error: { code: "session_not_found", message: "Sesión no encontrada." } });
        return;
      }
      sendJSON(res, 200, { closed: true });
      return;
    }

    if (method !== "POST" || !action) {
      sendJSON(res, 405, { error: { code: "method_not_allowed", message: "Método no permitido." } });
      return;
    }

    const body = await readJSONBody(req);

    switch (action) {
      case "navigate": {
        const parsed = navigateSchema.parse(body);
        const result = await sessions.navigate(sessionId, parsed.url, parsed.wait_until);
        sendJSON(res, 200, result);
        return;
      }
      case "inspect": {
        const parsed = inspectSchema.parse(body);
        const result = await sessions.inspect(sessionId, {
          includeLinks: parsed.include_links,
          includeForms: parsed.include_forms,
          maxLinks: parsed.max_links,
          maxHeadings: parsed.max_headings,
        });
        sendJSON(res, 200, result);
        return;
      }
      case "extract": {
        const parsed = extractSchema.parse(body);
        const result = await sessions.extract(sessionId, parsed.section, parsed.max_chars);
        sendJSON(res, 200, result);
        return;
      }
      case "capture": {
        const parsed = captureSchema.parse(body);
        const result = await sessions.capture(sessionId, parsed.full_page);
        // Binary transfer (NOT Base64 in JSON).
        res.writeHead(200, {
          "Content-Type": result.media_type,
          "Content-Length": String(result.byte_size),
          "Cache-Control": "no-store",
          "X-Source-URL": encodeHeaderValue(result.url),
          "X-Page-Title": encodeHeaderValue(result.title),
          "X-Captured-At": result.captured_at,
          "X-Content-SHA256": result.sha256,
          "X-Byte-Size": String(result.byte_size),
        });
        res.end(result.data);
        return;
      }
      case "download": {
        const parsed = downloadSchema.parse(body);
        const result = await sessions.download(sessionId, parsed.url);
        // Binary transfer (NOT Base64 in JSON).
        res.writeHead(200, {
          "Content-Type": result.media_type,
          "Content-Length": String(result.byte_size),
          "Cache-Control": "no-store",
          "X-Source-URL": encodeHeaderValue(result.final_url),
          "X-File-Name": encodeHeaderValue(result.file_name),
          "X-Media-Type": result.media_type,
          "X-Content-SHA256": result.sha256,
          "X-Byte-Size": String(result.byte_size),
        });
        res.end(result.data);
        return;
      }
      default:
        sendJSON(res, 404, { error: { code: "not_found", message: "Acción no encontrada." } });
    }
  } catch (err) {
    handleError(res, err);
  }
}

async function readJSONBody(req: IncomingMessage): Promise<unknown> {
  const chunks: Buffer[] = [];
  let total = 0;

  for await (const chunk of req) {
    const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    total += buf.length;
    if (total > MAX_JSON_BODY_BYTES) {
      throw new SessionError("payload_too_large", "El cuerpo de la solicitud supera el límite de 64 KiB.", 413);
    }
    chunks.push(buf);
  }

  const raw = Buffer.concat(chunks).toString("utf8").trim();
  if (!raw) return {};
  try {
    return JSON.parse(raw);
  } catch {
    throw new SessionError("invalid_json", "JSON inválido en el cuerpo de la solicitud.", 400);
  }
}

function handleError(res: ServerResponse, err: unknown): void {
  if (err instanceof z.ZodError) {
    sendJSON(res, 400, {
      error: {
        code: "invalid_input",
        message: err.issues.map((i) => `${i.path.join(".") || "body"}: ${i.message}`).join("; "),
      },
    });
    return;
  }
  if (err instanceof WebPolicyError || err instanceof SessionError) {
    sendJSON(res, err.statusCode, {
      error: { code: err.code, message: err.message },
    });
    return;
  }
  sendJSON(res, 500, {
    error: { code: "internal_error", message: "Error interno en browser-worker." },
  });
}

function sendJSON(res: ServerResponse, statusCode: number, body: unknown): void {
  const payload = JSON.stringify(body);
  res.writeHead(statusCode, {
    "Content-Type": "application/json; charset=utf-8",
    "Content-Length": String(Buffer.byteLength(payload)),
    "Cache-Control": "no-store",
  });
  res.end(payload);
}

function encodeHeaderValue(raw: string): string {
  return encodeURIComponent(raw.replace(/[\r\n]/g, " ").slice(0, 500));
}
