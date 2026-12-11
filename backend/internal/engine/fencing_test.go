package engine_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/engine"
	"github.com/Adrian102022/Deskathon/backend/internal/llm"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
)

// Regression test for Audit Bug 1b:
// A stale worker whose run was recovered and reassigned to Worker 2 must receive ErrConflict
// on CancelRun and leave Worker 2's task and run untouched in 'running'.
func TestFencingStaleCancelRunRejectedAndWorker2Intact(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Regresión fencing CancelRun")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	claim1, err := taskStore.ClaimNextTask(ctx, "stale-worker-1", 50*time.Millisecond, 3)
	if err != nil || claim1 == nil {
		t.Fatalf("claim1 falló: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	if n, err := taskStore.RecoverAbandonedRuns(ctx, 50*time.Millisecond, 3); err != nil || n < 1 {
		t.Fatalf("RecoverAbandonedRuns falló: n=%d err=%v", n, err)
	}

	claim2, err := taskStore.ClaimNextTask(ctx, "fresh-worker-2", 5*time.Second, 3)
	if err != nil || claim2 == nil {
		t.Fatalf("claim2 falló: %v", err)
	}

	// Stale Worker 1 checks heartbeat -> must observe HeartbeatLeaseLost (not HeartbeatPaused).
	outcome, err := taskStore.HeartbeatRun(ctx, claim1.RunID, claim1.WorkerID, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("HeartbeatRun devolvió error: %v", err)
	}
	if outcome != store.HeartbeatLeaseLost {
		t.Fatalf("esperado HeartbeatLeaseLost para run recuperado, obtenido %q", outcome)
	}

	// Even if CancelRun is called directly with stale claim1, it must fail with ErrConflict
	// and never touch Worker 2's active task or run.
	if err := taskStore.CancelRun(ctx, *claim1, true); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("esperado domain.ErrConflict al cancelar run obsoleto, obtenido: %v", err)
	}

	var taskStatus, run2Status string
	if err := pg.Pool().QueryRow(ctx, `SELECT status FROM public.agent_tasks WHERE id = $1`, claim2.TaskID).Scan(&taskStatus); err != nil {
		t.Fatal(err)
	}
	if err := pg.Pool().QueryRow(ctx, `SELECT status FROM public.agent_runs WHERE id = $1`, claim2.RunID).Scan(&run2Status); err != nil {
		t.Fatal(err)
	}
	if taskStatus != string(domain.TaskRunning) || run2Status != string(domain.RunRunning) {
		t.Fatalf("Worker 2 fue corrompido: taskStatus=%q run2Status=%q (ambos deben ser 'running')", taskStatus, run2Status)
	}

	// Worker 2 advances cleanly.
	if err := taskStore.AdvanceStage(ctx, *claim2, store.NextStageSpec{
		NextRole:      domain.RoleResearcher,
		NextObjective: "Consultar requisitos",
		StatusSteps:   []domain.CaseStatus{domain.StatusResearching},
	}); err != nil {
		t.Fatalf("Worker 2 no pudo avanzar tras fencing de Worker 1: %v", err)
	}
}

