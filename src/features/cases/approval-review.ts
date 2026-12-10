type ReviewValue = string | number | boolean | null;

export interface ReviewAttachment {
  readonly kind: "document" | "artifact";
  readonly id: string;
}

interface ReviewInput {
  readonly fields: Readonly<Record<string, ReviewValue>>;
  readonly attachments: readonly ReviewAttachment[];
}

function isObject(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function isReviewValue(value: unknown): value is ReviewValue {
  return value === null || typeof value === "boolean" || (typeof value === "number" && Number.isFinite(value))
    || (typeof value === "string" && value.length <= 2000);
}

function isAttachment(value: unknown): value is ReviewAttachment {
  return isObject(value) && Object.keys(value).length === 2
    && (value.kind === "document" || value.kind === "artifact")
    && typeof value.id === "string" && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(value.id);
}

export function resolveApprovalReview<T extends { id: string }>(
  input: unknown, files: { documents: readonly T[]; artifacts: readonly T[] },
) {
  if (!isObject(input) || Object.keys(input).length !== 2 || !isObject(input.fields) || !Array.isArray(input.attachments)) return null;

  const fields = Object.entries(input.fields);
  const attachments: unknown[] = input.attachments;
  if (fields.length > 20 || attachments.length > 30 || !fields.every(([label, value]) =>
    label.trim().length > 0 && label.length <= 100 && isReviewValue(value)) || !attachments.every(isAttachment)) return null;

  const resolved: { kind: "documents" | "artifacts"; file: T }[] = [];
  for (const attachment of attachments) {
    const kind = attachment.kind === "document" ? "documents" : "artifacts";
    const file = files[kind].find(({ id }) => id === attachment.id.toLowerCase());
    if (!file || resolved.some((entry) => entry.kind === kind && entry.file.id === file.id)) return null;
    resolved.push({ kind, file });
  }

  return { fields: input.fields as ReviewInput["fields"], attachments: resolved };
}
