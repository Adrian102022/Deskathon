package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenRouterProviderToolCallingAndUsage(t *testing.T) {
	var capturedAuth string
	var capturedBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		capturedAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
			t.Errorf("failed decoding request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "gen-test-123",
			"model": "google/gemini-2.5-flash-lite",
			"choices": [{
				"finish_reason": "tool_calls",
				"message": {
					"role": "assistant",
					"content": null,
					"tool_calls": [{
						"id": "call_abc",
						"type": "function",
						"function": {
							"name": "list_case_documents",
							"arguments": "{}"
						}
					}]
				}
			}],
			"usage": {
				"prompt_tokens": 120,
				"completion_tokens": 25,
				"total_tokens": 145,
				"cost": 0.00018
			}
		}`))
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	apiKey := "sk-or-v1-secret-must-never-appear-in-logs"

	prov, err := NewOpenRouterProvider(OpenRouterConfig{
		APIKey:          apiKey,
		Model:           "google/gemini-2.5-flash-lite",
		BaseURL:         srv.URL,
		MaxOutputTokens: 1200,
		CallTimeout:     5 * time.Second,
		AppTitle:        "ExpedIA-Test",
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("NewOpenRouterProvider failed: %v", err)
	}

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		SystemPrompt: "Eres ExpedIA.",
		Messages:     []Message{{Role: "user", Content: "Necesito una beca de posgrado."}},
		Tools: []ToolSpec{{
			Name:        "list_case_documents",
			Description: "Lista documentos del expediente.",
			JSONSchema:  map[string]any{"type": "object", "properties": map[string]any{}},
		}},
		MaxTokens: 2000, // Should be capped by provider MaxOutputTokens (1200).
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}

	if capturedAuth != "Bearer "+apiKey {
		t.Fatalf("expected Bearer auth header, got %q", capturedAuth)
	}
	if maxTok, _ := capturedBody["max_tokens"].(float64); int(maxTok) != 1200 {
		t.Fatalf("expected max_tokens capped at 1200, got %v", capturedBody["max_tokens"])
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "list_case_documents" || resp.ToolCalls[0].ID != "call_abc" {
		t.Fatalf("unexpected tool calls: %+v", resp.ToolCalls)
	}
	if resp.Usage.PromptTokens != 120 || resp.Usage.CompletionTokens != 25 || resp.Usage.TotalTokens != 145 {
		t.Fatalf("unexpected token usage: %+v", resp.Usage)
	}
	if resp.Usage.CostUSD == nil || *resp.Usage.CostUSD <= 0 {
		t.Fatalf("expected provider cost_usd, got %v", resp.Usage.CostUSD)
	}
	if strings.Contains(logBuf.String(), apiKey) {
		t.Fatalf("API key leaked into logs: %s", logBuf.String())
	}
}

func TestOpenRouterProviderRetriesTransientErrorsOnly(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"message":"rate limit"}}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"id": "gen-retry-ok",
			"model": "test/model",
			"choices": [{"finish_reason":"stop","message":{"role":"assistant","content":"Listo."}}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14}
		}`))
	}))
	defer srv.Close()

	prov, err := NewOpenRouterProvider(OpenRouterConfig{
		APIKey:         "sk-or-test",
		Model:          "test/model",
		BaseURL:        srv.URL,
		MaxRetries:     2,
		RetryBaseDelay: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hola"}},
	})
	if err != nil {
		t.Fatalf("expected retry success, got %v", err)
	}
	if resp.Content != "Listo." || attempts.Load() != 3 {
		t.Fatalf("unexpected response/attempts: content=%q attempts=%d", resp.Content, attempts.Load())
	}

	// Non-retryable 401 must fail immediately on first attempt without leaking key.
	attempts.Store(0)
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"invalid api key"}}`))
	}))
	defer srv401.Close()

	prov401, _ := NewOpenRouterProvider(OpenRouterConfig{
		APIKey:         "sk-or-very-secret",
		Model:          "test/model",
		BaseURL:        srv401.URL,
		MaxRetries:     2,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	_, err = prov401.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hola"}},
	})
	if err == nil {
		t.Fatal("expected 401 error")
	}
	if attempts.Load() != 1 {
		t.Fatalf("401 must not be retried; got %d attempts", attempts.Load())
	}
	if strings.Contains(err.Error(), "sk-or-very-secret") {
		t.Fatalf("API key leaked into error: %v", err)
	}
	var provErr *ProviderError
	if !errors.As(err, &provErr) || provErr.StatusCode != http.StatusUnauthorized || provErr.Retryable {
		t.Fatalf("expected non-retryable 401 ProviderError, got %#v", err)
	}
}

func TestOpenRouterProviderTimeoutAndCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	prov, err := NewOpenRouterProvider(OpenRouterConfig{
		APIKey:         "sk-or-test",
		Model:          "test/model",
		BaseURL:        srv.URL,
		CallTimeout:    60 * time.Millisecond,
		MaxRetries:     0,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Per-call timeout.
	_, err = prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hola"}},
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}

	// 2. Explicit context cancellation.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err = prov.Complete(ctx, CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hola"}},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestOpenRouterProviderZeroRetriesMeansSingleHTTPAttempt(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":429,"message":"rate limit"}}`))
	}))
	defer srv.Close()

	prov, err := NewOpenRouterProvider(OpenRouterConfig{
		APIKey:         "sk-or-zero-retry-secret",
		Model:          "qwen/qwen4-35b-a3b",
		BaseURL:        srv.URL,
		MaxRetries:     0, // Strictly 0 retries -> exactly 1 HTTP attempt.
		RetryBaseDelay: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hola"}},
	})
	if err == nil {
		t.Fatal("expected HTTP 429 error")
	}
	if attempts.Load() != 1 {
		t.Fatalf("expected strictly 1 HTTP attempt when MaxRetries=0, got %d", attempts.Load())
	}
	if strings.Contains(err.Error(), "sk-or-zero-retry-secret") {
		t.Fatalf("API key leaked into error: %v", err)
	}
}

