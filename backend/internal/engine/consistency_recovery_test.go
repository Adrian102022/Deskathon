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

// 1. Lecturas concurrentes de GetCaseRuntime desde una misma instantánea MVCC.
func TestConcurrentGetCaseRuntimeConsistentSnapshots(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Prueba instantáneas consistentes de GetCaseRuntime")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	stub := llm.NewStubProvider(llm.WithStageDelay(25 * time.Millisecond))
	pool := engine.NewWorkerPool(taskStore, engine.NewOrchestrator(taskStore, stub), engine.PoolConfig{
		Concurrency:       2,
		PollInterval:      10 * time.Millisecond,
		LeaseDuration:     5 * time.Second,
		HeartbeatInterval: 1 * time.Second,
		SweepInterval:     2 * time.Second,
		MaxAttempts:       3,
	}, nil)

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = pool.Start(runCtx)
	}()
	pool.Wake()

	// 4 concurrent readers hammer GetCaseRuntime while the case advances to completion.
	var reads atomic.Int64
	errCh := make(chan error, 16)
	readCtx, cancelReads := context.WithCancel(ctx)
	defer cancelReads()

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for readCtx.Err() == nil {
				rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
				if err != nil {
					select {
					case errCh <- err:
					default:
					}
					return
				}
				reads.Add(1)
				// Invariants that must NEVER be violated inside a single snapshot:
				if rt.CompletedTasks > rt.TotalTasks || rt.RunningTasks+rt.PendingTasks+rt.CompletedTasks > rt.TotalTasks {
					select {
					case errCh <- errors.New("conteo de tareas inconsistente en snapshot"):
					default:
					}
					return
				}
				if rt.Paused != (rt.Status == domain.StatusBlocked) {
					select {
					case errCh <- errors.New("bandera paused contradictoria con status"):
					default:
					}
					return
				}
				if rt.Status == domain.StatusCompleted && (rt.HasActiveRun || rt.RunningTasks > 0 || rt.PendingTasks > 0 || rt.CompletedAt == nil) {
					select {
					case errCh <- errors.New("instantánea contradictoria: caso completed con tareas o run activo"):
					default:
					}
					return
				}
				if rt.HasActiveRun && rt.Status == domain.StatusDraft {
					select {
					case errCh <- errors.New("instantánea contradictoria: draft con run activo"):
					default:
					}
					return
				}
			}
		}()
	}

	waitUntil(t, 5*time.Second, func() (bool, error) {
		rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
		return rt.Status == domain.StatusCompleted, err
	})

	cancelReads()
	cancelRun()
	wg.Wait()

	close(errCh)
	for err := range errCh {
		t.Fatalf("inconsistencia detectada en lectura concurrente de GetCaseRuntime: %v", err)
	}
	if reads.Load() < 10 {
		t.Fatalf("muy pocas lecturas concurrentes ejecutadas: %d", reads.Load())
	}
	t.Logf("verificadas %d lecturas concurrentes de GetCaseRuntime sin instantáneas contradictorias", reads.Load())
}

