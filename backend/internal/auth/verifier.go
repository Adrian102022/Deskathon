package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/golang-jwt/jwt/v5"
)

// Subject is the verified authenticated Supabase user attached to request context.
type Subject struct {
	UserID    string
	SessionID string
	Role      string
}

type contextKey struct{}

// WithSubject binds an authenticated Subject to ctx.
func WithSubject(ctx context.Context, subject Subject) context.Context {
	return context.WithValue(ctx, contextKey{}, subject)
}

// SubjectFromContext extracts the verified authenticated Subject from ctx.
func SubjectFromContext(ctx context.Context) (Subject, bool) {
	subject, ok := ctx.Value(contextKey{}).(Subject)
	return subject, ok && subject.UserID != ""
}

type supabaseClaims struct {
	Role      string `json:"role"`
	SessionID string `json:"session_id"`
	jwt.RegisteredClaims
}

// VerifierConfig configures Supabase JWT verification.
type VerifierConfig struct {
	SupabaseURL         string
	PublishableKey      string
	Issuer              string
	JWKS                *JWKSProvider
	LegacyJWTSecret     string
	VerifyActiveSession bool
	HTTPClient          *http.Client
}

// Verifier validates Supabase Auth JWT access tokens without trusting client headers.
type Verifier struct {
	supabaseURL         string
	publishableKey      string
	issuer              string
	jwks                *JWKSProvider
	legacyJWTSecret     []byte
	verifyActiveSession bool
	httpClient          *http.Client
}

// NewVerifier creates a Supabase JWT verifier.
func NewVerifier(cfg VerifierConfig) *Verifier {
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
	var secret []byte
	if cfg.LegacyJWTSecret != "" {
		secret = []byte(cfg.LegacyJWTSecret)
	}
	return &Verifier{
		supabaseURL:         strings.TrimRight(cfg.SupabaseURL, "/"),
		publishableKey:      cfg.PublishableKey,
		issuer:              strings.TrimRight(cfg.Issuer, "/"),
		jwks:                cfg.JWKS,
		legacyJWTSecret:     secret,
		verifyActiveSession: cfg.VerifyActiveSession,
		httpClient:          client,
	}
}

// Ready checks whether the underlying JWKS provider is healthy when asymmetric verification is active.
func (v *Verifier) Ready(ctx context.Context) error {
	if v.jwks == nil {
		return nil
	}
	return v.jwks.Ready(ctx)
}

// VerifyToken validates a raw Supabase access token and returns the canonical Subject.
func (v *Verifier) VerifyToken(ctx context.Context, rawToken string) (Subject, error) {
	tokenStr := strings.TrimSpace(rawToken)
	if tokenStr == "" {
		return Subject{}, domain.ErrUnauthorized
	}

	claims := &supabaseClaims{}
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "EdDSA", "HS256"}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience("authenticated"),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
	)

	parsed, err := parser.ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (any, error) {
		alg := token.Method.Alg()
		if alg == "HS256" {
			if len(v.legacyJWTSecret) == 0 {
				return nil, errors.New("auth: firma simétrica HS256 no habilitada")
			}
			return v.legacyJWTSecret, nil
		}
		if v.jwks == nil {
			return nil, errors.New("auth: proveedor JWKS no configurado")
		}
		kid, _ := token.Header["kid"].(string)
		pubKey, err := v.jwks.ResolveKey(ctx, kid)
		if err != nil {
			return nil, err
		}
		if err := ensureKeyMatchesMethod(pubKey, token.Method); err != nil {
			return nil, err
		}
		return pubKey, nil
	})
	if err != nil || !parsed.Valid {
		return Subject{}, fmt.Errorf("%w: token inválido", domain.ErrUnauthorized)
	}

	// Never use user_metadata for authorization. Enforce authenticated role and canonical UUID sub.
	if claims.Role != "authenticated" {
		return Subject{}, fmt.Errorf("%w: rol no autorizado", domain.ErrUnauthorized)
	}
	userID, err := domain.ValidateUUID(claims.Subject)
	if err != nil {
		return Subject{}, fmt.Errorf("%w: identificador de usuario inválido", domain.ErrUnauthorized)
	}

	if v.verifyActiveSession {
		if err := v.confirmActiveUser(ctx, tokenStr, userID); err != nil {
			return Subject{}, err
		}
	}

	return Subject{
		UserID:    userID,
		SessionID: claims.SessionID,
		Role:      claims.Role,
	}, nil
}

func (v *Verifier) confirmActiveUser(ctx context.Context, rawToken, expectedUserID string) error {
	if v.supabaseURL == "" || v.publishableKey == "" {
		return fmt.Errorf("%w: verificación activa de sesión no configurada", domain.ErrUnavailable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.supabaseURL+"/auth/v1/user", nil)
	if err != nil {
		return fmt.Errorf("%w: petición de sesión inválida", domain.ErrUnavailable)
	}
	req.Header.Set("apikey", v.publishableKey)
	req.Header.Set("Authorization", "Bearer "+rawToken)

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: no se pudo confirmar la sesión con Supabase Auth", domain.ErrUnavailable)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w: sesión revocada o expirada", domain.ErrUnauthorized)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: Supabase Auth devolvió estado %d", domain.ErrUnavailable, resp.StatusCode)
	}

	var payload struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return fmt.Errorf("%w: respuesta inválida de Supabase Auth", domain.ErrUnavailable)
	}
	confirmedID, err := domain.ValidateUUID(payload.ID)
	if err != nil || confirmedID != expectedUserID {
		return fmt.Errorf("%w: identidad de sesión no coincide", domain.ErrUnauthorized)
	}
	return nil
}

func ensureKeyMatchesMethod(pubKey any, method jwt.SigningMethod) error {
	switch method.(type) {
	case *jwt.SigningMethodRSA:
		if _, ok := pubKey.(*rsa.PublicKey); ok {
			return nil
		}
	case *jwt.SigningMethodECDSA:
		if _, ok := pubKey.(*ecdsa.PublicKey); ok {
			return nil
		}
	case *jwt.SigningMethodEd25519:
		if _, ok := pubKey.(ed25519.PublicKey); ok {
			return nil
		}
	}
	return errors.New("auth: el algoritmo del token no coincide con la llave pública")
}
