package engine_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/config"
	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/engine"
	"github.com/Adrian102022/Deskathon/backend/internal/llm"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
)

func openTestDB(t *testing.T) *store.Postgres {
	t.Helper()
	dbURL := os.Getenv("EXPEDIA_TEST_DATABASE_URL")
	if dbURL == "" {
		if os.Getenv("DATABASE_URL") != "" {
			t.Fatal("seguridad de pruebas: configura EXPEDIA_TEST_DATABASE_URL apuntando a una base aislada (p. ej. expedia_test); las pruebas no pueden usar DATABASE_URL compartida")
		}
		t.Skip("omitida: configura EXPEDIA_TEST_DATABASE_URL (p. ej. .../expedia_test) para ejecutar pruebas de integración")
	}
	if err := store.RequireIsolatedTestDatabaseURL(dbURL); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pg, err := store.NewPostgres(ctx, config.Config{
		DatabaseURL: dbURL,
		DBPoolMode:  config.PoolModeTransaction,
		DBMaxConns:  10,
		DBMinConns:  1,
	})
	if err != nil {
		t.Fatalf("no se pudo conectar a PostgreSQL: %v", err)
	}
	t.Cleanup(pg.Close)
	return pg
}

func randomUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

type fixture struct {
	userID string
	caseID string
}

