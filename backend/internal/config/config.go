package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Mode selects which subsystems run in the process.
type Mode string

const (
	ModeAPI    Mode = "api"
	ModeWorker Mode = "worker"
	ModeAll    Mode = "all"
)

// PoolMode configures pgx compatibility with Supabase Supavisor.
type PoolMode string

const (
	PoolModeTransaction PoolMode = "transaction"
	PoolModeSession     PoolMode = "session"
)

// LLMProviderMode selects the reasoning backend ("stub" or "openrouter").
type LLMProviderMode string

const (
	LLMProviderStub       LLMProviderMode = "stub"
	LLMProviderOpenRouter LLMProviderMode = "openrouter"
)

// Config holds runtime settings loaded strictly from environment variables.
type Config struct {
	Port                    int
	Mode                    Mode
	LogLevel                slog.Level
	ShutdownTimeout         time.Duration
	ReadHeaderTimeout       time.Duration
	ReadTimeout             time.Duration
	WriteTimeout            time.Duration
	IdleTimeout             time.Duration
	DatabaseURL             string
	DBPoolMode              PoolMode
	DBMaxConns              int32
	DBMinConns              int32
	SupabaseURL             string
	SupabasePublishableKey  string
	SupabaseServiceRoleKey  string
	SupabaseJWTIssuer       string
	SupabaseJWKSURL         string
	SupabaseJWTSecret       string
	VerifyActiveSession     bool
	JWKSRefreshInterval     time.Duration
	WorkerConcurrency       int
	WorkerPollInterval      time.Duration
	WorkerLeaseDuration     time.Duration
	WorkerHeartbeatInterval time.Duration
	WorkerSweepInterval     time.Duration
	WorkerMaxAttempts       int
	StubStageDelay          time.Duration
	SSEPollInterval         time.Duration
	SSEHeartbeatInterval    time.Duration

	// Phase 3A: OpenRouter & autonomous agent budget controls (server-only, never NEXT_PUBLIC).
	LLMProvider              LLMProviderMode
	OpenRouterAPIKey         string
	OpenRouterModel          string
	OpenRouterBaseURL        string
	OpenRouterMaxOutputToken int
	OpenRouterHTTPReferer    string
	OpenRouterAppTitle       string
	AgentMaxSteps            int
	AgentMaxModelCalls       int
	AgentTimeout             time.Duration
}

// Load reads and validates configuration from environment variables.
func Load() (Config, error) {
	return LoadFromLookup(os.LookupEnv)
}

