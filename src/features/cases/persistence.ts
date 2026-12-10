import "server-only";

import type { Case } from "./case";
import type { CaseStatus } from "./status";
import { createAdminClient } from "@/lib/supabase/admin";
import { BackendError, readResult, requireUuid } from "@/lib/supabase/errors";
import type { Session } from "@/lib/supabase/session";

const caseColumns = "id,owner_id,request,status,created_at,updated_at,completion_source_id,completed_at";

interface CaseRow {
  id: string;
  owner_id: string;
  request: string;
  status: CaseStatus;
  created_at: string;
  updated_at: string;
  completion_source_id: string | null;
  completed_at: string | null;
}

function asCase(row: CaseRow): Case & { completionSourceId: string | null; completedAt: string | null } {
  return {
    id: row.id, ownerId: row.owner_id, request: row.request, status: row.status,
    createdAt: row.created_at, updatedAt: row.updated_at,
    completionSourceId: row.completion_source_id, completedAt: row.completed_at,
  };
}

export async function listCases({ db, user }: Session) {
  const result = await db.from("cases").select(caseColumns).eq("owner_id", user.id)
    .order("updated_at", { ascending: false }).order("id").limit(100).returns<CaseRow[]>();
  return (readResult(result) ?? []).map(asCase);
}

export async function findCase({ db, user }: Session, id: string) {
  const result = await db.from("cases").select(caseColumns)
    .eq("id", requireUuid(id)).eq("owner_id", user.id).maybeSingle<CaseRow>();
  const row = readResult(result);
  return row ? asCase(row) : null;
}

export async function createCase(session: Session, id: string, description: string) {
  const caseId = requireUuid(id);
  const request = description.trim();
  if (request.length < 1 || request.length > 2_000) {
    throw new BackendError("Describe tu trámite en un máximo de 2,000 caracteres.", 400);
  }

  const { error } = await createAdminClient().from("cases")
    .upsert({ id: caseId, owner_id: session.user.id, request }, { onConflict: "id", ignoreDuplicates: true });
  if (error) throw new BackendError("No se pudo guardar el expediente.", 503);

  const record = await findCase(session, caseId);
  if (!record || record.request !== request) {
    throw new BackendError("Esta solicitud ya se guardó. Abre el expediente desde el inicio.", 409);
  }
  return record;
}

export async function updateCaseStatus(
  caseId: string, expected: CaseStatus, status: CaseStatus, completionSourceId?: string,
) {
  const db = createAdminClient();
  const { data, error } = await db.from("cases").update({
    status,
    ...(completionSourceId ? { completion_source_id: requireUuid(completionSourceId) } : {}),
  }).eq("id", requireUuid(caseId)).eq("status", expected).select(caseColumns).maybeSingle<CaseRow>();

  if (error?.code === "23514" || error?.code === "23503" || (!error && !data)) {
    throw new BackendError("El estado cambió o faltan requisitos para la transición.", 409);
  }
  return asCase(readResult({ data: data!, error }));
}
