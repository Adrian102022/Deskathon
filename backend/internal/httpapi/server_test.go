package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/auth"
	"github.com/Adrian102022/Deskathon/backend/internal/config"
	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
)

const (
	ownerAlice = "10000000-0000-4000-8000-000000000001"
	ownerBob   = "10000000-0000-4000-8000-000000000002"
	caseAlice  = "20000000-0000-4000-8000-000000000001"
	eventOneID = "70000000-0000-4000-8000-000000000001"
	eventTwoID = "70000000-0000-4000-8000-000000000002"
)

type stubVerifier struct {
	tokens map[string]auth.Subject
}

func (s stubVerifier) VerifyToken(_ context.Context, rawToken string) (auth.Subject, error) {
	sub, ok := s.tokens[rawToken]
	if !ok {
		return auth.Subject{}, domain.ErrUnauthorized
	}
	return sub, nil
}

type stubRunner struct {
	mu           sync.Mutex
	wakes        int
	cancelledIDs []string
}

func (r *stubRunner) Start(ctx context.Context) error { <-ctx.Done(); return nil }
func (r *stubRunner) Wake() {
	r.mu.Lock()
	r.wakes++
	r.mu.Unlock()
}
func (r *stubRunner) CancelCase(caseID string) {
	r.mu.Lock()
	r.cancelledIDs = append(r.cancelledIDs, caseID)
	r.mu.Unlock()
}

type stubCaseRepo struct {
	mu      sync.Mutex
	records map[string]domain.CaseRecord
	events  map[string][]domain.ActivityEvent
}

func (r *stubCaseRepo) GetOwnedCase(_ context.Context, caseID, ownerID string) (domain.CaseRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.records[caseID]
	if !ok || rec.OwnerID != ownerID {
		return domain.CaseRecord{}, domain.ErrNotFound
	}
	return rec, nil
}

func (r *stubCaseRepo) GetCaseRuntime(ctx context.Context, caseID, ownerID string) (domain.CaseRuntime, error) {
	rec, err := r.GetOwnedCase(ctx, caseID, ownerID)
	if err != nil {
		return domain.CaseRuntime{}, err
	}
	pct, label := domain.CaseProgress(rec.Status)
	return domain.CaseRuntime{
		CaseID:          rec.ID,
		Status:          rec.Status,
		StageLabel:      label,
		ProgressPercent: pct,
		Paused:          rec.Status == domain.StatusBlocked,
		PendingTasks:    1,
		UpdatedAt:       rec.UpdatedAt,
	}, nil
}

func (r *stubCaseRepo) ListActivityEvents(ctx context.Context, caseID, ownerID, afterID string, _ int) ([]domain.ActivityEvent, error) {
	if _, err := r.GetOwnedCase(ctx, caseID, ownerID); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all := r.events[caseID]
	if afterID == "" {
		out := make([]domain.ActivityEvent, len(all))
		copy(out, all)
		return out, nil
	}
	for i, ev := range all {
		if ev.ID == afterID {
			out := make([]domain.ActivityEvent, len(all[i+1:]))
			copy(out, all[i+1:])
			return out, nil
		}
	}
	return nil, nil
}

func (r *stubCaseRepo) StartCase(_ context.Context, caseID, ownerID string) (store.ControlResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.records[caseID]
	if !ok || rec.OwnerID != ownerID {
		return store.ControlResult{}, domain.ErrNotFound
	}
	if rec.Status == domain.StatusCompleted || rec.Status == domain.StatusFailed {
		return store.ControlResult{}, domain.ErrConflict
	}
	changed := rec.Status == domain.StatusDraft
	if changed {
		rec.Status = domain.StatusPlanning
		rec.UpdatedAt = time.Now().UTC()
		r.records[caseID] = rec
	}
	pct, label := domain.CaseProgress(rec.Status)
	return store.ControlResult{
		Changed: changed,
		Runtime: domain.CaseRuntime{CaseID: rec.ID, Status: rec.Status, StageLabel: label, ProgressPercent: pct, UpdatedAt: rec.UpdatedAt},
	}, nil
}

func (r *stubCaseRepo) PauseCase(_ context.Context, caseID, ownerID string) (store.ControlResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.records[caseID]
	if !ok || rec.OwnerID != ownerID {
		return store.ControlResult{}, domain.ErrNotFound
	}
	if rec.Status == domain.StatusCompleted || rec.Status == domain.StatusFailed {
		return store.ControlResult{}, domain.ErrConflict
	}
	changed := rec.Status != domain.StatusBlocked
	rec.Status = domain.StatusBlocked
	rec.UpdatedAt = time.Now().UTC()
	r.records[caseID] = rec
	pct, label := domain.CaseProgress(rec.Status)
	return store.ControlResult{
		Changed: changed,
		Runtime: domain.CaseRuntime{CaseID: rec.ID, Status: rec.Status, StageLabel: label, ProgressPercent: pct, Paused: true, UpdatedAt: rec.UpdatedAt},
	}, nil
}

