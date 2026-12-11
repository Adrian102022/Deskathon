package store

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/jackc/pgx/v5"
)

// ReferenceSource describes an optional consulted source recorded during a stage.
type ReferenceSource struct {
	URL       string
	Title     string
	Publisher string
}

// NextStageSpec describes the idempotent follow-up task and case status transitions after a stage succeeds.
type NextStageSpec struct {
	NextRole        domain.AgentRole
	NextObjective   string
	StatusSteps     []domain.CaseStatus
	Summary         string
	ReferenceSource *ReferenceSource
}

// CompletionSpec describes the verified closing source required by guard_case.
type CompletionSpec struct {
	URL              string
	Title            string
	Publisher        string
	VerificationNote string
	Summary          string
}

// HeartbeatOutcome distinguishes an active renewed lease, a legitimate pause/close,
// and complete loss of run ownership (already recovered, cancelled, or reassigned).
type HeartbeatOutcome string

const (
	HeartbeatActive    HeartbeatOutcome = "active"
	HeartbeatPaused    HeartbeatOutcome = "paused"
	HeartbeatLeaseLost HeartbeatOutcome = "lease_lost"
)

// TaskStore defines durable worker persistence, leasing, heartbeat, and crash-recovery operations.
type TaskStore interface {
	DetectTaskLeases(ctx context.Context) (bool, error)
	HasTaskLeases() bool
	ClaimNextTask(ctx context.Context, workerID string, leaseDuration time.Duration, maxAttempts int) (*domain.ClaimedTask, error)
	HeartbeatRun(ctx context.Context, runID, workerID string, leaseDuration time.Duration) (HeartbeatOutcome, error)
	CountReadyDocuments(ctx context.Context, caseID string) (int, error)
	RecordEvent(ctx context.Context, caseID, kind string, detail map[string]any) error
	AdvanceStage(ctx context.Context, claim domain.ClaimedTask, next NextStageSpec) error
	CompleteCase(ctx context.Context, claim domain.ClaimedTask, spec CompletionSpec) error
	FailRun(ctx context.Context, claim domain.ClaimedTask, summary string) (requeued bool, err error)
	CancelRun(ctx context.Context, claim domain.ClaimedTask, markTaskBlocked bool) error
	RecoverAbandonedRuns(ctx context.Context, leaseDuration time.Duration, maxAttempts int) (int, error)
}

// PostgresTaskStore implements durable claiming, leases, heartbeats, and crash recovery.
// It checks whether expedia_private.task_leases exists before using it, and works natively
// on the existing public.agent_tasks + public.agent_runs schema when absent.
type PostgresTaskStore struct {
	pg            *Postgres
	hasTaskLeases atomic.Bool
}

// NewPostgresTaskStore constructs a PostgresTaskStore bound to the existing ExpedIA schema.
func NewPostgresTaskStore(pg *Postgres) *PostgresTaskStore {
	return &PostgresTaskStore{pg: pg}
}

// DetectTaskLeases inspects PostgreSQL once to check whether expedia_private.task_leases exists.
func (s *PostgresTaskStore) DetectTaskLeases(ctx context.Context) (bool, error) {
	var exists bool
	if err := s.pg.pool.QueryRow(ctx, `SELECT to_regclass('expedia_private.task_leases') IS NOT NULL`).Scan(&exists); err != nil {
		return false, fmt.Errorf("store: error verificando expedia_private.task_leases: %w", err)
	}
	s.hasTaskLeases.Store(exists)
	return exists, nil
}

// HasTaskLeases returns the cached result of DetectTaskLeases.
func (s *PostgresTaskStore) HasTaskLeases() bool {
	return s.hasTaskLeases.Load()
}

