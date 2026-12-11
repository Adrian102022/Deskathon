import { createHash, randomUUID } from "node:crypto";
import http from "node:http";
import https from "node:https";
import net from "node:net";
import tls from "node:tls";
import { chromium, type Browser, type BrowserContext, type Page } from "playwright";
import {
  detectCaptcha,
  extractContent,
  inspectPage,
  type ExtractContentResult,
  type ExtractSectionMode,
  type InspectPageResult,
} from "./extractor.js";
import {
  detectAllowedMagicBytes,
  MAX_DOWNLOAD_BYTES,
  MAX_REDIRECTS,
  NetworkPolicy,
  sanitizeFileName,
  WebPolicyError,
  type AllowedDownloadMediaType,
} from "./policy.js";

export const MAX_SESSION_TTL_MS = 90_000;
export const DEFAULT_OPERATION_TIMEOUT_MS = 15_000;

/**
 * Test-only network fixture adapter injected exclusively from test code.
 * NEVER wired from environment variables or production entrypoints.
 */
export interface TestFixtureResponse {
  status: number;
  headers?: Record<string, string>;
  body: string | Buffer;
}

export type TestFixtureAdapter = (url: string, headers: Record<string, string>) => TestFixtureResponse | null;

export interface SessionManagerConfig {
  globalPolicy: NetworkPolicy;
  maxSessions: number;
  sessionTtlMs?: number;
  operationTimeoutMs?: number;
  stopOnUnauthorizedDomain?: boolean;
  /** Independent external CONNECT egress proxy URL (e.g. http://egress-proxy:3128). */
  egressProxyUrl?: string;
  /** Test-only injection hook; MUST remain undefined in production. */
  testFixtureAdapter?: TestFixtureAdapter;
}

export interface SessionInfo {
  session_id: string;
  run_id: string;
  allowed_domains: string[];
  expires_at: string;
}

export interface NavigateResult {
  final_url: string;
  status: number;
  title: string;
  fetched_at: string;
  redirect_chain: string[];
  captcha_detected: boolean;
  captcha_indicators: string[];
}

export interface CaptureResult {
  url: string;
  title: string;
  captured_at: string;
  media_type: "image/png";
  sha256: string;
  byte_size: number;
  data: Buffer;
}

export interface DownloadResult {
  final_url: string;
  file_name: string;
  media_type: AllowedDownloadMediaType;
  sha256: string;
  byte_size: number;
  data: Buffer;
}

interface ActiveSession {
  id: string;
  runId: string;
  policy: NetworkPolicy;
  context: BrowserContext;
  page: Page;
  expiresAt: number;
  timeoutMs: number;
  busy: boolean;
  closed: boolean;
  blockedWebSockets: number;
  domainViolation?: WebPolicyError;
}

/**
 * Controlled local CONNECT egress proxy routed underneath Chromium so security
 * does NOT rely solely on Playwright's page.route().
 * Validates every CONNECT host against NetworkPolicy, resolves DNS once, checks
 * all IPs against isBlockedIP, and connects directly to the validated IP (anti-DNS-rebinding).
 */
class ValidatingEgressProxy {
  private readonly server: http.Server;
  private readonly policy: NetworkPolicy;
  private port = 0;

  constructor(policy: NetworkPolicy) {
    this.policy = policy;
    this.server = http.createServer((_req, res) => {
      // Plain HTTP proxying is strictly forbidden (HTTPS CONNECT only).
      res.writeHead(403, { "Content-Type": "text/plain" });
      res.end("Plain HTTP egress forbidden; HTTPS only.");
    });

    this.server.on("connect", (req, clientSocket, head) => {
      void this.handleConnect(req, clientSocket as net.Socket, head);
    });
  }

  async start(): Promise<string> {
    await new Promise<void>((resolve, reject) => {
      this.server.once("error", reject);
      this.server.listen(0, "127.0.0.1", () => {
        const addr = this.server.address();
        if (addr && typeof addr === "object") {
          this.port = addr.port;
        }
        resolve();
      });
    });
    return `http://127.0.0.1:${this.port}`;
  }

  async stop(): Promise<void> {
    await new Promise<void>((resolve) => {
      this.server.close(() => resolve());
    });
  }

