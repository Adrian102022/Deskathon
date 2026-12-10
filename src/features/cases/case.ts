import type { CaseStatus } from "./status";

export interface Case {
  readonly id: string;
  readonly ownerId: string;
  readonly request: string;
  readonly status: CaseStatus;
  readonly createdAt: string;
  readonly updatedAt: string;
}

export interface CaseRepository {
  findById(ownerId: string, caseId: string): Promise<Case | null>;
}
