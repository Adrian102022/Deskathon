package engine_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/auth"
	"github.com/Adrian102022/Deskathon/backend/internal/config"
	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/httpapi"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
)

type mapTokenVerifier struct {
	users map[string]string
}

func (m mapTokenVerifier) VerifyToken(_ context.Context, rawToken string) (auth.Subject, error) {
	uid, ok := m.users[rawToken]
	if !ok {
		return auth.Subject{}, domain.ErrUnauthorized
	}
	return auth.Subject{UserID: uid, Role: "authenticated"}, nil
}

type sseFrame struct {
	ID    string
	Event string
	Data  domain.ActivityEvent
}

func openTestSSEServer(
	t *testing.T,
	pg *store.Postgres,
	caseStore store.CaseRepository,
	broker *httpapi.EventBroker,
	tokens map[string]string,
	pollInterval, heartbeatInterval time.Duration,
) *httptest.Server {
	t.Helper()
	handler := httpapi.NewHandler(httpapi.Dependencies{
		Config: config.Config{
			Mode:                 config.ModeAll,
			SSEPollInterval:      pollInterval,
			SSEHeartbeatInterval: heartbeatInterval,
		},
		Verifier: mapTokenVerifier{users: tokens},
		Cases:    caseStore,
		Broker:   broker,
		DBReady:  httpapi.ReadinessFunc(pg.Ping),
	})
	return httptest.NewServer(handler)
}

func collectSSEActivityFrames(
	t *testing.T,
	srv *httptest.Server,
	caseID, token, lastEventID string,
	wantCount int,
	timeout time.Duration,
) ([]sseFrame, bool, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/cases/"+caseID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on SSE, got %d", resp.StatusCode)
	}

	var frames []sseFrame
	var seenRetry, seenHeartbeat bool
	var curID, curEvent string

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "retry: "):
			seenRetry = true
		case line == ": heartbeat":
			seenHeartbeat = true
		case strings.HasPrefix(line, "id: "):
			curID = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			curEvent = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if curEvent == "activity.created" {
				var ev domain.ActivityEvent
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
					t.Fatalf("failed decoding SSE activity data: %v", err)
				}
				frames = append(frames, sseFrame{ID: curID, Event: curEvent, Data: ev})
				curID = ""
				curEvent = ""
				if wantCount > 0 && len(frames) >= wantCount {
					cancel()
					return frames, seenRetry, seenHeartbeat
				}
			} else {
				curID = ""
				curEvent = ""
			}
		}
	}
	return frames, seenRetry, seenHeartbeat
}