// ClaimNextTask atomically claims a single pending task using FOR UPDATE SKIP LOCKED.
// Returns (nil, nil) when no eligible pending task is available.
func (s *PostgresTaskStore) ClaimNextTask(ctx context.Context, workerID string, leaseDuration time.Duration, maxAttempts int) (*domain.ClaimedTask, error) {
	if maxAttempts < 1 {
		maxAttempts = 3
	}
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: no se pudo iniciar transacción de reclamo: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const claimQuery = `
		SELECT t.id::text, t.case_id::text, c.owner_id::text, t.agent_role, t.objective, c.request, c.status::text
		FROM public.cases c
		JOIN public.agent_tasks t ON t.case_id = c.id
		WHERE t.status = 'pending'
		  AND c.status IN ('planning', 'researching', 'analyzing', 'preparing', 'verifying')
		  AND NOT EXISTS (
			SELECT 1
			FROM public.agent_runs r
			WHERE r.case_id = t.case_id AND r.task_id = t.id AND r.status = 'running'
		  )
		ORDER BY t.created_at ASC, t.id ASC
		FOR UPDATE OF c, t SKIP LOCKED
		LIMIT 1
	`
	var claim domain.ClaimedTask
	var rawRole, rawStatus string
	err = tx.QueryRow(ctx, claimQuery).Scan(
		&claim.TaskID,
		&claim.CaseID,
		&claim.OwnerID,
		&rawRole,
		&claim.Objective,
		&claim.CaseRequest,
		&rawStatus,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: error buscando tarea pendiente: %w", err)
	}
	claim.Role = domain.AgentRole(rawRole)
	claim.CaseStatus = domain.CaseStatus(rawStatus)
	claim.MaxAttempts = maxAttempts
	claim.WorkerID = workerID

	var priorRuns int
	if err := tx.QueryRow(ctx, `
		SELECT count(*)::int FROM public.agent_runs WHERE case_id = $1 AND task_id = $2
	`, claim.CaseID, claim.TaskID).Scan(&priorRuns); err != nil {
		return nil, fmt.Errorf("store: error contando intentos previos: %w", err)
	}
	claim.Attempt = priorRuns + 1

	cmdTag, err := tx.Exec(ctx, `
		UPDATE public.agent_tasks
		SET status = 'running'
		WHERE id = $1 AND case_id = $2 AND status = 'pending'
	`, claim.TaskID, claim.CaseID)
	if err != nil {
		return nil, fmt.Errorf("store: error marcando tarea en curso: %w", err)
	}
	if cmdTag.RowsAffected() != 1 {
		return nil, nil
	}

	if err := tx.QueryRow(ctx, `
		INSERT INTO public.agent_runs (case_id, task_id, status, started_at, updated_at)
		VALUES ($1, $2, 'running', clock_timestamp(), clock_timestamp())
		RETURNING id::text
	`, claim.CaseID, claim.TaskID).Scan(&claim.RunID); err != nil {
		return nil, fmt.Errorf("store: error creando agent_run: %w", err)
	}

	if s.hasTaskLeases.Load() {
		leaseMs := maxInt(1, int(leaseDuration.Milliseconds()))
		if _, err := tx.Exec(ctx, `
			INSERT INTO expedia_private.task_leases (run_id, case_id, task_id, worker_id, leased_until, attempt, max_attempts)
			VALUES ($1, $2, $3, $4, clock_timestamp() + ($5 * interval '1 millisecond'), $6, $7)
		`, claim.RunID, claim.CaseID, claim.TaskID, workerID, leaseMs, claim.Attempt, maxAttempts); err != nil {
			return nil, fmt.Errorf("store: error registrando task_lease: %w", err)
		}
	}

	if err := insertActivity(ctx, tx, claim.CaseID, nil, "task.started", map[string]any{
		"task_id": claim.TaskID,
		"run_id":  claim.RunID,
		"role":    string(claim.Role),
		"attempt": claim.Attempt,
		"summary": fmt.Sprintf("Iniciando etapa: %s.", claim.Objective),
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("store: error confirmando reclamo de tarea: %w", err)
	}
	return &claim, nil
}

// HeartbeatRun validates agent_runs, agent_tasks, and cases jointly before renewing any lease
// timestamp. It never modifies updated_at or leased_until when the case is paused/closed,
// the task is no longer running, or the run has already been recovered/cancelled.
func (s *PostgresTaskStore) HeartbeatRun(ctx context.Context, runID, workerID string, leaseDuration time.Duration) (HeartbeatOutcome, error) {
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return HeartbeatActive, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if s.hasTaskLeases.Load() {
		leaseMs := maxInt(1, int(leaseDuration.Milliseconds()))
		cmdLease, err := tx.Exec(ctx, `
			UPDATE expedia_private.task_leases
			SET leased_until = clock_timestamp() + ($3 * interval '1 millisecond')
			WHERE run_id = $1 AND worker_id = $2 AND pause_requested = false
		`, runID, workerID, leaseMs)
		if err != nil {
			return HeartbeatActive, fmt.Errorf("store: error actualizando task_leases: %w", err)
		}
		if cmdLease.RowsAffected() != 1 {
			var pauseRequested bool
			err := tx.QueryRow(ctx, `
				SELECT pause_requested
				FROM expedia_private.task_leases
				WHERE run_id = $1 AND worker_id = $2
			`, runID, workerID).Scan(&pauseRequested)
			if err == nil && pauseRequested {
				return HeartbeatPaused, nil
			}
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return HeartbeatActive, fmt.Errorf("store: error verificando estado de task_leases: %w", err)
			}
			return HeartbeatLeaseLost, nil
		}
	}

	cmdRun, err := tx.Exec(ctx, `
		UPDATE public.agent_runs r
		SET status = 'running'
		FROM public.cases c, public.agent_tasks t
		WHERE r.id = $1
		  AND r.case_id = c.id
		  AND r.case_id = t.case_id
		  AND r.task_id = t.id
		  AND r.status = 'running'
		  AND t.status = 'running'
		  AND c.status IN ('planning', 'researching', 'analyzing', 'preparing', 'verifying')
	`, runID)
	if err != nil {
		return HeartbeatActive, fmt.Errorf("store: error renovando latido de ejecución: %w", err)
	}
	if cmdRun.RowsAffected() == 1 {
		if err := tx.Commit(ctx); err != nil {
			return HeartbeatActive, err
		}
		return HeartbeatActive, nil
	}

	// Zero rows updated: classify why without committing any timestamp mutation.
	var runStatus, taskStatus, caseStatus string
	err = tx.QueryRow(ctx, `
		SELECT r.status, t.status, c.status::text
		FROM public.agent_runs r
		JOIN public.cases c ON c.id = r.case_id
		JOIN public.agent_tasks t ON t.case_id = r.case_id AND t.id = r.task_id
		WHERE r.id = $1
	`, runID).Scan(&runStatus, &taskStatus, &caseStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return HeartbeatLeaseLost, nil
	}
	if err != nil {
		return HeartbeatActive, fmt.Errorf("store: error inspeccionando estado tras latido sin cambios: %w", err)
	}

	if runStatus != string(domain.RunRunning) || taskStatus != string(domain.TaskRunning) {
		return HeartbeatLeaseLost, nil
	}
	return HeartbeatPaused, nil
}

