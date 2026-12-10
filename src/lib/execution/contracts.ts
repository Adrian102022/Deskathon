import type { ActionEffect, ExternalAction } from "../../types/actions";
import type { Evidence } from "../../types/evidence";

export interface ToolDefinition {
  readonly id: string;
  readonly transport: "api" | "web" | "mcp";
  readonly effect: ActionEffect;
}

export type ToolResult = { readonly evidence: Evidence } & (
  | { readonly status: "confirmed"; readonly confirmedAt: string }
  | { readonly status: "failed" | "uncertain"; readonly detail: string }
);

export interface ToolAdapter<Input> {
  readonly definition: ToolDefinition;
  validateInput(input: unknown): Input;
  execute(context: {
    readonly action: Extract<ExternalAction, { status: "executing" }>;
    readonly input: Input;
    readonly idempotencyKey: string;
    readonly signal?: AbortSignal;
  }): Promise<ToolResult>;
}