// LoadFromLookup allows deterministic unit testing without mutating process env.
func LoadFromLookup(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, fallback string) string {
		if v, ok := lookup(key); ok {
			trimmed := strings.TrimSpace(v)
			if trimmed != "" {
				return trimmed
			}
		}
		return fallback
	}

	port, err := parsePort(get("PORT", "8080"))
	if err != nil {
		return Config{}, err
	}

	mode := Mode(strings.ToLower(get("ENGINE_MODE", string(ModeAPI))))
	switch mode {
	case ModeAPI, ModeWorker, ModeAll:
	default:
		return Config{}, fmt.Errorf("config: ENGINE_MODE inválido %q (use api, worker o all)", mode)
	}

	logLevel, err := parseLogLevel(get("LOG_LEVEL", "info"))
	if err != nil {
		return Config{}, err
	}

	shutdownTimeout, err := parseDuration("SHUTDOWN_TIMEOUT", get("SHUTDOWN_TIMEOUT", "15s"))
	if err != nil {
		return Config{}, err
	}

	jwksRefresh, err := parseDuration("JWKS_REFRESH_INTERVAL", get("JWKS_REFRESH_INTERVAL", "15m"))
	if err != nil {
		return Config{}, err
	}

	poolMode := PoolMode(strings.ToLower(get("DB_POOL_MODE", string(PoolModeTransaction))))
	switch poolMode {
	case PoolModeTransaction, PoolModeSession:
	default:
		return Config{}, fmt.Errorf("config: DB_POOL_MODE inválido %q (use transaction o session)", poolMode)
	}

	maxConns, err := parsePositiveInt32("DB_MAX_CONNS", get("DB_MAX_CONNS", "10"))
	if err != nil {
		return Config{}, err
	}
	minConns, err := parseNonNegativeInt32("DB_MIN_CONNS", get("DB_MIN_CONNS", "1"))
	if err != nil {
		return Config{}, err
	}
	if minConns > maxConns {
		return Config{}, errors.New("config: DB_MIN_CONNS no puede ser mayor que DB_MAX_CONNS")
	}

	workerConcurrency, err := parsePositiveInt("WORKER_CONCURRENCY", get("WORKER_CONCURRENCY", "2"))
	if err != nil {
		return Config{}, err
	}
	workerPollInterval, err := parseDuration("WORKER_POLL_INTERVAL", get("WORKER_POLL_INTERVAL", "1s"))
	if err != nil {
		return Config{}, err
	}
	workerLeaseDuration, err := parseDuration("WORKER_LEASE_DURATION", get("WORKER_LEASE_DURATION", "45s"))
	if err != nil {
		return Config{}, err
	}
	workerHeartbeatInterval, err := parseDuration("WORKER_HEARTBEAT_INTERVAL", get("WORKER_HEARTBEAT_INTERVAL", "15s"))
	if err != nil {
		return Config{}, err
	}
	if workerHeartbeatInterval >= workerLeaseDuration {
		return Config{}, errors.New("config: WORKER_HEARTBEAT_INTERVAL debe ser menor que WORKER_LEASE_DURATION")
	}
	workerSweepInterval, err := parseDuration("WORKER_SWEEP_INTERVAL", get("WORKER_SWEEP_INTERVAL", "20s"))
	if err != nil {
		return Config{}, err
	}
	workerMaxAttempts, err := parsePositiveInt("WORKER_MAX_ATTEMPTS", get("WORKER_MAX_ATTEMPTS", "3"))
	if err != nil {
		return Config{}, err
	}
	stubStageDelay, err := parseNonNegativeDuration("STUB_STAGE_DELAY", get("STUB_STAGE_DELAY", "150ms"))
	if err != nil {
		return Config{}, err
	}
	ssePollInterval, err := parseDuration("SSE_POLL_INTERVAL", get("SSE_POLL_INTERVAL", "1s"))
	if err != nil {
		return Config{}, err
	}
	sseHeartbeatInterval, err := parseDuration("SSE_HEARTBEAT_INTERVAL", get("SSE_HEARTBEAT_INTERVAL", "15s"))
	if err != nil {
		return Config{}, err
	}

	dbURL := get("DATABASE_URL", "")
	if dbURL == "" {
		return Config{}, errors.New("config: DATABASE_URL es obligatoria")
	}
	parsedDB, err := url.Parse(dbURL)
	if err != nil || (parsedDB.Scheme != "postgres" && parsedDB.Scheme != "postgresql") || parsedDB.Host == "" {
		return Config{}, errors.New("config: DATABASE_URL debe ser una URL válida de PostgreSQL")
	}

	supabaseURL := strings.TrimRight(get("SUPABASE_URL", ""), "/")
	if supabaseURL == "" {
		return Config{}, errors.New("config: SUPABASE_URL es obligatoria")
	}
	parsedSupa, err := url.Parse(supabaseURL)
	if err != nil || (parsedSupa.Scheme != "http" && parsedSupa.Scheme != "https") || parsedSupa.Host == "" {
		return Config{}, errors.New("config: SUPABASE_URL debe ser una URL http/https válida")
	}

	issuer := strings.TrimRight(get("SUPABASE_JWT_ISSUER", supabaseURL+"/auth/v1"), "/")
	jwksURL := get("SUPABASE_JWKS_URL", supabaseURL+"/auth/v1/.well-known/jwks.json")
	parsedJWKS, err := url.Parse(jwksURL)
	if err != nil || (parsedJWKS.Scheme != "http" && parsedJWKS.Scheme != "https") || parsedJWKS.Host == "" {
		return Config{}, errors.New("config: SUPABASE_JWKS_URL debe ser una URL http/https válida")
	}

	verifyActive, err := parseBool("AUTH_VERIFY_ACTIVE_SESSION", get("AUTH_VERIFY_ACTIVE_SESSION", "false"))
	if err != nil {
		return Config{}, err
	}
	publishableKey := get("SUPABASE_PUBLISHABLE_KEY", "")
	if verifyActive && publishableKey == "" {
		return Config{}, errors.New("config: SUPABASE_PUBLISHABLE_KEY es obligatoria cuando AUTH_VERIFY_ACTIVE_SESSION=true")
	}
	serviceRoleKey := get("SUPABASE_SERVICE_ROLE_KEY", "")

	llmProvider := LLMProviderMode(strings.ToLower(get("LLM_PROVIDER", string(LLMProviderStub))))
	switch llmProvider {
	case LLMProviderStub, LLMProviderOpenRouter:
	default:
		return Config{}, fmt.Errorf("config: LLM_PROVIDER inválido %q (use stub o openrouter)", llmProvider)
	}

	openRouterAPIKey := get("OPENROUTER_API_KEY", "")
	openRouterModel := get("OPENROUTER_MODEL", "")
	openRouterBaseURL := strings.TrimRight(get("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"), "/")
	parsedOR, err := url.Parse(openRouterBaseURL)
	if err != nil || (parsedOR.Scheme != "http" && parsedOR.Scheme != "https") || parsedOR.Host == "" {
		return Config{}, errors.New("config: OPENROUTER_BASE_URL debe ser una URL http/https válida")
	}

	openRouterMaxOut, err := parsePositiveInt("OPENROUTER_MAX_OUTPUT_TOKENS", get("OPENROUTER_MAX_OUTPUT_TOKENS", "1200"))
	if err != nil {
		return Config{}, err
	}
	if openRouterMaxOut > 16384 {
		return Config{}, errors.New("config: OPENROUTER_MAX_OUTPUT_TOKENS no puede superar 16384")
	}

	agentMaxSteps, err := parsePositiveInt("AGENT_MAX_STEPS", get("AGENT_MAX_STEPS", "6"))
	if err != nil {
		return Config{}, err
	}
	if agentMaxSteps > 50 {
		return Config{}, errors.New("config: AGENT_MAX_STEPS no puede superar 50")
	}

	defaultMaxCalls := strconv.Itoa(agentMaxSteps)
	agentMaxModelCalls, err := parsePositiveInt("AGENT_MAX_MODEL_CALLS", get("AGENT_MAX_MODEL_CALLS", defaultMaxCalls))
	if err != nil {
		return Config{}, err
	}
	if agentMaxModelCalls > 50 {
		return Config{}, errors.New("config: AGENT_MAX_MODEL_CALLS no puede superar 50")
	}

	agentTimeout, err := parseDuration("AGENT_TIMEOUT", get("AGENT_TIMEOUT", "30s"))
	if err != nil {
		return Config{}, err
	}

	if llmProvider == LLMProviderOpenRouter {
		if openRouterAPIKey == "" {
			return Config{}, errors.New("config: OPENROUTER_API_KEY es obligatoria cuando LLM_PROVIDER=openrouter")
		}
		if openRouterModel == "" {
			return Config{}, errors.New("config: OPENROUTER_MODEL es obligatoria cuando LLM_PROVIDER=openrouter (no se fija un modelo costoso por defecto)")
		}
	}

	return Config{
		Port:                     port,
		Mode:                     mode,
		LogLevel:                 logLevel,
		ShutdownTimeout:          shutdownTimeout,
		ReadHeaderTimeout:        5 * time.Second,
		ReadTimeout:              15 * time.Second,
		WriteTimeout:             30 * time.Second,
		IdleTimeout:              60 * time.Second,
		DatabaseURL:              dbURL,
		DBPoolMode:               poolMode,
		DBMaxConns:               maxConns,
		DBMinConns:               minConns,
		SupabaseURL:              supabaseURL,
		SupabasePublishableKey:   publishableKey,
		SupabaseServiceRoleKey:   serviceRoleKey,
		SupabaseJWTIssuer:        issuer,
		SupabaseJWKSURL:          jwksURL,
		SupabaseJWTSecret:        get("SUPABASE_JWT_SECRET", ""),
		VerifyActiveSession:      verifyActive,
		JWKSRefreshInterval:      jwksRefresh,
		WorkerConcurrency:        workerConcurrency,
		WorkerPollInterval:       workerPollInterval,
		WorkerLeaseDuration:      workerLeaseDuration,
		WorkerHeartbeatInterval:  workerHeartbeatInterval,
		WorkerSweepInterval:      workerSweepInterval,
		WorkerMaxAttempts:        workerMaxAttempts,
		StubStageDelay:           stubStageDelay,
		SSEPollInterval:          ssePollInterval,
		SSEHeartbeatInterval:     sseHeartbeatInterval,
		LLMProvider:              llmProvider,
		OpenRouterAPIKey:         openRouterAPIKey,
		OpenRouterModel:          openRouterModel,
		OpenRouterBaseURL:        openRouterBaseURL,
		OpenRouterMaxOutputToken: openRouterMaxOut,
		OpenRouterHTTPReferer:    get("OPENROUTER_HTTP_REFERER", ""),
		OpenRouterAppTitle:       get("OPENROUTER_APP_TITLE", "ExpedIA"),
		AgentMaxSteps:            agentMaxSteps,
		AgentMaxModelCalls:       agentMaxModelCalls,
		AgentTimeout:             agentTimeout,
	}, nil
}