// 2. Reanudación desde blocked con solicitudes de información pendientes (awaiting_input) y posterior entrega.
func TestResumeFromBlockedWithPendingInformationRequests(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Prueba reanudación awaiting_input")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	// Complete planner stage cleanly (so planner is already completed).
	claim, err := taskStore.ClaimNextTask(ctx, "worker-init", 5*time.Second, 3)
	if err != nil || claim == nil {
		t.Fatalf("claim planner falló: %v", err)
	}
	if err := taskStore.AdvanceStage(ctx, *claim, store.NextStageSpec{
		StatusSteps: []domain.CaseStatus{domain.StatusAwaitingInput},
		Summary:     "Planificación completada; falta información del usuario.",
	}); err != nil {
		t.Fatalf("AdvanceStage a awaiting_input falló: %v", err)
	}

	// Register a real information request via the existing RPC.
	var requestID string
	if err := pg.Pool().QueryRow(ctx, `
		SELECT public.request_case_information($1, '¿Cuál es tu municipio?', 'Para validar cobertura', 'text')::text
	`, f.caseID).Scan(&requestID); err != nil {
		t.Fatalf("request_case_information falló: %v", err)
	}

	// User pauses while awaiting_input -> blocked.
	pauseRes, err := caseStore.PauseCase(ctx, f.caseID, f.userID)
	if err != nil || pauseRes.Runtime.Status != domain.StatusBlocked {
		t.Fatalf("PauseCase falló: res=%+v err=%v", pauseRes, err)
	}

	// ResumeCase from blocked MUST restore awaiting_input without duplicating tasks.
	resumeToInput, err := caseStore.ResumeCase(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatalf("ResumeCase desde blocked falló: %v", err)
	}
	if resumeToInput.Runtime.Status != domain.StatusAwaitingInput {
		t.Fatalf("esperado awaiting_input al reanudar con pregunta pendiente, obtenido %q", resumeToInput.Runtime.Status)
	}
	if resumeToInput.Runtime.TotalTasks != 1 {
		t.Fatalf("no debía crear tareas duplicadas al restaurar awaiting_input; TotalTasks=%d", resumeToInput.Runtime.TotalTasks)
	}

	// Calling ResumeCase while question is still unanswered must fail with ErrConflict.
	if _, err := caseStore.ResumeCase(ctx, f.caseID, f.userID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("esperado ErrConflict mientras existan preguntas sin entregar, obtenido: %v", err)
	}

	// User submits the answer via the existing RPC save_case_information.
	var rev int
	if err := pg.Pool().QueryRow(ctx, `
		SELECT public.save_case_information($1, $2, $3, 0, 'Guadalajara', NULL, true)
	`, f.userID, f.caseID, requestID).Scan(&rev); err != nil {
		t.Fatalf("save_case_information falló: %v", err)
	}

	// Now ResumeCase advances out of awaiting_input without restarting planner.
	resumeActive, err := caseStore.ResumeCase(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatalf("ResumeCase tras responder falló: %v", err)
	}
	if resumeActive.Runtime.Status != domain.StatusResearching {
		t.Fatalf("esperado researching como siguiente etapa tras planner completado, obtenido %q", resumeActive.Runtime.Status)
	}

	// Worker completes the remaining stages (researcher -> document_analyst -> auditor).
	stub := llm.NewStubProvider()
	pool := engine.NewWorkerPool(taskStore, engine.NewOrchestrator(taskStore, stub), engine.PoolConfig{
		Concurrency:   1,
		LeaseDuration: 5 * time.Second,
		MaxAttempts:   3,
	}, nil)
	for i := 0; i < 6; i++ {
		worked, err := pool.RunOnce(ctx, "resume-worker")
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
	if rt.Status != domain.StatusCompleted || rt.TotalTasks != 4 || rt.CompletedTasks != 4 {
		t.Fatalf("esperado completed con 4 tareas únicas, obtenido: %+v", rt)
	}
	if stub.Invocations(string(domain.RolePlanner)) != 0 {
		t.Fatalf("planner ya estaba completado y no debía reejecutarse; invocaciones=%d", stub.Invocations(string(domain.RolePlanner)))
	}
}

// 3. Reanudación desde blocked con autorizaciones pendientes (awaiting_approval).
func TestResumeFromBlockedWithPendingApproval(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Prueba reanudación awaiting_approval")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	// Move case to preparing and request an approval using the real RPC.
	if _, err := pg.Pool().Exec(ctx, `UPDATE public.cases SET status = 'preparing' WHERE id = $1`, f.caseID); err != nil {
		t.Fatal(err)
	}
	var taskID string
	if err := pg.Pool().QueryRow(ctx, `SELECT id::text FROM public.agent_tasks WHERE case_id = $1 LIMIT 1`, f.caseID).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Pool().Exec(ctx, `UPDATE public.agent_tasks SET status = 'completed' WHERE id = $1`, taskID); err != nil {
		t.Fatal(err)
	}
	var actionID string
	if err := pg.Pool().QueryRow(ctx, `
		INSERT INTO public.external_actions (case_id, task_id, tool_id, target, description, input, effect, requires_approval, required)
		VALUES ($1, $2, 'portal_demo', 'Dependencia ejemplo', 'Enviar solicitud', '{"fields":{"Solicitante":"Prueba"},"attachments":[]}'::jsonb, 'irreversible', true, true)
		RETURNING id::text
	`, f.caseID, taskID).Scan(&actionID); err != nil {
		t.Fatalf("insert external_actions falló: %v", err)
	}
	if _, err := pg.Pool().Exec(ctx, `
		SELECT public.request_case_approval($1, $2, 1, clock_timestamp() + interval '1 hour')
	`, f.caseID, actionID); err != nil {
		t.Fatalf("request_case_approval falló: %v", err)
	}

	// Pause while awaiting_approval -> blocked.
	if _, err := caseStore.PauseCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatalf("PauseCase en awaiting_approval falló: %v", err)
	}

	// ResumeCase from blocked MUST restore awaiting_approval and NOT schedule new tasks.
	res, err := caseStore.ResumeCase(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatalf("ResumeCase desde blocked con aprobación pendiente falló: %v", err)
	}
	if res.Runtime.Status != domain.StatusAwaitingApproval {
		t.Fatalf("esperado awaiting_approval, obtenido %q", res.Runtime.Status)
	}
	if res.Runtime.PendingTasks != 0 || res.Runtime.TotalTasks != 1 || res.Runtime.PendingApprovals != 1 {
		t.Fatalf("no debía crear tareas nuevas en awaiting_approval: %+v", res.Runtime)
	}

	// Worker must NOT claim anything while awaiting_approval.
	claim, err := taskStore.ClaimNextTask(ctx, "worker-check", 5*time.Second, 3)
	if err != nil {
		t.Fatal(err)
	}
	if claim != nil && claim.CaseID == f.caseID {
		t.Fatal("un worker reclamó una tarea en un expediente awaiting_approval")
	}

	// Calling ResumeCase again while awaiting_approval must fail with ErrConflict.
	if _, err := caseStore.ResumeCase(ctx, f.caseID, f.userID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("esperado ErrConflict al reanudar en awaiting_approval, obtenido: %v", err)
	}
}

