import assert from "node:assert/strict";
import { test } from "node:test";
import { CASE_STATUSES, isCaseStatus } from "../src/features/cases/status.ts";

test("the case lifecycle exposes all thirteen statuses exactly once", () => {
  assert.deepEqual(CASE_STATUSES, [
    "draft", "planning", "researching", "analyzing", "awaiting_input", "preparing",
    "awaiting_approval", "approved", "executing", "verifying", "completed", "blocked", "failed",
  ]);
  for (const status of CASE_STATUSES) assert.equal(isCaseStatus(status), true);
});

test("unrecognized inputs are rejected without coercion", () => {
  for (const value of [null, undefined, 0, "", "Draft", "presented", ["draft"]]) {
    assert.equal(isCaseStatus(value), false);
  }
});
