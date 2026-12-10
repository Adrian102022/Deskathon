"use server";

import { createCase } from "@/features/cases/persistence";
import { getCaseOverview } from "@/features/cases/overview";
import { resolveApprovalReview } from "@/features/cases/approval-review";
import { recordApproval } from "@/features/cases/records";
import { BackendError } from "@/lib/supabase/errors";
import { getSession } from "@/lib/supabase/session";

export async function saveCase(id: string, request: string) {
  try {
    const session = await getSession();
    if (!session) return { error: "Inicia sesión para guardar el expediente." };
    if (typeof request !== "string") return { error: "Describe el trámite que necesitas." };
    return { id: (await createCase(session, id, request)).id };
  } catch (error) {
    return { error: error instanceof BackendError ? error.message : "El servicio de expedientes no está disponible." };
  }
}

export async function decideApproval(input: Parameters<typeof recordApproval>[1]) {
  try {
    const session = await getSession();
    if (!session) return { error: "Inicia sesión para registrar tu decisión." };
    if (input.decision === "approved") {
      const overview = await getCaseOverview(session, input.caseId);
      const action = overview?.actions.find(({ id, revision }) => id === input.actionId && revision === input.revision);
      if (!overview || !action || !resolveApprovalReview(action.input, overview)) {
        return { error: "La acción todavía no tiene todos los datos y archivos necesarios para que puedas revisarla." };
      }
    }
    await recordApproval(session, input);
    return { saved: true as const };
  } catch (error) {
    return { error: error instanceof BackendError ? error.message : "La autorización no se pudo guardar." };
  }
}
