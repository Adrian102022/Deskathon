package browser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/web"
)

const (
	defaultClientTimeout = 20 * time.Second
	defaultSessionTTL    = 90 * time.Second
	maxSessionTTL        = 90 * time.Second
	sessionExpiryMargin  = 2 * time.Second
	cleanupCloseTimeout  = 5 * time.Second
)

// Sentinel errors for clear security and operational classification.
var (
	ErrInvalidResponse = errors.New("browser: respuesta inválida del browser-worker")
	ErrPayloadTooLarge = errors.New("browser: respuesta supera el tamaño máximo permitido")
	ErrInvalidMedia    = errors.New("browser: tipo de archivo o firma binaria no permitida")
	ErrNoActiveSession = errors.New("browser: no hay una sesión activa de navegación; navega primero a una URL autorizada")
	ErrSessionMismatch = errors.New("browser: intento de acceso a sesión perteneciente a otro expediente o propietario")
)

// ClientConfig configures the typed HTTP client talking to the internal browser-worker service.
type ClientConfig struct {
	BaseURL        string
	InternalToken  string
	Timeout        time.Duration
	MaxJSONBytes   int64
	MaxCaptureSize int64
	MaxDownload    int64
	HTTPClient     *http.Client
}

// Client communicates with the internal TypeScript/Playwright browser-worker over HTTP.
// X-Internal-Token is attached strictly server-side and never exposed to logs, models, or users.
type Client struct {
	baseURL        string
	internalToken  string
	timeout        time.Duration
	maxJSONBytes   int64
	maxCaptureSize int64
	maxDownload    int64
	httpClient     *http.Client
}

// NewClient constructs a validated browser-worker HTTP client.
func NewClient(cfg ClientConfig) (*Client, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, errors.New("browser: BaseURL es obligatorio")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("browser: BaseURL debe ser una URL http o https válida")
	}

	token := strings.TrimSpace(cfg.InternalToken)
	if len(token) < 16 {
		return nil, errors.New("browser: InternalToken es obligatorio (mínimo 16 caracteres)")
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultClientTimeout
	}
	maxJSON := cfg.MaxJSONBytes
	if maxJSON <= 0 {
		maxJSON = MaxJSONResponseBytes
	}
	maxCapture := cfg.MaxCaptureSize
	if maxCapture <= 0 {
		maxCapture = MaxCaptureBytes
	}
	maxDownload := cfg.MaxDownload
	if maxDownload <= 0 {
		maxDownload = MaxDownloadBytes
	}

	var hc *http.Client
	if cfg.HTTPClient != nil {
		// Copy client to enforce CheckRedirect without mutating caller's client.
		copied := *cfg.HTTPClient
		copied.CheckRedirect = denyRedirects
		if copied.Timeout == 0 {
			copied.Timeout = timeout
		}
		hc = &copied
	} else {
		hc = &http.Client{
			Timeout:       timeout,
			CheckRedirect: denyRedirects,
		}
	}

	return &Client{
		baseURL:        baseURL,
		internalToken:  token,
		timeout:        timeout,
		maxJSONBytes:   maxJSON,
		maxCaptureSize: maxCapture,
		maxDownload:    maxDownload,
		httpClient:     hc,
	}, nil
}

func denyRedirects(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

// LogValue ensures InternalToken is never serialized into structured logs.
func (c *Client) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("base_url", c.baseURL),
		slog.Duration("timeout", c.timeout),
		slog.Bool("has_internal_token", c.internalToken != ""),
	)
}

// Health queries GET /healthz without X-Internal-Token.
func (c *Client) Health(ctx context.Context) (HealthStatus, error) {
	reqCtx, cancel := withBoundedTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+"/healthz", nil)
	if err != nil {
		return HealthStatus{}, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return HealthStatus{}, err
	}
	defer resp.Body.Close()

	var status HealthStatus
	if err := c.decodeJSONResponse(resp, http.StatusOK, &status); err != nil {
		return HealthStatus{}, err
	}
	return status, nil
}