// 1. Desconexión y reconexión (+ retry directive, heartbeat y limpieza de suscripción).
func TestSSE_DisconnectAndReconnect(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "SSE desconexión y reconexión")

	caseStore := store.NewPostgresCaseStore(pg)
	if _, err := caseStore.DetectEventStreamSeq(ctx); err != nil {
		t.Fatal(err)
	}
	taskStore := store.NewPostgresTaskStore(pg)
	broker := httpapi.NewEventBroker()

	srv := openTestSSEServer(t, pg, caseStore, broker, map[string]string{"tok": f.userID}, 25*time.Millisecond, 60*time.Millisecond)
	defer srv.Close()

	_ = taskStore.RecordEvent(ctx, f.caseID, "task.started", map[string]any{"summary": "Paso 1"})

	// Connect, receive initial 2 events + wait briefly for a heartbeat, then disconnect.
	hbCtx, cancelHB := context.WithTimeout(ctx, 2*time.Second)
	defer cancelHB()
	req, _ := http.NewRequestWithContext(hbCtx, http.MethodGet, srv.URL+"/v1/cases/"+f.caseID+"/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	var initialFrames []sseFrame
	var seenRetry, seenHeartbeat bool
	var curID, curEvent string
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "retry: "):
			seenRetry = true
		case line == ": heartbeat":
			seenHeartbeat = true
		case strings.HasPrefix(line, "id: "):
			curID = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			curEvent = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if curEvent == "activity.created" {
				var ev domain.ActivityEvent
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev)
				initialFrames = append(initialFrames, sseFrame{ID: curID, Event: curEvent, Data: ev})
			}
			curID, curEvent = "", ""
		}
		if len(initialFrames) >= 2 && seenHeartbeat {
			cancelHB()
			break
		}
	}
	resp.Body.Close()

	if !seenRetry || !seenHeartbeat || len(initialFrames) != 2 {
		t.Fatalf("esperado retry=%t heartbeat=%t initialFrames=%d", seenRetry, seenHeartbeat, len(initialFrames))
	}

	// Confirm subscription cleanup on disconnect.
	waitUntil(t, 2*time.Second, func() (bool, error) {
		return broker.SubscriberCount(f.caseID) == 0, nil
	})

	lastCursor := initialFrames[len(initialFrames)-1].ID

	// Persist 3 new events while client is disconnected.
	for i := 2; i <= 4; i++ {
		time.Sleep(5 * time.Millisecond)
		if err := taskStore.RecordEvent(ctx, f.caseID, "task.completed", map[string]any{"summary": fmt.Sprintf("Paso %d", i)}); err != nil {
			t.Fatal(err)
		}
	}

	// Reconnect with Last-Event-ID and verify exact recovery of the 3 missed events.
	replayed, _, _ := collectSSEActivityFrames(t, srv, f.caseID, "tok", lastCursor, 3, 3*time.Second)
	if len(replayed) != 3 {
		t.Fatalf("esperados 3 eventos recuperados tras reconexión, obtenidos %d", len(replayed))
	}
	for i, fr := range replayed {
		want := fmt.Sprintf("Paso %d", i+2)
		if fr.Data.Message != want {
			t.Fatalf("evento[%d]: esperado %q, obtenido %q", i, want, fr.Data.Message)
		}
	}
}

// 2. Last-Event-ID antiguo (>50 eventos acumulados: drenaje multipágina completo).
func TestSSE_OldLastEventIDRecoversAllBacklog(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "SSE Last-Event-ID antiguo con 75 eventos")

	caseStore := store.NewPostgresCaseStore(pg)
	if _, err := caseStore.DetectEventStreamSeq(ctx); err != nil {
		t.Fatal(err)
	}
	taskStore := store.NewPostgresTaskStore(pg)
	broker := httpapi.NewEventBroker()

	// Very long pollInterval proves immediate full multi-page drain without waiting on poll ticks.
	srv := openTestSSEServer(t, pg, caseStore, broker, map[string]string{"tok": f.userID}, 10*time.Second, 30*time.Second)
	defer srv.Close()

	// Capture initial case.created cursor.
	initial, _, _ := collectSSEActivityFrames(t, srv, f.caseID, "tok", "", 1, 2*time.Second)
	if len(initial) != 1 {
		t.Fatalf("esperado 1 evento inicial, obtenidos %d", len(initial))
	}
	oldCursor := initial[0].ID

	// Generate 75 events while disconnected (> 1 page of 50).
	const backlog = 75
	for i := 1; i <= backlog; i++ {
		if err := taskStore.RecordEvent(ctx, f.caseID, "task.completed", map[string]any{"summary": fmt.Sprintf("Hito %03d", i)}); err != nil {
			t.Fatal(err)
		}
	}

	replayed, _, _ := collectSSEActivityFrames(t, srv, f.caseID, "tok", oldCursor, backlog, 4*time.Second)
	if len(replayed) != backlog {
		t.Fatalf("esperados %d eventos drenados desde Last-Event-ID antiguo, obtenidos %d", backlog, len(replayed))
	}

	seen := make(map[string]bool, backlog)
	var prevSeq int64
	for i, fr := range replayed {
		if seen[fr.Data.ID] {
			t.Fatalf("evento duplicado en posición %d: %s", i, fr.Data.ID)
		}
		seen[fr.Data.ID] = true
		if caseStore.HasEventStreamSeq() {
			if fr.Data.StreamSeq <= prevSeq {
				t.Fatalf("orden no monotónico en posición %d: prev=%d curr=%d", i, prevSeq, fr.Data.StreamSeq)
			}
			prevSeq = fr.Data.StreamSeq
			want := fmt.Sprintf("Hito %03d", i+1)
			if fr.Data.Message != want {
				t.Fatalf("orden incorrecto en %d: esperado %q, obtenido %q", i, want, fr.Data.Message)
			}
		}
	}
}