func createFixture(t *testing.T, pg *store.Postgres, request string) fixture {
	t.Helper()
	ctx := context.Background()
	f := fixture{
		userID: randomUUID(t),
		caseID: randomUUID(t),
	}

	if _, err := pg.Pool().Exec(ctx, `INSERT INTO auth.users (id) VALUES ($1)`, f.userID); err != nil {
		t.Fatalf("error creando auth.users fixture: %v", err)
	}
	if _, err := pg.Pool().Exec(ctx, `INSERT INTO public.cases (id, owner_id, request) VALUES ($1, $2, $3)`, f.caseID, f.userID, request); err != nil {
		t.Fatalf("error creando public.cases fixture: %v", err)
	}

	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		tx, err := pg.Pool().Begin(cleanCtx)
		if err != nil {
			t.Logf("cleanup begin failed: %v", err)
			return
		}
		defer func() { _ = tx.Rollback(cleanCtx) }()
		// Break the mutual cases <-> sources FK and immutability trigger strictly for test fixture teardown.
		_, _ = tx.Exec(cleanCtx, `SET LOCAL session_replication_role = 'replica'`)
		var hasCounters *string
		if err := tx.QueryRow(cleanCtx, `SELECT to_regclass('expedia_private.case_event_counters')::text`).Scan(&hasCounters); err == nil && hasCounters != nil {
			_, _ = tx.Exec(cleanCtx, `DELETE FROM expedia_private.case_event_counters WHERE case_id = $1`, f.caseID)
		}
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.activity_events WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.approvals WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.external_actions WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.artifacts WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.information_requests WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.case_documents WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.agent_runs WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.agent_tasks WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.sources WHERE case_id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM public.cases WHERE id = $1`, f.caseID)
		_, _ = tx.Exec(cleanCtx, `DELETE FROM auth.users WHERE id = $1`, f.userID)
		if err := tx.Commit(cleanCtx); err != nil {
			t.Logf("cleanup commit failed: %v", err)
		}
	})
	return f
}

func waitUntil(t *testing.T, timeout time.Duration, check func() (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ok, err := check()
		if err != nil {
			t.Fatalf("waitUntil error: %v", err)
		}
		if ok {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("condición no alcanzada dentro de %s", timeout)
}

// 1. Dos trabajadores intentando reclamar la misma tarea (FOR UPDATE SKIP LOCKED).
func TestConcurrentWorkersClaimSameTaskOnce(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Trámite de prueba concurrencia")

	taskStore := store.NewPostgresTaskStore(pg)
	if _, err := taskStore.DetectTaskLeases(ctx); err != nil {
		t.Fatal(err)
	}
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatalf("StartCase falló: %v", err)
	}

	startGate := make(chan struct{})
	const contenders = 4
	results := make([]*domain.ClaimedTask, contenders)
	errs := make([]error, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			results[idx], errs[idx] = taskStore.ClaimNextTask(ctx, fmt.Sprintf("worker-%d", idx), 30*time.Second, 3)
		}(i)
	}
	close(startGate)
	wg.Wait()

	claimedCount := 0
	for i := 0; i < contenders; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d devolvió error inesperado: %v", i, errs[i])
		}
		if results[i] != nil && results[i].CaseID == f.caseID {
			claimedCount++
		}
	}
	if claimedCount != 1 {
		t.Fatalf("esperado exactamente 1 reclamo exitoso para la tarea, obtenidos %d", claimedCount)
	}
}

// 2. Pausar y reanudar sin perder progreso ni reejecutar etapas completadas.
func TestPauseAndResumeLifecycle(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Trámite de prueba pausa y reanudación")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	// Block inside researcher stage until paused, proving cooperative pause and clean resume.
	researcherStarted := make(chan struct{}, 2)
	stub := llm.NewStubProvider(llm.WithHook(func(callCtx context.Context, req llm.CompletionRequest) error {
		if req.Model == string(domain.RoleResearcher) {
			select {
			case researcherStarted <- struct{}{}:
			default:
			}
			// Wait briefly so the test can pause while researcher is running.
			select {
			case <-callCtx.Done():
				return callCtx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		return nil
	}))
	orch := engine.NewOrchestrator(taskStore, stub)
	pool := engine.NewWorkerPool(taskStore, orch, engine.PoolConfig{
		Concurrency:       1,
		PollInterval:      25 * time.Millisecond,
		LeaseDuration:     10 * time.Second,
		HeartbeatInterval: 40 * time.Millisecond,
		SweepInterval:     time.Second,
		MaxAttempts:       3,
	}, nil)

	poolCtx, cancelPool := context.WithCancel(ctx)
	defer cancelPool()
	var poolWG sync.WaitGroup
	poolWG.Add(1)
	go func() {
		defer poolWG.Done()
		_ = pool.Start(poolCtx)
	}()

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatalf("StartCase falló: %v", err)
	}
	pool.Wake()

	// Wait until planner finished and researcher started running.
	select {
	case <-researcherStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout esperando inicio de researcher")
	}

	// Pause case while researcher is active.
	pauseRes, err := caseStore.PauseCase(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatalf("PauseCase falló: %v", err)
	}
	pool.CancelCase(f.caseID)
	if !pauseRes.Runtime.Paused || pauseRes.Runtime.Status != domain.StatusBlocked {
		t.Fatalf("esperado estado blocked/paused, obtenido: %+v", pauseRes.Runtime)
	}

	// Ensure no active run remains while paused.
	waitUntil(t, 3*time.Second, func() (bool, error) {
		rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
		if err != nil {
			return false, err
		}
		return rt.Status == domain.StatusBlocked && !rt.HasActiveRun, nil
	})

	// Planner must have executed exactly once and NOT be re-executed after resume.
	if got := stub.Invocations(string(domain.RolePlanner)); got != 1 {
		t.Fatalf("planner debió ejecutarse 1 vez antes de pausar, fueron %d", got)
	}

	// Resume and wait for full verified completion.
	resumeRes, err := caseStore.ResumeCase(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatalf("ResumeCase falló: %v", err)
	}
	if !resumeRes.Changed || resumeRes.Runtime.Paused {
		t.Fatalf("reanudación inesperada: %+v", resumeRes)
	}
	pool.Wake()

	waitUntil(t, 5*time.Second, func() (bool, error) {
		rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
		if err != nil {
			return false, err
		}
		return rt.Status == domain.StatusCompleted, nil
	})

	cancelPool()
	poolWG.Wait()

	if got := stub.Invocations(string(domain.RolePlanner)); got != 1 {
		t.Fatalf("planner se reejecutó tras reanudar: %d veces", got)
	}
}

// 3. Interrumpir el proceso (crash simulado) y recuperar la tarea abandonada.
func TestCrashRecoveryAbandonedRun(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Trámite de prueba recuperación tras caída")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatalf("StartCase falló: %v", err)
	}

	// Worker 1 claims the task and crashes abruptly without releasing or finishing the run.
	claim1, err := taskStore.ClaimNextTask(ctx, "crashed-worker-1", 100*time.Millisecond, 3)
	if err != nil || claim1 == nil {
		t.Fatalf("worker 1 no pudo reclamar tarea: claim=%v err=%v", claim1, err)
	}

	// While lease has not expired, Worker 2 must NOT claim the same task.
	claimDuringLease, err := taskStore.ClaimNextTask(ctx, "worker-2", 100*time.Millisecond, 3)
	if err != nil {
		t.Fatal(err)
	}
	if claimDuringLease != nil && claimDuringLease.CaseID == f.caseID {
		t.Fatal("worker 2 reclamó una tarea que todavía estaba en curso")
	}

	// Wait past the short lease duration, then run the recovery sweeper.
	time.Sleep(160 * time.Millisecond)
	recovered, err := taskStore.RecoverAbandonedRuns(ctx, 100*time.Millisecond, 3)
	if err != nil {
		t.Fatalf("RecoverAbandonedRuns falló: %v", err)
	}
	if recovered < 1 {
		t.Fatalf("se esperaba recuperar al menos 1 ejecución abandonada, recuperadas %d", recovered)
	}

	// Worker 2 now runs the full pipeline to verified completion.
	stub := llm.NewStubProvider()
	orch := engine.NewOrchestrator(taskStore, stub)
	pool := engine.NewWorkerPool(taskStore, orch, engine.PoolConfig{
		Concurrency:   1,
		LeaseDuration: 5 * time.Second,
		MaxAttempts:   3,
	}, nil)

	for i := 0; i < 6; i++ {
		worked, err := pool.RunOnce(ctx, "recovery-worker-2")
		if err != nil {
			t.Fatalf("RunOnce %d falló: %v", i, err)
		}
		if !worked {
			break
		}
	}

	rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if rt.Status != domain.StatusCompleted || rt.CompletedAt == nil {
		t.Fatalf("el expediente recuperado debía concluir en completed, obtenido: %+v", rt)
	}

	// Verify task.recovered event persisted in activity_events.
	events, err := caseStore.ListActivityEvents(ctx, f.caseID, f.userID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	foundRecovered := false
	for _, ev := range events {
		if ev.Kind == "task.recovered" {
			foundRecovered = true
			break
		}
	}
	if !foundRecovered {
		t.Fatalf("no se encontró evento task.recovered persistido en activity_events")
	}
}

// 4 & 6. Evitar ejecuciones duplicadas, comprobar aislamiento entre usuarios y persistencia de eventos.
func TestIdempotencyNoDuplicatesIsolationAndEvents(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	alice := createFixture(t, pg, "Solicitud de constancia simulada")
	bob := createFixture(t, pg, "Otro trámite ajeno")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	// Bob cannot start, pause, resume, read runtime, or read activity of Alice's case.
	if _, err := caseStore.StartCase(ctx, alice.caseID, bob.userID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Bob no debe poder iniciar el caso de Alice: %v", err)
	}
	if _, err := caseStore.GetCaseRuntime(ctx, alice.caseID, bob.userID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Bob no debe poder leer runtime de Alice: %v", err)
	}
	if _, err := caseStore.ListActivityEvents(ctx, alice.caseID, bob.userID, "", 50); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Bob no debe poder leer eventos de Alice: %v", err)
	}

	// Duplicate StartCase calls by Alice must be idempotent.
	res1, err := caseStore.StartCase(ctx, alice.caseID, alice.userID)
	if err != nil || !res1.Changed {
		t.Fatalf("primer StartCase falló: res=%+v err=%v", res1, err)
	}
	res2, err := caseStore.StartCase(ctx, alice.caseID, alice.userID)
	if err != nil || res2.Changed {
		t.Fatalf("segundo StartCase debía ser idempotente (Changed=false): res=%+v err=%v", res2, err)
	}

	// Run 3 concurrent workers over Alice's case until completion.
	stub := llm.NewStubProvider(llm.WithStageDelay(15 * time.Millisecond))
	orch := engine.NewOrchestrator(taskStore, stub)
	pool := engine.NewWorkerPool(taskStore, orch, engine.PoolConfig{
		Concurrency:       3,
		PollInterval:      20 * time.Millisecond,
		LeaseDuration:     10 * time.Second,
		HeartbeatInterval: 2 * time.Second,
		SweepInterval:     time.Second,
		MaxAttempts:       3,
	}, nil)

	poolCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = pool.Start(poolCtx)
	}()
	pool.Wake()

	waitUntil(t, 5*time.Second, func() (bool, error) {
		rt, err := caseStore.GetCaseRuntime(ctx, alice.caseID, alice.userID)
		if err != nil {
			return false, err
		}
		return rt.Status == domain.StatusCompleted, nil
	})
	cancel()
	wg.Wait()

	// Each role must have executed strictly once (zero duplicates).
	for _, role := range []domain.AgentRole{
		domain.RolePlanner,
		domain.RoleResearcher,
		domain.RoleDocumentAnalyst,
		domain.RoleAuditor,
	} {
		if got := stub.Invocations(string(role)); got != 1 {
			t.Fatalf("rol %s debió ejecutarse exactamente 1 vez, fueron %d", role, got)
		}
	}

	// Bob's untouched case must remain draft.
	bobRT, err := caseStore.GetCaseRuntime(ctx, bob.caseID, bob.userID)
	if err != nil || bobRT.Status != domain.StatusDraft {
		t.Fatalf("caso de Bob no debió alterarse: rt=%+v err=%v", bobRT, err)
	}

	// Verify activity events persisted in PostgreSQL.
	events, err := caseStore.ListActivityEvents(ctx, alice.caseID, alice.userID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, ev := range events {
		kinds[ev.Kind]++
		if ev.Message == "" {
			t.Fatalf("evento %s sin mensaje comprensible", ev.Kind)
		}
	}
	for _, requiredKind := range []string{"case.created", "engine.started", "task.started", "task.completed", "case.completed_verified"} {
		if kinds[requiredKind] == 0 {
			t.Fatalf("falta evento persistido obligatorio %q (encontrados: %v)", requiredKind, kinds)
		}
	}
}

// 7. Comprobar que los errores no producen cierres falsos del expediente.
func TestExecutionErrorsNeverCauseFalseCompletion(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Trámite con error determinista")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	// Fail document_analyst permanently across all attempts (maxAttempts = 2).
	stub := llm.NewStubProvider(llm.WithRoleFailures(string(domain.RoleDocumentAnalyst), 5))
	orch := engine.NewOrchestrator(taskStore, stub)
	pool := engine.NewWorkerPool(taskStore, orch, engine.PoolConfig{
		Concurrency:   1,
		LeaseDuration: 5 * time.Second,
		MaxAttempts:   2,
	}, nil)

	for i := 0; i < 8; i++ {
		worked, err := pool.RunOnce(ctx, "error-worker")
		if err != nil {
			t.Fatalf("RunOnce %d devolvió error: %v", i, err)
		}
		if !worked {
			break
		}
	}

	rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if rt.Status != domain.StatusFailed {
		t.Fatalf("un error persistente debe cerrar el expediente como failed y nunca completed; obtenido: %q", rt.Status)
	}
	if rt.CompletedAt != nil {
		t.Fatalf("un expediente fallido no debe tener completed_at: %v", rt.CompletedAt)
	}

	// Verify document_analyst attempted exactly maxAttempts=2 times and task.failed persisted.
	if got := stub.Invocations(string(domain.RoleDocumentAnalyst)); got != 2 {
		t.Fatalf("document_analyst debió intentar 2 veces (maxAttempts=2), fueron %d", got)
	}
	events, err := caseStore.ListActivityEvents(ctx, f.caseID, f.userID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	failEvents := 0
	for _, ev := range events {
		if ev.Kind == "task.failed" {
			failEvents++
		}
		if ev.Kind == "case.completed_verified" {
			t.Fatal("se registró case.completed_verified en un expediente fallido")
		}
	}
	if failEvents != 2 {
		t.Fatalf("esperados 2 eventos task.failed persistidos, obtenidos %d", failEvents)
	}
}
