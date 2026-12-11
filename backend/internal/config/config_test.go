package config

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func envMap(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestLoadValidDefaultsAndOverrides(t *testing.T) {
	cfg, err := LoadFromLookup(envMap(map[string]string{
		"DATABASE_URL": "postgres://user:pass@127.0.0.1:55322/postgres?sslmode=disable",
		"SUPABASE_URL": "http://127.0.0.1:55321/",
	}))
	if err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}
	if cfg.Port != 8080 {
		t.Fatalf("expected default port 8080, got %d", cfg.Port)
	}
	if cfg.Mode != ModeAPI {
		t.Fatalf("expected default mode api, got %q", cfg.Mode)
	}
	if cfg.DBPoolMode != PoolModeTransaction {
		t.Fatalf("expected transaction pool mode, got %q", cfg.DBPoolMode)
	}
	if cfg.SupabaseJWTIssuer != "http://127.0.0.1:55321/auth/v1" {
		t.Fatalf("unexpected issuer: %q", cfg.SupabaseJWTIssuer)
	}
	if cfg.SupabaseJWKSURL != "http://127.0.0.1:55321/auth/v1/.well-known/jwks.json" {
		t.Fatalf("unexpected JWKS URL: %q", cfg.SupabaseJWKSURL)
	}
	if cfg.LLMProvider != LLMProviderStub {
		t.Fatalf("expected default LLM provider stub, got %q", cfg.LLMProvider)
	}
	if cfg.OpenRouterBaseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("unexpected OpenRouter base URL: %q", cfg.OpenRouterBaseURL)
	}
	if cfg.OpenRouterMaxOutputToken != 800 {
		t.Fatalf("expected default OPENROUTER_MAX_OUTPUT_TOKENS 800, got %d", cfg.OpenRouterMaxOutputToken)
	}
	if cfg.OpenRouterMaxRetries != 0 {
		t.Fatalf("expected default OPENROUTER_MAX_RETRIES 0, got %d", cfg.OpenRouterMaxRetries)
	}
	if cfg.OpenRouterReasoning != "low" {
		t.Fatalf("expected default OPENROUTER_REASONING_EFFORT low, got %q", cfg.OpenRouterReasoning)
	}
	if cfg.AgentMaxSteps != 5 || cfg.AgentMaxModelCalls != 5 {
		t.Fatalf("expected default steps/calls 5/5, got %d/%d", cfg.AgentMaxSteps, cfg.AgentMaxModelCalls)
	}
	if cfg.AgentMaxInputChars != 30000 {
		t.Fatalf("expected default AGENT_MAX_INPUT_CHARS 30000, got %d", cfg.AgentMaxInputChars)
	}
	if cfg.OpenRouterModel != "" {
		t.Fatalf("expected no hardcoded default model, got %q", cfg.OpenRouterModel)
	}
}

func TestLoadValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "missing database url",
			env:  map[string]string{"SUPABASE_URL": "http://127.0.0.1:55321"},
		},
		{
			name: "missing supabase url",
			env:  map[string]string{"DATABASE_URL": "postgres://u:p@localhost:5432/db"},
		},
		{
			name: "invalid port",
			env: map[string]string{
				"PORT":         "99999",
				"DATABASE_URL": "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL": "http://127.0.0.1:55321",
			},
		},
		{
			name: "invalid engine mode",
			env: map[string]string{
				"ENGINE_MODE":  "unknown",
				"DATABASE_URL": "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL": "http://127.0.0.1:55321",
			},
		},
		{
			name: "active session check requires publishable key",
			env: map[string]string{
				"DATABASE_URL":               "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":               "http://127.0.0.1:55321",
				"AUTH_VERIFY_ACTIVE_SESSION": "true",
			},
		},
		{
			name: "openrouter requires api key",
			env: map[string]string{
				"DATABASE_URL":     "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":     "http://127.0.0.1:55321",
				"LLM_PROVIDER":     "openrouter",
				"OPENROUTER_MODEL": "openai/gpt-4o-mini",
			},
		},
		{
			name: "openrouter requires explicit model",
			env: map[string]string{
				"DATABASE_URL":       "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":       "http://127.0.0.1:55321",
				"LLM_PROVIDER":       "openrouter",
				"OPENROUTER_API_KEY": "sk-or-test-key",
			},
		},
		{
			name: "invalid llm provider",
			env: map[string]string{
				"DATABASE_URL": "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL": "http://127.0.0.1:55321",
				"LLM_PROVIDER": "unknown-llm",
			},
		},
		{
			name: "invalid openrouter base url",
			env: map[string]string{
				"DATABASE_URL":        "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":        "http://127.0.0.1:55321",
				"OPENROUTER_BASE_URL": "ftp://invalid.local",
			},
		},
		{
			name: "negative openrouter max retries",
			env: map[string]string{
				"DATABASE_URL":           "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":           "http://127.0.0.1:55321",
				"OPENROUTER_MAX_RETRIES": "-1",
			},
		},
		{
			name: "invalid reasoning effort",
			env: map[string]string{
				"DATABASE_URL":                "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":                "http://127.0.0.1:55321",
				"OPENROUTER_REASONING_EFFORT": "turbo",
			},
		},
		{
			name: "invalid agent max input chars",
			env: map[string]string{
				"DATABASE_URL":          "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":          "http://127.0.0.1:55321",
				"AGENT_MAX_INPUT_CHARS": "0",
			},
		},
		{
			name: "tavily provider requires api key",
			env: map[string]string{
				"DATABASE_URL":    "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":    "http://127.0.0.1:55321",
				"SEARCH_PROVIDER": "tavily",
			},
		},
		{
			name: "browser worker url requires internal token",
			env: map[string]string{
				"DATABASE_URL":       "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":       "http://127.0.0.1:55321",
				"BROWSER_WORKER_URL": "http://browser-worker:8090",
			},
		},
		{
			name: "browser session ttl cannot exceed 90s",
			env: map[string]string{
				"DATABASE_URL":        "postgres://u:p@localhost:5432/db",
				"SUPABASE_URL":        "http://127.0.0.1:55321",
				"BROWSER_SESSION_TTL": "120s",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadFromLookup(envMap(tc.env)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestConfigLogValueRedactsSecrets(t *testing.T) {
	cfg, err := LoadFromLookup(envMap(map[string]string{
		"DATABASE_URL":              "postgres://admin:super-secret-db-pass@db.example.internal:5432/postgres",
		"SUPABASE_URL":              "https://proj.supabase.co",
		"SUPABASE_PUBLISHABLE_KEY":  "sb_publishable_secret_value",
		"SUPABASE_SERVICE_ROLE_KEY": "sb_service_role_secret_value",
		"SUPABASE_JWT_SECRET":       "jwt-hmac-secret-value",
		"LLM_PROVIDER":              "openrouter",
		"OPENROUTER_API_KEY":        "sk-or-v1-super-secret-openrouter-key",
		"OPENROUTER_MODEL":          "google/gemini-2.5-flash-lite",
		"SEARCH_PROVIDER":           "tavily",
		"TAVILY_API_KEY":            "tvly-super-secret-tavily-key",
		"BROWSER_WORKER_URL":        "http://browser-worker:8090",
		"BROWSER_INTERNAL_TOKEN":    "bw-super-secret-internal-token-1234",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info("config_dump", slog.Any("cfg", cfg))
	out := buf.String()

	for _, secret := range []string{
		"super-secret-db-pass",
		"sb_publishable_secret_value",
		"sb_service_role_secret_value",
		"jwt-hmac-secret-value",
		"sk-or-v1-super-secret-openrouter-key",
		"tvly-super-secret-tavily-key",
		"bw-super-secret-internal-token-1234",
	} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked into structured logs: %s", secret, out)
		}
	}
}
