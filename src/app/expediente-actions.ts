"use server";

import { createCase } from "@/features/cases/persistence";
import { getCaseOverview } from "@/features/cases/overview";
import { resolveApprovalReview } from "@/features/cases/approval-review";
import type { InformationResponse } from "@/features/cases/information";
import { recordApproval } from "@/features/cases/records";
import {
  executeRetryCaseResume,
  executeSaveInformationWithResume,
  resumeCaseInEngine,
  type RetryResumeOutcome,
} from "@/lib/engine/resume";
import { createAdminClient } from "@/lib/supabase/admin";
import { BackendError, requireUuid } from "@/lib/supabase/errors";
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

export async function saveInformation(input: InformationResponse): Promise<
  { revision: number; resumePending?: boolean; notice?: string } | { error: string; field?: boolean }
> {
  try {
    const session = await getSession();
    if (!session) return { error: "Inicia sesión para guardar tu respuesta." };
    if (!input || !Number.isInteger(input.revision) || input.revision < 0 || input.revision >= 2147483647
      || typeof input.submit !== "boolean"
      || (input.text !== null && (typeof input.text !== "string" || input.text.length > 2000))) {
      return { error: "Revisa tu respuesta e inténtalo de nuevo.", field: true };
    }
    const caseId = requireUuid(input.caseId);
    const requestId = requireUuid(input.requestId);
    const documentId = input.documentId === null ? null : requireUuid(input.documentId);

    return await executeSaveInformationWithResume(caseId, input.submit, {
      saveRpc: async () => {
        const { data, error } = await createAdminClient().rpc("save_case_information", {
          p_owner: session.user.id,
          p_case: caseId,
          p_request: requestId,
          p_revision: input.revision,
          p_text: input.text?.trim() ?? null,
          p_document: documentId,
          p_submit: input.submit,
        });
        if (error) return { errorMessage: error.message };
        return { revision: data };
      },
      getAccessToken: async () => {
        const { data } = await session.db.auth.getSession();
        return data.session?.access_token ?? null;
      },
      resumeEngine: (id, token) => resumeCaseInEngine({ caseId: id, accessToken: token }),
    });
  } catch (error) {
    if (error instanceof BackendError) return { error: error.message };
  }
  return { error: "No pudimos confirmar que se guardó tu respuesta. Puedes reintentar sin duplicar la entrega." };
}

export async function retryCaseResume(caseId: string): Promise<RetryResumeOutcome> {
  try {
    const session = await getSession();
    if (!session) {
      return { resumed: false, error: "Inicia sesión para reanudar el trámite." };
    }
    const validCaseId = requireUuid(caseId);
    return await executeRetryCaseResume(validCaseId, {
      getAccessToken: async () => {
        const { data } = await session.db.auth.getSession();
        return data.session?.access_token ?? null;
      },
      resumeEngine: (id, token) => resumeCaseInEngine({ caseId: id, accessToken: token }),
    });
  } catch (error) {
    if (error instanceof BackendError) return { resumed: false, error: error.message };
  }
  return { resumed: false, error: "No pudimos reanudar el trámite en este momento. Inténtalo de nuevo." };
}
