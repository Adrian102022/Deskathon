import type { Approval, Artifact, Case, ExternalAction } from "../src/types";

type Assert<Valid extends true> = Valid;
type Equal<Left, Right> = [Left] extends [Right] ? ([Right] extends [Left] ? true : false) : false;

export type CaseContractRejectsUnknownStatus = Assert<Equal<"presented" extends Case["status"] ? true : false, false>>;

export type ConfirmationRequiresTimestamp = Assert<Equal<
  Extract<ExternalAction, { status: "confirmed" }>["confirmedAt"], string
>>;

export type ApprovalRequiresAuthenticatedActor = Assert<Equal<
  Extract<Approval, { status: "approved" | "rejected" }>["decidedByUserId"], string
>>;

export type ArtifactEvidenceCannotBeEmpty = Assert<Equal<[] extends Artifact["evidence"] ? true : false, false>>;