  private async handleConnect(req: http.IncomingMessage, clientSocket: net.Socket, head: Buffer): Promise<void> {
    const rawTarget = req.url ?? "";
    const lastColon = rawTarget.lastIndexOf(":");
    if (lastColon <= 0) {
      clientSocket.write("HTTP/1.1 400 Bad Request\r\n\r\n");
      clientSocket.destroy();
      return;
    }
    const host = rawTarget.slice(0, lastColon).replace(/^\[|\]$/g, "");
    const port = Number(rawTarget.slice(lastColon + 1));
    if (port !== 443) {
      clientSocket.write("HTTP/1.1 403 Forbidden\r\n\r\n");
      clientSocket.destroy();
      return;
    }

    let ips: string[];
    try {
      ips = await this.policy.resolveAndValidateHost(host);
    } catch {
      clientSocket.write("HTTP/1.1 403 Forbidden\r\n\r\n");
      clientSocket.destroy();
      return;
    }

    // Anti-DNS-rebinding: connect directly to the ALREADY-VALIDATED IP literal!
    const targetIP = ips[0]!;
    const upstream = net.connect({ host: targetIP, port: 443 });
    upstream.setTimeout(15_000);

    upstream.once("connect", () => {
      clientSocket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
      if (head.length > 0) upstream.write(head);
      upstream.pipe(clientSocket);
      clientSocket.pipe(upstream);
    });

    const cleanup = () => {
      upstream.destroy();
      clientSocket.destroy();
    };
    upstream.once("error", () => {
      if (!clientSocket.destroyed) {
        clientSocket.write("HTTP/1.1 502 Bad Gateway\r\n\r\n");
      }
      cleanup();
    });
    upstream.once("timeout", cleanup);
    clientSocket.once("error", cleanup);
  }
}

export class SessionError extends Error {
  readonly code: string;
  readonly statusCode: number;

  constructor(code: string, message: string, statusCode: number) {
    super(message);
    this.name = "SessionError";
    this.code = code;
    this.statusCode = statusCode;
  }
}

export class SessionManager {
  private readonly globalPolicy: NetworkPolicy;
  private readonly maxSessions: number;
  private readonly sessionTtlMs: number;
  private readonly defaultTimeoutMs: number;
  private readonly stopOnUnauthorizedDomain: boolean;
  private readonly externalEgressProxyUrl?: string;
  private readonly testFixtureAdapter?: TestFixtureAdapter;

  private readonly sessions = new Map<string, ActiveSession>();
  private egressProxy: ValidatingEgressProxy | null = null;
  private browser: Browser | null = null;
  private reaperTimer: NodeJS.Timeout | null = null;
  private ready = false;

  constructor(cfg: SessionManagerConfig) {
    this.globalPolicy = cfg.globalPolicy;
    this.maxSessions = Math.max(1, Math.min(cfg.maxSessions, 8));
    this.sessionTtlMs = Math.min(Math.max(500, cfg.sessionTtlMs ?? MAX_SESSION_TTL_MS), MAX_SESSION_TTL_MS);
    this.defaultTimeoutMs = Math.min(Math.max(1000, cfg.operationTimeoutMs ?? DEFAULT_OPERATION_TIMEOUT_MS), 30_000);
    this.stopOnUnauthorizedDomain = cfg.stopOnUnauthorizedDomain ?? false;
    if (cfg.egressProxyUrl && cfg.egressProxyUrl.trim() !== "") {
      const parsed = new URL(cfg.egressProxyUrl.trim());
      if (parsed.protocol !== "http:" || !parsed.hostname) {
        throw new Error("EGRESS_PROXY_URL debe ser una URL http://host:puerto válida");
      }
      this.externalEgressProxyUrl = parsed.origin;
    }
    this.testFixtureAdapter = cfg.testFixtureAdapter;
  }

  async start(): Promise<void> {
    let proxyUrl: string;
    if (this.externalEgressProxyUrl) {
      proxyUrl = this.externalEgressProxyUrl;
    } else {
      this.egressProxy = new ValidatingEgressProxy(this.globalPolicy);
      proxyUrl = await this.egressProxy.start();
    }

    // SECURITY: Chromium sandbox stays ENABLED (NEVER pass --no-sandbox!).
    this.browser = await chromium.launch({
      headless: true,
      proxy: { server: proxyUrl },
      args: [
        "--disable-dev-shm-usage",
        "--disable-gpu",
        "--disable-background-networking",
        "--disable-default-apps",
        "--disable-extensions",
        "--disable-sync",
        "--no-first-run",
      ],
    });
    this.ready = true;

    this.reaperTimer = setInterval(() => {
      void this.reapExpiredSessions();
    }, 1000);
    this.reaperTimer.unref();
  }

