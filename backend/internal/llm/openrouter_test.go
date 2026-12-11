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
		MaxRetries:     -1,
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
