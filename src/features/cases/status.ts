export const CASE_STATUSES = [
  "draft",
  "planning",
  "researching",
  "analyzing",
  "awaiting_input",
  "preparing",
  "awaiting_approval",
  "approved",
  "executing",
  "verifying",
  "completed",
  "blocked",
  "failed",
] as const;

export type CaseStatus = (typeof CASE_STATUSES)[number];

export function isCaseStatus(value: unknown): value is CaseStatus {
  return CASE_STATUSES.some((status) => status === value);
}