  async shutdown(): Promise<void> {
    this.ready = false;
    if (this.reaperTimer) {
      clearInterval(this.reaperTimer);
      this.reaperTimer = null;
    }
    const ids = [...this.sessions.keys()];
    await Promise.allSettled(ids.map((id) => this.closeSession(id)));
    if (this.browser) {
      await this.browser.close().catch(() => {});
      this.browser = null;
    }
    if (this.egressProxy) {
      await this.egressProxy.stop().catch(() => {});
      this.egressProxy = null;
    }
  }

  health(): { ok: boolean; browser_ready: boolean; active_sessions: number; max_sessions: number } {
    return {
      ok: this.ready && !!this.browser?.isConnected(),
      browser_ready: this.ready && !!this.browser?.isConnected(),
      active_sessions: this.sessions.size,
      max_sessions: this.maxSessions,
    };
  }

  async createSession(input: {
    runId: string;
    allowedDomains?: string[];
    timeoutMs?: number;
  }): Promise<SessionInfo> {
    await this.reapExpiredSessions();

    if (!this.browser || !this.browser.isConnected()) {
      throw new SessionError("browser_unavailable", "El navegador interno no está listo.", 503);
    }
    if (this.sessions.size >= this.maxSessions) {
      throw new SessionError(
        "concurrency_limit_reached",
        `Se alcanzó el límite de sesiones simultáneas (${this.maxSessions}).`,
        429,
      );
    }

    // Session allowlist MUST be a subset of the global allowlist.
    const scopedDomains = this.globalPolicy.intersectDomains(input.allowedDomains);
    const sessionPolicy = new NetworkPolicy(scopedDomains);
    const timeoutMs = Math.min(Math.max(1000, input.timeoutMs ?? this.defaultTimeoutMs), 30_000);

    // Independent context per run: empty cookies/storage, service workers blocked, downloads disabled.
    const context = await this.browser.newContext({
      serviceWorkers: "block",
      acceptDownloads: false,
      ignoreHTTPSErrors: false,
      javaScriptEnabled: !this.stopOnUnauthorizedDomain,
      viewport: { width: 1280, height: 800 },
      locale: "es-MX",
      timezoneId: "America/Mexico_City",
    });

    const sessionId = randomUUID();
    const page = await context.newPage();
    page.setDefaultTimeout(timeoutMs);
    page.setDefaultNavigationTimeout(timeoutMs);

    const session: ActiveSession = {
      id: sessionId,
      runId: input.runId,
      policy: sessionPolicy,
      context,
      page,
      expiresAt: Date.now() + this.sessionTtlMs,
      timeoutMs,
      busy: false,
      closed: false,
      blockedWebSockets: 0,
    };

    const recordDomainViolation = (target: string) => {
      if (!this.stopOnUnauthorizedDomain || session.domainViolation) return;
      try {
        sessionPolicy.validateURLSyntax(target);
      } catch (err) {
        if (err instanceof WebPolicyError && err.statusCode === 403) {
          session.domainViolation = err;
        }
      }
    };

    context.on("response", (response) => {
      const status = response.status();
      if (status < 300 || status >= 400) return;
      const location = response.headers().location;
      if (!location) return;
      try {
        recordDomainViolation(new URL(location, response.url()).href);
      } catch {
        // Chromium handles invalid Location headers.
      }
    });

    // Block ALL unauthorized WebSockets explicitly (read-only mode denies WS).
    await context.routeWebSocket("**/*", (ws) => {
      session.blockedWebSockets++;
      ws.close({ code: 1008, reason: "websocket_blocked" });
    });

    // Layer 2 secondary traffic & redirect guard via context.route.
    await context.route("**/*", async (route) => {
      const req = route.request();
      const urlStr = req.url();
      if (session.domainViolation || !["GET", "HEAD"].includes(req.method())) {
        await route.abort("blockedbyclient");
        return;
      }
      if (urlStr === "about:blank") {
        await route.continue();
        return;
      }

      try {
        sessionPolicy.validateURLSyntax(urlStr);
      } catch {
        recordDomainViolation(urlStr);
        await route.abort("blockedbyclient");
        return;
      }

      // Test-only fixture adapter (only present when injected directly by tests).
      if (this.testFixtureAdapter) {
        const res = this.testFixtureAdapter(urlStr, req.headers());
        if (res) {
          // Validate redirect targets from fixture responses too!
          if (res.status >= 300 && res.status < 400 && res.headers?.location) {
            try {
              const target = new URL(res.headers.location, urlStr).toString();
              sessionPolicy.validateURLSyntax(target);
            } catch {
              await route.abort("blockedbyclient");
              return;
            }
          }
          await route.fulfill({
            status: res.status,
            headers: res.headers,
            body: res.body,
          });
          return;
        }
        await route.abort("blockedbyclient");
        return;
      }

      if (this.externalEgressProxyUrl) {
        // Inside an internal-only Docker network, external DNS resolution and pinned-IP
        // anti-rebinding checks are enforced authoritatively by the independent egress proxy.
        await route.continue();
        return;
      }

      try {
        await sessionPolicy.resolveAndValidateHost(new URL(urlStr).hostname);
        await route.continue();
      } catch {
        await route.abort("blockedbyclient");
      }
    });

    this.sessions.set(sessionId, session);
    return {
      session_id: sessionId,
      run_id: input.runId,
      allowed_domains: scopedDomains,
      expires_at: new Date(session.expiresAt).toISOString(),
    };
  }

