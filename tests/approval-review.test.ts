import assert from "node:assert/strict";
import { test } from "node:test";
import { resolveApprovalReview } from "../src/features/cases/approval-review.ts";

const document = { id: "10000000-0000-4000-8000-000000000001", name: "Constancia.pdf" };
const artifact = { id: "10000000-0000-4000-8000-000000000002", name: "Formulario.pdf" };
const files = { documents: [document], artifacts: [artifact] };

test("approval review resolves exactly the visible fields and same-case file references", () => {
  const fields = { Solicitud: "Beca", Anexos: 2, Firma: false, Observación: null };
  const attachments = [{ kind: "artifact", id: artifact.id }, { kind: "document", id: document.id }];

  assert.deepEqual(resolveApprovalReview({ fields, attachments }, files), {
    fields,
    attachments: [{ kind: "artifacts", file: artifact }, { kind: "documents", file: document }],
  });
  assert.deepEqual(resolveApprovalReview({ fields: {}, attachments: [] }, files), { fields: {}, attachments: [] });
});

test("approval review rejects legacy, incomplete or ambiguous scope", () => {
  const attachment = { kind: "document", id: document.id };
  const invalid = [
    {},
    { fields: {}, attachments: [], extra: "hidden" },
    { fields: { Campo: { hidden: true } }, attachments: [] },
    { fields: {}, attachments: [{ kind: "artifact", id: document.id }] },
    { fields: {}, attachments: [attachment, attachment] },
    { fields: {}, attachments: [attachment, { kind: "document", id: "invalid" }] },
  ];
  for (const input of invalid) assert.equal(resolveApprovalReview(input, files), null);
});