func (r *stubCaseRepo) ResumeCase(_ context.Context, caseID, ownerID string) (store.ControlResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.records[caseID]
	if !ok || rec.OwnerID != ownerID {
		return store.ControlResult{}, domain.ErrNotFound
	}
	if rec.Status != domain.StatusBlocked {
		return store.ControlResult{}, domain.ErrConflict
	}
	rec.Status = domain.StatusPlanning
	rec.UpdatedAt = time.Now().UTC()
	r.records[caseID] = rec
	pct, label := domain.CaseProgress(rec.Status)
	return store.ControlResult{
		Changed: true,
		Runtime: domain.CaseRuntime{CaseID: rec.ID, Status: rec.Status, StageLabel: label, ProgressPercent: pct, UpdatedAt: rec.UpdatedAt},
	}, nil
}

func TestHealthzAndReadyzEndpoints(t *testing.T) {
	okHandler := NewHandler(Dependencies{
		Config:    config.Config{Mode: config.ModeAPI},
		Verifier:  stubVerifier{},
		Cases:     &stubCaseRepo{},
		DBReady:   ReadinessFunc(func(context.Context) error { return nil }),
		AuthReady: ReadinessFunc(func(context.Context) error { return nil }),
	})

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	okHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", rec.Code)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("expected X-Request-Id header")
	}

	reqReady := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	recReady := httptest.NewRecorder()
	okHandler.ServeHTTP(recReady, reqReady)
	if recReady.Code != http.StatusOK {
		t.Fatalf("expected 200 on /readyz, got %d", recReady.Code)
	}

	degraded := NewHandler(Dependencies{
		Config:    config.Config{Mode: config.ModeAPI},
		Verifier:  stubVerifier{},
		Cases:     &stubCaseRepo{},
		DBReady:   ReadinessFunc(func(context.Context) error { return errors.New("db down") }),
		AuthReady: ReadinessFunc(func(context.Context) error { return nil }),
	})
	recFail := httptest.NewRecorder()
	degraded.ServeHTTP(recFail, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recFail.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on degraded /readyz, got %d", recFail.Code)
	}
}

func TestControlEndpointsAndUserIsolation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := &stubCaseRepo{
		records: map[string]domain.CaseRecord{
			caseAlice: {ID: caseAlice, OwnerID: ownerAlice, Status: domain.StatusDraft, UpdatedAt: now},
		},
		events: map[string][]domain.ActivityEvent{
			caseAlice: {
				{ID: eventOneID, CaseID: caseAlice, Kind: "case.created", Message: "Se creó el expediente.", OccurredAt: now},
			},
		},
	}
	runner := &stubRunner{}
	broker := NewEventBroker()

	handler := NewHandler(Dependencies{
		Config: config.Config{Mode: config.ModeAll, SSEPollInterval: 50 * time.Millisecond, SSEHeartbeatInterval: time.Second},
		Verifier: stubVerifier{tokens: map[string]auth.Subject{
			"alice-jwt": {UserID: ownerAlice, Role: "authenticated"},
			"bob-jwt":   {UserID: ownerBob, Role: "authenticated"},
		}},
		Cases:   repo,
		Runner:  runner,
		Broker:  broker,
		DBReady: ReadinessFunc(func(context.Context) error { return nil }),
	})

	// Bob tries every endpoint on Alice's case (even spoofing X-User-Id) -> strictly 404.
	for _, ep := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/cases/" + caseAlice + "/start"},
		{http.MethodPost, "/v1/cases/" + caseAlice + "/pause"},
		{http.MethodPost, "/v1/cases/" + caseAlice + "/resume"},
		{http.MethodGet, "/v1/cases/" + caseAlice + "/runtime"},
		{http.MethodGet, "/v1/cases/" + caseAlice + "/activity"},
		{http.MethodGet, "/v1/cases/" + caseAlice + "/events"},
	} {
		req := httptest.NewRequest(ep.method, ep.path, nil)
		req.Header.Set("Authorization", "Bearer bob-jwt")
		req.Header.Set("X-User-Id", ownerAlice)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s by non-owner expected 404, got %d", ep.method, ep.path, rec.Code)
		}
	}

	// Alice starts her draft case -> 202 Accepted and wakes runner.
	reqStart := httptest.NewRequest(http.MethodPost, "/v1/cases/"+caseAlice+"/start", nil)
	reqStart.Header.Set("Authorization", "Bearer alice-jwt")
	recStart := httptest.NewRecorder()
	handler.ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on start, got %d (%s)", recStart.Code, recStart.Body.String())
	}

	// Alice repeats start -> idempotent 200 OK.
	recStart2 := httptest.NewRecorder()
	handler.ServeHTTP(recStart2, reqStart)
	if recStart2.Code != http.StatusOK {
		t.Fatalf("expected 200 on duplicate start, got %d", recStart2.Code)
	}

	// Alice pauses -> 200 OK and cancels local run.
	reqPause := httptest.NewRequest(http.MethodPost, "/v1/cases/"+caseAlice+"/pause", nil)
	reqPause.Header.Set("Authorization", "Bearer alice-jwt")
	recPause := httptest.NewRecorder()
	handler.ServeHTTP(recPause, reqPause)
	if recPause.Code != http.StatusOK {
		t.Fatalf("expected 200 on pause, got %d", recPause.Code)
	}

	// Alice resumes -> 202 Accepted.
	reqResume := httptest.NewRequest(http.MethodPost, "/v1/cases/"+caseAlice+"/resume", nil)
	reqResume.Header.Set("Authorization", "Bearer alice-jwt")
	recResume := httptest.NewRecorder()
	handler.ServeHTTP(recResume, reqResume)
	if recResume.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on resume, got %d", recResume.Code)
	}

	// Alice reads persisted activity history -> 200 OK.
	reqAct := httptest.NewRequest(http.MethodGet, "/v1/cases/"+caseAlice+"/activity", nil)
	reqAct.Header.Set("Authorization", "Bearer alice-jwt")
	recAct := httptest.NewRecorder()
	handler.ServeHTTP(recAct, reqAct)
	if recAct.Code != http.StatusOK {
		t.Fatalf("expected 200 on activity, got %d", recAct.Code)
	}
	var actPayload struct {
		CaseID string                 `json:"case_id"`
		Events []domain.ActivityEvent `json:"events"`
	}
	if err := json.NewDecoder(recAct.Body).Decode(&actPayload); err != nil {
		t.Fatalf("decode activity failed: %v", err)
	}
	if len(actPayload.Events) != 1 || actPayload.Events[0].ID != eventOneID {
		t.Fatalf("unexpected activity events: %+v", actPayload.Events)
	}
}