// Regression test for Audit Bug 1c:
// A stale worker calling FailRun after Worker 2 recovered the task must receive ErrConflict
// and must NOT modify agent_tasks, cases, or insert a spurious task.failed event.
func TestFencingStaleFailRunRejectedAndWorker2Intact(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Regresión fencing FailRun")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	// maxAttempts = 2: Run 1 expires (attempt 1), Worker 2 holds Run 2 (attempt 2).
	claim1, err := taskStore.ClaimNextTask(ctx, "stale-worker-1", 50*time.Millisecond, 2)
	if err != nil || claim1 == nil {
		t.Fatalf("claim1 falló: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	if n, err := taskStore.RecoverAbandonedRuns(ctx, 50*time.Millisecond, 2); err != nil || n < 1 {
		t.Fatalf("RecoverAbandonedRuns falló: n=%d err=%v", n, err)
	}

	claim2, err := taskStore.ClaimNextTask(ctx, "fresh-worker-2", 5*time.Second, 2)
	if err != nil || claim2 == nil {
		t.Fatalf("claim2 falló: %v", err)
	}

	var failedEventsBefore int
	_ = pg.Pool().QueryRow(ctx, `SELECT count(*)::int FROM public.activity_events WHERE case_id = $1 AND kind = 'task.failed'`, f.caseID).Scan(&failedEventsBefore)

	requeued, err := taskStore.FailRun(ctx, *claim1, "error obsoleto de Worker 1")
	if !errors.Is(err, domain.ErrConflict) || requeued {
		t.Fatalf("esperado (false, domain.ErrConflict) en FailRun obsoleto, obtenido (%t, %v)", requeued, err)
	}

	var taskStatus, run2Status, caseStatus string
	var failedEventsAfter int
	_ = pg.Pool().QueryRow(ctx, `SELECT status FROM public.agent_tasks WHERE id = $1`, claim2.TaskID).Scan(&taskStatus)
	_ = pg.Pool().QueryRow(ctx, `SELECT status FROM public.agent_runs WHERE id = $1`, claim2.RunID).Scan(&run2Status)
	_ = pg.Pool().QueryRow(ctx, `SELECT status::text FROM public.cases WHERE id = $1`, f.caseID).Scan(&caseStatus)
	_ = pg.Pool().QueryRow(ctx, `SELECT count(*)::int FROM public.activity_events WHERE case_id = $1 AND kind = 'task.failed'`, f.caseID).Scan(&failedEventsAfter)

	if taskStatus != string(domain.TaskRunning) || run2Status != string(domain.RunRunning) || caseStatus != string(domain.StatusPlanning) {
		t.Fatalf("Worker 2 o caso corrompidos por FailRun obsoleto: task=%q run2=%q case=%q", taskStatus, run2Status, caseStatus)
	}
	if failedEventsAfter != failedEventsBefore {
		t.Fatalf("FailRun obsoleto insertó eventos task.failed indebidos: antes=%d después=%d", failedEventsBefore, failedEventsAfter)
	}
}

// Regression test for Audit Bug 2:
// HeartbeatRun must validate agent_runs, cases, and agent_tasks jointly and NEVER renew updated_at
// when the case is blocked/closed, the task is inactive, or the run was recovered/cancelled.
func TestHeartbeatDoesNotRenewBlockedCancelledRecoveredOrInactiveTask(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()

	t.Run("Externally_Blocked_Case_Preserves_UpdatedAt", func(t *testing.T) {
		f := createFixture(t, pg, "Regresión heartbeat caso bloqueado")
		taskStore := store.NewPostgresTaskStore(pg)
		caseStore := store.NewPostgresCaseStore(pg)
		_, _ = caseStore.StartCase(ctx, f.caseID, f.userID)
		claim, _ := taskStore.ClaimNextTask(ctx, "w1", 5*time.Second, 3)

		if _, err := pg.Pool().Exec(ctx, `UPDATE public.cases SET status = 'blocked' WHERE id = $1`, f.caseID); err != nil {
			t.Fatal(err)
		}
		var before time.Time
		_ = pg.Pool().QueryRow(ctx, `SELECT updated_at FROM public.agent_runs WHERE id = $1`, claim.RunID).Scan(&before)
		time.Sleep(30 * time.Millisecond)

		outcome, err := taskStore.HeartbeatRun(ctx, claim.RunID, "w1", 5*time.Second)
		var after time.Time
		_ = pg.Pool().QueryRow(ctx, `SELECT updated_at FROM public.agent_runs WHERE id = $1`, claim.RunID).Scan(&after)

		if err != nil {
			t.Fatalf("HeartbeatRun error: %v", err)
		}
		if outcome != store.HeartbeatPaused {
			t.Fatalf("esperado HeartbeatPaused para caso bloqueado con run activo, obtenido %q", outcome)
		}
		if !before.Equal(after) {
			t.Fatalf("updated_at no debía cambiar en caso bloqueado: before=%v after=%v", before, after)
		}
	})

	t.Run("Paused_Cancelled_Run_Preserves_UpdatedAt", func(t *testing.T) {
		f := createFixture(t, pg, "Regresión heartbeat run cancelado")
		taskStore := store.NewPostgresTaskStore(pg)
		caseStore := store.NewPostgresCaseStore(pg)
		_, _ = caseStore.StartCase(ctx, f.caseID, f.userID)
		claim, _ := taskStore.ClaimNextTask(ctx, "w1", 5*time.Second, 3)
		_, _ = caseStore.PauseCase(ctx, f.caseID, f.userID)

		var before time.Time
		_ = pg.Pool().QueryRow(ctx, `SELECT updated_at FROM public.agent_runs WHERE id = $1`, claim.RunID).Scan(&before)
		time.Sleep(30 * time.Millisecond)

		outcome, err := taskStore.HeartbeatRun(ctx, claim.RunID, "w1", 5*time.Second)
		var after time.Time
		_ = pg.Pool().QueryRow(ctx, `SELECT updated_at FROM public.agent_runs WHERE id = $1`, claim.RunID).Scan(&after)

		if err != nil || outcome != store.HeartbeatLeaseLost || !before.Equal(after) {
			t.Fatalf("esperado HeartbeatLeaseLost sin modificar updated_at: outcome=%q err=%v unchanged=%t", outcome, err, before.Equal(after))
		}
	})

	t.Run("Inactive_Task_Preserves_UpdatedAt", func(t *testing.T) {
		f := createFixture(t, pg, "Regresión heartbeat tarea inactiva")
		taskStore := store.NewPostgresTaskStore(pg)
		caseStore := store.NewPostgresCaseStore(pg)
		_, _ = caseStore.StartCase(ctx, f.caseID, f.userID)
		claim, _ := taskStore.ClaimNextTask(ctx, "w1", 5*time.Second, 3)

		if _, err := pg.Pool().Exec(ctx, `UPDATE public.agent_tasks SET status = 'blocked' WHERE id = $1`, claim.TaskID); err != nil {
			t.Fatal(err)
		}
		var before time.Time
		_ = pg.Pool().QueryRow(ctx, `SELECT updated_at FROM public.agent_runs WHERE id = $1`, claim.RunID).Scan(&before)
		time.Sleep(30 * time.Millisecond)

		outcome, err := taskStore.HeartbeatRun(ctx, claim.RunID, "w1", 5*time.Second)
		var after time.Time
		_ = pg.Pool().QueryRow(ctx, `SELECT updated_at FROM public.agent_runs WHERE id = $1`, claim.RunID).Scan(&after)

		if err != nil || outcome != store.HeartbeatLeaseLost || !before.Equal(after) {
			t.Fatalf("esperado HeartbeatLeaseLost para tarea inactiva sin renovar updated_at: outcome=%q err=%v unchanged=%t", outcome, err, before.Equal(after))
		}
	})

	t.Run("Active_Run_Renews_UpdatedAt", func(t *testing.T) {
		f := createFixture(t, pg, "Regresión heartbeat activo")
		taskStore := store.NewPostgresTaskStore(pg)
		caseStore := store.NewPostgresCaseStore(pg)
		_, _ = caseStore.StartCase(ctx, f.caseID, f.userID)
		claim, _ := taskStore.ClaimNextTask(ctx, "w1", 5*time.Second, 3)

		var before time.Time
		_ = pg.Pool().QueryRow(ctx, `SELECT updated_at FROM public.agent_runs WHERE id = $1`, claim.RunID).Scan(&before)
		time.Sleep(30 * time.Millisecond)

		outcome, err := taskStore.HeartbeatRun(ctx, claim.RunID, "w1", 5*time.Second)
		var after time.Time
		_ = pg.Pool().QueryRow(ctx, `SELECT updated_at FROM public.agent_runs WHERE id = $1`, claim.RunID).Scan(&after)

		if err != nil || outcome != store.HeartbeatActive || !after.After(before) {
			t.Fatalf("esperado HeartbeatActive renovando updated_at: outcome=%q err=%v after>%v=%t", outcome, err, before, after.After(before))
		}
	})
}

type partitionedHeartbeatStore struct {
	store.TaskStore
	blockHeartbeats atomic.Bool
}

func (p *partitionedHeartbeatStore) HeartbeatRun(ctx context.Context, runID, workerID string, leaseDuration time.Duration) (store.HeartbeatOutcome, error) {
	if p.blockHeartbeats.Load() {
		return store.HeartbeatActive, errors.New("partición de red simulada en latido")
	}
	return p.TaskStore.HeartbeatRun(ctx, runID, workerID, leaseDuration)
}

// End-to-end concurrent two-worker fencing test:
// Worker 1 claims planner and suffers a simulated network partition (dropped heartbeats);
// Sweeper recovers the expired lease; Worker 2 claims planner and runs to completion while
// Worker 1's partition heals (observing HeartbeatLeaseLost and/or returning a late error)
// without ever disrupting Worker 2.
func TestConcurrentTwoWorkersStaleRunnerDoesNotDisruptWorker2(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Regresión dos workers concurrentes con worker obsoleto")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	partitionedStore := &partitionedHeartbeatStore{TaskStore: taskStore}
	partitionedStore.blockHeartbeats.Store(true)

	worker1Entered := make(chan struct{}, 1)
	releaseWorker1 := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseWorker1) }) }
	defer release()

	var worker1Cancelled atomic.Bool
	stub1 := llm.NewStubProvider(llm.WithHook(func(callCtx context.Context, _ llm.CompletionRequest) error {
		select {
		case worker1Entered <- struct{}{}:
		default:
		}
		select {
		case <-callCtx.Done():
			worker1Cancelled.Store(true)
			return callCtx.Err()
		case <-releaseWorker1:
			return errors.New("fallo tardío de worker obsoleto")
		}
	}))
	pool1 := engine.NewWorkerPool(partitionedStore, engine.NewOrchestrator(partitionedStore, stub1), engine.PoolConfig{
		WorkerPrefix:      "stale-pool",
		Concurrency:       1,
		LeaseDuration:     90 * time.Millisecond,
		HeartbeatInterval: 30 * time.Millisecond,
		MaxAttempts:       3,
	}, nil)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = pool1.RunOnce(ctx, "stale-worker-1")
	}()

	select {
	case <-worker1Entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout esperando a que Worker 1 entre a planner")
	}

	// Wait past Worker 1's 90ms lease while its heartbeats fail due to simulated partition.
	time.Sleep(130 * time.Millisecond)
	recovered, err := taskStore.RecoverAbandonedRuns(ctx, 90*time.Millisecond, 3)
	if err != nil || recovered < 1 {
		t.Fatalf("RecoverAbandonedRuns falló: recovered=%d err=%v", recovered, err)
	}

	// Worker 2 starts and claims the recovered task.
	worker2Pool := engine.NewWorkerPool(taskStore, engine.NewOrchestrator(taskStore, llm.NewStubProvider(llm.WithStageDelay(40*time.Millisecond))), engine.PoolConfig{
		WorkerPrefix:      "healthy-pool",
		Concurrency:       2,
		PollInterval:      15 * time.Millisecond,
		LeaseDuration:     5 * time.Second,
		HeartbeatInterval: 1 * time.Second,
		SweepInterval:     2 * time.Second,
		MaxAttempts:       3,
	}, nil)

	w2Ctx, cancelW2 := context.WithCancel(ctx)
	defer cancelW2()
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = worker2Pool.Start(w2Ctx)
	}()
	worker2Pool.Wake()

	// Heal Worker 1's partition while Worker 2 is executing: Worker 1's heartbeat now observes
	// HeartbeatLeaseLost, cancels its local context, and exits without touching Worker 2's task.
	time.Sleep(35 * time.Millisecond)
	partitionedStore.blockHeartbeats.Store(false)
	time.Sleep(70 * time.Millisecond)
	release()

	waitUntil(t, 5*time.Second, func() (bool, error) {
		rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
		return rt.Status == domain.StatusCompleted, err
	})

	cancelW2()
	wg.Wait()

	if !worker1Cancelled.Load() {
		t.Fatal("Worker 1 debió cancelar su contexto local al detectar HeartbeatLeaseLost")
	}
	rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if rt.Status != domain.StatusCompleted || rt.CompletedAt == nil {
		t.Fatalf("Worker 2 debió completar el expediente intacto, obtenido: %+v", rt)
	}
}
