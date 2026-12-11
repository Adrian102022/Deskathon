package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	testIssuer = "https://expedia.supabase.test/auth/v1"
	aliceUUID  = "10000000-0000-4000-8000-000000000001"
	bobUUID    = "10000000-0000-4000-8000-000000000002"
)

func rsaJWK(kid string, pub *rsa.PublicKey) jwkEntry {
	return jwkEntry{
		Kty: "RSA",
		Kid: kid,
		Use: "sig",
		Alg: "RS256",
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}
}

func ecJWK(kid string, pub *ecdsa.PublicKey) jwkEntry {
	size := (pub.Curve.Params().BitSize + 7) / 8
	return jwkEntry{
		Kty: "EC",
		Kid: kid,
		Use: "sig",
		Alg: "ES256",
		Crv: "P-256",
		X:   base64.RawURLEncoding.EncodeToString(pub.X.FillBytes(make([]byte, size))),
		Y:   base64.RawURLEncoding.EncodeToString(pub.Y.FillBytes(make([]byte, size))),
	}
}

func signToken(t *testing.T, method jwt.SigningMethod, kid string, key any, claims supabaseClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(method, claims)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("failed signing token: %v", err)
	}
	return signed
}

func validClaims(sub string) supabaseClaims {
	now := time.Now()
	return supabaseClaims{
		Role:      "authenticated",
		SessionID: "sess-123",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    testIssuer,
			Subject:   sub,
			Audience:  jwt.ClaimStrings{"authenticated"},
			ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(now),
		},
	}
}

func TestVerifierJWKSAndKeyRotation(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var rotated atomic.Bool
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		keys := []jwkEntry{rsaJWK("rsa-1", &rsaKey.PublicKey)}
		if rotated.Load() {
			keys = append(keys, ecJWK("ec-2", &ecKey.PublicKey))
		}
		_ = json.NewEncoder(w).Encode(jwksDocument{Keys: keys})
	}))
	defer jwksServer.Close()

	provider := NewJWKSProvider(jwksServer.URL, time.Minute, jwksServer.Client())
	provider.minForceRefresh = 0
	verifier := NewVerifier(VerifierConfig{
		Issuer: testIssuer,
		JWKS:   provider,
	})

	rsaTok := signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, validClaims("10000000-0000-4000-8000-000000000001"))
	sub, err := verifier.VerifyToken(context.Background(), rsaTok)
	if err != nil {
		t.Fatalf("expected valid RS256 token, got error: %v", err)
	}
	if sub.UserID != aliceUUID || sub.SessionID != "sess-123" || sub.Role != "authenticated" {
		t.Fatalf("unexpected subject: %+v", sub)
	}

	// Simulate Supabase key rotation to ES256 with new kid.
	rotated.Store(true)
	ecTok := signToken(t, jwt.SigningMethodES256, "ec-2", ecKey, validClaims(bobUUID))
	sub2, err := verifier.VerifyToken(context.Background(), ecTok)
	if err != nil {
		t.Fatalf("expected rotated ES256 token to succeed, got error: %v", err)
	}
	if sub2.UserID != bobUUID {
		t.Fatalf("expected bob UUID, got %q", sub2.UserID)
	}
}

