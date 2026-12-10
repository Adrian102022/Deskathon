import "server-only";

import type { AgentRole } from "@/features/agents/contracts";
import { createAdminClient } from "@/lib/supabase/admin";
import { BackendError, readResult, requireUuid } from "@/lib/supabase/errors";
import type { Session } from "@/lib/supabase/session";

export async function registerTask(caseId: string, role: AgentRole, objective: string) {
  const result = await createAdminClient().from("agent_tasks").insert({
    case_id: requireUuid(caseId), agent_role: role, objective: objective.trim(),
  }).select("id").single<{ id: string }>();
  return readResult(result)!.id;
}

export async function registerActivity(
  caseId: string, kind: string, detail: Readonly<Record<string, string | number | boolean | null>>,
) {
  const result = await createAdminClient().from("activity_events").insert({
    case_id: requireUuid(caseId), kind, detail,
  }).select("id").single<{ id: string }>();
  return readResult(result)!.id;
}

export async function registerSource(caseId: string, source: {
  url: string; title: string; publisher: string; consultedAt: string;
  purpose: "reference" | "action_confirmation" | "completion";
  verification?: { verifiedAt: string; note: string };
}) {
  const url = new URL(source.url);
  if (!["https:", "http:"].includes(url.protocol) || url.username || url.password) {
    throw new BackendError("La referencia de evidencia no es válida.", 400);
  }
  const result = await createAdminClient().from("sources").insert({
    case_id: requireUuid(caseId), url: url.href, title: source.title, publisher: source.publisher,
    purpose: source.purpose, consulted_at: source.consultedAt,
    verified_at: source.verification?.verifiedAt ?? null, verification_note: source.verification?.note ?? null,
  }).select("id").single<{ id: string }>();
  return readResult(result)!.id;
}

export async function requestApproval(caseId: string, actionId: string, revision: number, expiresAt: string) {
  const result = await createAdminClient().rpc("request_case_approval", {
    p_case: requireUuid(caseId), p_action: requireUuid(actionId), p_revision: revision, p_expires_at: expiresAt,
  });
  return readResult(result) as string;
}

export async function recordApproval(session: Session, input: {
  caseId: string; actionId: string; revision: number; approvalId: string; decision: "approved" | "rejected";
}) {
  if (!Number.isSafeInteger(input.revision) || input.revision < 1 || input.revision > 2_147_483_647
    || (input.decision !== "approved" && input.decision !== "rejected")) {
    throw new BackendError("La decisión o la revisión no es válida.", 400);
  }
  const { error } = await createAdminClient().rpc("record_case_approval", {
    p_owner: session.user.id, p_case: requireUuid(input.caseId), p_action: requireUuid(input.actionId),
    p_revision: input.revision, p_approval: requireUuid(input.approvalId), p_decision: input.decision,
  });
  if (error?.code === "23514") {
    throw new BackendError("La solicitud de autorización ya cambió, venció o no está disponible.", 409);
  }
  if (error) throw new BackendError("No se pudo registrar la decisión.", 503);
}