// 3. Dos transacciones concurrentes con commits en orden inverso (requiere migración stream_seq).
func TestSSE_ConcurrentReverseCommitOrder(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	caseStore := store.NewPostgresCaseStore(pg)
	hasSeq, err := caseStore.DetectEventStreamSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !hasSeq {
		t.Skip("omitida: activity_events.stream_seq no existe aún en esta BD; aplica 20261211004500_secuencia_eventos_sse.sql para validar commits concurrentes en orden inverso")
	}

	t.Run("Tx1_Starts_First_Tx2_Inserts_And_Commits_First_Then_Tx1_Inserts_And_Commits", func(t *testing.T) {
		f := createFixture(t, pg, "SSE reverse commit order A")

		// Tx1 starts FIRST (its now() = T1).
		tx1, err := pg.Pool().Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx1.Rollback(ctx) }()
		var tx1Now time.Time
		if err := tx1.QueryRow(ctx, `SELECT now()`).Scan(&tx1Now); err != nil {
			t.Fatal(err)
		}

		time.Sleep(25 * time.Millisecond)

		// Tx2 starts SECOND (now() = T2 > T1), inserts event A, and commits IMMEDIATELY.
		var evAID string
		var evASeq int64
		if err := pg.Pool().QueryRow(ctx, `
			INSERT INTO public.activity_events (case_id, kind, detail)
			VALUES ($1, 'task.started', '{"summary":"Tx2 primero en confirmar"}'::jsonb)
			RETURNING id::text, stream_seq
		`, f.caseID).Scan(&evAID, &evASeq); err != nil {
			t.Fatal(err)
		}

		// Client reads up to evA and records its Last-Event-ID cursor.
		beforeTx1, err := caseStore.ListActivityEvents(ctx, f.caseID, f.userID, "", 50)
		if err != nil {
			t.Fatal(err)
		}
		lastCursor := beforeTx1[len(beforeTx1)-1].Cursor()

		// Now older Tx1 (with occurred_at = now() = T1 < T2!) inserts event B and commits!
		var evBID string
		var evBSeq int64
		if err := tx1.QueryRow(ctx, `
			INSERT INTO public.activity_events (case_id, kind, detail)
			VALUES ($1, 'task.completed', '{"summary":"Tx1 inicio antes pero confirmo despues"}'::jsonb)
			RETURNING id::text, stream_seq
		`, f.caseID).Scan(&evBID, &evBSeq); err != nil {
			t.Fatal(err)
		}
		if err := tx1.Commit(ctx); err != nil {
			t.Fatal(err)
		}

		if evBSeq <= evASeq {
			t.Fatalf("stream_seq debe seguir orden de confirmación: evASeq=%d evBSeq=%d", evASeq, evBSeq)
		}

		// Client reconnects with Last-Event-ID = lastCursor -> MUST receive evB with zero loss!
		srv := openTestSSEServer(t, pg, caseStore, nil, map[string]string{"tok": f.userID}, 25*time.Millisecond, 5*time.Second)
		defer srv.Close()

		replayed, _, _ := collectSSEActivityFrames(t, srv, f.caseID, "tok", lastCursor, 1, 2*time.Second)
		if len(replayed) != 1 || replayed[0].Data.ID != evBID {
			t.Fatalf("evento %s de Tx1 (T1 < T2) se perdió o llegó fuera de orden: %+v", evBID, replayed)
		}
	})

	t.Run("Tx1_Holds_Counter_Lock_Serializes_Tx2_Until_Commit", func(t *testing.T) {
		f := createFixture(t, pg, "SSE reverse commit order B lock serialization")

		// Tx1 inserts event A (acquiring per-case counter row lock) and holds open briefly.
		tx1, err := pg.Pool().Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx1.Rollback(ctx) }()

		var evAID string
		var evASeq int64
		if err := tx1.QueryRow(ctx, `
			INSERT INTO public.activity_events (case_id, kind, detail)
			VALUES ($1, 'task.started', '{"summary":"Tx1 bloquea contador"}'::jsonb)
			RETURNING id::text, stream_seq
		`, f.caseID).Scan(&evAID, &evASeq); err != nil {
			t.Fatal(err)
		}

		// Tx2 tries to insert event B concurrently while Tx1 has not committed yet.
		var evBID string
		var evBSeq int64
		tx2Done := make(chan error, 1)
		go func() {
			err := pg.Pool().QueryRow(ctx, `
				INSERT INTO public.activity_events (case_id, kind, detail)
				VALUES ($1, 'task.completed', '{"summary":"Tx2 espera a Tx1"}'::jsonb)
				RETURNING id::text, stream_seq
			`, f.caseID).Scan(&evBID, &evBSeq)
			tx2Done <- err
		}()

		// While Tx1 is uncommitted, Tx2 MUST NOT commit ahead of Tx1 and reader MUST NOT see evB.
		select {
		case err := <-tx2Done:
			t.Fatalf("Tx2 no debió confirmar antes que Tx1 (err=%v)", err)
		case <-time.After(80 * time.Millisecond):
		}

		midEvents, err := caseStore.ListActivityEvents(ctx, f.caseID, f.userID, "", 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range midEvents {
			if ev.ID == evBID || ev.ID == evAID {
				t.Fatalf("lector vio evento no confirmado antes de commit: %s", ev.ID)
			}
		}

		// Commit Tx1 -> Tx2 unblocks, gets evASeq+1, and both appear in strict commit order.
		if err := tx1.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-tx2Done; err != nil {
			t.Fatalf("Tx2 falló tras commit de Tx1: %v", err)
		}
		if evBSeq != evASeq+1 {
			t.Fatalf("esperado evBSeq=%d, obtenido %d", evASeq+1, evBSeq)
		}

		finalEvents, err := caseStore.ListActivityEvents(ctx, f.caseID, f.userID, "", 50)
		if err != nil {
			t.Fatal(err)
		}
		if len(finalEvents) < 3 || finalEvents[len(finalEvents)-2].ID != evAID || finalEvents[len(finalEvents)-1].ID != evBID {
			t.Fatalf("orden final inesperado tras serialización: %+v", finalEvents)
		}
	})
}

