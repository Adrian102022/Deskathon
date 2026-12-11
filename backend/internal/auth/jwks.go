package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"sync"
	"time"
)

type jwksDocument struct {
	Keys []jwkEntry `json:"keys"`
}

type jwkEntry struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// JWKSProvider caches Supabase Auth public signing keys with rate-limited refresh on unknown kid.
type JWKSProvider struct {
	url             string
	httpClient      *http.Client
	refreshInterval time.Duration
	minForceRefresh time.Duration

	mu          sync.RWMutex
	keys        map[string]crypto.PublicKey
	fetchedAt   time.Time
	lastForceAt time.Time
}

// NewJWKSProvider constructs a JWKS key resolver for a Supabase Auth JWKS URL.
func NewJWKSProvider(jwksURL string, refreshInterval time.Duration, client *http.Client) *JWKSProvider {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	if refreshInterval <= 0 {
		refreshInterval = 15 * time.Minute
	}
	return &JWKSProvider{
		url:             jwksURL,
		httpClient:      client,
		refreshInterval: refreshInterval,
		minForceRefresh: 30 * time.Second,
		keys:            make(map[string]crypto.PublicKey),
	}
}

// Ready ensures the JWKS endpoint is reachable (used by /readyz).
func (p *JWKSProvider) Ready(ctx context.Context) error {
	p.mu.RLock()
	fresh := !p.fetchedAt.IsZero() && time.Since(p.fetchedAt) < p.refreshInterval
	p.mu.RUnlock()
	if fresh {
		return nil
	}
	return p.refresh(ctx, false)
}

// ResolveKey returns the public key for kid, refreshing when expired or unknown (rate-limited).
func (p *JWKSProvider) ResolveKey(ctx context.Context, kid string) (crypto.PublicKey, error) {
	if kid == "" {
		return nil, errors.New("auth: token sin identificador de llave (kid)")
	}

	p.mu.RLock()
	key, found := p.keys[kid]
	expired := p.fetchedAt.IsZero() || time.Since(p.fetchedAt) >= p.refreshInterval
	p.mu.RUnlock()

	if found && !expired {
		return key, nil
	}

	if err := p.refresh(ctx, !found); err != nil {
		if found {
			// Graceful degradation: serve previously cached key if transient refresh fails.
			return key, nil
		}
		return nil, err
	}

	p.mu.RLock()
	key, found = p.keys[kid]
	p.mu.RUnlock()
	if !found {
		return nil, fmt.Errorf("auth: llave pública %q no encontrada en JWKS", kid)
	}
	return key, nil
}

func (p *JWKSProvider) refresh(ctx context.Context, forced bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	if !forced && !p.fetchedAt.IsZero() && now.Sub(p.fetchedAt) < p.refreshInterval {
		return nil
	}
	if forced && !p.lastForceAt.IsZero() && now.Sub(p.lastForceAt) < p.minForceRefresh {
		return nil
	}
	if forced {
		p.lastForceAt = now
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return fmt.Errorf("auth: petición JWKS inválida: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("auth: error consultando JWKS: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("auth: JWKS respondió estado HTTP %d", resp.StatusCode)
	}

	var doc jwksDocument
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return fmt.Errorf("auth: respuesta JWKS inválida: %w", err)
	}

	parsed := make(map[string]crypto.PublicKey, len(doc.Keys))
	for _, entry := range doc.Keys {
		if entry.Kid == "" || (entry.Use != "" && entry.Use != "sig") {
			continue
		}
		pub, err := parseJWK(entry)
		if err != nil {
			continue
		}
		parsed[entry.Kid] = pub
	}

	p.keys = parsed
	p.fetchedAt = now
	return nil
}

func parseJWK(entry jwkEntry) (crypto.PublicKey, error) {
	switch entry.Kty {
	case "RSA":
		nBytes, err := base64.RawURLEncoding.DecodeString(entry.N)
		if err != nil {
			return nil, err
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(entry.E)
		if err != nil {
			return nil, err
		}
		n := new(big.Int).SetBytes(nBytes)
		e := int(new(big.Int).SetBytes(eBytes).Int64())
		if n.Sign() <= 0 || e <= 1 {
			return nil, errors.New("auth: llave RSA inválida")
		}
		return &rsa.PublicKey{N: n, E: e}, nil

	case "EC":
		var curve elliptic.Curve
		switch entry.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, fmt.Errorf("auth: curva EC no soportada %q", entry.Crv)
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
		if err != nil {
			return nil, err
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(entry.Y)
		if err != nil {
			return nil, err
		}
		x := new(big.Int).SetBytes(xBytes)
		y := new(big.Int).SetBytes(yBytes)
		if !curve.IsOnCurve(x, y) {
			return nil, errors.New("auth: punto EC fuera de la curva")
		}
		return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil

	case "OKP":
		if entry.Crv != "Ed25519" {
			return nil, fmt.Errorf("auth: curva OKP no soportada %q", entry.Crv)
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return nil, errors.New("auth: llave Ed25519 inválida")
		}
		return ed25519.PublicKey(xBytes), nil

	default:
		return nil, fmt.Errorf("auth: tipo de llave JWK no soportado %q", entry.Kty)
	}
}