// 4. Reanudación con etapas anteriores completadas sin duplicar ni reiniciar etapas.
func TestResumePreservesCompletedStagesNoDuplicates(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Prueba reanudación preservando etapas completadas")

	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	// Complete planner and researcher, pause before document_analyst is even created.
	claim1, _ := taskStore.ClaimNextTask(ctx, "w1", 5*time.Second, 3)
	if err := taskStore.AdvanceStage(ctx, *claim1, store.NextStageSpec{
		NextRole:      domain.RoleResearcher,
		NextObjective: "Consultar requisitos",
		StatusSteps:   []domain.CaseStatus{domain.StatusResearching},
	}); err != nil {
		t.Fatal(err)
	}
	claim2, _ := taskStore.ClaimNextTask(ctx, "w1", 5*time.Second, 3)
	if err := taskStore.AdvanceStage(ctx, *claim2, store.NextStageSpec{
		StatusSteps: []domain.CaseStatus{domain.StatusAnalyzing},
	}); err != nil {
		t.Fatal(err)
	}

	// Pause with 2 completed tasks and 0 pending/blocked tasks.
	if _, err := caseStore.PauseCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatal(err)
	}

	res, err := caseStore.ResumeCase(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatalf("ResumeCase falló: %v", err)
	}
	if res.Runtime.Status != domain.StatusAnalyzing || res.Runtime.PendingTasks != 1 || res.Runtime.CompletedTasks != 2 {
		t.Fatalf("esperado analyzing con 1 tarea pendiente (document_analyst) y 2 completadas, obtenido: %+v", res.Runtime)
	}

	stub := llm.NewStubProvider()
	pool := engine.NewWorkerPool(taskStore, engine.NewOrchestrator(taskStore, stub), engine.PoolConfig{
		Concurrency:   1,
		LeaseDuration: 5 * time.Second,
		MaxAttempts:   3,
	}, nil)
	for i := 0; i < 6; i++ {
		worked, err := pool.RunOnce(ctx, "w2")
		if err != nil {
			t.Fatal(err)
		}
		if !worked {
			break
		}
	}

	if stub.Invocations(string(domain.RolePlanner)) != 0 || stub.Invocations(string(domain.RoleResearcher)) != 0 {
		t.Fatalf("no debían reejecutarse etapas completadas: planner=%d researcher=%d",
			stub.Invocations(string(domain.RolePlanner)), stub.Invocations(string(domain.RoleResearcher)))
	}
	if stub.Invocations(string(domain.RoleDocumentAnalyst)) != 1 || stub.Invocations(string(domain.RoleAuditor)) != 1 {
		t.Fatalf("etapas restantes debían ejecutarse exactamente 1 vez: analyst=%d auditor=%d",
			stub.Invocations(string(domain.RoleDocumentAnalyst)), stub.Invocations(string(domain.RoleAuditor)))
	}

	rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if rt.Status != domain.StatusCompleted || rt.TotalTasks != 4 || rt.CompletedTasks != 4 {
		t.Fatalf("esperado completed con 4 tareas únicas, obtenido: %+v", rt)
	}
}

