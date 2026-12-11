package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/auth"
	"github.com/Adrian102022/Deskathon/backend/internal/config"
	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/engine"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
)

// ReadinessChecker checks a single runtime dependency for /readyz.
type ReadinessChecker interface {
	Ready(ctx context.Context) error
}

// ReadinessFunc adapts a function to ReadinessChecker.
type ReadinessFunc func(ctx context.Context) error

func (f ReadinessFunc) Ready(ctx context.Context) error { return f(ctx) }

// Dependencies groups all injected collaborators for the HTTP server.
type Dependencies struct {
	Config    config.Config
	Logger    *slog.Logger
	Verifier  auth.TokenVerifier
	Cases     store.CaseRepository
	Runner    engine.Runner
	Broker    *EventBroker
	DBReady   ReadinessChecker
	AuthReady ReadinessChecker
}

type reqIDKey struct{}

// RequestIDFromContext returns the correlation ID attached to the current request.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(reqIDKey{}).(string)
	return id
}

// NewHandler constructs the HTTP handler tree with middleware and routes.
func NewHandler(deps Dependencies) http.Handler {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz(deps.Config.Mode))
	mux.HandleFunc("GET /readyz", handleReadyz(deps.DBReady, deps.AuthReady))

	authMW := auth.Middleware(deps.Verifier, RequestIDFromContext)
	mux.Handle("POST /v1/cases/{id}/start", authMW(handleCaseStart(deps.Cases, deps.Runner, deps.Broker)))
	mux.Handle("POST /v1/cases/{id}/pause", authMW(handleCasePause(deps.Cases, deps.Runner, deps.Broker)))
	mux.Handle("POST /v1/cases/{id}/resume", authMW(handleCaseResume(deps.Cases, deps.Runner, deps.Broker)))
	mux.Handle("GET /v1/cases/{id}/runtime", authMW(handleCaseRuntime(deps.Cases)))
	mux.Handle("GET /v1/cases/{id}/activity", authMW(handleCaseActivity(deps.Cases)))
	mux.Handle("GET /v1/cases/{id}/events", authMW(handleCaseEventsSSE(
		deps.Cases,
		deps.Broker,
		deps.Config.SSEPollInterval,
		deps.Config.SSEHeartbeatInterval,
	)))

	return recoverMiddleware(logger, requestIDMiddleware(loggingMiddleware(logger, securityHeadersMiddleware(mux))))
}

// NewServer creates a hardened net/http.Server ready for graceful shutdown.
func NewServer(cfg config.Config, handler http.Handler) *http.Server {
	return NewServerWithContext(context.Background(), cfg, handler)
}

// NewServerWithContext binds baseCtx to incoming requests so graceful shutdown
// cancels long-lived SSE streams immediately instead of waiting for ShutdownTimeout.
func NewServerWithContext(baseCtx context.Context, cfg config.Config, handler http.Handler) *http.Server {
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	return &http.Server{
		Addr:              cfg.Address(),
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}
}

func handleHealthz(mode config.Mode) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "expedia-engine",
			"mode":    string(mode),
		})
	}
}

func handleReadyz(dbReady, authReady ReadinessChecker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		checks := map[string]string{
			"postgres": "ok",
			"auth":     "ok",
		}
		ready := true

		if dbReady == nil {
			checks["postgres"] = "unavailable"
			ready = false
		} else if err := dbReady.Ready(ctx); err != nil {
			checks["postgres"] = "unavailable"
			ready = false
		}

		if authReady != nil {
			if err := authReady.Ready(ctx); err != nil {
				checks["auth"] = "unavailable"
				ready = false
			}
		}

		statusCode := http.StatusOK
		status := "ready"
		if !ready {
			statusCode = http.StatusServiceUnavailable
			status = "not_ready"
		}
		writeJSON(w, statusCode, map[string]any{
			"status": status,
			"checks": checks,
		})
	}
}

func handleCaseStart(cases store.CaseRepository, runner engine.Runner, broker *EventBroker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := RequestIDFromContext(r.Context())
		subject, caseID, ok := extractAuthorizedCaseRequest(w, r, cases, reqID)
		if !ok {
			return
		}

		res, err := cases.StartCase(r.Context(), caseID, subject.UserID)
		if err != nil {
			writeCaseError(w, err, reqID)
			return
		}
		if res.Changed {
			if runner != nil {
				runner.Wake()
			}
			broker.Publish(caseID)
			writeJSON(w, http.StatusAccepted, res.Runtime)
			return
		}
		writeJSON(w, http.StatusOK, res.Runtime)
	})
}