// CreateSession opens an isolated browser session via POST /v1/sessions.
func (c *Client) CreateSession(ctx context.Context, input CreateSessionRequest) (SessionInfo, error) {
	runID, err := domain.ValidateUUID(input.RunID)
	if err != nil {
		return SessionInfo{}, fmt.Errorf("%w: run_id inválido", domain.ErrInvalidInput)
	}
	input.RunID = runID

	var out SessionInfo
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions", input, http.StatusCreated, &out); err != nil {
		return SessionInfo{}, err
	}
	if _, err := domain.ValidateUUID(out.SessionID); err != nil {
		return SessionInfo{}, fmt.Errorf("%w: session_id inválido", ErrInvalidResponse)
	}
	if strings.TrimSpace(out.ExpiresAt) == "" {
		return SessionInfo{}, fmt.Errorf("%w: expires_at ausente", ErrInvalidResponse)
	}
	if _, err := time.Parse(time.RFC3339Nano, out.ExpiresAt); err != nil {
		return SessionInfo{}, fmt.Errorf("%w: expires_at inválido", ErrInvalidResponse)
	}
	return out, nil
}

// Navigate opens an allowlisted HTTPS URL inside sessionID via POST /v1/sessions/:id/navigate.
func (c *Client) Navigate(ctx context.Context, sessionID string, input NavigateRequest) (NavigateResult, error) {
	sid, err := domain.ValidateUUID(sessionID)
	if err != nil {
		return NavigateResult{}, fmt.Errorf("%w: session_id inválido", domain.ErrInvalidInput)
	}
	var out NavigateResult
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/"+sid+"/navigate", input, http.StatusOK, &out); err != nil {
		return NavigateResult{}, err
	}
	if strings.TrimSpace(out.FinalURL) == "" || out.Status < 100 || out.Status > 599 {
		return NavigateResult{}, fmt.Errorf("%w: respuesta de navegación incompleta", ErrInvalidResponse)
	}
	return out, nil
}

// Inspect reads visible page structure without form values via POST /v1/sessions/:id/inspect.
func (c *Client) Inspect(ctx context.Context, sessionID string, input InspectRequest) (InspectResult, error) {
	sid, err := domain.ValidateUUID(sessionID)
	if err != nil {
		return InspectResult{}, fmt.Errorf("%w: session_id inválido", domain.ErrInvalidInput)
	}
	var out InspectResult
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/"+sid+"/inspect", input, http.StatusOK, &out); err != nil {
		return InspectResult{}, err
	}
	if strings.TrimSpace(out.URL) == "" {
		return InspectResult{}, fmt.Errorf("%w: url ausente en inspección", ErrInvalidResponse)
	}
	// Always enforce untrusted marker regardless of upstream serialization.
	out.UntrustedWebContent = true
	return out, nil
}

// Extract retrieves bounded visible text via POST /v1/sessions/:id/extract.
func (c *Client) Extract(ctx context.Context, sessionID string, input ExtractRequest) (ExtractResult, error) {
	sid, err := domain.ValidateUUID(sessionID)
	if err != nil {
		return ExtractResult{}, fmt.Errorf("%w: session_id inválido", domain.ErrInvalidInput)
	}
	var out ExtractResult
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/"+sid+"/extract", input, http.StatusOK, &out); err != nil {
		return ExtractResult{}, err
	}
	if strings.TrimSpace(out.URL) == "" {
		return ExtractResult{}, fmt.Errorf("%w: url ausente en extracción", ErrInvalidResponse)
	}
	if len([]rune(out.Text)) > MaxExtractChars {
		runes := []rune(out.Text)
		out.Text = string(runes[:MaxExtractChars])
		out.Truncated = true
	}
	out.UntrustedWebContent = true
	return out, nil
}

