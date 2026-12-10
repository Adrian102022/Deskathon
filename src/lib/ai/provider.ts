export interface TextGenerationRequest {
  readonly instructions: string;
  readonly input: string;
  readonly signal?: AbortSignal;
}

export interface TextGenerationResult {
  readonly text: string;
  readonly model: string;
  readonly providerRequestId?: string;
}

export interface AiProvider {
  readonly id: string;
  generateText(request: TextGenerationRequest): Promise<TextGenerationResult>;
}
