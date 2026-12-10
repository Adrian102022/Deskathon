import type { CaseStatus } from "./status";

export function describeDelivery<Source extends { id: string; purpose: string; verified_at: string | null }, File extends {
  kind: string; source_id: string;
}>(record: { status: CaseStatus; completedAt: string | null; completionSourceId: string | null },
  sources: readonly Source[], files: readonly File[]) {
  const completion = record.status === "completed" && record.completedAt
    ? sources.find(({ id, purpose, verified_at }) => id === record.completionSourceId && purpose === "completion" && verified_at)
    : undefined;
  const receipts = files.flatMap((file) => {
    if (file.kind !== "receipt") return [];
    const source = sources.find(({ id, purpose, verified_at }) => id === file.source_id && verified_at
      && (purpose === "completion" || purpose === "action_confirmation"));
    return source?.verified_at ? [{ file, source, verifiedAt: source.verified_at }] : [];
  });
  return { completion, receipts };
}
