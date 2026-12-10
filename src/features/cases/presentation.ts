import type { CaseStatus } from "./status";

export const caseStatusLabels = {
  draft: { label: "Borrador", tone: "neutral" },
  planning: { label: "Planificación", tone: "blue" },
  researching: { label: "Investigación", tone: "blue" },
  analyzing: { label: "Análisis", tone: "blue" },
  awaiting_input: { label: "Requiere datos", tone: "amber" },
  preparing: { label: "En preparación", tone: "blue" },
  awaiting_approval: { label: "Por autorizar", tone: "amber" },
  approved: { label: "Autorizado", tone: "blue" },
  executing: { label: "En ejecución", tone: "blue" },
  verifying: { label: "En verificación", tone: "blue" },
  completed: { label: "Completado", tone: "green" },
  blocked: { label: "Bloqueado", tone: "amber" },
  failed: { label: "Fallido", tone: "amber" },
} as const satisfies Record<CaseStatus, { label: string; tone: "neutral" | "blue" | "green" | "amber" }>;

export function caseLink(path: string, caseId: string) {
  return `${path}?caso=${encodeURIComponent(caseId)}`;
}

export function caseTitle(request: string) {
  const [firstLine] = request.trim().split(/\r?\n/, 1);
  if (!firstLine) return "Solicitud de trámite";
  const characters = Array.from(firstLine);
  return characters.length > 120 ? `${characters.slice(0, 117).join("").trimEnd()}…` : firstLine;
}