type hookCaseRepo struct {
	store.CaseRepository
	onFirstRuntime func()
	fired          atomic.Bool
}

func (h *hookCaseRepo) GetCaseRuntime(ctx context.Context, caseID, ownerID string) (domain.CaseRuntime, error) {
	rt, err := h.CaseRepository.GetCaseRuntime(ctx, caseID, ownerID)
	if err == nil && h.onFirstRuntime != nil && h.fired.CompareAndSwap(false, true) {
		h.onFirstRuntime()
	}
	return rt, err
}

// 4. Eventos generados durante la transición entre consulta histórica y suscripción en vivo.
func TestSSE_EventsGeneratedDuringSubscriptionTransition(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "SSE eventos durante suscripción")

	baseStore := store.NewPostgresCaseStore(pg)
	_, _ = baseStore.DetectEventStreamSeq(ctx)
	taskStore := store.NewPostgresTaskStore(pg)
	broker := httpapi.NewEventBroker()

	// Inject an event right during the initial GetCaseRuntime call (between broker.Subscribe and live loop).
	wrapped := &hookCaseRepo{
		CaseRepository: baseStore,
		onFirstRuntime: func() {
			_ = taskStore.RecordEvent(ctx, f.caseID, "task.started", map[string]any{"summary": "Evento durante suscripción"})
			broker.Publish(f.caseID)
		},
	}

	// Long poll interval (10s) proves delivery happens immediately via subscription-before-query, NOT poll!
	srv := openTestSSEServer(t, pg, wrapped, broker, map[string]string{"tok": f.userID}, 10*time.Second, 30*time.Second)
	defer srv.Close()

	frames, _, _ := collectSSEActivityFrames(t, srv, f.caseID, "tok", "", 2, 2*time.Second)
	if len(frames) != 2 {
		t.Fatalf("esperados 2 eventos (case.created + evento durante suscripción), obtenidos %d", len(frames))
	}
	if frames[1].Data.Message != "Evento durante suscripción" {
		t.Fatalf("evento inesperado: %+v", frames[1].Data)
	}
}