func TestVerifierRejectsInvalidTokens(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jwksDocument{Keys: []jwkEntry{rsaJWK("rsa-1", &rsaKey.PublicKey)}})
	}))
	defer jwksServer.Close()

	verifier := NewVerifier(VerifierConfig{
		Issuer: testIssuer,
		JWKS:   NewJWKSProvider(jwksServer.URL, time.Minute, jwksServer.Client()),
	})

	expired := validClaims(aliceUUID)
	expired.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-5 * time.Minute))

	wrongIssuer := validClaims(aliceUUID)
	wrongIssuer.Issuer = "https://evil.example/auth/v1"

	wrongAud := validClaims(aliceUUID)
	wrongAud.Audience = jwt.ClaimStrings{"anon"}

	anonRole := validClaims(aliceUUID)
	anonRole.Role = "anon"

	badSub := validClaims("not-a-uuid")

	hsTok := signToken(t, jwt.SigningMethodHS256, "", []byte("dev-secret"), validClaims(aliceUUID))

	invalidTokens := map[string]string{
		"empty":        "",
		"expired":      signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, expired),
		"wrong_issuer": signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, wrongIssuer),
		"wrong_aud":    signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, wrongAud),
		"anon_role":    signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, anonRole),
		"bad_sub":      signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, badSub),
		"hs256_off":    hsTok,
	}

	for name, tok := range invalidTokens {
		t.Run(name, func(t *testing.T) {
			if _, err := verifier.VerifyToken(context.Background(), tok); err == nil {
				t.Fatalf("expected token %s to be rejected", name)
			}
		})
	}
}

func TestVerifierActiveSessionConfirmation(t *testing.T) {
	secret := "local-dev-hs256-secret-32-bytes-min"
	var activeStatus atomic.Int32
	activeStatus.Store(http.StatusOK)

	authServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/v1/user" || r.Header.Get("apikey") != "pub-key" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(int(activeStatus.Load()))
		if activeStatus.Load() == http.StatusOK {
			_ = json.NewEncoder(w).Encode(map[string]string{"id": aliceUUID})
		}
	}))
	defer authServer.Close()

	verifier := NewVerifier(VerifierConfig{
		SupabaseURL:         authServer.URL,
		PublishableKey:      "pub-key",
		Issuer:              testIssuer,
		LegacyJWTSecret:     secret,
		VerifyActiveSession: true,
		HTTPClient:          authServer.Client(),
	})

	tok := signToken(t, jwt.SigningMethodHS256, "", []byte(secret), validClaims(aliceUUID))
	if _, err := verifier.VerifyToken(context.Background(), tok); err != nil {
		t.Fatalf("expected active session to pass, got %v", err)
	}

	activeStatus.Store(http.StatusUnauthorized)
	if _, err := verifier.VerifyToken(context.Background(), tok); err == nil {
		t.Fatal("expected revoked session to be rejected")
	}
}

func TestMiddlewareIgnoresClientIdentityHeaders(t *testing.T) {
	secret := "local-dev-hs256-secret-32-bytes-min"
	verifier := NewVerifier(VerifierConfig{
		Issuer:          testIssuer,
		LegacyJWTSecret: secret,
	})

	var observedUser string
	protected := Middleware(verifier, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sub, ok := SubjectFromContext(r.Context())
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		observedUser = sub.UserID
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Spoofed X-User-Id without Bearer token MUST fail with 401.
	reqNoAuth := httptest.NewRequest(http.MethodGet, "/v1/cases/test/runtime", nil)
	reqNoAuth.Header.Set("X-User-Id", aliceUUID)
	recNoAuth := httptest.NewRecorder()
	protected.ServeHTTP(recNoAuth, reqNoAuth)
	if recNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when only X-User-Id is sent, got %d", recNoAuth.Code)
	}

	// 2. Spoofed X-User-Id alongside Alice's valid JWT MUST still resolve strictly to Alice.
	tok := signToken(t, jwt.SigningMethodHS256, "", []byte(secret), validClaims(aliceUUID))
	reqSpoof := httptest.NewRequest(http.MethodGet, "/v1/cases/test/runtime", nil)
	reqSpoof.Header.Set("Authorization", "Bearer "+tok)
	reqSpoof.Header.Set("X-User-Id", bobUUID)
	recSpoof := httptest.NewRecorder()
	protected.ServeHTTP(recSpoof, reqSpoof)
	if recSpoof.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid Bearer JWT, got %d", recSpoof.Code)
	}
	if observedUser != aliceUUID {
		t.Fatalf("expected JWT subject %s, got %s", aliceUUID, observedUser)
	}
}
