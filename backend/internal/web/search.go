package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
)

const (
	// MaxSearchResults caps returned items per search call to protect context budget and cost.
	MaxSearchResults = 5
	// MaxSearchQueryLength caps query text sent to SearchProvider.
	MaxSearchQueryLength = 200
	// MaxSearchResponseBytes caps raw JSON downloaded from SearchProvider.
	MaxSearchResponseBytes = 512 << 10 // 512 KiB
	maxResultTitleChars    = 160
	maxResultSnippetChars  = 500
	defaultTavilyBaseURL   = "https://api.tavily.com"
)

// SearchQuery specifies a validated domain-scoped search request.
type SearchQuery struct {
	Query      string
	Domains    []string
	MaxResults int
}

// SearchResult is a normalized, allowlist-verified search hit.
type SearchResult struct {
	URL         string    `json:"url"`
	Title       string    `json:"title"`
	Snippet     string    `json:"snippet"`
	Domain      string    `json:"domain"`
	IsOfficial  bool      `json:"is_official"`
	RetrievedAt time.Time `json:"retrieved_at"`
}

// SearchProvider decouples web research from any specific search vendor.
type SearchProvider interface {
	ID() string
	Search(ctx context.Context, query SearchQuery) ([]SearchResult, error)
}

// StubSearchProvider is a deterministic, zero-network SearchProvider for automated tests and offline development.
type StubSearchProvider struct {
	policy  *DomainPolicy
	results []SearchResult
}

// NewStubSearchProvider creates a deterministic SearchProvider bound to policy.
func NewStubSearchProvider(policy *DomainPolicy, fixtures []SearchResult) *StubSearchProvider {
	return &StubSearchProvider{
		policy:  policy,
		results: fixtures,
	}
}

// ID returns the provider identifier.
func (s *StubSearchProvider) ID() string {
	return "stub-search"
}