func TestSSEStreamDeliversSnapshotAndLiveEvent(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := &stubCaseRepo{
		records: map[string]domain.CaseRecord{
			caseAlice: {ID: caseAlice, OwnerID: ownerAlice, Status: domain.StatusPlanning, UpdatedAt: now},
		},
		events: map[string][]domain.ActivityEvent{
			caseAlice: {
				{ID: eventOneID, CaseID: caseAlice, Kind: "engine.started", Message: "El asistente inició la organización del trámite.", OccurredAt: now},
			},
		},
	}
	broker := NewEventBroker()

	handler := NewHandler(Dependencies{
		Config: config.Config{Mode: config.ModeAll, SSEPollInterval: 500 * time.Millisecond, SSEHeartbeatInterval: 5 * time.Second},
		Verifier: stubVerifier{tokens: map[string]auth.Subject{
			"alice-jwt": {UserID: ownerAlice, Role: "authenticated"},
		}},
		Cases:   repo,
		Broker:  broker,
		DBReady: ReadinessFunc(func(context.Context) error { return nil }),
	})

	srv := httptest.NewServer(handler)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/cases/"+caseAlice+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer alice-jwt")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("sse request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for SSE, got %d", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", resp.Header.Get("Content-Type"))
	}

	// Publish a live second event right after stream opens.
	go func() {
		time.Sleep(80 * time.Millisecond)
		repo.mu.Lock()
		repo.events[caseAlice] = append(repo.events[caseAlice], domain.ActivityEvent{
			ID:         eventTwoID,
			CaseID:     caseAlice,
			Kind:       "task.completed",
			Message:    "Etapa completada.",
			OccurredAt: time.Now().UTC(),
		})
		repo.mu.Unlock()
		broker.Publish(caseAlice)
	}()

	scanner := bufio.NewScanner(resp.Body)
	var seenRuntime, seenEventOne, seenEventTwo bool
	for scanner.Scan() {
		line := scanner.Text()
		if line == "event: case.updated" {
			seenRuntime = true
		}
		if line == "id: "+eventOneID {
			seenEventOne = true
		}
		if line == "id: "+eventTwoID {
			seenEventTwo = true
			cancel()
			break
		}
	}

	if !seenRuntime || !seenEventOne || !seenEventTwo {
		t.Fatalf("expected runtime=%t, event1=%t, event2=%t", seenRuntime, seenEventOne, seenEventTwo)
	}
}
