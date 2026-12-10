import assert from "node:assert/strict";
import { test } from "node:test";
import { describeDelivery } from "../src/features/cases/result.ts";

const date = "2026-12-10T20:00:00Z";
const confirmation = { id: "reception", purpose: "action_confirmation", verified_at: date };
const closingSource = { id: "closing", purpose: "completion", verified_at: date };
const receipt = { kind: "receipt", source_id: confirmation.id };

test("a confirmed receipt is available while the case is open or only authorized", () => {
  const state = describeDelivery({ status: "approved", completedAt: null, completionSourceId: null }, [confirmation], [receipt]);
  assert.equal(state.completion, undefined);
  assert.deepEqual(state.receipts, [{ file: receipt, source: confirmation, verifiedAt: date }]);
});

test("closing requires its own verified evidence and receipts need matching evidence", () => {
  const record = { status: "completed" as const, completedAt: date, completionSourceId: closingSource.id };
  const unverified = { ...confirmation, verified_at: null };
  assert.deepEqual(describeDelivery(record, [unverified], [receipt]), { completion: undefined, receipts: [] });
  assert.equal(describeDelivery(record, [closingSource], []).completion, closingSource);
});
