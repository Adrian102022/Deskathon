package engine_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/browser"
	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/engine"
	"github.com/Adrian102022/Deskathon/backend/internal/httpapi"
	"github.com/Adrian102022/Deskathon/backend/internal/llm"
	"github.com/Adrian102022/Deskathon/backend/internal/storage"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
	"github.com/Adrian102022/Deskathon/backend/internal/tools"
	"github.com/Adrian102022/Deskathon/backend/internal/web"
)

const mockBrowserToken = "integration-browser-token-32-chars-ok"

type mockBrowserServerState struct {
	mu             sync.Mutex
	sessionsByRun  map[string]string
	activeSessions map[string]string // sessionID -> runID
	closedCount    atomic.Int32
	createCount    atomic.Int32
	navigateDelay  time.Duration
}

func startMockBrowserWorker(t *testing.T, state *mockBrowserServerState) *httptest.Server {
	t.Helper()
	if state.sessionsByRun == nil {
		state.sessionsByRun = make(map[string]string)
	}
	if state.activeSessions == nil {
		state.activeSessions = make(map[string]string)
	}

	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52}
	pngSum := sha256.Sum256(pngBytes)
	pngSHA := hex.EncodeToString(pngSum[:])

	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	pdfSum := sha256.Sum256(pdfBytes)
	pdfSHA := hex.EncodeToString(pdfSum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"browser_ready":true,"active_sessions":0,"max_sessions":4}`))
			return
		}
		if r.Header.Get("X-Internal-Token") != mockBrowserToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"Token inválido."}}`))
			return
		}

		if r.Method == http.MethodPost && r.URL.Path == "/v1/sessions" {
			var req browser.CreateSessionRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			sid := randomUUID(t)
			state.createCount.Add(1)
			state.mu.Lock()
			state.sessionsByRun[req.RunID] = sid
			state.activeSessions[sid] = req.RunID
			state.mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(browser.SessionInfo{
				SessionID:      sid,
				RunID:          req.RunID,
				AllowedDomains: req.AllowedDomains,
				ExpiresAt:      time.Now().Add(90 * time.Second).UTC().Format(time.RFC3339Nano),
			})
			return
		}

		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/sessions/") {
			sid := strings.TrimPrefix(r.URL.Path, "/v1/sessions/")
			state.mu.Lock()
			delete(state.activeSessions, sid)
			state.mu.Unlock()
			state.closedCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"closed":true}`))
			return
		}

		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/sessions/"), "/")
		if len(parts) != 2 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		sid, action := parts[0], parts[1]
		state.mu.Lock()
		_, exists := state.activeSessions[sid]
		state.mu.Unlock()
		if !exists {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"session_not_found","message":"Sesión no encontrada."}}`))
			return
		}

		switch action {
		case "navigate":
			if state.navigateDelay > 0 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(state.navigateDelay):
				}
			}
			var req browser.NavigateRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(browser.NavigateResult{
				FinalURL:        req.URL,
				Status:          200,
				Title:           "Pasaporte Mexicano — Primera Vez",
				FetchedAt:       time.Now().UTC().Format(time.RFC3339Nano),
				RedirectChain:   []string{},
				CaptchaDetected: false,
			})
		case "inspect":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(browser.InspectResult{
				URL:                 "https://www.gob.mx/pasaporte",
				Title:               "Pasaporte Mexicano — Primera Vez",
				InspectedAt:         time.Now().UTC().Format(time.RFC3339Nano),
				Headings:            []browser.PageHeading{{Level: "h1", Text: "Pasaporte por primera vez"}},
				Links:               []browser.PageLink{{Text: "Guía oficial PDF", URL: "https://www.gob.mx/pasaporte/guia.pdf"}},
				UntrustedWebContent: true,
			})
		case "extract":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(browser.ExtractResult{
				URL:                 "https://www.gob.mx/pasaporte",
				Title:               "Pasaporte Mexicano — Primera Vez",
				Section:             "main",
				ExtractedAt:         time.Now().UTC().Format(time.RFC3339Nano),
				Text:                "Requisitos oficiales: Acta de nacimiento certificada, INE vigente, pago de derechos y cita SRE.",
				Truncated:           false,
				UntrustedWebContent: true,
			})
		case "capture":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("X-Content-SHA256", pngSHA)
			w.Header().Set("X-Page-URL", "https://www.gob.mx/pasaporte")
			w.Header().Set("X-Captured-At", time.Now().UTC().Format(time.RFC3339Nano))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(pngBytes)
		case "download":
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("X-Content-SHA256", pdfSHA)
			w.Header().Set("X-Final-URL", "https://www.gob.mx/pasaporte/guia.pdf")
			w.Header().Set("X-File-Name", "guia-pasaporte.pdf")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(pdfBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAutonomousBrowserIntegration_FullResearchFlowAndCleanup(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Investiga qué necesito para obtener mi pasaporte mexicano por primera vez en fuentes oficiales.")

	taskStore := store.NewPostgresTaskStore(pg)
	caseStore := store.NewPostgresCaseStore(pg)
	memStore := storage.NewMemoryObjectStore()
	broker := httpapi.NewEventBroker()

	bwState := &mockBrowserServerState{}
	bwSrv := startMockBrowserWorker(t, bwState)

	policy, err := web.NewDomainPolicy(web.PolicyConfig{AllowedDomains: []string{"gob.mx"}})
	if err != nil {
		t.Fatalf("NewDomainPolicy: %v", err)
	}
	bwClient, err := browser.NewClient(browser.ClientConfig{
		BaseURL:       bwSrv.URL,
		InternalToken: mockBrowserToken,
		Timeout:       5 * time.Second,
	})
	if err != nil {
		t.Fatalf("browser.NewClient: %v", err)
	}
	bwSessions, err := browser.NewRunSessionManager(bwClient, policy, 90*time.Second, 5*time.Second)
	if err != nil {
		t.Fatalf("browser.NewRunSessionManager: %v", err)
	}

	// Scripted LLM executes the exact expected investigation flow:
	// 1. search_official_web
	// 2. browser_navigate -> browser_inspect_page -> browser_extract_content (reusing 1 session!)
	// 3. browser_capture_evidence + browser_download_document
	// 4. finish_task
	llmSrv, _ := startMockOpenRouterServer(t, []scriptedOpenRouterTurn{
		{
			toolCalls: []map[string]any{
				makeToolCall("call_1", "search_official_web", map[string]any{
					"query": "requisitos pasaporte mexicano primera vez",
				}),
			},
		},
		{
			toolCalls: []map[string]any{
				makeToolCall("call_2", "browser_navigate", map[string]any{
					"url": "https://www.gob.mx/pasaporte",
				}),
				makeToolCall("call_3", "browser_inspect_page", map[string]any{}),
				makeToolCall("call_4", "browser_extract_content", map[string]any{
					"section":   "main",
					"max_chars": 4000,
				}),
			},
		},
		{
			toolCalls: []map[string]any{
				makeToolCall("call_5", "browser_capture_evidence", map[string]any{
					"title": "Captura oficial requisitos pasaporte",
				}),
				makeToolCall("call_6", "browser_download_document", map[string]any{
					"url":   "https://www.gob.mx/pasaporte/guia.pdf",
					"title": "Guía oficial pasaporte",
				}),
			},
		},
		{
			toolCalls: []map[string]any{
				makeToolCall("call_7", "finish_task", map[string]any{
					"summary": "Se investigaron los requisitos oficiales del pasaporte mexicano en gob.mx y se guardaron la captura y la guía oficial como evidencias.",
				}),
			},
		},
	}, nil)
	defer llmSrv.Close()

	provider, err := llm.NewOpenRouterProvider(llm.OpenRouterConfig{
		APIKey:          "sk-or-test-mock-key",
		Model:           "qwen/qwen4-35b-a3b",
		BaseURL:         llmSrv.URL,
		MaxOutputTokens: 800,
		CallTimeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewOpenRouterProvider: %v", err)
	}

	reg := tools.NewRegistry()
	if err := tools.RegisterBuiltinTools(reg, taskStore, memStore); err != nil {
		t.Fatalf("RegisterBuiltinTools: %v", err)
	}
	searchProv := web.NewStubSearchProvider(policy, []web.SearchResult{
		{
			URL:        "https://www.gob.mx/pasaporte",
			Title:      "Pasaporte Mexicano — Primera Vez",
			Snippet:    "Consulta los requisitos oficiales y costos del pasaporte mexicano.",
			Domain:     "www.gob.mx",
			IsOfficial: true,
		},
	})
	if err := tools.RegisterSearchTool(reg, searchProv, policy); err != nil {
		t.Fatalf("RegisterSearchTool: %v", err)
	}
	if err := tools.RegisterBrowserTools(reg, bwSessions, policy, taskStore, memStore); err != nil {
		t.Fatalf("RegisterBrowserTools: %v", err)
	}

	orch := engine.NewOrchestrator(taskStore, provider).
		WithAutonomousAgent(engine.AgentConfig{
			Enabled:         true,
			Model:           "qwen/qwen4-35b-a3b",
			MaxSteps:        6,
			MaxModelCalls:   6,
			MaxOutputTokens: 800,
			MaxInputChars:   30000,
			CallTimeout:     5 * time.Second,
		}, reg, taskStore, broker.Publish, slog.Default()).
		WithBrowserSessionCloser(bwSessions)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatalf("StartCase: %v", err)
	}
	claim, err := taskStore.ClaimNextTask(ctx, "worker-browser-e2e", 30*time.Second, 3)
	if err != nil || claim == nil {
		t.Fatalf("ClaimNextTask: claim=%v err=%v", claim, err)
	}

	if err := orch.ExecuteTask(ctx, *claim); err != nil {
		t.Fatalf("ExecuteTask failed: %v", err)
	}

	// Verify exactly 1 browser session was created, reused across all browser calls, and closed on finish!
	if bwState.createCount.Load() != 1 {
		t.Fatalf("expected exactly 1 browser session created for the run, got %d", bwState.createCount.Load())
	}
	if bwState.closedCount.Load() != 1 || bwSessions.ActiveCount() != 0 {
		t.Fatalf("expected session cleaned up after run: closed=%d active=%d", bwState.closedCount.Load(), bwSessions.ActiveCount())
	}

	// Verify both evidence artifacts (PNG capture + PDF download) are persisted as ready in expedia_test!
	snap, err := taskStore.GetCaseContextSnapshot(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatalf("GetCaseContextSnapshot: %v", err)
	}
	if len(snap.Artifacts) != 2 {
		t.Fatalf("expected 2 ready evidence artifacts in DB, got %d", len(snap.Artifacts))
	}
	for _, a := range snap.Artifacts {
		if a.Kind != "evidence" || a.StorageState != "ready" {
			t.Fatalf("unexpected artifact state: %+v", a)
		}
		if _, err := memStore.Download(ctx, a.ObjectKey); err != nil {
			t.Fatalf("expected backing object in storage for %s: %v", a.ObjectKey, err)
		}
	}
}

func TestAutonomousBrowserIntegration_IsolationAndFencingCleanup(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f1 := createFixture(t, pg, "Investigar pasaporte usuario 1")
	f2 := createFixture(t, pg, "Investigar pasaporte usuario 2")

	taskStore := store.NewPostgresTaskStore(pg)
	caseStore := store.NewPostgresCaseStore(pg)
	memStore := storage.NewMemoryObjectStore()
	broker := httpapi.NewEventBroker()

	bwState := &mockBrowserServerState{}
	bwSrv := startMockBrowserWorker(t, bwState)

	policy, err := web.NewDomainPolicy(web.PolicyConfig{AllowedDomains: []string{"gob.mx"}})
	if err != nil {
		t.Fatalf("NewDomainPolicy: %v", err)
	}
	bwClient, err := browser.NewClient(browser.ClientConfig{
		BaseURL:       bwSrv.URL,
		InternalToken: mockBrowserToken,
		Timeout:       5 * time.Second,
	})
	if err != nil {
		t.Fatalf("browser.NewClient: %v", err)
	}
	bwSessions, err := browser.NewRunSessionManager(bwClient, policy, 90*time.Second, 5*time.Second)
	if err != nil {
		t.Fatalf("browser.NewRunSessionManager: %v", err)
	}

	// Part A: Two distinct users/cases run concurrently -> independent sessions, both cleaned up.
	makeOrch := func(turns []scriptedOpenRouterTurn) *engine.Orchestrator {
		srv, _ := startMockOpenRouterServer(t, turns, nil)
		t.Cleanup(srv.Close)
		prov, err := llm.NewOpenRouterProvider(llm.OpenRouterConfig{
			APIKey:          "sk-or-test-mock",
			Model:           "qwen/qwen4-35b-a3b",
			BaseURL:         srv.URL,
			MaxOutputTokens: 400,
			CallTimeout:     5 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewOpenRouterProvider: %v", err)
		}
		reg := tools.NewRegistry()
		_ = tools.RegisterBuiltinTools(reg, taskStore, memStore)
		_ = tools.RegisterBrowserTools(reg, bwSessions, policy, taskStore, memStore)
		return engine.NewOrchestrator(taskStore, prov).
			WithAutonomousAgent(engine.AgentConfig{
				Enabled:       true,
				Model:         "qwen/qwen4-35b-a3b",
				MaxSteps:      4,
				MaxModelCalls: 4,
				CallTimeout:   5 * time.Second,
			}, reg, taskStore, broker.Publish, slog.Default()).
			WithBrowserSessionCloser(bwSessions)
	}

	if _, err := caseStore.StartCase(ctx, f1.caseID, f1.userID); err != nil {
		t.Fatalf("StartCase f1: %v", err)
	}
	if _, err := caseStore.StartCase(ctx, f2.caseID, f2.userID); err != nil {
		t.Fatalf("StartCase f2: %v", err)
	}

	c1, err := taskStore.ClaimNextTask(ctx, "worker-iso-1", 30*time.Second, 3)
	if err != nil || c1 == nil {
		t.Fatalf("ClaimNextTask 1: claim=%v err=%v", c1, err)
	}
	c2, err := taskStore.ClaimNextTask(ctx, "worker-iso-2", 30*time.Second, 3)
	if err != nil || c2 == nil {
		t.Fatalf("ClaimNextTask 2: claim=%v err=%v", c2, err)
	}

	// Simulate fencing loss on c2: pause f2 while c2 tries to finish after opening a browser session!
	// c1 finishes normally; c2 opens a browser session then hits fencing ErrConflict on capture/finish
	// and MUST still close its browser session cleanly!
	o1 := makeOrch([]scriptedOpenRouterTurn{
		{toolCalls: []map[string]any{makeToolCall("u1_1", "browser_navigate", map[string]any{"url": "https://www.gob.mx/pasaporte"})}},
		{toolCalls: []map[string]any{makeToolCall("u1_2", "finish_task", map[string]any{"summary": "Listo usuario 1."})}},
	})
	o2 := makeOrch([]scriptedOpenRouterTurn{
		{toolCalls: []map[string]any{makeToolCall("u2_1", "browser_navigate", map[string]any{"url": "https://www.gob.mx/pasaporte"})}},
		{toolCalls: []map[string]any{makeToolCall("u2_2", "browser_capture_evidence", map[string]any{"title": "Intento tras pausa"})}},
	})

	if err := o1.ExecuteTask(ctx, *c1); err != nil {
		t.Fatalf("o1.ExecuteTask failed: %v", err)
	}

	// Pause c2's case BEFORE c2 runs capture -> c2 opens a session in step 1, then step 2 capture hits
	// fencing ErrConflict on public.cases/agent_runs and exits while defer closes its browser session!
	ownerForC2 := f2.userID
	if c2.CaseID == f1.caseID {
		ownerForC2 = f1.userID
	}
	if _, err := caseStore.PauseCase(ctx, c2.CaseID, ownerForC2); err != nil {
		t.Fatalf("PauseCase c2: %v", err)
	}

	errC2 := o2.ExecuteTask(ctx, *c2)
	if !errors.Is(errC2, domain.ErrConflict) {
		t.Fatalf("expected fencing domain.ErrConflict for paused run c2, got %v", errC2)
	}

	// Verify BOTH independent sessions were created with distinct session IDs AND both were closed!
	bwState.mu.Lock()
	sid1 := bwState.sessionsByRun[c1.RunID]
	sid2 := bwState.sessionsByRun[c2.RunID]
	remainingRemote := len(bwState.activeSessions)
	bwState.mu.Unlock()

	if sid1 == "" || sid2 == "" || sid1 == sid2 {
		t.Fatalf("expected two distinct browser sessions per run, got sid1=%q sid2=%q", sid1, sid2)
	}
	if remainingRemote != 0 || bwSessions.ActiveCount() != 0 {
		t.Fatalf("expected zero orphan sessions after normal finish + fencing conflict, got remote=%d local=%d", remainingRemote, bwSessions.ActiveCount())
	}

	// Cross-user isolation: f1 cannot read f2's snapshot.
	if _, err := taskStore.GetCaseContextSnapshot(ctx, f2.caseID, f1.userID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-user snapshot, got %v", err)
	}
	_ = fmt.Sprint("verified")
}