// Capture streams a binary PNG screenshot from POST /v1/sessions/:id/capture and validates magic bytes + SHA-256.
func (c *Client) Capture(ctx context.Context, sessionID string, input CaptureRequest) (CaptureResult, error) {
	sid, err := domain.ValidateUUID(sessionID)
	if err != nil {
		return CaptureResult{}, fmt.Errorf("%w: session_id inválido", domain.ErrInvalidInput)
	}

	data, shaHex, hdr, err := c.doBinaryStream(ctx, "/v1/sessions/"+sid+"/capture", input, c.maxCaptureSize)
	if err != nil {
		return CaptureResult{}, err
	}

	mediaType := normalizeMediaType(hdr.Get("Content-Type"))
	detected := detectAllowedBinaryMagic(data)
	if mediaType != "image/png" || detected != "image/png" {
		return CaptureResult{}, fmt.Errorf("%w: la captura debe ser una imagen PNG válida", ErrInvalidMedia)
	}
	if expectedSHA := strings.ToLower(strings.TrimSpace(hdr.Get("X-Content-SHA256"))); expectedSHA != "" && expectedSHA != shaHex {
		return CaptureResult{}, fmt.Errorf("%w: el hash SHA-256 de la captura no coincide", ErrInvalidResponse)
	}

	return CaptureResult{
		URL:        strings.TrimSpace(hdr.Get("X-Page-URL")),
		CapturedAt: strings.TrimSpace(hdr.Get("X-Captured-At")),
		MediaType:  "image/png",
		SHA256:     shaHex,
		ByteSize:   len(data),
		Data:       data,
	}, nil
}

// Download streams an allowlisted binary document (PDF/PNG/JPEG, <= 15 MB) from POST /v1/sessions/:id/download
// and independently verifies MIME type, magic bytes, size cap, and SHA-256 checksum.
func (c *Client) Download(ctx context.Context, sessionID string, input DownloadRequest) (DownloadResult, error) {
	sid, err := domain.ValidateUUID(sessionID)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("%w: session_id inválido", domain.ErrInvalidInput)
	}

	data, shaHex, hdr, err := c.doBinaryStream(ctx, "/v1/sessions/"+sid+"/download", input, c.maxDownload)
	if err != nil {
		return DownloadResult{}, err
	}

	mediaType := normalizeMediaType(hdr.Get("Content-Type"))
	detected := detectAllowedBinaryMagic(data)
	if detected == "" || mediaType != detected {
		return DownloadResult{}, fmt.Errorf("%w: solo se permiten archivos PDF, PNG o JPEG con firma binaria válida", ErrInvalidMedia)
	}
	if expectedSHA := strings.ToLower(strings.TrimSpace(hdr.Get("X-Content-SHA256"))); expectedSHA != "" && expectedSHA != shaHex {
		return DownloadResult{}, fmt.Errorf("%w: el hash SHA-256 del documento descargado no coincide", ErrInvalidResponse)
	}

	finalURL := strings.TrimSpace(hdr.Get("X-Final-URL"))
	if finalURL == "" {
		finalURL = strings.TrimSpace(input.URL)
	}
	fileName := sanitizeDownloadedFileName(hdr.Get("X-File-Name"), detected)

	return DownloadResult{
		FinalURL:  finalURL,
		FileName:  fileName,
		MediaType: detected,
		SHA256:    shaHex,
		ByteSize:  len(data),
		Data:      data,
	}, nil
}