func TestOpenRouterProviderModelAndReasoningConfig(t *testing.T) {
	tests := []struct {
		name            string
		reasoningEffort string
		wantPresent     bool
		wantEffort      string
		wantEnabledPtr  *bool
		wantExclude     bool
	}{
		{
			name:            "low reasoning effort",
			reasoningEffort: "low",
			wantPresent:     true,
			wantEffort:      "low",
			wantExclude:     true,
		},
		{
			name:            "disabled reasoning (none)",
			reasoningEffort: "none",
			wantPresent:     true,
			wantEnabledPtr:  func() *bool { b := false; return &b }(),
			wantExclude:     true,
		},
		{
			name:            "omitted when empty",
			reasoningEffort: "",
			wantPresent:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var captured map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&captured)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{
					"id": "gen-qwen-1",
					"model": "qwen/qwen4-35b-a3b",
					"choices": [{"finish_reason":"stop","message":{"role":"assistant","content":"OK"}}],
					"usage": {"prompt_tokens": 20, "completion_tokens": 5, "total_tokens": 25}
				}`))
			}))
			defer srv.Close()

			prov, err := NewOpenRouterProvider(OpenRouterConfig{
				APIKey:          "sk-or-test",
				Model:           "qwen/qwen4-35b-a3b",
				BaseURL:         srv.URL,
				MaxOutputTokens: 800,
				MaxRetries:      0,
				ReasoningEffort: tc.reasoningEffort,
			})
			if err != nil {
				t.Fatal(err)
			}

			resp, err := prov.Complete(context.Background(), CompletionRequest{
				Messages: []Message{{Role: "user", Content: "Prueba"}},
			})
			if err != nil {
				t.Fatalf("Complete failed: %v", err)
			}
			if captured["model"] != "qwen/qwen4-35b-a3b" || resp.Model != "qwen/qwen4-35b-a3b" {
				t.Fatalf("expected configured model qwen/qwen4-35b-a3b, req=%v resp=%q", captured["model"], resp.Model)
			}

			rawReasoning, present := captured["reasoning"]
			if present != tc.wantPresent {
				t.Fatalf("reasoning present=%v, want %v (payload=%v)", present, tc.wantPresent, captured)
			}
			if !tc.wantPresent {
				return
			}
			rm, ok := rawReasoning.(map[string]any)
			if !ok {
				t.Fatalf("expected reasoning object, got %T", rawReasoning)
			}
			if tc.wantEffort != "" && rm["effort"] != tc.wantEffort {
				t.Fatalf("expected reasoning.effort=%q, got %v", tc.wantEffort, rm["effort"])
			}
			if tc.wantEnabledPtr != nil {
				if en, ok := rm["enabled"].(bool); !ok || en != *tc.wantEnabledPtr {
					t.Fatalf("expected reasoning.enabled=%v, got %v", *tc.wantEnabledPtr, rm["enabled"])
				}
			}
			if ex, ok := rm["exclude"].(bool); !ok || ex != tc.wantExclude {
				t.Fatalf("expected reasoning.exclude=%v, got %v", tc.wantExclude, rm["exclude"])
			}
		})
	}
}