func handleCasePause(cases store.CaseRepository, runner engine.Runner, broker *EventBroker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := RequestIDFromContext(r.Context())
		subject, caseID, ok := extractAuthorizedCaseRequest(w, r, cases, reqID)
		if !ok {
			return
		}

		res, err := cases.PauseCase(r.Context(), caseID, subject.UserID)
		if err != nil {
			writeCaseError(w, err, reqID)
			return
		}
		if runner != nil {
			runner.CancelCase(caseID)
		}
		broker.Publish(caseID)
		writeJSON(w, http.StatusOK, res.Runtime)
	})
}

func handleCaseResume(cases store.CaseRepository, runner engine.Runner, broker *EventBroker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := RequestIDFromContext(r.Context())
		subject, caseID, ok := extractAuthorizedCaseRequest(w, r, cases, reqID)
		if !ok {
			return
		}

		res, err := cases.ResumeCase(r.Context(), caseID, subject.UserID)
		if err != nil {
			writeCaseError(w, err, reqID)
			return
		}
		if res.Changed {
			if runner != nil {
				runner.Wake()
			}
			broker.Publish(caseID)
			writeJSON(w, http.StatusAccepted, res.Runtime)
			return
		}
		writeJSON(w, http.StatusOK, res.Runtime)
	})
}

func handleCaseRuntime(cases store.CaseRepository) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := RequestIDFromContext(r.Context())
		subject, caseID, ok := extractAuthorizedCaseRequest(w, r, cases, reqID)
		if !ok {
			return
		}

		runtime, err := cases.GetCaseRuntime(r.Context(), caseID, subject.UserID)
		if err != nil {
			writeCaseError(w, err, reqID)
			return
		}
		writeJSON(w, http.StatusOK, runtime)
	})
}

func handleCaseActivity(cases store.CaseRepository) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := RequestIDFromContext(r.Context())
		subject, caseID, ok := extractAuthorizedCaseRequest(w, r, cases, reqID)
		if !ok {
			return
		}

		limit := 50
		if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
			parsed, err := strconv.Atoi(rawLimit)
			if err != nil || parsed < 1 || parsed > 100 {
				writeError(w, http.StatusBadRequest, "invalid_limit", "El parámetro limit debe estar entre 1 y 100.", reqID)
				return
			}
			limit = parsed
		}

		afterID := r.URL.Query().Get("after")
		if afterID != "" {
			if _, err := domain.ParseEventCursor(afterID); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_cursor", "El parámetro after debe ser un cursor de evento válido.", reqID)
				return
			}
		}

		events, err := cases.ListActivityEvents(r.Context(), caseID, subject.UserID, afterID, limit)
		if err != nil {
			writeCaseError(w, err, reqID)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"case_id": caseID,
			"events":  events,
		})
	})
}

func extractAuthorizedCaseRequest(
	w http.ResponseWriter,
	r *http.Request,
	cases store.CaseRepository,
	reqID string,
) (auth.Subject, string, bool) {
	subject, ok := auth.SubjectFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Inicia sesión para consultar el expediente.", reqID)
		return auth.Subject{}, "", false
	}
	caseID, err := domain.ValidateUUID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_case_id", "El identificador del expediente no es válido.", reqID)
		return auth.Subject{}, "", false
	}
	if cases == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "El servicio de expedientes no está disponible.", reqID)
		return auth.Subject{}, "", false
	}
	return subject, caseID, true
}

func writeCaseError(w http.ResponseWriter, err error, reqID string) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "case_not_found", "No se encontró el expediente.", reqID)
	case errors.Is(err, domain.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_input", "La solicitud no es válida.", reqID)
	case errors.Is(err, domain.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", "La operación no está disponible para el estado actual del expediente.", reqID)
	default:
		writeError(w, http.StatusServiceUnavailable, "unavailable", "No se pudo procesar la operación del expediente.", reqID)
	}
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := r.Header.Get("X-Request-Id")
		if len(reqID) == 0 || len(reqID) > 64 {
			reqID = newRequestID()
		}
		w.Header().Set("X-Request-Id", reqID)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), reqIDKey{}, reqID)))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func loggingMiddleware(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Info("http_request",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rec.status),
			slog.Duration("duration", time.Since(start)),
		)
	})
}

func recoverMiddleware(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				reqID := RequestIDFromContext(r.Context())
				logger.Error("http_panic", slog.String("request_id", reqID))
				writeError(w, http.StatusInternalServerError, "internal_error", "Ocurrió un error interno.", reqID)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message, reqID string) {
	writeJSON(w, status, map[string]string{
		"code":       code,
		"message":    message,
		"request_id": reqID,
	})
}

func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req-fallback"
	}
	return hex.EncodeToString(b[:])
}