// CountReadyDocuments returns how many user documents are ready on the case (read-only).
func (s *PostgresTaskStore) CountReadyDocuments(ctx context.Context, caseID string) (int, error) {
	var count int
	if err := s.pg.pool.QueryRow(ctx, `
		SELECT count(*)::int FROM public.case_documents WHERE case_id = $1 AND storage_state = 'ready'
	`, caseID).Scan(&count); err != nil {
		return 0, fmt.Errorf("store: error contando documentos listos: %w", err)
	}
	return count, nil
}

// RecordEvent appends a single event to public.activity_events.
func (s *PostgresTaskStore) RecordEvent(ctx context.Context, caseID, kind string, detail map[string]any) error {
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := insertActivity(ctx, tx, caseID, nil, kind, detail); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AdvanceStage atomically completes the current task/run, records optional reference source,
// creates the next task idempotently, and advances case status without violating guard_case.
func (s *PostgresTaskStore) AdvanceStage(ctx context.Context, claim domain.ClaimedTask, next NextStageSpec) error {
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentStatus string
	if err := tx.QueryRow(ctx, `SELECT status::text FROM public.cases WHERE id = $1 FOR UPDATE`, claim.CaseID).Scan(&currentStatus); err != nil {
		return fmt.Errorf("store: error bloqueando expediente al avanzar: %w", err)
	}
	if currentStatus == string(domain.StatusBlocked) || currentStatus == string(domain.StatusCompleted) || currentStatus == string(domain.StatusFailed) {
		return domain.ErrConflict
	}

	cmd, err := tx.Exec(ctx, `
		UPDATE public.agent_runs
		SET status = 'completed', finished_at = GREATEST(clock_timestamp(), started_at)
		WHERE id = $1 AND case_id = $2 AND status = 'running'
	`, claim.RunID, claim.CaseID)
	if err != nil {
		return fmt.Errorf("store: error completando agent_run: %w", err)
	}
	if cmd.RowsAffected() != 1 {
		return domain.ErrConflict
	}

	cmdTask, err := tx.Exec(ctx, `
		UPDATE public.agent_tasks
		SET status = 'completed'
		WHERE id = $1 AND case_id = $2 AND status = 'running'
	`, claim.TaskID, claim.CaseID)
	if err != nil {
		return fmt.Errorf("store: error completando agent_task: %w", err)
	}
	if cmdTask.RowsAffected() != 1 {
		return domain.ErrConflict
	}

	if s.hasTaskLeases.Load() {
		_, _ = tx.Exec(ctx, `DELETE FROM expedia_private.task_leases WHERE run_id = $1`, claim.RunID)
	}

	if next.ReferenceSource != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO public.sources (case_id, url, title, publisher, purpose, consulted_at)
			VALUES ($1, $2, $3, $4, 'reference', clock_timestamp())
		`, claim.CaseID, next.ReferenceSource.URL, next.ReferenceSource.Title, next.ReferenceSource.Publisher); err != nil {
			return fmt.Errorf("store: error registrando fuente de referencia: %w", err)
		}
	}

	if next.NextRole != "" {
		if err := ensurePendingTask(ctx, tx, claim.CaseID, next.NextRole, next.NextObjective); err != nil {
			return err
		}
	}

	for _, stepStatus := range next.StatusSteps {
		if string(stepStatus) == currentStatus {
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE public.cases SET status = $2::public.case_status WHERE id = $1
		`, claim.CaseID, string(stepStatus)); err != nil {
			return fmt.Errorf("store: error transicionando expediente a %s: %w", stepStatus, err)
		}
		currentStatus = string(stepStatus)
	}

	summary := next.Summary
	if summary == "" {
		summary = fmt.Sprintf("Etapa completada: %s.", claim.Objective)
	}
	if err := insertActivity(ctx, tx, claim.CaseID, nil, "task.completed", map[string]any{
		"task_id": claim.TaskID,
		"run_id":  claim.RunID,
		"role":    string(claim.Role),
		"summary": summary,
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// CompleteCase completes the final verification task, inserts a verified completion source,
// and closes the case through guard_case (which blocks false completion if any required work failed).
func (s *PostgresTaskStore) CompleteCase(ctx context.Context, claim domain.ClaimedTask, spec CompletionSpec) error {
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentStatus string
	var createdAt time.Time
	if err := tx.QueryRow(ctx, `
		SELECT status::text, created_at FROM public.cases WHERE id = $1 FOR UPDATE
	`, claim.CaseID).Scan(&currentStatus, &createdAt); err != nil {
		return fmt.Errorf("store: error bloqueando expediente para cierre: %w", err)
	}
	if currentStatus == string(domain.StatusBlocked) || currentStatus == string(domain.StatusCompleted) || currentStatus == string(domain.StatusFailed) {
		return domain.ErrConflict
	}

	cmd, err := tx.Exec(ctx, `
		UPDATE public.agent_runs
		SET status = 'completed', finished_at = GREATEST(clock_timestamp(), started_at)
		WHERE id = $1 AND case_id = $2 AND status = 'running'
	`, claim.RunID, claim.CaseID)
	if err != nil {
		return fmt.Errorf("store: error completando ejecución final: %w", err)
	}
	if cmd.RowsAffected() != 1 {
		return domain.ErrConflict
	}

	cmdTask, err := tx.Exec(ctx, `
		UPDATE public.agent_tasks
		SET status = 'completed'
		WHERE id = $1 AND case_id = $2 AND status = 'running'
	`, claim.TaskID, claim.CaseID)
	if err != nil {
		return fmt.Errorf("store: error completando tarea final: %w", err)
	}
	if cmdTask.RowsAffected() != 1 {
		return domain.ErrConflict
	}

	if s.hasTaskLeases.Load() {
		_, _ = tx.Exec(ctx, `DELETE FROM expedia_private.task_leases WHERE run_id = $1`, claim.RunID)
	}

	if currentStatus != string(domain.StatusVerifying) {
		if currentStatus != string(domain.StatusPreparing) && currentStatus != string(domain.StatusExecuting) {
			if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = 'preparing' WHERE id = $1`, claim.CaseID); err != nil {
				return fmt.Errorf("store: error preparando cierre: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = 'verifying' WHERE id = $1`, claim.CaseID); err != nil {
			return fmt.Errorf("store: error pasando a verificación: %w", err)
		}
	}

	var sourceID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO public.sources (case_id, url, title, publisher, purpose, consulted_at, verified_at, verification_note)
		VALUES (
			$1, $2, $3, $4, 'completion',
			GREATEST(clock_timestamp(), $5),
			GREATEST(clock_timestamp(), $5),
			$6
		)
		RETURNING id::text
	`, claim.CaseID, spec.URL, spec.Title, spec.Publisher, createdAt, spec.VerificationNote).Scan(&sourceID); err != nil {
		return fmt.Errorf("store: error guardando fuente de cierre verificada: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE public.cases
		SET status = 'completed', completion_source_id = $2
		WHERE id = $1
	`, claim.CaseID, sourceID); err != nil {
		return fmt.Errorf("store: cierre rechazado por invariantes de verificación: %w", err)
	}

	summary := spec.Summary
	if summary == "" {
		summary = "Se verificaron todas las etapas y el expediente quedó completado."
	}
	if err := insertActivity(ctx, tx, claim.CaseID, nil, "case.completed_verified", map[string]any{
		"source_id": sourceID,
		"summary":   summary,
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// FailRun records an execution error, requeuing if attempts remain or failing the task and case safely.
// Errors NEVER close a case as completed.
func (s *PostgresTaskStore) FailRun(ctx context.Context, claim domain.ClaimedTask, summary string) (bool, error) {
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentStatus string
	if err := tx.QueryRow(ctx, `SELECT status::text FROM public.cases WHERE id = $1 FOR UPDATE`, claim.CaseID).Scan(&currentStatus); err != nil {
		return false, fmt.Errorf("store: error bloqueando expediente al registrar fallo: %w", err)
	}

	cmdRun, err := tx.Exec(ctx, `
		UPDATE public.agent_runs
		SET status = 'failed', finished_at = GREATEST(clock_timestamp(), started_at)
		WHERE id = $1 AND case_id = $2 AND status = 'running'
	`, claim.RunID, claim.CaseID)
	if err != nil {
		return false, fmt.Errorf("store: error marcando agent_run fallido: %w", err)
	}
	if cmdRun.RowsAffected() != 1 {
		return false, domain.ErrConflict
	}

	if s.hasTaskLeases.Load() {
		if _, err := tx.Exec(ctx, `DELETE FROM expedia_private.task_leases WHERE run_id = $1`, claim.RunID); err != nil {
			return false, fmt.Errorf("store: error liberando task_lease al fallar: %w", err)
		}
	}

	var attempts int
	if err := tx.QueryRow(ctx, `
		SELECT count(*)::int FROM public.agent_runs WHERE case_id = $1 AND task_id = $2
	`, claim.CaseID, claim.TaskID).Scan(&attempts); err != nil {
		return false, err
	}

	requeued := attempts < claim.MaxAttempts && currentStatus != string(domain.StatusBlocked) &&
		currentStatus != string(domain.StatusCompleted) && currentStatus != string(domain.StatusFailed)

	if requeued {
		if _, err := tx.Exec(ctx, `
			UPDATE public.agent_tasks SET status = 'pending' WHERE id = $1 AND case_id = $2 AND status = 'running'
		`, claim.TaskID, claim.CaseID); err != nil {
			return false, err
		}
		if err := insertActivity(ctx, tx, claim.CaseID, nil, "task.failed", map[string]any{
			"task_id":  claim.TaskID,
			"run_id":   claim.RunID,
			"attempt":  attempts,
			"requeued": true,
			"summary":  summary,
		}); err != nil {
			return false, err
		}
	} else {
		if currentStatus != string(domain.StatusCompleted) && currentStatus != string(domain.StatusFailed) {
			if _, err := tx.Exec(ctx, `
				UPDATE public.agent_tasks SET status = 'failed' WHERE id = $1 AND case_id = $2
			`, claim.TaskID, claim.CaseID); err != nil {
				return false, err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE public.cases SET status = 'failed' WHERE id = $1
			`, claim.CaseID); err != nil {
				return false, err
			}
		}
		if err := insertActivity(ctx, tx, claim.CaseID, nil, "task.failed", map[string]any{
			"task_id":  claim.TaskID,
			"run_id":   claim.RunID,
			"attempt":  attempts,
			"requeued": false,
			"summary":  summary,
		}); err != nil {
			return false, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return requeued, nil
}

// CancelRun marks an interrupted run cancelled and sets its task to blocked (paused) or pending (shutdown).
func (s *PostgresTaskStore) CancelRun(ctx context.Context, claim domain.ClaimedTask, markTaskBlocked bool) error {
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentStatus string
	if err := tx.QueryRow(ctx, `SELECT status::text FROM public.cases WHERE id = $1 FOR UPDATE`, claim.CaseID).Scan(&currentStatus); err != nil {
		return err
	}

	cmdRun, err := tx.Exec(ctx, `
		UPDATE public.agent_runs
		SET status = 'cancelled', finished_at = GREATEST(clock_timestamp(), started_at)
		WHERE id = $1 AND case_id = $2 AND status = 'running'
	`, claim.RunID, claim.CaseID)
	if err != nil {
		return err
	}
	if cmdRun.RowsAffected() != 1 {
		return domain.ErrConflict
	}

	if s.hasTaskLeases.Load() {
		if _, err := tx.Exec(ctx, `DELETE FROM expedia_private.task_leases WHERE run_id = $1`, claim.RunID); err != nil {
			return fmt.Errorf("store: error liberando task_lease al cancelar: %w", err)
		}
	}

	if currentStatus != string(domain.StatusCompleted) && currentStatus != string(domain.StatusFailed) {
		targetTaskStatus := domain.TaskPending
		if markTaskBlocked || currentStatus == string(domain.StatusBlocked) {
			targetTaskStatus = domain.TaskBlocked
		}
		_, err = tx.Exec(ctx, `
			UPDATE public.agent_tasks
			SET status = $3
			WHERE id = $1 AND case_id = $2 AND status = 'running'
		`, claim.TaskID, claim.CaseID, string(targetTaskStatus))
		if err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

// RecoverAbandonedRuns detects expired running leases/heartbeats after crashes and safely recovers them.
// Each expired run is recovered in its own short atomic transaction (re-reading the locked case/task
// state on every iteration) so one run cannot roll back unrelated recoveries or trip guard_task when
// multiple expired runs belong to the same case.
func (s *PostgresTaskStore) RecoverAbandonedRuns(ctx context.Context, leaseDuration time.Duration, maxAttempts int) (int, error) {
	if maxAttempts < 1 {
		maxAttempts = 3
	}
	const maxPerSweep = 20
	recovered := 0
	for i := 0; i < maxPerSweep; i++ {
		ok, err := s.recoverOneAbandonedRun(ctx, leaseDuration, maxAttempts)
		if err != nil {
			return recovered, err
		}
		if !ok {
			break
		}
		recovered++
	}
	return recovered, nil
}

func (s *PostgresTaskStore) recoverOneAbandonedRun(ctx context.Context, leaseDuration time.Duration, maxAttempts int) (bool, error) {
	leaseMs := maxInt(1, int(leaseDuration.Milliseconds()))

	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("store: error iniciando transacción de recuperación: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var runID, caseID, taskID, caseStatus, taskStatus string
	if s.hasTaskLeases.Load() {
		err = tx.QueryRow(ctx, `
			SELECT r.id::text, r.case_id::text, r.task_id::text, c.status::text, t.status
			FROM expedia_private.task_leases l
			JOIN public.agent_runs r ON r.id = l.run_id
			JOIN public.cases c ON c.id = r.case_id
			JOIN public.agent_tasks t ON t.case_id = r.case_id AND t.id = r.task_id
			WHERE r.status = 'running'
			  AND l.leased_until < clock_timestamp()
			ORDER BY l.leased_until ASC, r.id ASC
			FOR UPDATE OF c, t, r SKIP LOCKED
			LIMIT 1
		`).Scan(&runID, &caseID, &taskID, &caseStatus, &taskStatus)
	} else {
		err = tx.QueryRow(ctx, `
			SELECT r.id::text, r.case_id::text, r.task_id::text, c.status::text, t.status
			FROM public.agent_runs r
			JOIN public.cases c ON c.id = r.case_id
			JOIN public.agent_tasks t ON t.case_id = r.case_id AND t.id = r.task_id
			WHERE r.status = 'running'
			  AND r.updated_at < clock_timestamp() - ($1 * interval '1 millisecond')
			ORDER BY r.updated_at ASC, r.id ASC
			FOR UPDATE OF c, t, r SKIP LOCKED
			LIMIT 1
		`, leaseMs).Scan(&runID, &caseID, &taskID, &caseStatus, &taskStatus)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: error buscando ejecución abandonada: %w", err)
	}

	cmdRun, err := tx.Exec(ctx, `
		UPDATE public.agent_runs
		SET status = 'failed', finished_at = GREATEST(clock_timestamp(), started_at)
		WHERE id = $1 AND status = 'running'
	`, runID)
	if err != nil {
		return false, fmt.Errorf("store: error cerrando ejecución abandonada: %w", err)
	}
	if cmdRun.RowsAffected() != 1 {
		return false, nil
	}
	if s.hasTaskLeases.Load() {
		if _, err := tx.Exec(ctx, `DELETE FROM expedia_private.task_leases WHERE run_id = $1`, runID); err != nil {
			return false, fmt.Errorf("store: error eliminando task_lease vencido: %w", err)
		}
	}

	// Never blindly retry a task with an external action in executing state.
	var hasExecutingAction bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM public.external_actions
			WHERE case_id = $1 AND task_id = $2 AND status = 'executing'
		)
	`, caseID, taskID).Scan(&hasExecutingAction); err != nil {
		return false, err
	}
	if hasExecutingAction {
		if _, err := tx.Exec(ctx, `
			UPDATE public.external_actions SET status = 'uncertain'
			WHERE case_id = $1 AND task_id = $2 AND status = 'executing'
		`, caseID, taskID); err != nil {
			return false, err
		}
		if caseStatus != string(domain.StatusCompleted) && caseStatus != string(domain.StatusFailed) {
			if _, err := tx.Exec(ctx, `UPDATE public.agent_tasks SET status = 'blocked' WHERE id = $1`, taskID); err != nil {
				return false, err
			}
			if caseStatus != string(domain.StatusBlocked) {
				if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = 'blocked' WHERE id = $1`, caseID); err != nil {
					return false, err
				}
			}
		}
		if err := insertActivity(ctx, tx, caseID, nil, "task.failed", map[string]any{
			"task_id": taskID,
			"run_id":  runID,
			"summary": "Se interrumpió una acción externa y quedó pausada para verificación segura.",
		}); err != nil {
			return false, err
		}
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		return true, nil
	}

	// If another active worker holds a running run on this same task, only close the stale orphan run
	// and never modify the active task or case.
	var hasOtherRunningRun bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM public.agent_runs
			WHERE case_id = $1 AND task_id = $2 AND status = 'running'
		)
	`, caseID, taskID).Scan(&hasOtherRunningRun); err != nil {
		return false, err
	}
	if hasOtherRunningRun {
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		return true, nil
	}

	// Re-validated case status: closed cases cannot have tasks updated (guard_task).
	if caseStatus == string(domain.StatusCompleted) || caseStatus == string(domain.StatusFailed) {
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		return true, nil
	}

	if caseStatus == string(domain.StatusBlocked) {
		if taskStatus == string(domain.TaskRunning) {
			if _, err := tx.Exec(ctx, `UPDATE public.agent_tasks SET status = 'blocked' WHERE id = $1 AND status = 'running'`, taskID); err != nil {
				return false, err
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		return true, nil
	}

	// Do not touch tasks that are already completed, failed, or blocked.
	if taskStatus != string(domain.TaskRunning) {
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		return true, nil
	}

	var attempts int
	if err := tx.QueryRow(ctx, `
		SELECT count(*)::int FROM public.agent_runs WHERE case_id = $1 AND task_id = $2
	`, caseID, taskID).Scan(&attempts); err != nil {
		return false, err
	}

	if attempts < maxAttempts {
		if _, err := tx.Exec(ctx, `
			UPDATE public.agent_tasks SET status = 'pending' WHERE id = $1 AND status = 'running'
		`, taskID); err != nil {
			return false, err
		}
		if err := insertActivity(ctx, tx, caseID, nil, "task.recovered", map[string]any{
			"task_id": taskID,
			"run_id":  runID,
			"attempt": attempts,
			"summary": "Se recuperó automáticamente una etapa interrumpida para continuarla.",
		}); err != nil {
			return false, err
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE public.agent_tasks SET status = 'failed' WHERE id = $1 AND status = 'running'
		`, taskID); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE public.cases SET status = 'failed' WHERE id = $1
		`, caseID); err != nil {
			return false, err
		}
		if err := insertActivity(ctx, tx, caseID, nil, "task.failed", map[string]any{
			"task_id": taskID,
			"run_id":  runID,
			"attempt": attempts,
			"summary": "La etapa alcanzó el máximo de reintentos tras una interrupción.",
		}); err != nil {
			return false, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("store: error confirmando recuperación de tarea: %w", err)
	}
	return true, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
