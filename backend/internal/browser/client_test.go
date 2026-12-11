package browser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/web"
)

const testInternalToken = "secret-internal-token-do-not-leak-012345"

var (
	samplePNG = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52}
	samplePDF = []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	fakeEXE   = []byte("MZ\x90\x00\x03\x00\x00\x00fake-executable")
)

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestClient_AuthHealthNavigationExtractCaptureDownloadAndCleanup(t *testing.T) {
	const (
		runID     = "11111111-1111-4111-8111-111111111111"
		sessionID = "22222222-2222-4222-8222-222222222222"
	)

	var (
		closedCount atomic.Int32
		authChecked atomic.Int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
			if r.Header.Get("X-Internal-Token") != "" {
				t.Errorf("/healthz should not require or send X-Internal-Token")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"browser_ready":true,"active_sessions":0,"max_sessions":2}`))
			return
		}

		if r.Header.Get("X-Internal-Token") != testInternalToken {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"Token interno ausente o inválido."}}`))
			return
		}
		authChecked.Add(1)

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(SessionInfo{
				SessionID:      sessionID,
				RunID:          runID,
				AllowedDomains: []string{"gob.mx"},
				ExpiresAt:      time.Now().Add(90 * time.Second).UTC().Format(time.RFC3339Nano),
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions/"+sessionID+"/navigate":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(NavigateResult{
				FinalURL:        "https://www.gob.mx/pasaporte",
				Status:          200,
				Title:           "Pasaporte Mexicano",
				FetchedAt:       time.Now().UTC().Format(time.RFC3339Nano),
				RedirectChain:   []string{},
				CaptchaDetected: false,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions/"+sessionID+"/inspect":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(InspectResult{
				URL:                 "https://www.gob.mx/pasaporte",
				Title:               "Pasaporte Mexicano",
				InspectedAt:         time.Now().UTC().Format(time.RFC3339Nano),
				Headings:            []PageHeading{{Level: "h1", Text: "Pasaporte por primera vez"}},
				Links:               []PageLink{{Text: "Formato", URL: "https://www.gob.mx/pasaporte/formato.pdf"}},
				UntrustedWebContent: true,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions/"+sessionID+"/extract":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ExtractResult{
				URL:                 "https://www.gob.mx/pasaporte",
				Title:               "Pasaporte Mexicano",
				Section:             "main",
				ExtractedAt:         time.Now().UTC().Format(time.RFC3339Nano),
				Text:                "Acta de nacimiento certificada e INE vigente.",
				Truncated:           false,
				UntrustedWebContent: true,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions/"+sessionID+"/capture":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("X-Content-SHA256", sha256Hex(samplePNG))
			w.Header().Set("X-Page-URL", "https://www.gob.mx/pasaporte")
			w.Header().Set("X-Captured-At", time.Now().UTC().Format(time.RFC3339Nano))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(samplePNG)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions/"+sessionID+"/download":
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("X-Content-SHA256", sha256Hex(samplePDF))
			w.Header().Set("X-Final-URL", "https://www.gob.mx/pasaporte/formato.pdf")
			w.Header().Set("X-File-Name", "formato.pdf")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(samplePDF)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/sessions/"+sessionID:
			closedCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"closed":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		BaseURL:       srv.URL,
		InternalToken: testInternalToken,
		Timeout:       5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	// Verify LogValue never leaks InternalToken.
	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("client_check", slog.Any("client", client))
	if strings.Contains(logBuf.String(), testInternalToken) {
		t.Fatalf("Client.LogValue leaked internal token!")
	}

	ctx := context.Background()
	h, err := client.Health(ctx)
	if err != nil || !h.OK || !h.BrowserReady {
		t.Fatalf("Health failed: %+v, err=%v", h, err)
	}

	sess, err := client.CreateSession(ctx, CreateSessionRequest{RunID: runID, AllowedDomains: []string{"gob.mx"}})
	if err != nil || sess.SessionID != sessionID {
		t.Fatalf("CreateSession failed: %+v, err=%v", sess, err)
	}

	nav, err := client.Navigate(ctx, sess.SessionID, NavigateRequest{URL: "https://www.gob.mx/pasaporte"})
	if err != nil || nav.FinalURL != "https://www.gob.mx/pasaporte" {
		t.Fatalf("Navigate failed: %+v, err=%v", nav, err)
	}

	ins, err := client.Inspect(ctx, sess.SessionID, InspectRequest{})
	if err != nil || !ins.UntrustedWebContent || len(ins.Headings) != 1 {
		t.Fatalf("Inspect failed: %+v, err=%v", ins, err)
	}

	ext, err := client.Extract(ctx, sess.SessionID, ExtractRequest{Section: "main", MaxChars: 5000})
	if err != nil || !ext.UntrustedWebContent || !strings.Contains(ext.Text, "Acta de nacimiento") {
		t.Fatalf("Extract failed: %+v, err=%v", ext, err)
	}

	capRes, err := client.Capture(ctx, sess.SessionID, CaptureRequest{FullPage: false})
	if err != nil || capRes.MediaType != "image/png" || capRes.SHA256 != sha256Hex(samplePNG) {
		t.Fatalf("Capture failed: %+v, err=%v", capRes, err)
	}

	dlRes, err := client.Download(ctx, sess.SessionID, DownloadRequest{URL: "https://www.gob.mx/pasaporte/formato.pdf"})
	if err != nil || dlRes.MediaType != "application/pdf" || dlRes.FileName != "formato.pdf" || dlRes.SHA256 != sha256Hex(samplePDF) {
		t.Fatalf("Download failed: %+v, err=%v", dlRes, err)
	}

	if err := client.CloseSession(ctx, sess.SessionID); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}
	if closedCount.Load() != 1 || authChecked.Load() != 7 {
		t.Fatalf("unexpected server call counts: closed=%d auth=%d", closedCount.Load(), authChecked.Load())
	}
}

