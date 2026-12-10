import type { Agent } from "../../features/agents/contracts";
import type { Case } from "../../features/cases/case";
import type { Approval, ExternalAction } from "../../types/actions";
import type { ToolDefinition } from "../execution/contracts";

interface AuthorizationContext {
  readonly caseRecord: Case;
  readonly agent: Agent;
  readonly action: ExternalAction;
  readonly tool: ToolDefinition;
  readonly approval?: Approval;
  readonly now: Date;
}

export function canStartExternalAction({ caseRecord, agent, action, tool, approval, now }: AuthorizationContext): boolean {
  if (action.status !== "pending" && action.status !== "awaiting_approval") return false;
  if (action.caseId !== caseRecord.id || action.agentId !== agent.id) return false;
  if (action.toolId !== tool.id || !agent.allowedToolIds.includes(tool.id)) return false;
  if (action.effect !== tool.effect) return false;

  if (!action.requiresApproval && tool.effect !== "irreversible" && action.status !== "awaiting_approval") return true;
  if (approval?.status !== "approved") return false;
  if (approval.caseId !== action.caseId || approval.actionId !== action.actionId) return false;
  if (approval.actionRevision !== action.actionRevision) return false;
  if (approval.requestedFromUserId !== caseRecord.ownerId || approval.decidedByUserId !== caseRecord.ownerId) return false;

  const requestedAt = Date.parse(approval.requestedAt);
  const decidedAt = Date.parse(approval.decidedAt);
  const expiresAt = Date.parse(approval.expiresAt);
  const checkedAt = now.getTime();

  return requestedAt <= decidedAt && decidedAt <= checkedAt && checkedAt < expiresAt;
}