// 5. Eventos duplicados bajo tormenta de wakeups del broker y polls simultáneos.
func TestSSE_NoDuplicateEventsUnderWakeupAndPollStorm(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "SSE cero duplicados")

	caseStore := store.NewPostgresCaseStore(pg)
	_, _ = caseStore.DetectEventStreamSeq(ctx)
	taskStore := store.NewPostgresTaskStore(pg)
	broker := httpapi.NewEventBroker()

	srv := openTestSSEServer(t, pg, caseStore, broker, map[string]string{"tok": f.userID}, 10*time.Millisecond, 5*time.Second)
	defer srv.Close()

	const totalNew = 12
	go func() {
		time.Sleep(30 * time.Millisecond)
		for i := 1; i <= totalNew; i++ {
			_ = taskStore.RecordEvent(ctx, f.caseID, "task.completed", map[string]any{"summary": fmt.Sprintf("Paso %d", i)})
			// Fire multiple concurrent broker notifications per single DB write.
			broker.Publish(f.caseID)
			broker.Publish(f.caseID)
			time.Sleep(8 * time.Millisecond)
		}
	}()

	frames, _, _ := collectSSEActivityFrames(t, srv, f.caseID, "tok", "", 1+totalNew, 4*time.Second)
	if len(frames) != 1+totalNew {
		t.Fatalf("esperados %d eventos, obtenidos %d", 1+totalNew, len(frames))
	}

	seen := make(map[string]int, len(frames))
	for _, fr := range frames {
		seen[fr.Data.ID]++
		if seen[fr.Data.ID] > 1 {
			t.Fatalf("evento duplicado emitido en SSE: %s", fr.Data.ID)
		}
	}
}