  async closeSession(sessionId: string): Promise<boolean> {
    const s = this.sessions.get(sessionId);
    if (!s) return false;
    this.sessions.delete(sessionId);
    s.closed = true;
    await s.context.close().catch(() => {});
    return true;
  }

  async navigate(
    sessionId: string,
    rawUrl: string,
    waitUntil: "domcontentloaded" | "load" = "domcontentloaded",
  ): Promise<NavigateResult> {
    return this.withSession(sessionId, async (s) => {
      const target =
        this.testFixtureAdapter || this.externalEgressProxyUrl
          ? s.policy.validateURLSyntax(rawUrl)
          : await s.policy.validateURL(rawUrl);

      const activePage = s.page;
      const redirectChain: string[] = [];
      const onResponse = (resp: { request: () => { isNavigationRequest: () => boolean }; status: () => number; url: () => string }) => {
        if (resp.request().isNavigationRequest() && resp.status() >= 300 && resp.status() < 400) {
          redirectChain.push(resp.url());
        }
      };
      activePage.on("response", onResponse);

      try {
        const resp = await activePage.goto(target.raw, {
          waitUntil,
          timeout: s.timeoutMs,
        });
        if (!resp) {
          throw new SessionError("navigation_failed", "No se recibió respuesta HTTP al navegar.", 502);
        }
        if (redirectChain.length > MAX_REDIRECTS) {
          throw new WebPolicyError("too_many_redirects", "Demasiadas redirecciones.", 403);
        }

        const finalUrl = activePage.url();
        // Re-validate final landing URL against session allowlist.
        s.policy.validateURLSyntax(finalUrl);

        const title = (await activePage.title()).trim().slice(0, 200);
        const captcha = await detectCaptcha(activePage);
        if (s.domainViolation) throw s.domainViolation;

        return {
          final_url: finalUrl,
          status: resp.status(),
          title,
          fetched_at: new Date().toISOString(),
          redirect_chain: redirectChain,
          captcha_detected: captcha.detected,
          captcha_indicators: captcha.indicators,
        };
      } catch (err) {
        // Recover cleanly from Chromium's asynchronous chrome-error://chromewebdata/ commit
        // by replacing the aborted Page inside the same isolated BrowserContext (preserving
        // context-scoped routes, WebSocket guard, and cookies).
        await this.resetPageAfterNavigationError(s);

        if (s.domainViolation) throw s.domainViolation;
        if (err instanceof WebPolicyError || err instanceof SessionError) {
          throw err;
        }
        const msg = err instanceof Error ? err.message : "Error de navegación";
        if (msg.includes("ERR_BLOCKED_BY_CLIENT")) {
          throw new WebPolicyError(
            "ssrf_blocked",
            "Navegación o redirección bloqueada por política de seguridad.",
            403,
          );
        }
        if (msg.includes("Timeout")) {
          throw new SessionError("timeout", "Tiempo de espera agotado al cargar la página.", 504);
        }
        throw new SessionError("navigation_failed", "No se pudo abrir la página solicitada.", 502);
      } finally {
        activePage.off("response", onResponse);
      }
    });
  }

