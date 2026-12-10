import type { Evidence } from "./evidence";

export type ActionEffect = "read_only" | "reversible" | "irreversible";

export interface ActionBinding {
  readonly caseId: string;
  readonly actionId: string;
  readonly actionRevision: number;
}

export type ExternalAction = ActionBinding & {
  readonly taskId: string;
  readonly agentId: string;
  readonly toolId: string;
  readonly target: string;
  readonly effect: ActionEffect;
  readonly requiresApproval?: boolean;
  readonly createdAt: string;
  readonly updatedAt: string;
  readonly evidence: Evidence;
} & (
  | { readonly status: "pending" | "awaiting_approval" }
  | { readonly status: "executing"; readonly startedAt: string }
  | { readonly status: "failed" | "uncertain"; readonly detail: string }
  | { readonly status: "confirmed"; readonly confirmedAt: string }
);

export type Approval = ActionBinding & {
  readonly id: string;
  readonly requestedFromUserId: string;
  readonly requestedAt: string;
  readonly expiresAt: string;
} & (
  | { readonly status: "pending" }
  | {
      readonly status: "approved" | "rejected";
      readonly decidedByUserId: string;
      readonly decidedAt: string;
    }
);