// 6. Dos usuarios aislados (ownership estricto y aislamiento de cursores).
func TestSSE_TwoUsersStrictlyIsolated(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	alice := createFixture(t, pg, "Expediente privado de Alice")
	bob := createFixture(t, pg, "Expediente privado de Bob")

	caseStore := store.NewPostgresCaseStore(pg)
	_, _ = caseStore.DetectEventStreamSeq(ctx)
	taskStore := store.NewPostgresTaskStore(pg)
	broker := httpapi.NewEventBroker()

	srv := openTestSSEServer(t, pg, caseStore, broker, map[string]string{
		"alice-tok": alice.userID,
		"bob-tok":   bob.userID,
	}, 20*time.Millisecond, 5*time.Second)
	defer srv.Close()

	// Bob cannot connect to Alice's SSE stream -> 404.
	reqBad, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/cases/"+alice.caseID+"/events", nil)
	reqBad.Header.Set("Authorization", "Bearer bob-tok")
	reqBad.Header.Set("X-User-Id", alice.userID)
	respBad, err := srv.Client().Do(reqBad)
	if err != nil {
		t.Fatal(err)
	}
	respBad.Body.Close()
	if respBad.StatusCode != http.StatusNotFound {
		t.Fatalf("esperado 404 para Bob accediendo a SSE de Alice, obtenido %d", respBad.StatusCode)
	}

	// Write distinct events to both cases concurrently; Alice must ONLY receive Alice's events.
	_ = taskStore.RecordEvent(ctx, alice.caseID, "task.started", map[string]any{"summary": "Secreto de Alice"})
	_ = taskStore.RecordEvent(ctx, bob.caseID, "task.started", map[string]any{"summary": "Secreto de Bob"})

	aliceFrames, _, _ := collectSSEActivityFrames(t, srv, alice.caseID, "alice-tok", "", 2, 2*time.Second)
	if len(aliceFrames) != 2 {
		t.Fatalf("esperados 2 eventos para Alice, obtenidos %d", len(aliceFrames))
	}
	for _, fr := range aliceFrames {
		if fr.Data.CaseID != alice.caseID || strings.Contains(fr.Data.Message, "Bob") {
			t.Fatalf("fuga de aislamiento hacia Alice: %+v", fr.Data)
		}
	}

	// Even if Bob passes Alice's event cursor on Bob's own case, Bob ONLY gets Bob's events.
	bobFrames, _, _ := collectSSEActivityFrames(t, srv, bob.caseID, "bob-tok", aliceFrames[1].ID, 2, 2*time.Second)
	if len(bobFrames) != 2 {
		t.Fatalf("esperados 2 eventos propios de Bob, obtenidos %d", len(bobFrames))
	}
	for _, fr := range bobFrames {
		if fr.Data.CaseID != bob.caseID || strings.Contains(fr.Data.Message, "Alice") {
			t.Fatalf("fuga de aislamiento hacia Bob: %+v", fr.Data)
		}
	}
}

// 7. Varios clientes conectados simultáneamente al mismo expediente y limpieza de suscripciones.
func TestSSE_MultipleClientsSameCase(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "SSE múltiples clientes")

	caseStore := store.NewPostgresCaseStore(pg)
	_, _ = caseStore.DetectEventStreamSeq(ctx)
	taskStore := store.NewPostgresTaskStore(pg)
	broker := httpapi.NewEventBroker()

	srv := openTestSSEServer(t, pg, caseStore, broker, map[string]string{"tok": f.userID}, 25*time.Millisecond, 5*time.Second)
	defer srv.Close()

	const clients = 3
	const liveEvents = 4
	results := make([][]sseFrame, clients)
	var wg sync.WaitGroup

	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			frames, _, _ := collectSSEActivityFrames(t, srv, f.caseID, "tok", "", 1+liveEvents, 4*time.Second)
			results[idx] = frames
		}(i)
	}

	// Wait until all 3 clients are subscribed simultaneously.
	waitUntil(t, 2*time.Second, func() (bool, error) {
		return broker.SubscriberCount(f.caseID) == clients, nil
	})

	for i := 1; i <= liveEvents; i++ {
		_ = taskStore.RecordEvent(ctx, f.caseID, "task.completed", map[string]any{"summary": fmt.Sprintf("Difusión %d", i)})
		broker.Publish(f.caseID)
		time.Sleep(15 * time.Millisecond)
	}

	wg.Wait()

	// All 3 clients must have received identical sequences, and broker must have 0 leaked subscribers.
	for i := 0; i < clients; i++ {
		if len(results[i]) != 1+liveEvents {
			t.Fatalf("cliente %d recibió %d eventos, esperados %d", i, len(results[i]), 1+liveEvents)
		}
		for j := range results[i] {
			if results[i][j].Data.ID != results[0][j].Data.ID {
				t.Fatalf("desalineación entre cliente %d y cliente 0 en posición %d", i, j)
			}
		}
	}

	waitUntil(t, 2*time.Second, func() (bool, error) {
		return broker.SubscriberCount(f.caseID) == 0 && broker.TotalSubscribers() == 0, nil
	})
}