  private async resetPageAfterNavigationError(s: ActiveSession): Promise<void> {
    if (s.closed) return;
    const oldPage = s.page;
    try {
      const freshPage = await s.context.newPage();
      freshPage.setDefaultTimeout(s.timeoutMs);
      freshPage.setDefaultNavigationTimeout(s.timeoutMs);
      s.page = freshPage;
    } catch {
      return;
    }
    await oldPage.close().catch(() => {});
  }

  async inspect(
    sessionId: string,
    opts: { includeLinks: boolean; includeForms: boolean; maxLinks: number; maxHeadings: number },
  ): Promise<InspectPageResult> {
    return this.withSession(sessionId, async (s) => {
      if (s.page.url() === "about:blank") {
        throw new SessionError("no_page_loaded", "Navega primero a una página antes de inspeccionar.", 400);
      }
      return inspectPage(s.page, s.policy, opts);
    });
  }

  async extract(
    sessionId: string,
    section: ExtractSectionMode,
    maxChars: number,
  ): Promise<ExtractContentResult> {
    return this.withSession(sessionId, async (s) => {
      if (s.page.url() === "about:blank") {
        throw new SessionError("no_page_loaded", "Navega primero a una página antes de extraer contenido.", 400);
      }
      return extractContent(s.page, section, maxChars);
    });
  }

  async capture(sessionId: string, fullPage: boolean): Promise<CaptureResult> {
    return this.withSession(sessionId, async (s) => {
      if (s.page.url() === "about:blank") {
        throw new SessionError("no_page_loaded", "Navega primero a una página antes de capturar evidencia.", 400);
      }
      const data = await s.page.screenshot({ type: "png", fullPage, timeout: s.timeoutMs });
      const title = (await s.page.title()).trim().slice(0, 200);
      const sha256 = createHash("sha256").update(data).digest("hex");
      return {
        url: s.page.url(),
        title,
        captured_at: new Date().toISOString(),
        media_type: "image/png",
        sha256,
        byte_size: data.length,
        data,
      };
    });
  }

  /**
   * Controlled binary download: validates URL, every redirect hop, DNS/IP (anti-rebinding),
   * max 15 MB size cap, and real file magic bytes (strictly PDF, PNG, or JPEG).
   */
  async download(sessionId: string, rawUrl: string): Promise<DownloadResult> {
    return this.withSession(sessionId, async (s) => {
      let currentUrl = rawUrl;
      let hops = 0;

      while (true) {
        if (hops > MAX_REDIRECTS) {
          throw new WebPolicyError("too_many_redirects", "Se excedió el límite de redirecciones al descargar.", 403);
        }

        if (this.testFixtureAdapter) {
          const validated = s.policy.validateURLSyntax(currentUrl);
          const res = this.testFixtureAdapter(validated.raw, {});
          if (!res) {
            throw new SessionError("download_not_found", "Recurso no encontrado.", 404);
          }
          if (res.status >= 300 && res.status < 400 && res.headers?.location) {
            currentUrl = new URL(res.headers.location, validated.raw).toString();
            hops++;
            continue;
          }
          if (res.status < 200 || res.status >= 300) {
            throw new SessionError("download_failed", `Descarga rechazada con HTTP ${res.status}.`, 502);
          }
          const buf = Buffer.isBuffer(res.body) ? res.body : Buffer.from(res.body, "utf8");
          return buildValidatedDownload(validated.raw, buf);
        }

        if (this.externalEgressProxyUrl) {
          const validated = s.policy.validateURLSyntax(currentUrl);
          const fetched = await fetchHTTPSViaConnectProxy(
            this.externalEgressProxyUrl,
            validated.url,
            s.timeoutMs,
            MAX_DOWNLOAD_BYTES,
          );
          if (fetched.redirectLocation) {
            currentUrl = new URL(fetched.redirectLocation, validated.raw).toString();
            hops++;
            continue;
          }
          return buildValidatedDownload(validated.raw, fetched.body);
        }

        const target = await s.policy.validateURL(currentUrl);
        const targetIP = target.resolvedIPs[0]!;
        const fetched = await fetchPinnedHTTPS(target.url, targetIP, s.timeoutMs, MAX_DOWNLOAD_BYTES);
        if (fetched.redirectLocation) {
          currentUrl = new URL(fetched.redirectLocation, target.raw).toString();
          hops++;
          continue;
        }
        return buildValidatedDownload(target.raw, fetched.body);
      }
    });
  }

