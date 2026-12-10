export interface Source {
  readonly id: string;
  readonly caseId: string;
  readonly url: string;
  readonly title: string;
  readonly publisher: string;
  readonly consultedAt: string;
  readonly snapshotArtifactId?: string;
}

export type EvidenceReference =
  | { readonly kind: "source"; readonly sourceId: string }
  | { readonly kind: "document"; readonly documentId: string }
  | { readonly kind: "artifact"; readonly artifactId: string };

export type Evidence = readonly [EvidenceReference, ...EvidenceReference[]];