// 5. Dos o más runs vencidos pertenecientes al mismo expediente + protección de worker activo.
func TestRecoverAbandonedRunsMultipleExpiredRunsSameCase(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()

	t.Run("Two_Expired_Runs_On_Two_Tasks_Same_Case_No_Batch_Rollback", func(t *testing.T) {
		f := createFixture(t, pg, "Prueba dos runs vencidos mismo expediente")
		taskStore := store.NewPostgresTaskStore(pg)
		caseStore := store.NewPostgresCaseStore(pg)
		_, _ = caseStore.StartCase(ctx, f.caseID, f.userID)

		// Create a second task on the same case and mark both running with expired runs (maxAttempts=1
		// so the first recovery transitions the case to 'failed', testing that the second run does NOT
		// trip guard_task and roll back the batch).
		var task1ID, task2ID string
		_ = pg.Pool().QueryRow(ctx, `SELECT id::text FROM public.agent_tasks WHERE case_id = $1 LIMIT 1`, f.caseID).Scan(&task1ID)
		if err := pg.Pool().QueryRow(ctx, `
			INSERT INTO public.agent_tasks (case_id, agent_role, objective, status, required)
			VALUES ($1, 'researcher', 'Segunda tarea simultánea vencida', 'running', true)
			RETURNING id::text
		`, f.caseID).Scan(&task2ID); err != nil {
			t.Fatal(err)
		}
		_, _ = pg.Pool().Exec(ctx, `UPDATE public.agent_tasks SET status = 'running' WHERE id = $1`, task1ID)

		oldTS := time.Now().UTC().Add(-2 * time.Minute)
		if _, err := pg.Pool().Exec(ctx, `
			INSERT INTO public.agent_runs (case_id, task_id, status, started_at, updated_at)
			VALUES ($1, $2, 'running', $4, $4), ($1, $3, 'running', $4, $4)
		`, f.caseID, task1ID, task2ID, oldTS); err != nil {
			t.Fatal(err)
		}

		recovered, err := taskStore.RecoverAbandonedRuns(ctx, 50*time.Millisecond, 1)
		if err != nil {
			t.Fatalf("RecoverAbandonedRuns no debía fallar con dos runs vencidos del mismo caso: %v", err)
		}
		if recovered != 2 {
			t.Fatalf("esperados 2 runs recuperados/cerrados, obtenidos %d", recovered)
		}

		var runningRuns int
		var caseStatus string
		_ = pg.Pool().QueryRow(ctx, `SELECT count(*)::int FROM public.agent_runs WHERE case_id = $1 AND status = 'running'`, f.caseID).Scan(&runningRuns)
		_ = pg.Pool().QueryRow(ctx, `SELECT status::text FROM public.cases WHERE id = $1`, f.caseID).Scan(&caseStatus)
		if runningRuns != 0 || caseStatus != string(domain.StatusFailed) {
			t.Fatalf("esperado 0 runs activos y caso failed, obtenido runningRuns=%d caseStatus=%q", runningRuns, caseStatus)
		}
	})

	t.Run("Expired_Orphan_Run_Does_Not_Disrupt_Active_Worker_On_Same_Task", func(t *testing.T) {
		f := createFixture(t, pg, "Prueba run huérfano junto a worker activo")
		taskStore := store.NewPostgresTaskStore(pg)
		caseStore := store.NewPostgresCaseStore(pg)
		_, _ = caseStore.StartCase(ctx, f.caseID, f.userID)

		// Active worker claims task cleanly (fresh updated_at = clock_timestamp()).
		activeClaim, err := taskStore.ClaimNextTask(ctx, "active-worker", 5*time.Second, 3)
		if err != nil || activeClaim == nil {
			t.Fatal(err)
		}

		// Simulate an expired orphan run on the same task (e.g. legacy/anomaly row).
		oldTS := time.Now().UTC().Add(-2 * time.Minute)
		var orphanRunID string
		if err := pg.Pool().QueryRow(ctx, `
			INSERT INTO public.agent_runs (case_id, task_id, status, started_at, updated_at)
			VALUES ($1, $2, 'running', $3, $3)
			RETURNING id::text
		`, f.caseID, activeClaim.TaskID, oldTS).Scan(&orphanRunID); err != nil {
			t.Fatal(err)
		}

		recovered, err := taskStore.RecoverAbandonedRuns(ctx, 10*time.Second, 3)
		if err != nil {
			t.Fatalf("RecoverAbandonedRuns error: %v", err)
		}
		if recovered != 1 {
			t.Fatalf("esperado 1 run huérfano cerrado, obtenidos %d", recovered)
		}

		// Orphan run must be 'failed', while active worker's run AND task must remain 'running'.
		var orphanStatus, activeRunStatus, taskStatus string
		_ = pg.Pool().QueryRow(ctx, `SELECT status FROM public.agent_runs WHERE id = $1`, orphanRunID).Scan(&orphanStatus)
		_ = pg.Pool().QueryRow(ctx, `SELECT status FROM public.agent_runs WHERE id = $1`, activeClaim.RunID).Scan(&activeRunStatus)
		_ = pg.Pool().QueryRow(ctx, `SELECT status FROM public.agent_tasks WHERE id = $1`, activeClaim.TaskID).Scan(&taskStatus)

		if orphanStatus != string(domain.RunFailed) || activeRunStatus != string(domain.RunRunning) || taskStatus != string(domain.TaskRunning) {
			t.Fatalf("worker activo fue afectado: orphan=%q activeRun=%q task=%q", orphanStatus, activeRunStatus, taskStatus)
		}
	})
}