func TestClient_ErrorsInvalidResponsesTimeoutsAndBinaryValidation(t *testing.T) {
	const sid = "33333333-3333-4333-8333-333333333333"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions":
			// Invalid JSON response.
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{not-valid-json`))
		case "/v1/sessions/" + sid + "/navigate":
			// Slow response to test strict timeout.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(400 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			}
		case "/v1/sessions/" + sid + "/inspect":
			// HTTP 403 error envelope.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"ssrf_blocked","message":"Dominio bloqueado."}}`))
		case "/v1/sessions/" + sid + "/capture":
			// Spoofed PNG (actually EXE bytes) -> must fail magic-bytes check.
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fakeEXE)
		case "/v1/sessions/" + sid + "/download":
			// Oversized payload > MaxDownload (we set tiny cap in test client).
			w.Header().Set("Content-Type", "application/pdf")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(append(append([]byte{}, samplePDF...), bytes.Repeat([]byte("A"), 2048)...))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		BaseURL:       srv.URL,
		InternalToken: testInternalToken,
		Timeout:       120 * time.Millisecond,
		MaxDownload:   512,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// Malformed JSON -> ErrInvalidResponse
	_, err = client.CreateSession(context.Background(), CreateSessionRequest{RunID: "11111111-1111-4111-8111-111111111111"})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse, got %v", err)
	}

	// Timeout -> DeadlineExceeded
	_, err = client.Navigate(context.Background(), sid, NavigateRequest{URL: "https://www.gob.mx/pasaporte"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}

	// HTTP 403 -> APIError without leaking internal token
	_, err = client.Inspect(context.Background(), sid, InspectRequest{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden || apiErr.Code != "ssrf_blocked" {
		t.Fatalf("expected 403 APIError, got %v", err)
	}
	if strings.Contains(err.Error(), testInternalToken) {
		t.Fatalf("APIError leaked internal token!")
	}

	// Spoofed PNG bytes -> ErrInvalidMedia
	_, err = client.Capture(context.Background(), sid, CaptureRequest{})
	if !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia on spoofed PNG, got %v", err)
	}

	// Oversized download -> ErrPayloadTooLarge
	_, err = client.Download(context.Background(), sid, DownloadRequest{URL: "https://www.gob.mx/pasaporte/grande.pdf"})
	if !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge on oversized download, got %v", err)
	}
}