// CloseSession terminates sessionID via DELETE /v1/sessions/:id.
// A 404 (already expired or closed) is treated as idempotent success.
func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	sid, err := domain.ValidateUUID(sessionID)
	if err != nil {
		return fmt.Errorf("%w: session_id inválido", domain.ErrInvalidInput)
	}
	reqCtx, cancel := withBoundedTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodDelete, c.baseURL+"/v1/sessions/"+sid, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Internal-Token", c.internalToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	return c.parseAPIError(resp)
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, body any, expectedStatus int, dst any) error {
	reqCtx, cancel := withBoundedTimeout(ctx, c.timeout)
	defer cancel()

	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("browser: error serializando solicitud: %w", err)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, c.baseURL+endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Internal-Token", c.internalToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return c.decodeJSONResponse(resp, expectedStatus, dst)
}

func (c *Client) decodeJSONResponse(resp *http.Response, expectedStatus int, dst any) error {
	if resp.StatusCode != expectedStatus {
		return c.parseAPIError(resp)
	}
	limited, err := readBounded(resp.Body, c.maxJSONBytes)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(limited)) == 0 {
		return fmt.Errorf("%w: cuerpo JSON vacío", ErrInvalidResponse)
	}
	if err := json.Unmarshal(limited, dst); err != nil {
		return fmt.Errorf("%w: JSON malformado: %v", ErrInvalidResponse, err)
	}
	return nil
}

// doBinaryStream streams the HTTP response body directly through a bounded reader and SHA-256 hasher,
// avoiding uncontrolled memory allocation on oversized responses.
func (c *Client) doBinaryStream(ctx context.Context, endpoint string, body any, maxBytes int64) ([]byte, string, http.Header, error) {
	reqCtx, cancel := withBoundedTimeout(ctx, c.timeout)
	defer cancel()

	payload, err := json.Marshal(body)
	if err != nil {
		return nil, "", nil, fmt.Errorf("browser: error serializando solicitud: %w", err)
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Token", c.internalToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", nil, c.parseAPIError(resp)
	}
	if resp.ContentLength > maxBytes {
		return nil, "", nil, fmt.Errorf("%w: Content-Length=%d supera el límite de %d bytes", ErrPayloadTooLarge, resp.ContentLength, maxBytes)
	}

	hasher := sha256.New()
	var buf bytes.Buffer
	if resp.ContentLength > 0 && resp.ContentLength <= maxBytes {
		buf.Grow(int(resp.ContentLength))
	}

	tee := io.TeeReader(io.LimitReader(resp.Body, maxBytes+1), hasher)
	n, err := io.Copy(&buf, tee)
	if err != nil {
		return nil, "", nil, fmt.Errorf("browser: error leyendo flujo binario: %w", err)
	}
	if n > maxBytes {
		return nil, "", nil, fmt.Errorf("%w: el archivo supera el límite máximo de %d bytes", ErrPayloadTooLarge, maxBytes)
	}
	if n == 0 {
		return nil, "", nil, fmt.Errorf("%w: respuesta binaria vacía", ErrInvalidResponse)
	}

	return buf.Bytes(), hex.EncodeToString(hasher.Sum(nil)), resp.Header.Clone(), nil
}

func (c *Client) parseAPIError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	apiErr := &APIError{
		StatusCode: resp.StatusCode,
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && (envelope.Error.Code != "" || envelope.Error.Message != "") {
		apiErr.Code = envelope.Error.Code
		apiErr.Message = envelope.Error.Message
	} else {
		apiErr.Code = strings.ToLower(strings.ReplaceAll(http.StatusText(resp.StatusCode), " ", "_"))
		apiErr.Message = "Error comunicándose con el servicio de navegación interno."
	}
	return apiErr
}

func readBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: supera %d bytes", ErrPayloadTooLarge, maxBytes)
	}
	return data, nil
}

func withBoundedTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= timeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func normalizeMediaType(raw string) string {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(raw))
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.Split(raw, ";")[0]))
	}
	return strings.ToLower(strings.TrimSpace(mediaType))
}

func detectAllowedBinaryMagic(data []byte) string {
	if len(data) >= 5 && bytes.Equal(data[:5], []byte("%PDF-")) {
		return "application/pdf"
	}
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	return ""
}

