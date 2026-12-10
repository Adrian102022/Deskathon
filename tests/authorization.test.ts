import assert from "node:assert/strict";
import { test } from "node:test";
import { canStartExternalAction } from "../src/lib/orchestrator/authorization.ts";
import type { Agent, Approval, Case, ExternalAction } from "../src/types/index.ts";
import type { ToolDefinition } from "../src/lib/execution/contracts.ts";

const now = new Date("2026-12-10T18:00:00Z");
const caseRecord: Case = {
  id: "case-1", ownerId: "owner-1", request: "Fixture", status: "awaiting_approval",
  createdAt: "2026-12-10T17:30:00Z", updatedAt: "2026-12-10T17:30:00Z",
};
const tool: ToolDefinition = { id: "tool-1", transport: "api", effect: "irreversible" };
const agent: Agent = { id: "agent-1", name: "Fixture", role: "executor", allowedToolIds: [tool.id] };
const action: ExternalAction = {
  caseId: caseRecord.id, actionId: "action-1", actionRevision: 1, taskId: "task-1",
  agentId: agent.id, toolId: tool.id, target: "fixture", effect: "irreversible", status: "awaiting_approval",
  createdAt: caseRecord.createdAt, updatedAt: caseRecord.updatedAt,
  evidence: [{ kind: "document", documentId: "document-1" }],
};
const approval: Approval = {
  caseId: action.caseId, actionId: action.actionId, actionRevision: action.actionRevision,
  id: "approval-1", status: "approved", requestedFromUserId: caseRecord.ownerId, decidedByUserId: caseRecord.ownerId,
  requestedAt: "2026-12-10T17:40:00Z", decidedAt: "2026-12-10T17:55:00Z", expiresAt: "2026-12-10T18:05:00Z",
};
const context = { caseRecord, agent, action, tool, now };

test("an irreversible action requires explicit, current approval for the same revision", () => {
  assert.equal(canStartExternalAction(context), false);
  assert.equal(canStartExternalAction({ ...context, approval }), true);
  for (const change of [
    { status: "pending" }, { status: "rejected" }, { caseId: "other" },
    { actionId: "other" }, { actionRevision: 2 }, { requestedFromUserId: "other" },
    { decidedByUserId: "other" }, { expiresAt: now.toISOString() },
    { decidedAt: "invalid" }, { decidedAt: "2026-12-10T18:01:00Z" },
  ] as const) {
    assert.equal(canStartExternalAction({ ...context, approval: { ...approval, ...change } }), false);
  }
});

test("approval cannot override a missing tool permission or a mismatched action effect", () => {
  assert.equal(canStartExternalAction({ ...context, approval, agent: { ...agent, allowedToolIds: [] } }), false);
  assert.equal(canStartExternalAction({ ...context, approval, action: { ...action, effect: "reversible" } }), false);
});

test("an action already in progress cannot be started again", () => {
  assert.equal(canStartExternalAction({
    ...context, approval, action: { ...action, status: "executing", startedAt: now.toISOString() },
  }), false);
});

test("a reversible action explicitly requiring authorization is protected", () => {
  const reversible = {
    ...context,
    tool: { ...tool, effect: "reversible" },
    action: { ...action, effect: "reversible", status: "pending", requiresApproval: true },
  } as const;
  assert.equal(canStartExternalAction(reversible), false);
  assert.equal(canStartExternalAction({ ...reversible, approval }), true);
});