func TestRunSessionManager_LifecycleIsolationTTLAndCanceledContextCleanup(t *testing.T) {
	var (
		mu              sync.Mutex
		createdByRun    = map[string][]string{}
		closedSessions  = map[string]int{}
		nextSessionSeq  int
		sessionIDs      = []string{
			"aaaa1111-1111-4111-8111-111111111111",
			"bbbb2222-2222-4222-8222-222222222222",
			"cccc3333-3333-4333-8333-333333333333",
		}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Internal-Token") != testInternalToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			var req CreateSessionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			sid := sessionIDs[nextSessionSeq%len(sessionIDs)]
			nextSessionSeq++
			createdByRun[req.RunID] = append(createdByRun[req.RunID], sid)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(SessionInfo{
				SessionID:      sid,
				RunID:          req.RunID,
				AllowedDomains: req.AllowedDomains,
				ExpiresAt:      time.Now().Add(60 * time.Second).UTC().Format(time.RFC3339Nano),
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/navigate"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(NavigateResult{
				FinalURL: "https://www.gob.mx/pasaporte",
				Status:   200,
				Title:    "Pasaporte",
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/extract"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ExtractResult{
				URL:                 "https://www.gob.mx/pasaporte",
				Text:                "Requisitos oficiales",
				UntrustedWebContent: true,
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/sessions/"):
			sid := strings.TrimPrefix(r.URL.Path, "/v1/sessions/")
			mu.Lock()
			closedSessions[sid]++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"closed":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{BaseURL: srv.URL, InternalToken: testInternalToken})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	policy, err := web.NewDomainPolicy(web.PolicyConfig{AllowedDomains: []string{"gob.mx"}})
	if err != nil {
		t.Fatalf("NewDomainPolicy: %v", err)
	}
	mgr, err := NewRunSessionManager(client, policy, 60*time.Second, 5*time.Second)
	if err != nil {
		t.Fatalf("NewRunSessionManager: %v", err)
	}

	fakeNow := time.Now()
	mgr.now = func() time.Time { return fakeNow }

	scopeA := SessionScope{
		CaseID:  "10000000-0000-4000-8000-000000000001",
		OwnerID: "20000000-0000-4000-8000-000000000001",
		RunID:   "30000000-0000-4000-8000-000000000001",
	}
	scopeB := SessionScope{
		CaseID:  "10000000-0000-4000-8000-000000000002",
		OwnerID: "20000000-0000-4000-8000-000000000002",
		RunID:   "30000000-0000-4000-8000-000000000002",
	}

	// Extract before navigate must return ErrNoActiveSession (no orphan session created).
	if _, err := mgr.Extract(context.Background(), scopeA, ExtractRequest{Section: "main"}); !errors.Is(err, ErrNoActiveSession) {
		t.Fatalf("expected ErrNoActiveSession, got %v", err)
	}
	if mgr.ActiveCount() != 0 {
		t.Fatalf("expected 0 active sessions, got %d", mgr.ActiveCount())
	}

	// Run A navigates twice -> reuses ONE session.
	if _, err := mgr.Navigate(context.Background(), scopeA, "https://www.gob.mx/pasaporte", "domcontentloaded"); err != nil {
		t.Fatalf("Run A navigate 1 failed: %v", err)
	}
	if _, err := mgr.Extract(context.Background(), scopeA, ExtractRequest{Section: "main"}); err != nil {
		t.Fatalf("Run A extract failed: %v", err)
	}

	// Cross-owner / cross-case hijack attempt with Run A's runID -> MUST be rejected!
	hijack := SessionScope{CaseID: scopeB.CaseID, OwnerID: scopeB.OwnerID, RunID: scopeA.RunID}
	if _, err := mgr.Extract(context.Background(), hijack, ExtractRequest{Section: "main"}); !errors.Is(err, ErrSessionMismatch) {
		t.Fatalf("expected ErrSessionMismatch on cross-case access, got %v", err)
	}

	// Run B gets its own independent session.
	if _, err := mgr.Navigate(context.Background(), scopeB, "https://www.gob.mx/pasaporte", "domcontentloaded"); err != nil {
		t.Fatalf("Run B navigate failed: %v", err)
	}
	if mgr.ActiveCount() != 2 {
		t.Fatalf("expected 2 independent sessions, got %d", mgr.ActiveCount())
	}

	// Advance clock past TTL -> Run A's next navigate closes old session and creates a fresh one.
	fakeNow = fakeNow.Add(65 * time.Second)
	if _, err := mgr.Navigate(context.Background(), scopeA, "https://www.gob.mx/pasaporte", "domcontentloaded"); err != nil {
		t.Fatalf("Run A post-TTL navigate failed: %v", err)
	}

	// CloseRunSession MUST still close remote session even when caller's ctx is ALREADY canceled!
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := mgr.CloseRunSession(canceledCtx, scopeA.RunID); err != nil {
		t.Fatalf("CloseRunSession with canceled ctx failed: %v", err)
	}
	if err := mgr.CloseAll(canceledCtx); err != nil {
		t.Fatalf("CloseAll failed: %v", err)
	}
	if mgr.ActiveCount() != 0 {
		t.Fatalf("expected 0 active sessions after CloseAll, got %d", mgr.ActiveCount())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(createdByRun[scopeA.RunID]) != 2 || len(createdByRun[scopeB.RunID]) != 1 {
		t.Fatalf("unexpected sessions created per run: %+v", createdByRun)
	}
	for _, sid := range sessionIDs {
		if closedSessions[sid] < 1 {
			t.Fatalf("expected session %s to be closed cleanly, closed map=%+v", sid, closedSessions)
		}
	}
}
