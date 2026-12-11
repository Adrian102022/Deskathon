package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultOpenRouterBaseURL = "https://openrouter.ai/api/v1"
	defaultCallTimeout       = 25 * time.Second
	defaultMaxOutputTokens   = 800
	maxResponseBodyBytes     = 2 << 20 // 2 MiB safety cap
)

// OpenRouterConfig configures the OpenRouter Chat Completions provider.
// MaxRetries == 0 means strictly 0 retries (a single HTTP attempt, no hidden retries).
type OpenRouterConfig struct {
	APIKey          string
	Model           string
	BaseURL         string
	MaxOutputTokens int
	CallTimeout     time.Duration
	MaxRetries      int
	RetryBaseDelay  time.Duration
	ReasoningEffort string
	HTTPReferer     string
	AppTitle        string
	HTTPClient      *http.Client
	Logger          *slog.Logger
}

// OpenRouterProvider implements Provider using OpenRouter's OpenAI-compatible Chat Completions API.
type OpenRouterProvider struct {
	apiKey          string
	defaultModel    string
	endpoint        string
	maxOutputTokens int
	callTimeout     time.Duration
	maxRetries      int
	retryBaseDelay  time.Duration
	reasoning       *ReasoningConfig
	httpReferer     string
	appTitle        string
	client          *http.Client
	logger          *slog.Logger
}

// NewOpenRouterProvider validates settings and constructs an OpenRouterProvider.
// APIKey is stored internally and never written to logs or error messages.
func NewOpenRouterProvider(cfg OpenRouterConfig) (*OpenRouterProvider, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, errors.New("llm: OPENROUTER_API_KEY es obligatoria")
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, errors.New("llm: OPENROUTER_MODEL es obligatoria")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultOpenRouterBaseURL
	}
	maxTokens := cfg.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxOutputTokens
	}
	callTimeout := cfg.CallTimeout
	if callTimeout <= 0 {
		callTimeout = defaultCallTimeout
	}
	maxRetries := cfg.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	retryBase := cfg.RetryBaseDelay
	if retryBase <= 0 {
		retryBase = 400 * time.Millisecond
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: callTimeout + 5*time.Second}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &OpenRouterProvider{
		apiKey:          apiKey,
		defaultModel:    model,
		endpoint:        baseURL + "/chat/completions",
		maxOutputTokens: maxTokens,
		callTimeout:     callTimeout,
		maxRetries:      maxRetries,
		retryBaseDelay:  retryBase,
		reasoning:       buildReasoningConfig(cfg.ReasoningEffort),
		httpReferer:     strings.TrimSpace(cfg.HTTPReferer),
		appTitle:        strings.TrimSpace(cfg.AppTitle),
		client:          client,
		logger:          logger,
	}, nil
}

func buildReasoningConfig(effort string) *ReasoningConfig {
	norm := strings.ToLower(strings.TrimSpace(effort))
	switch norm {
	case "":
		return nil
	case "none":
		disabled := false
		return &ReasoningConfig{
			Enabled: &disabled,
			Exclude: true,
		}
	default:
		return &ReasoningConfig{
			Effort:  norm,
			Exclude: true,
		}
	}
}

// ID returns the provider identifier.
func (p *OpenRouterProvider) ID() string {
	return "openrouter"
}

type orChatRequest struct {
	Model          string           `json:"model"`
	Messages       []orMessage      `json:"messages"`
	Tools          []orToolDef      `json:"tools,omitempty"`
	ToolChoice     string           `json:"tool_choice,omitempty"`
	MaxTokens      int              `json:"max_tokens,omitempty"`
	Temperature    *float64         `json:"temperature,omitempty"`
	ResponseFormat *ResponseFormat  `json:"response_format,omitempty"`
	Reasoning      *ReasoningConfig `json:"reasoning,omitempty"`
}

type orMessage struct {
	Role       string       `json:"role"`
	Content    any          `json:"content"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	Name       string       `json:"name,omitempty"`
	ToolCalls  []orToolCall `json:"tool_calls,omitempty"`
}

type orToolDef struct {
	Type     string        `json:"type"`
	Function orFunctionDef `json:"function"`
}

type orFunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type orToolCall struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Function orFunctionCall `json:"function"`
}

type orFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type orChatResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			ToolCalls []orToolCall    `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int      `json:"prompt_tokens"`
		CompletionTokens int      `json:"completion_tokens"`
		TotalTokens      int      `json:"total_tokens"`
		Cost             *float64 `json:"cost"`
		TotalCost        *float64 `json:"total_cost"`
	} `json:"usage"`
	Error *orErrorBody `json:"error"`
}

type orErrorEnvelope struct {
	Error *orErrorBody `json:"error"`
}