// 8. Reconexión después de reiniciar el servidor (instancia 1 apagada -> instancia 2 con memoria limpia).
func TestSSE_ReconnectAfterServerRestart(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "SSE reinicio de servidor")

	caseStore1 := store.NewPostgresCaseStore(pg)
	_, _ = caseStore1.DetectEventStreamSeq(ctx)
	taskStore := store.NewPostgresTaskStore(pg)

	// Instance 1 starts, client connects and receives initial events.
	srv1 := openTestSSEServer(t, pg, caseStore1, httpapi.NewEventBroker(), map[string]string{"tok": f.userID}, 25*time.Millisecond, 5*time.Second)
	_ = taskStore.RecordEvent(ctx, f.caseID, "task.started", map[string]any{"summary": "Antes del reinicio"})
	beforeRestart, _, _ := collectSSEActivityFrames(t, srv1, f.caseID, "tok", "", 2, 2*time.Second)
	if len(beforeRestart) != 2 {
		t.Fatalf("esperados 2 eventos antes del reinicio, obtenidos %d", len(beforeRestart))
	}
	savedLastEventID := beforeRestart[len(beforeRestart)-1].ID

	// Shut down Server Instance 1 completely.
	srv1.Close()

	// Persist 4 events while Server 1 is down (no process memory exists).
	for i := 1; i <= 4; i++ {
		time.Sleep(5 * time.Millisecond)
		if err := taskStore.RecordEvent(ctx, f.caseID, "task.completed", map[string]any{"summary": fmt.Sprintf("Durante caída %d", i)}); err != nil {
			t.Fatal(err)
		}
	}

	// Start brand-new Server Instance 2 with completely fresh store and empty broker.
	caseStore2 := store.NewPostgresCaseStore(pg)
	_, _ = caseStore2.DetectEventStreamSeq(ctx)
	srv2 := openTestSSEServer(t, pg, caseStore2, httpapi.NewEventBroker(), map[string]string{"tok": f.userID}, 25*time.Millisecond, 5*time.Second)
	defer srv2.Close()

	afterRestart, _, _ := collectSSEActivityFrames(t, srv2, f.caseID, "tok", savedLastEventID, 4, 3*time.Second)
	if len(afterRestart) != 4 {
		t.Fatalf("esperados 4 eventos recuperados tras reiniciar servidor, obtenidos %d", len(afterRestart))
	}
	for i, fr := range afterRestart {
		want := fmt.Sprintf("Durante caída %d", i+1)
		if fr.Data.Message != want {
			t.Fatalf("evento[%d] tras reinicio: esperado %q, obtenido %q", i, want, fr.Data.Message)
		}
	}
}

// 9. Recuperación completa sin depender de la memoria del proceso (broker = nil, simulando múltiples instancias).
func TestSSE_FullRecoveryWithoutInMemoryBroker(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "SSE sin broker en memoria")

	caseStore := store.NewPostgresCaseStore(pg)
	_, _ = caseStore.DetectEventStreamSeq(ctx)
	taskStore := store.NewPostgresTaskStore(pg)

	// Explicitly pass nil broker so ZERO in-memory notifications exist.
	srv := openTestSSEServer(t, pg, caseStore, nil, map[string]string{"tok": f.userID}, 25*time.Millisecond, 5*time.Second)
	defer srv.Close()

	go func() {
		time.Sleep(40 * time.Millisecond)
		for i := 1; i <= 3; i++ {
			_ = taskStore.RecordEvent(ctx, f.caseID, "task.completed", map[string]any{"summary": fmt.Sprintf("Evento externo %d", i)})
			time.Sleep(20 * time.Millisecond)
		}
	}()

	frames, _, _ := collectSSEActivityFrames(t, srv, f.caseID, "tok", "", 4, 3*time.Second)
	if len(frames) != 4 {
		t.Fatalf("esperados 4 eventos recuperados estrictamente desde PostgreSQL (broker=nil), obtenidos %d", len(frames))
	}
	for i := 1; i <= 3; i++ {
		want := fmt.Sprintf("Evento externo %d", i)
		if frames[i].Data.Message != want {
			t.Fatalf("evento[%d]: esperado %q, obtenido %q", i, want, frames[i].Data.Message)
		}
	}
}
