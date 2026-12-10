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
  blocked: { label: "En pausa", tone: "amber" },
  failed: { label: "Con incidencia", tone: "amber" },
} as const satisfies Record<CaseStatus, { label: string; tone: "neutral" | "blue" | "green" | "amber" }>;

const caseProgressMap: Record<CaseStatus, { percent: number; step: number; total: number; active: boolean }> = {
  draft: { percent: 15, step: 1, total: 6, active: false },
  planning: { percent: 28, step: 2, total: 6, active: true },
  researching: { percent: 40, step: 2, total: 6, active: true },
  analyzing: { percent: 52, step: 3, total: 6, active: true },
  awaiting_input: { percent: 58, step: 3, total: 6, active: false },
  preparing: { percent: 68, step: 4, total: 6, active: true },
  awaiting_approval: { percent: 76, step: 4, total: 6, active: false },
  approved: { percent: 84, step: 5, total: 6, active: true },
  executing: { percent: 90, step: 5, total: 6, active: true },
  verifying: { percent: 96, step: 6, total: 6, active: true },
  completed: { percent: 100, step: 6, total: 6, active: false },
  blocked: { percent: 50, step: 3, total: 6, active: false },
  failed: { percent: 100, step: 6, total: 6, active: false },
};

export function caseProgress(status: CaseStatus) {
  return caseProgressMap[status];
}

export function caseLink(path: string, caseId: string) {
  return `${path}?caso=${encodeURIComponent(caseId)}`;
}

export function caseTitle(request: string) {
  const [firstLine] = request.trim().split(/\r?\n/, 1);
  if (!firstLine) return "Solicitud de trámite";
  const characters = Array.from(firstLine);
  return characters.length > 120 ? `${characters.slice(0, 117).join("").trimEnd()}…` : firstLine;
}