// Address returns the HTTP listen address.
func (c Config) Address() string {
	return fmt.Sprintf(":%d", c.Port)
}

// LogValue redacts all sensitive credentials when Config is logged with slog.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("port", c.Port),
		slog.String("mode", string(c.Mode)),
		slog.String("llm_provider", string(c.LLMProvider)),
		slog.String("openrouter_model", c.OpenRouterModel),
		slog.String("openrouter_base_url", c.OpenRouterBaseURL),
		slog.Int("openrouter_max_output_tokens", c.OpenRouterMaxOutputToken),
		slog.Int("agent_max_steps", c.AgentMaxSteps),
		slog.Int("agent_max_model_calls", c.AgentMaxModelCalls),
		slog.Duration("agent_timeout", c.AgentTimeout),
		slog.String("db_pool_mode", string(c.DBPoolMode)),
		slog.Int("db_max_conns", int(c.DBMaxConns)),
		slog.Int("worker_concurrency", c.WorkerConcurrency),
		slog.Duration("worker_lease_duration", c.WorkerLeaseDuration),
		slog.Duration("worker_heartbeat_interval", c.WorkerHeartbeatInterval),
		slog.Int("worker_max_attempts", c.WorkerMaxAttempts),
		slog.String("supabase_url", c.SupabaseURL),
		slog.String("jwt_issuer", c.SupabaseJWTIssuer),
		slog.Bool("verify_active_session", c.VerifyActiveSession),
		slog.Bool("has_database_url", c.DatabaseURL != ""),
		slog.Bool("has_jwt_secret_fallback", c.SupabaseJWTSecret != ""),
		slog.Bool("has_service_role_key", c.SupabaseServiceRoleKey != ""),
		slog.Bool("has_openrouter_api_key", c.OpenRouterAPIKey != ""),
	)
}

func parsePort(raw string) (int, error) {
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("config: PORT inválido %q", raw)
	}
	return port, nil
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(raw) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("config: LOG_LEVEL inválido %q", raw)
	}
}

func parseDuration(name, raw string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("config: %s inválida %q", name, raw)
	}
	return d, nil
}

func parseNonNegativeDuration(name, raw string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("config: %s inválida %q", name, raw)
	}
	return d, nil
}

func parsePositiveInt(name, raw string) (int, error) {
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 {
		return 0, fmt.Errorf("config: %s debe ser un entero positivo", name)
	}
	return v, nil
}

func parsePositiveInt32(name, raw string) (int32, error) {
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || v < 1 {
		return 0, fmt.Errorf("config: %s debe ser un entero positivo", name)
	}
	return int32(v), nil
}

func parseNonNegativeInt32(name, raw string) (int32, error) {
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("config: %s debe ser un entero mayor o igual a 0", name)
	}
	return int32(v), nil
}

func parseBool(name, raw string) (bool, error) {
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("config: %s debe ser true o false", name)
	}
	return v, nil
}
