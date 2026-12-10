import type { Evidence } from "./evidence";

export interface StoredFile {
  readonly objectKey: string;
  readonly fileName: string;
  readonly mediaType: string;
  readonly sha256: string;
}

export type Document = StoredFile & {
  readonly id: string;
  readonly caseId: string;
  readonly createdAt: string;
} & (
  | { readonly origin: "uploaded"; readonly uploadedBy: string }
  | { readonly origin: "generated"; readonly generatedByTaskId: string }
);

export interface Artifact extends StoredFile {
  readonly id: string;
  readonly caseId: string;
  readonly kind: "receipt" | "report" | "export" | "evidence";
  readonly createdAt: string;
  readonly evidence: Evidence;
}