func sanitizeDownloadedFileName(raw, mediaType string) string {
	ext := ".pdf"
	switch mediaType {
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	}
	base := path.Base(strings.TrimSpace(raw))
	if base == "" || base == "." || base == "/" {
		base = "documento-oficial" + ext
	}
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	clean := strings.Trim(b.String(), ".-_")
	if clean == "" {
		clean = "documento-oficial"
	}
	lower := strings.ToLower(clean)
	switch mediaType {
	case "application/pdf":
		if !strings.HasSuffix(lower, ".pdf") {
			clean += ".pdf"
		}
	case "image/png":
		if !strings.HasSuffix(lower, ".png") {
			clean += ".png"
		}
	case "image/jpeg":
		if !strings.HasSuffix(lower, ".jpg") && !strings.HasSuffix(lower, ".jpeg") {
			clean += ".jpg"
		}
	}
	if len(clean) > 160 {
		clean = clean[:160-len(ext)] + ext
	}
	return clean
}

// SessionScope identifies the immutable owner/case/run boundary for one browser session.
type SessionScope struct {
	CaseID  string
	OwnerID string
	RunID   string
}

type managedSession struct {
	scope     SessionScope
	sessionID string
	expiresAt time.Time
	mu        sync.Mutex
}

// RunSessionManager enforces one isolated browser session per active run_id:
// - Lazily creates a session with the backend's authoritative DomainPolicy allowlist.
// - Reuses the same session across tool calls within the same run until TTL expiry.
// - Prevents cross-case/cross-owner access even if callers supply mismatched metadata.
// - Guarantees cleanup via CloseRunSession (safe even on canceled run contexts) and CloseAll.
type RunSessionManager struct {
	client     *Client
	policy     *web.DomainPolicy
	sessionTTL time.Duration
	opTimeout  time.Duration
	now        func() time.Time

	mu       sync.Mutex
	sessions map[string]*managedSession
}

// NewRunSessionManager builds a per-run browser session coordinator.
func NewRunSessionManager(client *Client, policy *web.DomainPolicy, sessionTTL, opTimeout time.Duration) (*RunSessionManager, error) {
	if client == nil {
		return nil, errors.New("browser: client es obligatorio")
	}
	if policy == nil {
		return nil, errors.New("browser: policy es obligatoria")
	}
	if sessionTTL <= 0 || sessionTTL > maxSessionTTL {
		sessionTTL = defaultSessionTTL
	}
	if opTimeout <= 0 {
		opTimeout = defaultClientTimeout
	}
	return &RunSessionManager{
		client:     client,
		policy:     policy,
		sessionTTL: sessionTTL,
		opTimeout:  opTimeout,
		now:        time.Now,
		sessions:   make(map[string]*managedSession),
	}, nil
}

// Client exposes the underlying typed HTTP client for read-only health diagnostics.
func (m *RunSessionManager) Client() *Client {
	return m.client
}

