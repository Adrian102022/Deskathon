package browser

import (
	"fmt"
	"net/http"
	"strings"
)

const (
	// MaxDownloadBytes matches public.artifacts byte_size upper limit (15 MB).
	MaxDownloadBytes = 15_000_000
	// MaxCaptureBytes bounds screenshot PNG payloads transferred from browser-worker.
	MaxCaptureBytes = 10_000_000
	// MaxJSONResponseBytes bounds control-plane JSON responses from browser-worker.
	MaxJSONResponseBytes = 512 * 1024
	// MaxExtractChars enforces the read-only text extraction cap per operation.
	MaxExtractChars = 5000
)

// APIError represents an error returned by the internal browser-worker HTTP service.
// It never includes the internal authentication token.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	code := strings.TrimSpace(e.Code)
	msg := strings.TrimSpace(e.Message)
	if code == "" {
		code = http.StatusText(e.StatusCode)
	}
	if msg == "" {
		return fmt.Sprintf("browser-worker HTTP %d (%s)", e.StatusCode, code)
	}
	return fmt.Sprintf("browser-worker HTTP %d (%s): %s", e.StatusCode, code, msg)
}

// HealthStatus mirrors GET /healthz.
type HealthStatus struct {
	OK             bool `json:"ok"`
	BrowserReady   bool `json:"browser_ready"`
	ActiveSessions int  `json:"active_sessions"`
	MaxSessions    int  `json:"max_sessions"`
}

// CreateSessionRequest mirrors POST /v1/sessions.
type CreateSessionRequest struct {
	RunID          string   `json:"run_id"`
	AllowedDomains []string `json:"allowed_domains,omitempty"`
	TimeoutMS      int      `json:"timeout_ms,omitempty"`
}

// SessionInfo mirrors the 201 response from POST /v1/sessions.
type SessionInfo struct {
	SessionID      string   `json:"session_id"`
	RunID          string   `json:"run_id"`
	AllowedDomains []string `json:"allowed_domains"`
	ExpiresAt      string   `json:"expires_at"`
}

// NavigateRequest mirrors POST /v1/sessions/:id/navigate.
type NavigateRequest struct {
	URL       string `json:"url"`
	WaitUntil string `json:"wait_until,omitempty"`
}

// NavigateResult mirrors the 200 response from POST /v1/sessions/:id/navigate.
type NavigateResult struct {
	FinalURL          string   `json:"final_url"`
	Status            int      `json:"status"`
	Title             string   `json:"title"`
	FetchedAt         string   `json:"fetched_at"`
	RedirectChain     []string `json:"redirect_chain"`
	CaptchaDetected   bool     `json:"captcha_detected"`
	CaptchaIndicators []string `json:"captcha_indicators"`
}

// InspectRequest mirrors POST /v1/sessions/:id/inspect.
type InspectRequest struct {
	IncludeLinks *bool `json:"include_links,omitempty"`
	IncludeForms *bool `json:"include_forms,omitempty"`
	MaxLinks     int   `json:"max_links,omitempty"`
	MaxHeadings  int   `json:"max_headings,omitempty"`
}

// PageHeading describes a visible heading extracted by browser-worker.
type PageHeading struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

// PageSectionSummary describes a visible semantic section landmark.
type PageSectionSummary struct {
	Tag   string `json:"tag"`
	Title string `json:"title"`
}

// PageLink describes an allowlisted hyperlink on the inspected page.
type PageLink struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// FormFieldStructure describes form field metadata without ever exposing private values.
type FormFieldStructure struct {
	Name        string `json:"name"`
	ID          string `json:"id"`
	Type        string `json:"type"`
	Label       string `json:"label"`
	Required    bool   `json:"required"`
	Placeholder string `json:"placeholder"`
}

// FormStructure describes a form's metadata on the page (read-only).
type FormStructure struct {
	Action  string               `json:"action"`
	Method  string               `json:"method"`
	Fields  []FormFieldStructure `json:"fields"`
	Buttons []string             `json:"buttons"`
}

// InspectResult mirrors POST /v1/sessions/:id/inspect.
type InspectResult struct {
	URL                 string               `json:"url"`
	Title               string               `json:"title"`
	InspectedAt         string               `json:"inspected_at"`
	Headings            []PageHeading        `json:"headings"`
	Sections            []PageSectionSummary `json:"sections"`
	Links               []PageLink           `json:"links"`
	Forms               []FormStructure      `json:"forms"`
	CaptchaDetected     bool                 `json:"captcha_detected"`
	CaptchaIndicators   []string             `json:"captcha_indicators"`
	UntrustedWebContent bool                 `json:"untrusted_web_content"`
	SecurityNote        string               `json:"security_note"`
}

// ExtractRequest mirrors POST /v1/sessions/:id/extract.
// CSS selectors and scripts are intentionally absent from this schema.
type ExtractRequest struct {
	Section  string `json:"section,omitempty"`
	MaxChars int    `json:"max_chars,omitempty"`
}

// ExtractResult mirrors POST /v1/sessions/:id/extract.
type ExtractResult struct {
	URL                 string `json:"url"`
	Title               string `json:"title"`
	Section             string `json:"section"`
	ExtractedAt         string `json:"extracted_at"`
	Text                string `json:"text"`
	Truncated           bool   `json:"truncated"`
	CaptchaDetected     bool   `json:"captcha_detected"`
	UntrustedWebContent bool   `json:"untrusted_web_content"`
	SecurityNote        string `json:"security_note"`
}

// CaptureRequest mirrors POST /v1/sessions/:id/capture.
type CaptureRequest struct {
	FullPage bool `json:"full_page"`
}

// CaptureResult holds the verified binary PNG screenshot streamed from browser-worker.
type CaptureResult struct {
	URL        string
	CapturedAt string
	MediaType  string
	SHA256     string
	ByteSize   int
	Data       []byte
}

// DownloadRequest mirrors POST /v1/sessions/:id/download.
type DownloadRequest struct {
	URL string `json:"url"`
}

// DownloadResult holds the verified binary document streamed from browser-worker.
type DownloadResult struct {
	FinalURL  string
	FileName  string
	MediaType string
	SHA256    string
	ByteSize  int
	Data      []byte
}