  getBlockedWebSocketCount(sessionId: string): number {
    return this.sessions.get(sessionId)?.blockedWebSockets ?? 0;
  }

  private async withSession<T>(sessionId: string, fn: (s: ActiveSession) => Promise<T>): Promise<T> {
    const s = this.sessions.get(sessionId);
    if (!s || s.closed) {
      throw new SessionError("session_not_found", "Sesión de navegador no encontrada.", 404);
    }
    if (s.domainViolation) throw s.domainViolation;
    if (Date.now() > s.expiresAt) {
      await this.closeSession(sessionId);
      throw new SessionError("session_expired", "La sesión de navegador expiró.", 410);
    }
    if (s.busy) {
      throw new SessionError("session_busy", "La sesión está ejecutando otra operación.", 409);
    }
    s.busy = true;
    try {
      const result = await fn(s);
      if (s.domainViolation) throw s.domainViolation;
      return result;
    } finally {
      s.busy = false;
    }
  }

  private async reapExpiredSessions(): Promise<void> {
    const now = Date.now();
    const expired: string[] = [];
    for (const [id, s] of this.sessions.entries()) {
      if (now > s.expiresAt) expired.push(id);
    }
    await Promise.allSettled(expired.map((id) => this.closeSession(id)));
  }
}

function buildValidatedDownload(finalUrl: string, data: Buffer): DownloadResult {
  if (data.length === 0 || data.length > MAX_DOWNLOAD_BYTES) {
    throw new WebPolicyError("download_rejected", "Archivo vacío o superior a 15 MB.", 422);
  }
  const detected = detectAllowedMagicBytes(data);
  if (!detected) {
    throw new WebPolicyError(
      "download_rejected",
      "Tipo de archivo no permitido; solo se aceptan PDF, PNG o JPEG verificados por magic bytes.",
      422,
    );
  }
  const urlPath = new URL(finalUrl).pathname;
  const rawName = urlPath.split("/").pop() || "documento";
  const fileName = sanitizeFileName(rawName, detected);
  const sha256 = createHash("sha256").update(data).digest("hex");
  return {
    final_url: finalUrl,
    file_name: fileName,
    media_type: detected,
    sha256,
    byte_size: data.length,
    data,
  };
}

/**
 * Direct pinned-IP HTTPS fetch (SNI = original hostname, TCP socket = validated IP literal)
 * to eliminate DNS rebinding on controlled document downloads.
 */
function fetchPinnedHTTPS(
  targetUrl: URL,
  validatedIP: string,
  timeoutMs: number,
  maxBytes: number,
): Promise<{ body: Buffer; redirectLocation?: string }> {
  return new Promise((resolve, reject) => {
    const req = https.request(
      {
        host: validatedIP,
        port: 443,
        servername: targetUrl.hostname,
        path: `${targetUrl.pathname}${targetUrl.search}`,
        method: "GET",
        timeout: timeoutMs,
        headers: {
          Host: targetUrl.host,
          Accept: "application/pdf,image/png,image/jpeg",
          "User-Agent": "ExpedIA-BrowserWorker/0.1",
        },
      },
      (res) => {
        const status = res.statusCode ?? 0;
        if (status >= 300 && status < 400 && res.headers.location) {
          res.resume();
          resolve({ body: Buffer.alloc(0), redirectLocation: res.headers.location });
          return;
        }
        if (status < 200 || status >= 300) {
          res.resume();
          reject(new SessionError("download_failed", `Descarga rechazada con HTTP ${status}.`, 502));
          return;
        }
        const chunks: Buffer[] = [];
        let total = 0;
        res.on("data", (chunk: Buffer) => {
          total += chunk.length;
          if (total > maxBytes) {
            req.destroy();
            reject(new WebPolicyError("download_rejected", "El archivo supera el límite de 15 MB.", 422));
            return;
          }
          chunks.push(chunk);
        });
        res.on("end", () => resolve({ body: Buffer.concat(chunks) }));
        res.on("error", () => reject(new SessionError("download_failed", "Error leyendo descarga.", 502)));
      },
    );
    req.on("timeout", () => {
      req.destroy();
      reject(new SessionError("timeout", "Tiempo de espera agotado en la descarga.", 504));
    });
    req.on("error", () => reject(new SessionError("download_failed", "Fallo de conexión en la descarga.", 502)));
    req.end();
  });
}

