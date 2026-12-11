package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
)

// TokenVerifier is the minimal contract required by HTTP middleware.
type TokenVerifier interface {
	VerifyToken(ctx context.Context, rawToken string) (Subject, error)
}

// Middleware authenticates requests strictly from Authorization: Bearer <Supabase JWT>.
// Any client-provided identity headers (e.g., X-User-Id) are intentionally ignored.
func Middleware(verifier TokenVerifier, requestIDFromCtx func(context.Context) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := extractBearerToken(r.Header.Get("Authorization"))
			if !ok {
				writeAuthError(w, http.StatusUnauthorized, "unauthorized", "Inicia sesión para continuar.", requestID(requestIDFromCtx, r.Context()))
				return
			}

			subject, err := verifier.VerifyToken(r.Context(), token)
			if err != nil {
				if errors.Is(err, domain.ErrUnavailable) {
					writeAuthError(w, http.StatusServiceUnavailable, "auth_unavailable", "No se pudo verificar tu sesión en este momento.", requestID(requestIDFromCtx, r.Context()))
					return
				}
				writeAuthError(w, http.StatusUnauthorized, "unauthorized", "Tu sesión no es válida o venció.", requestID(requestIDFromCtx, r.Context()))
				return
			}

			next.ServeHTTP(w, r.WithContext(WithSubject(r.Context(), subject)))
		})
	}
}

func extractBearerToken(header string) (string, bool) {
	if header == "" {
		return "", false
	}
	scheme, token, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}
	return token, true
}

func requestID(fn func(context.Context) string, ctx context.Context) string {
	if fn == nil {
		return ""
	}
	return fn(ctx)
}

func writeAuthError(w http.ResponseWriter, status int, code, message, reqID string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":       code,
		"message":    message,
		"request_id": reqID,
	})
}