// Search filters deterministic fixture results strictly through DomainPolicy and MaxSearchResults.
func (s *StubSearchProvider) Search(ctx context.Context, query SearchQuery) ([]SearchResult, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	q, allowedDomains, limit, err := validateSearchQuery(s.policy, query)
	if err != nil {
		return nil, err
	}
	_ = q

	now := time.Now().UTC()
	out := make([]SearchResult, 0, limit)
	for _, item := range s.results {
		v, err := s.policy.ValidateURLSyntax(item.URL)
		if err != nil {
			continue
		}
		if !matchesAnyDomain(v.Host, allowedDomains) {
			continue
		}
		ts := item.RetrievedAt
		if ts.IsZero() {
			ts = now
		}
		out = append(out, SearchResult{
			URL:         v.Raw,
			Title:       sanitizeSnippetText(item.Title, maxResultTitleChars),
			Snippet:     sanitizeSnippetText(item.Snippet, maxResultSnippetChars),
			Domain:      v.Host,
			IsOfficial:  s.policy.IsDomainAllowed(v.Host),
			RetrievedAt: ts,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// TavilyConfig configures TavilyProvider (backend-only, zero automatic retries).
type TavilyConfig struct {
	APIKey      string
	BaseURL     string
	Timeout     time.Duration
	Policy      *DomainPolicy
	HTTPClient  *http.Client
}

// TavilyProvider implements SearchProvider against Tavily's Search API with strict
// allowlist enforcement, result cap (<= 5), response size cap, timeout, and zero retries.
type TavilyProvider struct {
	apiKey   string
	endpoint string
	timeout  time.Duration
	policy   *DomainPolicy
	client   *http.Client
}

// NewTavilyProvider constructs a TavilyProvider. APIKey is never written to logs or errors.
func NewTavilyProvider(cfg TavilyConfig) (*TavilyProvider, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, errors.New("web: TAVILY_API_KEY es obligatoria para TavilyProvider")
	}
	if cfg.Policy == nil {
		return nil, errors.New("web: DomainPolicy es obligatoria para TavilyProvider")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultTavilyBaseURL
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("web: redirecciones deshabilitadas en API de búsqueda")
			},
		}
	}
	return &TavilyProvider{
		apiKey:   apiKey,
		endpoint: baseURL + "/search",
		timeout:  timeout,
		policy:   cfg.Policy,
		client:   client,
	}, nil
}

// ID returns the provider identifier.
func (t *TavilyProvider) ID() string {
	return "tavily"
}

type tavilySearchRequest struct {
	Query             string   `json:"query"`
	SearchDepth       string   `json:"search_depth"`
	MaxResults        int      `json:"max_results"`
	IncludeDomains    []string `json:"include_domains"`
	IncludeAnswer     bool     `json:"include_answer"`
	IncludeRawContent bool     `json:"include_raw_content"`
}

type tavilySearchResponse struct {
	Results []struct {
		URL     string `json:"url"`
		Title   string `json:"title"`
		Content string `json:"content"`
	} `json:"results"`
}

// Search performs a single bounded HTTP request to Tavily (zero automatic retries),
// enforcing the domain allowlist both in the request and on every returned result URL.
func (t *TavilyProvider) Search(ctx context.Context, query SearchQuery) ([]SearchResult, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	cleanQuery, allowedDomains, limit, err := validateSearchQuery(t.policy, query)
	if err != nil {
		return nil, err
	}

	payload, err := json.Marshal(tavilySearchRequest{
		Query:             cleanQuery,
		SearchDepth:       "basic",
		MaxResults:        limit,
		IncludeDomains:    allowedDomains,
		IncludeAnswer:     false,
		IncludeRawContent: false,
	})
	if err != nil {
		return nil, fmt.Errorf("web: error serializando consulta de búsqueda: %w", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, t.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("web: error creando petición de búsqueda: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return nil, callCtx.Err()
		}
		return nil, errors.New("web: fallo de conexión con el proveedor de búsqueda")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxSearchResponseBytes+1))
	if err != nil {
		return nil, errors.New("web: error leyendo respuesta del proveedor de búsqueda")
	}
	if len(body) > MaxSearchResponseBytes {
		return nil, errors.New("web: la respuesta del proveedor de búsqueda excedió el límite permitido")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("web: el proveedor de búsqueda respondió HTTP %d", resp.StatusCode)
	}

	var parsed tavilySearchResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, errors.New("web: respuesta JSON inválida del proveedor de búsqueda")
	}

	now := time.Now().UTC()
	out := make([]SearchResult, 0, limit)
	seenURLs := make(map[string]struct{}, limit)
	for _, item := range parsed.Results {
		// Re-validate EVERY result URL returned by the provider against DomainPolicy!
		v, err := t.policy.ValidateURLSyntax(item.URL)
		if err != nil {
			continue
		}
		if !matchesAnyDomain(v.Host, allowedDomains) {
			continue
		}
		if _, dup := seenURLs[v.Raw]; dup {
			continue
		}
		seenURLs[v.Raw] = struct{}{}

		out = append(out, SearchResult{
			URL:         v.Raw,
			Title:       sanitizeSnippetText(item.Title, maxResultTitleChars),
			Snippet:     sanitizeSnippetText(item.Content, maxResultSnippetChars),
			Domain:      v.Host,
			IsOfficial:  t.policy.IsDomainAllowed(v.Host),
			RetrievedAt: now,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func validateSearchQuery(policy *DomainPolicy, query SearchQuery) (string, []string, int, error) {
	if policy == nil {
		return "", nil, 0, errors.New("web: DomainPolicy es obligatoria")
	}
	cleanQuery := strings.TrimSpace(query.Query)
	qLen := len([]rune(cleanQuery))
	if qLen < 3 || qLen > MaxSearchQueryLength {
		return "", nil, 0, fmt.Errorf("web: la consulta debe tener entre 3 y %d caracteres", MaxSearchQueryLength)
	}
	allowedDomains, err := policy.IntersectDomains(query.Domains)
	if err != nil {
		return "", nil, 0, err
	}
	limit := query.MaxResults
	if limit <= 0 || limit > MaxSearchResults {
		limit = MaxSearchResults
	}
	return cleanQuery, allowedDomains, limit, nil
}

func matchesAnyDomain(host string, domains []string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func sanitizeSnippetText(raw string, maxChars int) string {
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			continue
		}
		b.WriteRune(r)
	}
	collapsed := strings.Join(strings.Fields(b.String()), " ")
	runes := []rune(collapsed)
	if len(runes) > maxChars {
		return string(runes[:maxChars-3]) + "..."
	}
	return collapsed
}