/**
 * Tunnels HTTPS downloads strictly through the independent CONNECT egress proxy so
 * isolated containers on internal Docker networks never attempt direct internet sockets.
 */
function fetchHTTPSViaConnectProxy(
  proxyOrigin: string,
  targetUrl: URL,
  timeoutMs: number,
  maxBytes: number,
): Promise<{ body: Buffer; redirectLocation?: string }> {
  return new Promise((resolve, reject) => {
    const proxy = new URL(proxyOrigin);
    const proxyPort = proxy.port ? Number(proxy.port) : 80;
    const connectReq = http.request({
      host: proxy.hostname,
      port: proxyPort,
      method: "CONNECT",
      path: `${targetUrl.hostname}:443`,
      timeout: timeoutMs,
    });

    let settled = false;
    const fail = (err: Error) => {
      if (settled) return;
      settled = true;
      reject(err);
    };
    const succeed = (val: { body: Buffer; redirectLocation?: string }) => {
      if (settled) return;
      settled = true;
      resolve(val);
    };

    connectReq.on("connect", (proxyRes, tunnelSocket) => {
      if (proxyRes.statusCode !== 200) {
        tunnelSocket.destroy();
        if (proxyRes.statusCode === 403) {
          fail(new WebPolicyError("ssrf_blocked", "Descarga bloqueada por la política del proxy de egress.", 403));
          return;
        }
        fail(new SessionError("download_failed", `Proxy de egress rechazó CONNECT con HTTP ${proxyRes.statusCode ?? 0}.`, 502));
        return;
      }

      const tlsSocket = tls.connect({
        socket: tunnelSocket,
        servername: targetUrl.hostname,
        rejectUnauthorized: true,
      });

      const req = https.request(
        {
          host: targetUrl.hostname,
          port: 443,
          path: `${targetUrl.pathname}${targetUrl.search}`,
          method: "GET",
          timeout: timeoutMs,
          createConnection: () => tlsSocket,
          headers: {
            Host: targetUrl.host,
            Accept: "application/pdf,image/png,image/jpeg",
            "User-Agent": "ExpedIA-BrowserWorker/0.1",
            Connection: "close",
          },
        },
        (res) => {
          const status = res.statusCode ?? 0;
          if (status >= 300 && status < 400 && res.headers.location) {
            res.resume();
            succeed({ body: Buffer.alloc(0), redirectLocation: res.headers.location });
            return;
          }
          if (status < 200 || status >= 300) {
            res.resume();
            fail(new SessionError("download_failed", `Descarga rechazada con HTTP ${status}.`, 502));
            return;
          }
          const chunks: Buffer[] = [];
          let total = 0;
          res.on("data", (chunk: Buffer) => {
            total += chunk.length;
            if (total > maxBytes) {
              req.destroy();
              fail(new WebPolicyError("download_rejected", "El archivo supera el límite de 15 MB.", 422));
              return;
            }
            chunks.push(chunk);
          });
          res.on("end", () => succeed({ body: Buffer.concat(chunks) }));
          res.on("error", () => fail(new SessionError("download_failed", "Error leyendo descarga.", 502)));
        },
      );
      req.on("timeout", () => {
        req.destroy();
        fail(new SessionError("timeout", "Tiempo de espera agotado en la descarga.", 504));
      });
      req.on("error", () => fail(new SessionError("download_failed", "Fallo de conexión TLS sobre proxy de egress.", 502)));
      req.end();
    });

    connectReq.on("timeout", () => {
      connectReq.destroy();
      fail(new SessionError("timeout", "Tiempo de espera agotado conectando al proxy de egress.", 504));
    });
    connectReq.on("error", () => {
      fail(new SessionError("download_failed", "No se pudo conectar con el proxy de egress.", 502));
    });
    connectReq.end();
  });
}