type orErrorBody struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
}

// Complete sends a Chat Completions request to OpenRouter with per-call timeout,
// context cancellation, structured usage tracking, and limited transient retries.
func (p *OpenRouterProvider) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	if ctx.Err() != nil {
		return CompletionResponse{}, ctx.Err()
	}

	payload, err := p.buildPayload(req)
	if err != nil {
		return CompletionResponse{}, err
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("openrouter: error serializando solicitud: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt <= p.maxRetries; attempt++ {
		if ctx.Err() != nil {
			return CompletionResponse{}, ctx.Err()
		}

		resp, retryAfter, err := p.doOnce(ctx, bodyBytes)
		if err == nil {
			p.logUsage(resp)
			return resp, nil
		}
		lastErr = err

		if errors.Is(err, context.Canceled) {
			return CompletionResponse{}, err
		}
		var provErr *ProviderError
		retryable := false
		if errors.As(err, &provErr) {
			retryable = provErr.Retryable
		} else if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			// Per-call timeout while parent context is still alive: retryable once/bounded.
			retryable = true
		} else if ctx.Err() == nil {
			// Transient transport error.
			retryable = true
		}

		if !retryable || attempt == p.maxRetries {
			return CompletionResponse{}, lastErr
		}

		delay := p.retryBaseDelay * time.Duration(1<<attempt)
		if retryAfter > delay && retryAfter <= 10*time.Second {
			delay = retryAfter
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return CompletionResponse{}, ctx.Err()
		case <-timer.C:
		}
	}

	return CompletionResponse{}, lastErr
}

func (p *OpenRouterProvider) buildPayload(req CompletionRequest) (orChatRequest, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.defaultModel
	}

	maxTokens := req.MaxTokens
	if maxTokens <= 0 || maxTokens > p.maxOutputTokens {
		maxTokens = p.maxOutputTokens
	}

	msgs := make([]orMessage, 0, len(req.Messages)+1)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		msgs = append(msgs, orMessage{
			Role:    "system",
			Content: req.SystemPrompt,
		})
	}
	for _, m := range req.Messages {
		om := orMessage{
			Role:       m.Role,
			ToolCallID: m.ToolCallID,
			Name:       m.ToolName,
		}
		if len(m.ToolCalls) > 0 {
			om.ToolCalls = make([]orToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				args := tc.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				om.ToolCalls = append(om.ToolCalls, orToolCall{
					ID:   tc.ID,
					Type: "function",
					Function: orFunctionCall{
						Name:      tc.Name,
						Arguments: args,
					},
				})
			}
			if m.Content == "" {
				om.Content = nil
			} else {
				om.Content = m.Content
			}
		} else {
			om.Content = m.Content
		}
		msgs = append(msgs, om)
	}
	if len(msgs) == 0 {
		return orChatRequest{}, errors.New("openrouter: se requiere al menos un mensaje")
	}

	var tools []orToolDef
	toolChoice := ""
	if len(req.Tools) > 0 {
		tools = make([]orToolDef, 0, len(req.Tools))
		for _, t := range req.Tools {
			schema := t.JSONSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, orToolDef{
				Type: "function",
				Function: orFunctionDef{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  schema,
				},
			})
		}
		toolChoice = "auto"
	}

	reasoning := req.Reasoning
	if reasoning == nil {
		reasoning = p.reasoning
	}

	return orChatRequest{
		Model:          model,
		Messages:       msgs,
		Tools:          tools,
		ToolChoice:     toolChoice,
		MaxTokens:      maxTokens,
		Temperature:    req.Temperature,
		ResponseFormat: req.ResponseFormat,
		Reasoning:      reasoning,
	}, nil
}

