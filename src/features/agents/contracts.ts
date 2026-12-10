export const AGENT_ROLES = [
  "planner",
  "researcher",
  "document_analyst",
  "executor",
  "auditor",
  "follow_up",
] as const;

export type AgentRole = (typeof AGENT_ROLES)[number];

export interface Agent {
  readonly id: string;
  readonly role: AgentRole;
  readonly name: string;
  readonly allowedToolIds: readonly string[];
}

export interface AgentTask {
  readonly id: string;
  readonly caseId: string;
  readonly agentId: string;
  readonly objective: string;
  readonly status: "pending" | "running" | "blocked" | "completed" | "failed";
  readonly createdAt: string;
  readonly updatedAt: string;
}
