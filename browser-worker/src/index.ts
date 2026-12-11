import { NetworkPolicy } from "./policy.js";
import { createBrowserWorkerServer } from "./routes.js";
import { MAX_SESSION_TTL_MS, SessionManager } from "./session-manager.js";

function loadConfig() {
  const port = Number(process.env.PORT ?? "8090");
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error("PORT inválido");
  }
  const host = (process.env.HOST ?? "0.0.0.0").trim() || "0.0.0.0";

  const internalToken = (process.env.BROWSER_INTERNAL_TOKEN ?? "").trim();
  if (internalToken.length < 16) {
    throw new Error("BROWSER_INTERNAL_TOKEN es obligatorio (mínimo 16 caracteres)");
  }

  const rawDomains = (process.env.WEB_ALLOWED_DOMAINS ?? "gob.mx")
    .split(",")
    .map((d) => d.trim())
    .filter(Boolean);
  const globalPolicy = new NetworkPolicy(rawDomains);

  const maxSessions = Number(process.env.BROWSER_MAX_SESSIONS ?? "2");
  if (!Number.isInteger(maxSessions) || maxSessions < 1 || maxSessions > 8) {
    throw new Error("BROWSER_MAX_SESSIONS debe estar entre 1 y 8");
  }

  const sessionTtlMs = Math.min(
    Number(process.env.BROWSER_SESSION_TTL_MS ?? String(MAX_SESSION_TTL_MS)),
    MAX_SESSION_TTL_MS,
  );
  const operationTimeoutMs = Number(process.env.BROWSER_OPERATION_TIMEOUT_MS ?? "15000");

  const egressProxyUrl = (process.env.EGRESS_PROXY_URL ?? "").trim();
  const requireExternalEgress = (process.env.REQUIRE_EXTERNAL_EGRESS_PROXY ?? "").trim().toLowerCase() === "true";
  if (requireExternalEgress && egressProxyUrl === "") {
    throw new Error("EGRESS_PROXY_URL es obligatoria cuando REQUIRE_EXTERNAL_EGRESS_PROXY=true");
  }

  return {
    host,
    port,
    internalToken,
    globalPolicy,
    maxSessions,
    sessionTtlMs,
    operationTimeoutMs,
    stopOnUnauthorizedDomain: process.env.BROWSER_STOP_ON_UNAUTHORIZED_DOMAIN === "true",
    egressProxyUrl: egressProxyUrl || undefined,
  };
}

async function main() {
  const cfg = loadConfig();
  const sessions = new SessionManager({
    globalPolicy: cfg.globalPolicy,
    maxSessions: cfg.maxSessions,
    sessionTtlMs: cfg.sessionTtlMs,
    operationTimeoutMs: cfg.operationTimeoutMs,
    stopOnUnauthorizedDomain: cfg.stopOnUnauthorizedDomain,
    egressProxyUrl: cfg.egressProxyUrl,
  });

  await sessions.start();
  const server = createBrowserWorkerServer({
    internalToken: cfg.internalToken,
    sessions,
  });

  await new Promise<void>((resolve) => {
    server.listen(cfg.port, cfg.host, () => resolve());
  });

  console.log(
    JSON.stringify({
      level: "INFO",
      msg: "browser_worker_listening",
      addr: `${cfg.host}:${cfg.port}`,
      allowed_domains: cfg.globalPolicy.allowedDomains,
      max_sessions: cfg.maxSessions,
      session_ttl_ms: cfg.sessionTtlMs,
      egress_proxy_mode: cfg.egressProxyUrl ? "external" : "local_loopback",
      has_internal_token: true,
    }),
  );

  const shutdown = async (signal: string) => {
    console.log(JSON.stringify({ level: "INFO", msg: "browser_worker_shutdown", signal }));
    await new Promise<void>((resolve) => server.close(() => resolve()));
    await sessions.shutdown();
    process.exit(0);
  };

  process.on("SIGINT", () => void shutdown("SIGINT"));
  process.on("SIGTERM", () => void shutdown("SIGTERM"));
}

main().catch((err) => {
  console.error(
    JSON.stringify({
      level: "ERROR",
      msg: "browser_worker_failed",
      error: err instanceof Error ? err.message : String(err),
    }),
  );
  process.exit(1);
});