func (p *OpenRouterProvider) doOnce(parentCtx context.Context, bodyBytes []byte) (CompletionResponse, time.Duration, error) {
	callCtx, cancel := context.WithTimeout(parentCtx, p.callTimeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, p.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return CompletionResponse{}, 0, fmt.Errorf("openrouter: error creando petición HTTP: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if p.httpReferer != "" {
		httpReq.Header.Set("HTTP-Referer", p.httpReferer)
	}
	if p.appTitle != "" {
		httpReq.Header.Set("X-Title", p.appTitle)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if errors.Is(parentCtx.Err(), context.Canceled) {
			return CompletionResponse{}, 0, parentCtx.Err()
		}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return CompletionResponse{}, 0, callCtx.Err()
		}
		return CompletionResponse{}, 0, fmt.Errorf("openrouter: fallo de conexión: %w", err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return CompletionResponse{}, 0, fmt.Errorf("openrouter: error leyendo respuesta: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		return CompletionResponse{}, retryAfter, parseHTTPError(resp.StatusCode, rawBody)
	}

	var parsed orChatResponse
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return CompletionResponse{}, 0, &ProviderError{
			Provider:   "openrouter",
			StatusCode: resp.StatusCode,
			Code:       "invalid_json",
			Message:    "respuesta JSON inválida del proveedor",
			Retryable:  false,
		}
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return CompletionResponse{}, 0, &ProviderError{
			Provider:   "openrouter",
			StatusCode: resp.StatusCode,
			Code:       formatErrorCode(parsed.Error.Code),
			Message:    sanitizeProviderMessage(parsed.Error.Message),
			Retryable:  false,
		}
	}
	if len(parsed.Choices) == 0 {
		return CompletionResponse{}, 0, &ProviderError{
			Provider:   "openrouter",
			StatusCode: resp.StatusCode,
			Code:       "empty_choices",
			Message:    "el proveedor no devolvió opciones de respuesta",
			Retryable:  true,
		}
	}

	choice := parsed.Choices[0]
	content := extractContentString(choice.Message.Content)
	toolCalls := make([]ToolCall, 0, len(choice.Message.ToolCalls))
	for i, tc := range choice.Message.ToolCalls {
		callID := strings.TrimSpace(tc.ID)
		if callID == "" {
			callID = fmt.Sprintf("call_%d", i+1)
		}
		args := strings.TrimSpace(tc.Function.Arguments)
		if args == "" {
			args = "{}"
		}
		toolCalls = append(toolCalls, ToolCall{
			ID:        callID,
			Name:      strings.TrimSpace(tc.Function.Name),
			Arguments: args,
		})
	}

	var usage Usage
	if parsed.Usage != nil {
		usage.PromptTokens = parsed.Usage.PromptTokens
		usage.CompletionTokens = parsed.Usage.CompletionTokens
		usage.TotalTokens = parsed.Usage.TotalTokens
		if usage.TotalTokens == 0 && (usage.PromptTokens > 0 || usage.CompletionTokens > 0) {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		}
		if parsed.Usage.Cost != nil {
			c := *parsed.Usage.Cost
			usage.CostUSD = &c
		} else if parsed.Usage.TotalCost != nil {
			c := *parsed.Usage.TotalCost
			usage.CostUSD = &c
		}
	}

	return CompletionResponse{
		Content:           content,
		ToolCalls:         toolCalls,
		FinishReason:      choice.FinishReason,
		ProviderRequestID: parsed.ID,
		Model:             parsed.Model,
		Usage:             usage,
	}, 0, nil
}

func (p *OpenRouterProvider) logUsage(resp CompletionResponse) {
	attrs := []any{
		slog.String("provider", "openrouter"),
		slog.String("model", resp.Model),
		slog.String("request_id", resp.ProviderRequestID),
		slog.String("finish_reason", resp.FinishReason),
		slog.Int("prompt_tokens", resp.Usage.PromptTokens),
		slog.Int("completion_tokens", resp.Usage.CompletionTokens),
		slog.Int("total_tokens", resp.Usage.TotalTokens),
		slog.Int("tool_calls", len(resp.ToolCalls)),
	}
	if resp.Usage.CostUSD != nil {
		attrs = append(attrs, slog.Float64("cost_usd", *resp.Usage.CostUSD))
	}
	p.logger.Info("llm_completion_usage", attrs...)
}

func parseHTTPError(statusCode int, body []byte) *ProviderError {
	var env orErrorEnvelope
	msg := http.StatusText(statusCode)
	code := strconv.Itoa(statusCode)
	if json.Unmarshal(body, &env) == nil && env.Error != nil {
		if strings.TrimSpace(env.Error.Message) != "" {
			msg = sanitizeProviderMessage(env.Error.Message)
		}
		if formatted := formatErrorCode(env.Error.Code); formatted != "" {
			code = formatted
		}
	}
	retryable := statusCode == http.StatusTooManyRequests ||
		statusCode == http.StatusRequestTimeout ||
		statusCode >= 500
	return &ProviderError{
		Provider:   "openrouter",
		StatusCode: statusCode,
		Code:       code,
		Message:    msg,
		Retryable:  retryable,
	}
}

func formatErrorCode(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case int:
		return strconv.Itoa(v)
	default:
		return ""
	}
}

func sanitizeProviderMessage(msg string) string {
	trimmed := strings.TrimSpace(msg)
	if len(trimmed) > 300 {
		trimmed = trimmed[:300]
	}
	return trimmed
}

func extractContentString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	// OpenAI/OpenRouter multimodal content parts array fallback.
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, part := range parts {
			if part.Text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(part.Text)
			}
		}
		return b.String()
	}
	return ""
}

func parseRetryAfter(val string) time.Duration {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}
