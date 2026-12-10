import type { CaseStatus } from "../features/cases/status";
import type { ExternalAction, Approval } from "./actions";
import type { Evidence } from "./evidence";

export type ActivityEvent = {
  readonly id: string;
  readonly caseId: string;
  readonly occurredAt: string;
  readonly actor:
    | { readonly kind: "user" | "agent"; readonly id: string }
    | { readonly kind: "system" };
} & (
  | { readonly kind: "case.status_changed"; readonly from: CaseStatus; readonly to: CaseStatus }
  | {
      readonly kind: "action.status_recorded";
      readonly actionId: string;
      readonly actionRevision: number;
      readonly status: ExternalAction["status"];
      readonly evidence: Evidence;
    }
  | { readonly kind: "approval.status_recorded"; readonly approvalId: string; readonly status: Approval["status"] }
);
