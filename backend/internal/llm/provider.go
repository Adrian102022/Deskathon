package llm

import (
	"context"
	"fmt"
)

// ToolSpec describes a tool callable by an LLM via OpenAI-compatible function calling.
type ToolSpec struct {
	Name        string
	Description string
	JSONSchema  map[string]any
}

// ResponseFormat optionally requests structured JSON output from the provider.
type ResponseFormat struct {
	Type       string         `json:"type"`
	JSONSchema map[string]any `json:"json_schema,omitempty"`
}

// ReasoningConfig maps directly to OpenRouter's unified "reasoning" request object.
// See https://openrouter.ai/docs/use-cases/reasoning-tokens
type ReasoningConfig struct {
	Effort  string `json:"effort,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
	Exclude bool   `json:"exclude,omitempty"`
}

// Message represents a single turn in an internal agent conversation.
type Message struct {
	Role       string
	Content    string
	ToolCallID string
	ToolName   string
	ToolCalls  []ToolCall
}

// CompletionRequest is the provider-agnostic request contract.
type CompletionRequest struct {
	Model          string
	SystemPrompt   string
	Messages       []Message
	Tools          []ToolSpec
	MaxTokens      int
	Temperature    *float64
	ResponseFormat *ResponseFormat
	Reasoning      *ReasoningConfig
}

// ToolCall represents a structured tool invocation proposed by a model.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Usage captures token accounting and provider-reported cost when available.
type Usage struct {
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	TotalTokens      int      `json:"total_tokens"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
}

// CompletionResponse is the normalized output from any LLM provider.
type CompletionResponse struct {
	Content           string
	ToolCalls         []ToolCall
	FinishReason      string
	ProviderRequestID string
	Model             string
	Usage             Usage
}

// ProviderError represents a structured HTTP or protocol error returned by an LLM provider.
type ProviderError struct {
	Provider   string
	StatusCode int
	Code       string
	Message    string
	Retryable  bool
}

// Error implements error without exposing API keys or sensitive headers.
func (e *ProviderError) Error() string {
	if e.StatusCode > 0 {
		return fmt.Sprintf("%s: error HTTP %d (%s): %s", e.Provider, e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Provider, e.Message)
}

// Provider abstracts LLM backends (deterministic stub and OpenRouter).
type Provider interface {
	ID() string
	Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
}