// ActiveCount reports currently tracked run sessions (useful for testing cleanup).
func (m *RunSessionManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Navigate lazily acquires or reuses the run's isolated session and navigates to rawURL.
func (m *RunSessionManager) Navigate(ctx context.Context, scope SessionScope, rawURL, waitUntil string) (NavigateResult, error) {
	entry, err := m.ensureSession(ctx, scope, true)
	if err != nil {
		return NavigateResult{}, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()

	if err := m.refreshIfExpiredLocked(ctx, entry); err != nil {
		return NavigateResult{}, err
	}
	res, err := m.client.Navigate(ctx, entry.sessionID, NavigateRequest{
		URL:       rawURL,
		WaitUntil: waitUntil,
	})
	if isSessionExpiredAPIError(err) {
		// Session expired remotely; recreate once cleanly and retry navigation.
		if recErr := m.recreateSessionLocked(ctx, entry); recErr != nil {
			return NavigateResult{}, recErr
		}
		return m.client.Navigate(ctx, entry.sessionID, NavigateRequest{
			URL:       rawURL,
			WaitUntil: waitUntil,
		})
	}
	return res, err
}

// Inspect inspects the currently loaded page inside the run's active session.
func (m *RunSessionManager) Inspect(ctx context.Context, scope SessionScope, req InspectRequest) (InspectResult, error) {
	entry, err := m.ensureSession(ctx, scope, false)
	if err != nil {
		return InspectResult{}, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()

	if m.isExpired(entry.expiresAt) {
		return InspectResult{}, fmt.Errorf("%w: la sesión de navegación expiró; navega nuevamente a la URL oficial", ErrNoActiveSession)
	}
	return m.client.Inspect(ctx, entry.sessionID, req)
}

// Extract extracts visible text from the currently loaded page inside the run's active session.
func (m *RunSessionManager) Extract(ctx context.Context, scope SessionScope, req ExtractRequest) (ExtractResult, error) {
	entry, err := m.ensureSession(ctx, scope, false)
	if err != nil {
		return ExtractResult{}, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()

	if m.isExpired(entry.expiresAt) {
		return ExtractResult{}, fmt.Errorf("%w: la sesión de navegación expiró; navega nuevamente a la URL oficial", ErrNoActiveSession)
	}
	return m.client.Extract(ctx, entry.sessionID, req)
}

// Capture takes a binary PNG screenshot of the currently loaded page in the run's active session.
func (m *RunSessionManager) Capture(ctx context.Context, scope SessionScope, fullPage bool) (CaptureResult, error) {
	entry, err := m.ensureSession(ctx, scope, false)
	if err != nil {
		return CaptureResult{}, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()

	if m.isExpired(entry.expiresAt) {
		return CaptureResult{}, fmt.Errorf("%w: la sesión de navegación expiró; navega nuevamente a la URL oficial", ErrNoActiveSession)
	}
	return m.client.Capture(ctx, entry.sessionID, CaptureRequest{FullPage: fullPage})
}

// Download lazily acquires or reuses the run's isolated session and downloads an allowlisted document.
func (m *RunSessionManager) Download(ctx context.Context, scope SessionScope, rawURL string) (DownloadResult, error) {
	entry, err := m.ensureSession(ctx, scope, true)
	if err != nil {
		return DownloadResult{}, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()

	if err := m.refreshIfExpiredLocked(ctx, entry); err != nil {
		return DownloadResult{}, err
	}
	res, err := m.client.Download(ctx, entry.sessionID, DownloadRequest{URL: rawURL})
	if isSessionExpiredAPIError(err) {
		if recErr := m.recreateSessionLocked(ctx, entry); recErr != nil {
			return DownloadResult{}, recErr
		}
		return m.client.Download(ctx, entry.sessionID, DownloadRequest{URL: rawURL})
	}
	return res, err
}

// CloseRunSession closes and removes any browser session associated with runID.
// Uses context.WithoutCancel + bounded timeout so cleanup still succeeds after run cancellation or fencing loss.
func (m *RunSessionManager) CloseRunSession(ctx context.Context, runID string) error {
	normRunID, err := domain.ValidateUUID(runID)
	if err != nil {
		return nil
	}

	m.mu.Lock()
	entry, ok := m.sessions[normRunID]
	if ok {
		delete(m.sessions, normRunID)
	}
	m.mu.Unlock()
	if !ok || entry == nil {
		return nil
	}

	entry.mu.Lock()
	sid := entry.sessionID
	entry.sessionID = ""
	entry.mu.Unlock()

	if sid == "" {
		return nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupCloseTimeout)
	defer cancel()
	return m.client.CloseSession(cleanupCtx, sid)
}

// CloseAll terminates every tracked browser session during graceful engine shutdown.
func (m *RunSessionManager) CloseAll(ctx context.Context) error {
	m.mu.Lock()
	runIDs := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		runIDs = append(runIDs, id)
	}
	m.mu.Unlock()

	var firstErr error
	for _, id := range runIDs {
		if err := m.CloseRunSession(ctx, id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *RunSessionManager) ensureSession(ctx context.Context, scope SessionScope, createIfMissing bool) (*managedSession, error) {
	normCase, err := domain.ValidateUUID(scope.CaseID)
	if err != nil {
		return nil, fmt.Errorf("%w: case_id inválido", domain.ErrInvalidInput)
	}
	normOwner, err := domain.ValidateUUID(scope.OwnerID)
	if err != nil {
		return nil, fmt.Errorf("%w: owner_id inválido", domain.ErrUnauthorized)
	}
	normRun, err := domain.ValidateUUID(scope.RunID)
	if err != nil {
		return nil, fmt.Errorf("%w: run_id inválido", domain.ErrInvalidInput)
	}
	normScope := SessionScope{CaseID: normCase, OwnerID: normOwner, RunID: normRun}

	m.mu.Lock()
	existing, ok := m.sessions[normRun]
	if ok {
		if existing.scope.CaseID != normScope.CaseID || existing.scope.OwnerID != normScope.OwnerID {
			m.mu.Unlock()
			return nil, fmt.Errorf("%w: %w", domain.ErrForbidden, ErrSessionMismatch)
		}
		m.mu.Unlock()
		return existing, nil
	}
	if !createIfMissing {
		m.mu.Unlock()
		return nil, ErrNoActiveSession
	}
	// Reserve entry for this run_id so concurrent calls within the same run share one session cleanly.
	entry := &managedSession{scope: normScope}
	m.sessions[normRun] = entry
	m.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.sessionID != "" {
		return entry, nil
	}
	if err := m.recreateSessionLocked(ctx, entry); err != nil {
		m.mu.Lock()
		if cur, still := m.sessions[normRun]; still && cur == entry {
			delete(m.sessions, normRun)
		}
		m.mu.Unlock()
		return nil, err
	}
	return entry, nil
}

func (m *RunSessionManager) refreshIfExpiredLocked(ctx context.Context, entry *managedSession) error {
	if entry.sessionID == "" || m.isExpired(entry.expiresAt) {
		return m.recreateSessionLocked(ctx, entry)
	}
	return nil
}

func (m *RunSessionManager) recreateSessionLocked(ctx context.Context, entry *managedSession) error {
	oldSID := entry.sessionID
	entry.sessionID = ""
	if oldSID != "" {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupCloseTimeout)
		_ = m.client.CloseSession(closeCtx, oldSID)
		cancel()
	}

	timeoutMS := int(m.opTimeout.Milliseconds())
	if timeoutMS < 1000 {
		timeoutMS = 1000
	}
	if timeoutMS > 30000 {
		timeoutMS = 30000
	}

	info, err := m.client.CreateSession(ctx, CreateSessionRequest{
		RunID:          entry.scope.RunID,
		AllowedDomains: m.policy.AllowedDomains(),
		TimeoutMS:      timeoutMS,
	})
	if err != nil {
		return err
	}
	exp, err := time.Parse(time.RFC3339Nano, info.ExpiresAt)
	if err != nil {
		exp = m.now().Add(m.sessionTTL)
	}
	maxAllowedExp := m.now().Add(m.sessionTTL)
	if exp.After(maxAllowedExp) {
		exp = maxAllowedExp
	}
	entry.sessionID = info.SessionID
	entry.expiresAt = exp
	return nil
}

func (m *RunSessionManager) isExpired(expiresAt time.Time) bool {
	if expiresAt.IsZero() {
		return true
	}
	return !m.now().Add(sessionExpiryMargin).Before(expiresAt)
}

func isSessionExpiredAPIError(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusNotFound && (apiErr.Code == "session_not_found" || apiErr.Code == "session_expired")
	}
	return false
}
