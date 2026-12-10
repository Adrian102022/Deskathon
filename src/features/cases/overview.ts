import "server-only";

import { findCase } from "./persistence";
import type { InformationRequest } from "./information";
import { readResult } from "@/lib/supabase/errors";
import type { Session } from "@/lib/supabase/session";

export interface StoredCaseFile { id: string; file_name: string; byte_size: number; sha256: string }
interface ListedAction { id: string; revision: number; target: string; description: string; status: string; input: unknown; effect: "read_only" | "reversible" | "irreversible" }
interface ListedApproval {
  id: string; action_id: string; action_revision: number; status: string;
  expires_at: string; decided_at: string | null;
}
interface ListedEvent { id: string; kind: string; occurred_at: string; detail: Record<string, unknown> }

export async function getCaseOverview(session: Session, caseId: string) {
  const record = await findCase(session, caseId);
  if (!record) return null;
  const db = session.db;
  const id = record.id;
  const results = await Promise.all([
    db.from("agent_tasks").select("id,agent_role,objective,status").eq("case_id", id).order("created_at")
      .returns<{ id: string; agent_role: string; objective: string; status: string }[]>(),
    db.from("external_actions").select("id,revision,target,description,status,input,effect").eq("case_id", id)
      .order("created_at").returns<ListedAction[]>(),
    db.from("sources").select("id,title,publisher,purpose,verified_at,verification_note").eq("case_id", id)
      .order("consulted_at").returns<{ id: string; title: string; publisher: string; purpose: string; verified_at: string | null; verification_note: string | null }[]>(),
    db.from("approvals").select("id,action_id,action_revision,status,expires_at,decided_at").eq("case_id", id)
      .order("requested_at", { ascending: false }).returns<ListedApproval[]>(),
    db.from("case_documents").select("id,file_name,byte_size,sha256").eq("case_id", id)
      .eq("storage_state", "ready").order("created_at").returns<StoredCaseFile[]>(),
    db.from("artifacts").select("id,file_name,byte_size,sha256,kind,source_id").eq("case_id", id)
      .eq("storage_state", "ready").order("created_at").returns<(StoredCaseFile & { kind: string; source_id: string })[]>(),
    db.from("activity_events").select("id,kind,occurred_at,detail").eq("case_id", id)
      .order("occurred_at", { ascending: false }).order("id").limit(25).returns<ListedEvent[]>(),
    db.from("information_requests").select("id,question,reason,response_kind,response_text,document_id,revision,submitted_at")
      .eq("case_id", id).order("created_at").order("id").returns<InformationRequest[]>(),
  ]);
  return {
    record, checkedAt: Date.now(), tasks: readResult(results[0]) ?? [], actions: readResult(results[1]) ?? [],
    sources: readResult(results[2]) ?? [], approvals: readResult(results[3]) ?? [],
    documents: readResult(results[4]) ?? [], artifacts: readResult(results[5]) ?? [],
    activity: readResult(results[6]) ?? [], informationRequests: readResult(results[7]) ?? [],
  };
}