// 6 & 7. Recuperación concurrente por varios workers sin tareas ni ejecuciones duplicadas.
func TestConcurrentRecoveryByMultipleWorkersNoDuplicates(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()

	const numCases = 5
	fixtures := make([]fixture, numCases)
	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = taskStore.DetectTaskLeases(ctx)
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)

	for i := 0; i < numCases; i++ {
		fixtures[i] = createFixture(t, pg, "Prueba recuperación concurrente sin duplicados")
		if _, err := caseStore.StartCase(ctx, fixtures[i].caseID, fixtures[i].userID); err != nil {
			t.Fatal(err)
		}
		// Claim and abandon each case's planner task.
		claim, err := taskStore.ClaimNextTask(ctx, "crashed-worker", 60*time.Millisecond, 3)
		if err != nil || claim == nil {
			t.Fatalf("claim inicial %d falló: %v", i, err)
		}
	}

	// Wait past the 60ms lease duration so all 5 runs are expired simultaneously.
	time.Sleep(100 * time.Millisecond)

	// Launch 4 concurrent recovery sweepers racing simultaneously.
	const sweepers = 4
	startGate := make(chan struct{})
	var totalRecovered atomic.Int32
	var sweepWG sync.WaitGroup
	sweepErrs := make(chan error, sweepers)
	for i := 0; i < sweepers; i++ {
		sweepWG.Add(1)
		go func() {
			defer sweepWG.Done()
			<-startGate
			n, err := taskStore.RecoverAbandonedRuns(ctx, 60*time.Millisecond, 3)
			if err != nil {
				sweepErrs <- err
				return
			}
			totalRecovered.Add(int32(n))
		}()
	}
	close(startGate)
	sweepWG.Wait()
	close(sweepErrs)
	for err := range sweepErrs {
		t.Fatalf("error en recuperación concurrente: %v", err)
	}
	if int(totalRecovered.Load()) != numCases {
		t.Fatalf("esperados exactamente %d runs recuperados entre %d sweepers concurrentes, obtenidos %d", numCases, sweepers, totalRecovered.Load())
	}

	// Now 3 concurrent workers execute all 5 recovered cases to completion.
	pool := engine.NewWorkerPool(taskStore, engine.NewOrchestrator(taskStore, llm.NewStubProvider(llm.WithStageDelay(10*time.Millisecond))), engine.PoolConfig{
		Concurrency:       3,
		PollInterval:      15 * time.Millisecond,
		LeaseDuration:     5 * time.Second,
		HeartbeatInterval: 1 * time.Second,
		SweepInterval:     2 * time.Second,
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

	waitUntil(t, 8*time.Second, func() (bool, error) {
		for _, f := range fixtures {
			rt, err := caseStore.GetCaseRuntime(ctx, f.caseID, f.userID)
			if err != nil {
				return false, err
			}
			if rt.Status != domain.StatusCompleted {
				return false, nil
			}
		}
		return true, nil
	})
	cancel()
	wg.Wait()

	// Verify strictly 4 tasks and 5 runs (1 crashed + 4 completed) per case — zero duplicates!
	for _, f := range fixtures {
		var tasksCount, completedRuns, failedRuns int
		_ = pg.Pool().QueryRow(ctx, `SELECT count(*)::int FROM public.agent_tasks WHERE case_id = $1`, f.caseID).Scan(&tasksCount)
		_ = pg.Pool().QueryRow(ctx, `SELECT count(*)::int FROM public.agent_runs WHERE case_id = $1 AND status = 'completed'`, f.caseID).Scan(&completedRuns)
		_ = pg.Pool().QueryRow(ctx, `SELECT count(*)::int FROM public.agent_runs WHERE case_id = $1 AND status = 'failed'`, f.caseID).Scan(&failedRuns)
		if tasksCount != 4 || completedRuns != 4 || failedRuns != 1 {
			t.Fatalf("caso %s inconsistente tras recuperación concurrente: tasks=%d completedRuns=%d failedRuns=%d",
				f.caseID, tasksCount, completedRuns, failedRuns)
		}
	}
}
