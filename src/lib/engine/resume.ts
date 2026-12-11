export interface ResumeEngineOptions {
  engineUrl?: string;
  caseId: string;
  accessToken: string | null | undefined;
  fetchImpl?: typeof fetch;
  timeoutMs?: number;
}

export interface ResumeEngineResult {
  resumed: boolean;
  pending: boolean;
  statusCode?: number;
  reason?: "engine_unconfigured" | "missing_token" | "conflict" | "unauthorized" | "unavailable";
}

export interface SaveInformationFlowDeps {
  saveRpc: () => Promise<{ revision?: number; errorMessage?: string }>;
  getAccessToken: () => Promise<string | null>;
  resumeEngine: (caseId: string, accessToken: string | null) => Promise<ResumeEngineResult>;
}

export type SaveInformationOutcome =
  | { revision: number; resumePending?: boolean; notice?: string }
  | { error: string; field?: boolean };

export interface RetryResumeDeps {
  getAccessToken: () => Promise<string | null>;
  resumeEngine: (caseId: string, accessToken: string | null) => Promise<ResumeEngineResult>;
}

export type RetryResumeOutcome =
  | { resumed: true }
  | { resumed: false; error: string };

/**
 * Retries ONLY case resumption in Go without re-saving any information_requests row.
 */
export async function executeRetryCaseResume(
  caseId: string,
  deps: RetryResumeDeps,
): Promise<RetryResumeOutcome> {
  const token = await deps.getAccessToken();
  const result = await deps.resumeEngine(caseId, token);
  if (result.resumed) {
    return { resumed: true };
  }
  if (result.reason === "missing_token" || result.reason === "unauthorized") {
    return { resumed: false, error: "Tu sesión no pudo confirmarse. Actualiza la página e inténtalo de nuevo." };
  }
  if (result.reason === "conflict") {
    return { resumed: false, error: "Aún hay datos pendientes o el trámite cambió de estado. Actualiza la página para revisar." };
  }
  return { resumed: false, error: "El motor todavía no responde. Tu respuesta sigue guardada; puedes volver a intentarlo en unos segundos." };
}

/**
 * Single-flight guard that prevents double-clicks from issuing duplicate concurrent resume calls.
 */
export function createSingleFlightRunner<T>(fn: () => Promise<T>): () => Promise<T | null> {
  let inFlight = false;
  return async () => {
    if (inFlight) return null;
    inFlight = true;
    try {
      return await fn();
    } finally {
      inFlight = false;
    }
  };
}

export function engineBaseUrlFromEnv(env: Record<string, string | undefined> = process.env): string {
  const raw = env.EXPEDIA_ENGINE_URL?.trim() ?? "";
  if (!raw) return "";
  try {
    const parsed = new URL(raw);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return "";
    return raw.replace(/\/+$/, "");
  } catch {
    return "";
  }
}

/**
 * Invokes Go's idempotent POST /v1/cases/{id}/resume using strictly the authenticated user's JWT.
 * Never falls back to service_role and never throws on network/engine unavailability.
 */
export async function resumeCaseInEngine(opts: ResumeEngineOptions): Promise<ResumeEngineResult> {
  const baseUrl = (opts.engineUrl ?? engineBaseUrlFromEnv()).trim().replace(/\/+$/, "");
  if (!baseUrl) {
    return { resumed: false, pending: true, reason: "engine_unconfigured" };
  }
  const token = opts.accessToken?.trim();
  if (!token) {
    return { resumed: false, pending: true, reason: "missing_token" };
  }

  const doFetch = opts.fetchImpl ?? fetch;
  const timeoutMs = opts.timeoutMs ?? 5000;
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);

  try {
    const res = await doFetch(`${baseUrl}/v1/cases/${encodeURIComponent(opts.caseId)}/resume`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${token}`,
        Accept: "application/json",
      },
      cache: "no-store",
      signal: controller.signal,
    });

    // 202 Accepted (resumed) or 200 OK (already active / idempotent).
    if (res.status === 200 || res.status === 202) {
      return { resumed: true, pending: false, statusCode: res.status };
    }
    if (res.status === 409) {
      return { resumed: false, pending: true, statusCode: res.status, reason: "conflict" };
    }
    if (res.status === 401 || res.status === 403 || res.status === 404) {
      return { resumed: false, pending: true, statusCode: res.status, reason: "unauthorized" };
    }
    return { resumed: false, pending: true, statusCode: res.status, reason: "unavailable" };
  } catch {
    return { resumed: false, pending: true, reason: "unavailable" };
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Coordinates saving a user's information response and resuming Go ONLY when submit === true.
 * If PostgreSQL succeeds but Go is unavailable, preserves the saved response and reports pending resume.
 */
export async function executeSaveInformationWithResume(
  caseId: string,
  submit: boolean,
  deps: SaveInformationFlowDeps,
): Promise<SaveInformationOutcome> {
  const saved = await deps.saveRpc();
  if (saved.errorMessage) {
    if (saved.errorMessage === "invalid_information_document") {
      return { error: "El archivo ya no está disponible. Elige otro documento.", field: true };
    }
    if (saved.errorMessage === "invalid_information_response") {
      return { error: "Completa este dato antes de entregar la respuesta.", field: true };
    }
    if (saved.errorMessage === "information_request_changed") {
      return {
        error:
          "La respuesta cambió en otra sesión. Copia el texto que quieras conservar y actualiza la página para ver la versión guardada.",
      };
    }
    if (["case_not_awaiting_information", "information_request_not_found"].includes(saved.errorMessage)) {
      return {
        error: "Esta solicitud de información ya no está disponible. Actualiza la página para consultar el estado del trámite.",
      };
    }
    return { error: "No pudimos confirmar que se guardó tu respuesta. Puedes reintentar sin duplicar la entrega." };
  }

  const revision = saved.revision ?? 0;
  if (!submit) {
    // Draft saved: never resume the autonomous engine.
    return { revision };
  }

  const token = await deps.getAccessToken();
  const resumed = await deps.resumeEngine(caseId, token);
  if (resumed.resumed) {
    return { revision };
  }

  return {
    revision,
    resumePending: true,
    notice:
      "Tu respuesta quedó guardada correctamente, pero la reanudación automática está pendiente porque el motor no está disponible en este momento.",
  };
}
