package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/jackc/pgx/v5"
)

// ControlResult captures the outcome of a start/pause/resume command.
type ControlResult struct {
	Changed bool               `json:"changed"`
	Runtime domain.CaseRuntime `json:"runtime"`
}

// CaseRepository defines ownership-enforced operations against existing ExpedIA tables.
type CaseRepository interface {
	GetOwnedCase(ctx context.Context, caseID, ownerID string) (domain.CaseRecord, error)
	GetCaseRuntime(ctx context.Context, caseID, ownerID string) (domain.CaseRuntime, error)
	ListActivityEvents(ctx context.Context, caseID, ownerID, afterID string, limit int) ([]domain.ActivityEvent, error)
	StartCase(ctx context.Context, caseID, ownerID string) (ControlResult, error)
	PauseCase(ctx context.Context, caseID, ownerID string) (ControlResult, error)
	ResumeCase(ctx context.Context, caseID, ownerID string) (ControlResult, error)
}

// PostgresCaseStore operates strictly on existing public.* tables without duplicating schema.
type PostgresCaseStore struct {
	pg                *Postgres
	hasTaskLeases     func() bool
	hasEventStreamSeq atomic.Bool
}

// NewPostgresCaseStore creates a CaseRepository backed by Supabase PostgreSQL.
func NewPostgresCaseStore(pg *Postgres) *PostgresCaseStore {
	return &PostgresCaseStore{
		pg:            pg,
		hasTaskLeases: func() bool { return false },
	}
}

// DetectEventStreamSeq checks whether the additive activity_events.stream_seq column exists.
func (s *PostgresCaseStore) DetectEventStreamSeq(ctx context.Context) (bool, error) {
	var exists bool
	if err := s.pg.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM information_schema.columns
			WHERE table_schema = 'public'
			  AND table_name = 'activity_events'
			  AND column_name = 'stream_seq'
		)
	`).Scan(&exists); err != nil {
		return false, fmt.Errorf("store: error verificando activity_events.stream_seq: %w", err)
	}
	s.hasEventStreamSeq.Store(exists)
	return exists, nil
}

// HasEventStreamSeq reports whether commit-ordered stream_seq cursors are active.
func (s *PostgresCaseStore) HasEventStreamSeq() bool {
	return s.hasEventStreamSeq.Load()
}

// WithTaskLeaseDetector links the runtime task_leases detector so pause/resume stay synchronized.
func (s *PostgresCaseStore) WithTaskLeaseDetector(fn func() bool) *PostgresCaseStore {
	if fn != nil {
		s.hasTaskLeases = fn
	}
	return s
}

// GetOwnedCase verifies that caseID exists and belongs strictly to ownerID.
// Returns domain.ErrNotFound when absent or owned by another user (anti-BOLA/IDOR).
func (s *PostgresCaseStore) GetOwnedCase(ctx context.Context, caseID, ownerID string) (domain.CaseRecord, error) {
	normCaseID, err := domain.ValidateUUID(caseID)
	if err != nil {
		return domain.CaseRecord{}, err
	}
	normOwnerID, err := domain.ValidateUUID(ownerID)
	if err != nil {
		return domain.CaseRecord{}, err
	}

	const query = `
		SELECT id::text, owner_id::text, request, status::text, completed_at, created_at, updated_at
		FROM public.cases
		WHERE id = $1 AND owner_id = $2
	`
	var rec domain.CaseRecord
	var rawStatus string
	err = s.pg.pool.QueryRow(ctx, query, normCaseID, normOwnerID).Scan(
		&rec.ID,
		&rec.OwnerID,
		&rec.Request,
		&rawStatus,
		&rec.CompletedAt,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CaseRecord{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CaseRecord{}, fmt.Errorf("store: error leyendo expediente: %w", err)
	}
	if !domain.IsValidCaseStatus(rawStatus) {
		return domain.CaseRecord{}, fmt.Errorf("store: estado desconocido %q en public.cases", rawStatus)
	}
	rec.Status = domain.CaseStatus(rawStatus)
	return rec, nil
}

// GetCaseRuntime returns a sanitized runtime summary strictly scoped to ownerID
// using a single SQL statement so case status and task/run/approval counters are
// read from one consistent PostgreSQL MVCC snapshot.
func (s *PostgresCaseStore) GetCaseRuntime(ctx context.Context, caseID, ownerID string) (domain.CaseRuntime, error) {
	normCaseID, err := domain.ValidateUUID(caseID)
	if err != nil {
		return domain.CaseRuntime{}, err
	}
	normOwnerID, err := domain.ValidateUUID(ownerID)
	if err != nil {
		return domain.CaseRuntime{}, err
	}

	const snapshotQuery = `
		SELECT
			c.id::text,
			c.status::text,
			c.completed_at,
			c.updated_at,
			(SELECT count(*) FROM public.agent_tasks WHERE case_id = c.id AND status = 'pending')::int,
			(SELECT count(*) FROM public.agent_tasks WHERE case_id = c.id AND status = 'running')::int,
			(SELECT count(*) FROM public.agent_tasks WHERE case_id = c.id AND status = 'completed')::int,
			(SELECT count(*) FROM public.agent_tasks WHERE case_id = c.id)::int,
			EXISTS (SELECT 1 FROM public.agent_runs WHERE case_id = c.id AND status = 'running'),
			(SELECT count(*) FROM public.approvals WHERE case_id = c.id AND status = 'pending' AND expires_at > clock_timestamp())::int,
			(SELECT count(*) FROM public.information_requests WHERE case_id = c.id AND submitted_at IS NULL)::int
		FROM public.cases c
		WHERE c.id = $1 AND c.owner_id = $2
	`
	var rt domain.CaseRuntime
	var rawStatus string
	err = s.pg.pool.QueryRow(ctx, snapshotQuery, normCaseID, normOwnerID).Scan(
		&rt.CaseID,
		&rawStatus,
		&rt.CompletedAt,
		&rt.UpdatedAt,
		&rt.PendingTasks,
		&rt.RunningTasks,
		&rt.CompletedTasks,
		&rt.TotalTasks,
		&rt.HasActiveRun,
		&rt.PendingApprovals,
		&rt.PendingInfoRequests,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CaseRuntime{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CaseRuntime{}, fmt.Errorf("store: error consultando resumen operativo: %w", err)
	}
	if !domain.IsValidCaseStatus(rawStatus) {
		return domain.CaseRuntime{}, fmt.Errorf("store: estado desconocido %q en public.cases", rawStatus)
	}
	rt.Status = domain.CaseStatus(rawStatus)
	rt.ProgressPercent, rt.StageLabel = domain.CaseProgress(rt.Status)
	rt.Paused = rt.Status == domain.StatusBlocked
	return rt, nil
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *PostgresCaseStore) queryRuntime(ctx context.Context, q queryRower, rec domain.CaseRecord) (domain.CaseRuntime, error) {
	const summaryQuery = `
		SELECT
			(SELECT count(*) FROM public.agent_tasks WHERE case_id = $1 AND status = 'pending')::int,
			(SELECT count(*) FROM public.agent_tasks WHERE case_id = $1 AND status = 'running')::int,
			(SELECT count(*) FROM public.agent_tasks WHERE case_id = $1 AND status = 'completed')::int,
			(SELECT count(*) FROM public.agent_tasks WHERE case_id = $1)::int,
			EXISTS (SELECT 1 FROM public.agent_runs WHERE case_id = $1 AND status = 'running'),
			(SELECT count(*) FROM public.approvals WHERE case_id = $1 AND status = 'pending' AND expires_at > clock_timestamp())::int,
			(SELECT count(*) FROM public.information_requests WHERE case_id = $1 AND submitted_at IS NULL)::int
	`
	percent, label := domain.CaseProgress(rec.Status)
	rt := domain.CaseRuntime{
		CaseID:          rec.ID,
		Status:          rec.Status,
		StageLabel:      label,
		ProgressPercent: percent,
		Paused:          rec.Status == domain.StatusBlocked,
		UpdatedAt:       rec.UpdatedAt,
		CompletedAt:     rec.CompletedAt,
	}
	if err := q.QueryRow(ctx, summaryQuery, rec.ID).Scan(
		&rt.PendingTasks,
		&rt.RunningTasks,
		&rt.CompletedTasks,
		&rt.TotalTasks,
		&rt.HasActiveRun,
		&rt.PendingApprovals,
		&rt.PendingInfoRequests,
	); err != nil {
		return domain.CaseRuntime{}, fmt.Errorf("store: error consultando resumen operativo: %w", err)
	}
	return rt, nil
}

// ListActivityEvents returns persisted activity_events strictly for an owned case.
// When afterID is set ("<stream_seq>:<uuid>" or "<uuid>"), only events strictly newer
// than that cursor (in commit order when stream_seq is available) are returned.
func (s *PostgresCaseStore) ListActivityEvents(ctx context.Context, caseID, ownerID, afterID string, limit int) ([]domain.ActivityEvent, error) {
	rec, err := s.GetOwnedCase(ctx, caseID, ownerID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	cursor, err := domain.ParseEventCursor(afterID)
	if err != nil {
		return nil, err
	}

	if s.hasEventStreamSeq.Load() {
		return s.listActivityEventsByStreamSeq(ctx, rec.ID, cursor, limit)
	}
	return s.listActivityEventsByTimestamp(ctx, rec.ID, cursor.EventID, limit)
}

func (s *PostgresCaseStore) listActivityEventsByStreamSeq(ctx context.Context, caseID string, cursor domain.EventCursor, limit int) ([]domain.ActivityEvent, error) {
	var rows pgx.Rows
	var err error
	if !cursor.Empty() {
		const afterSeqQuery = `
			WITH cursor_row AS (
				SELECT stream_seq
				FROM public.activity_events
				WHERE case_id = $1 AND id = $2
			)
			SELECT e.id::text, e.stream_seq, e.case_id::text, e.kind, e.actor_user_id::text, e.detail, e.occurred_at
			FROM public.activity_events e
			WHERE e.case_id = $1
			  AND (
				NOT EXISTS (SELECT 1 FROM cursor_row)
				OR e.stream_seq > (SELECT stream_seq FROM cursor_row)
			  )
			ORDER BY e.stream_seq ASC
			LIMIT $3
		`
		rows, err = s.pg.pool.Query(ctx, afterSeqQuery, caseID, cursor.EventID, limit)
	} else {
		const latestSeqQuery = `
			SELECT id::text, stream_seq, case_id::text, kind, actor_user_id::text, detail, occurred_at
			FROM (
				SELECT id, stream_seq, case_id, kind, actor_user_id, detail, occurred_at
				FROM public.activity_events
				WHERE case_id = $1
				ORDER BY stream_seq DESC
				LIMIT $2
			) recent
			ORDER BY stream_seq ASC
		`
		rows, err = s.pg.pool.Query(ctx, latestSeqQuery, caseID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("store: error leyendo eventos por stream_seq: %w", err)
	}
	defer rows.Close()

	events := make([]domain.ActivityEvent, 0)
	for rows.Next() {
		var ev domain.ActivityEvent
		var rawDetail []byte
		if err := rows.Scan(&ev.ID, &ev.StreamSeq, &ev.CaseID, &ev.Kind, &ev.ActorUserID, &rawDetail, &ev.OccurredAt); err != nil {
			return nil, fmt.Errorf("store: error escaneando evento: %w", err)
		}
		if len(rawDetail) > 0 {
			_ = json.Unmarshal(rawDetail, &ev.Detail)
		}
		ev.Message = domain.DescribeEvent(ev.Kind, ev.Detail)
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: error iterando eventos: %w", err)
	}
	return events, nil
}

func (s *PostgresCaseStore) listActivityEventsByTimestamp(ctx context.Context, caseID, afterEventID string, limit int) ([]domain.ActivityEvent, error) {
	var rows pgx.Rows
	var err error
	if afterEventID != "" {
		const afterQuery = `
			WITH cursor_row AS (
				SELECT occurred_at, id
				FROM public.activity_events
				WHERE case_id = $1 AND id = $2
			)
			SELECT e.id::text, e.case_id::text, e.kind, e.actor_user_id::text, e.detail, e.occurred_at
			FROM public.activity_events e
			WHERE e.case_id = $1
			  AND (
				NOT EXISTS (SELECT 1 FROM cursor_row)
				OR (e.occurred_at, e.id) > (SELECT occurred_at, id FROM cursor_row)
			  )
			ORDER BY e.occurred_at ASC, e.id ASC
			LIMIT $3
		`
		rows, err = s.pg.pool.Query(ctx, afterQuery, caseID, afterEventID, limit)
	} else {
		const latestQuery = `
			SELECT id::text, case_id::text, kind, actor_user_id::text, detail, occurred_at
			FROM (
				SELECT id, case_id, kind, actor_user_id, detail, occurred_at
				FROM public.activity_events
				WHERE case_id = $1
				ORDER BY occurred_at DESC, id DESC
				LIMIT $2
			) recent
			ORDER BY occurred_at ASC, id ASC
		`
		rows, err = s.pg.pool.Query(ctx, latestQuery, caseID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("store: error leyendo historial de eventos: %w", err)
	}
	defer rows.Close()

	events := make([]domain.ActivityEvent, 0)
	for rows.Next() {
		var ev domain.ActivityEvent
		var rawDetail []byte
		if err := rows.Scan(&ev.ID, &ev.CaseID, &ev.Kind, &ev.ActorUserID, &rawDetail, &ev.OccurredAt); err != nil {
			return nil, fmt.Errorf("store: error escaneando evento: %w", err)
		}
		if len(rawDetail) > 0 {
			_ = json.Unmarshal(rawDetail, &ev.Detail)
		}
		ev.Message = domain.DescribeEvent(ev.Kind, ev.Detail)
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: error iterando eventos: %w", err)
	}
	return events, nil
}

// StartCase transitions a draft case to planning and schedules its initial planner task idempotently.
func (s *PostgresCaseStore) StartCase(ctx context.Context, caseID, ownerID string) (ControlResult, error) {
	normCaseID, err := domain.ValidateUUID(caseID)
	if err != nil {
		return ControlResult{}, err
	}
	normOwnerID, err := domain.ValidateUUID(ownerID)
	if err != nil {
		return ControlResult{}, err
	}

	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return ControlResult{}, fmt.Errorf("store: no se pudo iniciar transacción: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rec, err := lockOwnedCase(ctx, tx, normCaseID, normOwnerID)
	if err != nil {
		return ControlResult{}, err
	}

	switch rec.Status {
	case domain.StatusCompleted, domain.StatusFailed:
		return ControlResult{}, fmt.Errorf("%w: el expediente ya concluyó y no puede iniciarse nuevamente", domain.ErrConflict)
	case domain.StatusBlocked:
		return ControlResult{}, fmt.Errorf("%w: el expediente está en pausa; usa reanudar para continuar", domain.ErrConflict)
	case domain.StatusDraft:
		if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = 'planning' WHERE id = $1`, rec.ID); err != nil {
			return ControlResult{}, fmt.Errorf("store: error iniciando expediente: %w", err)
		}
		rec.Status = domain.StatusPlanning
		if err := ensurePendingTask(ctx, tx, rec.ID, domain.RolePlanner, "Organizar etapas y requisitos del trámite"); err != nil {
			return ControlResult{}, err
		}
		if err := insertActivity(ctx, tx, rec.ID, &normOwnerID, "engine.started", map[string]any{
			"summary": "El asistente inició la organización del trámite.",
		}); err != nil {
			return ControlResult{}, err
		}
		rt, err := s.queryRuntime(ctx, tx, rec)
		if err != nil {
			return ControlResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ControlResult{}, fmt.Errorf("store: error confirmando inicio: %w", err)
		}
		return ControlResult{Changed: true, Runtime: rt}, nil
	default:
		// Idempotent: already started and active/waiting.
		rt, err := s.queryRuntime(ctx, tx, rec)
		if err != nil {
			return ControlResult{}, err
		}
		return ControlResult{Changed: false, Runtime: rt}, nil
	}
}

// PauseCase transitions an active case to blocked, cancels active runs, and holds tasks safely.
func (s *PostgresCaseStore) PauseCase(ctx context.Context, caseID, ownerID string) (ControlResult, error) {
	normCaseID, err := domain.ValidateUUID(caseID)
	if err != nil {
		return ControlResult{}, err
	}
	normOwnerID, err := domain.ValidateUUID(ownerID)
	if err != nil {
		return ControlResult{}, err
	}

	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return ControlResult{}, fmt.Errorf("store: no se pudo iniciar transacción: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rec, err := lockOwnedCase(ctx, tx, normCaseID, normOwnerID)
	if err != nil {
		return ControlResult{}, err
	}

	if rec.Status == domain.StatusCompleted || rec.Status == domain.StatusFailed {
		return ControlResult{}, fmt.Errorf("%w: un expediente cerrado no puede pausarse", domain.ErrConflict)
	}
	if rec.Status == domain.StatusBlocked {
		rt, err := s.queryRuntime(ctx, tx, rec)
		if err != nil {
			return ControlResult{}, err
		}
		return ControlResult{Changed: false, Runtime: rt}, nil
	}

	if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = 'blocked' WHERE id = $1`, rec.ID); err != nil {
		return ControlResult{}, fmt.Errorf("store: error pausando expediente: %w", err)
	}
	rec.Status = domain.StatusBlocked

	if _, err := tx.Exec(ctx, `
		UPDATE public.agent_runs
		SET status = 'cancelled', finished_at = GREATEST(clock_timestamp(), started_at)
		WHERE case_id = $1 AND status = 'running'
	`, rec.ID); err != nil {
		return ControlResult{}, fmt.Errorf("store: error cancelando ejecuciones activas: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE public.agent_tasks
		SET status = 'blocked'
		WHERE case_id = $1 AND status IN ('pending', 'running')
	`, rec.ID); err != nil {
		return ControlResult{}, fmt.Errorf("store: error pausando tareas: %w", err)
	}

	if s.hasTaskLeases() {
		_, _ = tx.Exec(ctx, `UPDATE expedia_private.task_leases SET pause_requested = true WHERE case_id = $1`, rec.ID)
		_, _ = tx.Exec(ctx, `DELETE FROM expedia_private.task_leases WHERE case_id = $1`, rec.ID)
	}

	if err := insertActivity(ctx, tx, rec.ID, &normOwnerID, "engine.paused", map[string]any{
		"summary": "La ejecución del asistente quedó en pausa por solicitud del usuario.",
	}); err != nil {
		return ControlResult{}, err
	}

	rt, err := s.queryRuntime(ctx, tx, rec)
	if err != nil {
		return ControlResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ControlResult{}, fmt.Errorf("store: error confirmando pausa: %w", err)
	}
	return ControlResult{Changed: true, Runtime: rt}, nil
}

// ResumeCase resumes a blocked or answered awaiting_input case without re-running completed tasks.
func (s *PostgresCaseStore) ResumeCase(ctx context.Context, caseID, ownerID string) (ControlResult, error) {
	normCaseID, err := domain.ValidateUUID(caseID)
	if err != nil {
		return ControlResult{}, err
	}
	normOwnerID, err := domain.ValidateUUID(ownerID)
	if err != nil {
		return ControlResult{}, err
	}

	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return ControlResult{}, fmt.Errorf("store: no se pudo iniciar transacción: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rec, err := lockOwnedCase(ctx, tx, normCaseID, normOwnerID)
	if err != nil {
		return ControlResult{}, err
	}

	switch rec.Status {
	case domain.StatusCompleted, domain.StatusFailed:
		return ControlResult{}, fmt.Errorf("%w: el expediente ya concluyó", domain.ErrConflict)
	case domain.StatusAwaitingApproval:
		return ControlResult{}, fmt.Errorf("%w: el expediente espera tu autorización antes de continuar", domain.ErrConflict)
	case domain.StatusDraft:
		return ControlResult{}, fmt.Errorf("%w: el expediente aún está en borrador; inícialo primero", domain.ErrConflict)
	case domain.StatusAwaitingInput:
		var pendingInfo int
		if err := tx.QueryRow(ctx, `
			SELECT count(*)::int FROM public.information_requests WHERE case_id = $1 AND submitted_at IS NULL
		`, rec.ID).Scan(&pendingInfo); err != nil {
			return ControlResult{}, fmt.Errorf("store: error verificando solicitudes de información: %w", err)
		}
		if pendingInfo > 0 {
			return ControlResult{}, fmt.Errorf("%w: todavía hay solicitudes de información sin entregar", domain.ErrConflict)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE public.agent_tasks
			SET status = 'pending'
			WHERE case_id = $1 AND status = 'blocked'
		`, rec.ID); err != nil {
			return ControlResult{}, fmt.Errorf("store: error reactivando tareas tras información: %w", err)
		}
		nextStatus, err := ensureNextStageAndStatus(ctx, tx, rec.ID, true)
		if err != nil {
			return ControlResult{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = $2::public.case_status WHERE id = $1`, rec.ID, string(nextStatus)); err != nil {
			return ControlResult{}, fmt.Errorf("store: error reanudando tras información: %w", err)
		}
		rec.Status = nextStatus
	case domain.StatusBlocked:
		// Priority 1: if an active, unexpired approval awaits user decision, restore awaiting_approval
		// without reopening or duplicating autonomous tasks.
		hasPendingApproval, err := caseHasPendingApproval(ctx, tx, rec.ID)
		if err != nil {
			return ControlResult{}, err
		}
		if hasPendingApproval {
			if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = 'awaiting_approval' WHERE id = $1`, rec.ID); err != nil {
				return ControlResult{}, fmt.Errorf("store: error restaurando awaiting_approval: %w", err)
			}
			rec.Status = domain.StatusAwaitingApproval
			break
		}

		// Priority 2: if information requests remain unanswered, restore awaiting_input
		// without reopening or duplicating autonomous tasks.
		hasPendingInfo, err := caseHasPendingInfoRequest(ctx, tx, rec.ID)
		if err != nil {
			return ControlResult{}, err
		}
		if hasPendingInfo {
			if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = 'awaiting_input' WHERE id = $1`, rec.ID); err != nil {
				return ControlResult{}, fmt.Errorf("store: error restaurando awaiting_input: %w", err)
			}
			rec.Status = domain.StatusAwaitingInput
			break
		}

		// Priority 3: reopen paused tasks without touching completed stages and transition to the next valid status.
		if _, err := tx.Exec(ctx, `
			UPDATE public.agent_tasks
			SET status = 'pending'
			WHERE case_id = $1 AND status = 'blocked'
		`, rec.ID); err != nil {
			return ControlResult{}, fmt.Errorf("store: error reactivando tareas pausadas: %w", err)
		}

		nextStatus, err := ensureNextStageAndStatus(ctx, tx, rec.ID, false)
		if err != nil {
			return ControlResult{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = $2::public.case_status WHERE id = $1`, rec.ID, string(nextStatus)); err != nil {
			return ControlResult{}, fmt.Errorf("store: error reanudando expediente: %w", err)
		}
		rec.Status = nextStatus
	default:
		// Already active: idempotent response.
		rt, err := s.queryRuntime(ctx, tx, rec)
		if err != nil {
			return ControlResult{}, err
		}
		return ControlResult{Changed: false, Runtime: rt}, nil
	}

	if err := insertActivity(ctx, tx, rec.ID, &normOwnerID, "engine.resumed", map[string]any{
		"summary": "Se reanudó la ejecución del asistente.",
	}); err != nil {
		return ControlResult{}, err
	}

	rt, err := s.queryRuntime(ctx, tx, rec)
	if err != nil {
		return ControlResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ControlResult{}, fmt.Errorf("store: error confirmando reanudación: %w", err)
	}
	return ControlResult{Changed: true, Runtime: rt}, nil
}

func lockOwnedCase(ctx context.Context, tx pgx.Tx, caseID, ownerID string) (domain.CaseRecord, error) {
	const query = `
		SELECT id::text, owner_id::text, request, status::text, completed_at, created_at, updated_at
		FROM public.cases
		WHERE id = $1 AND owner_id = $2
		FOR UPDATE
	`
	var rec domain.CaseRecord
	var rawStatus string
	err := tx.QueryRow(ctx, query, caseID, ownerID).Scan(
		&rec.ID,
		&rec.OwnerID,
		&rec.Request,
		&rawStatus,
		&rec.CompletedAt,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CaseRecord{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CaseRecord{}, fmt.Errorf("store: error bloqueando expediente: %w", err)
	}
	rec.Status = domain.CaseStatus(rawStatus)
	return rec, nil
}

func caseHasPendingApproval(ctx context.Context, tx pgx.Tx, caseID string) (bool, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM public.approvals p
			JOIN public.external_actions a
			  ON (a.case_id, a.id, a.revision) = (p.case_id, p.action_id, p.action_revision)
			WHERE p.case_id = $1
			  AND p.status = 'pending'
			  AND p.expires_at > clock_timestamp()
			  AND a.status = 'awaiting_approval'
		)
	`, caseID).Scan(&exists); err != nil {
		return false, fmt.Errorf("store: error verificando autorizaciones pendientes: %w", err)
	}
	return exists, nil
}

func caseHasPendingInfoRequest(ctx context.Context, tx pgx.Tx, caseID string) (bool, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM public.information_requests
			WHERE case_id = $1 AND submitted_at IS NULL
		)
	`, caseID).Scan(&exists); err != nil {
		return false, fmt.Errorf("store: error verificando solicitudes de información: %w", err)
	}
	return exists, nil
}

// ensureNextStageAndStatus inspects existing pending/completed tasks to select the next valid
// case_status allowed by guard_case without duplicating tasks or restarting completed stages.
// When fromAwaitingInput is true, verifying is mapped to preparing (since guard_case forbids
// awaiting_input -> verifying directly).
func ensureNextStageAndStatus(ctx context.Context, tx pgx.Tx, caseID string, fromAwaitingInput bool) (domain.CaseStatus, error) {
	var nextRole string
	err := tx.QueryRow(ctx, `
		SELECT agent_role
		FROM public.agent_tasks
		WHERE case_id = $1 AND status = 'pending'
		ORDER BY created_at ASC, id ASC
		LIMIT 1
	`, caseID).Scan(&nextRole)
	if err == nil {
		return statusForRole(domain.AgentRole(nextRole), fromAwaitingInput), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("store: error determinando etapa de reanudación: %w", err)
	}

	// No pending task exists: find the first canonical stage not yet completed/running/pending.
	stages := []struct {
		role      domain.AgentRole
		objective string
	}{
		{domain.RolePlanner, "Organizar etapas y requisitos del trámite"},
		{domain.RoleResearcher, "Consultar requisitos y referencias del trámite"},
		{domain.RoleDocumentAnalyst, "Revisar documentos y consistencia del expediente"},
		{domain.RoleAuditor, "Verificar etapas completadas y preparar cierre"},
	}

	rows, err := tx.Query(ctx, `
		SELECT agent_role
		FROM public.agent_tasks
		WHERE case_id = $1 AND status IN ('pending', 'running', 'completed')
	`, caseID)
	if err != nil {
		return "", fmt.Errorf("store: error leyendo etapas existentes: %w", err)
	}
	seenRoles := make(map[domain.AgentRole]bool)
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			rows.Close()
			return "", err
		}
		seenRoles[domain.AgentRole(r)] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}

	for _, stage := range stages {
		if !seenRoles[stage.role] {
			if err := ensurePendingTask(ctx, tx, caseID, stage.role, stage.objective); err != nil {
				return "", err
			}
			return statusForRole(stage.role, fromAwaitingInput), nil
		}
	}

	// All canonical stages are already completed.
	if fromAwaitingInput {
		return domain.StatusPreparing, nil
	}
	return domain.StatusVerifying, nil
}

func statusForRole(role domain.AgentRole, fromAwaitingInput bool) domain.CaseStatus {
	switch role {
	case domain.RolePlanner:
		return domain.StatusPlanning
	case domain.RoleResearcher:
		return domain.StatusResearching
	case domain.RoleDocumentAnalyst:
		return domain.StatusAnalyzing
	case domain.RoleAuditor:
		if fromAwaitingInput {
			return domain.StatusPreparing
		}
		return domain.StatusVerifying
	default:
		return domain.StatusPreparing
	}
}

func ensurePendingTask(ctx context.Context, tx pgx.Tx, caseID string, role domain.AgentRole, objective string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM public.agent_tasks
			WHERE case_id = $1 AND agent_role = $2 AND status IN ('pending', 'running', 'completed')
		)
	`, caseID, string(role)).Scan(&exists); err != nil {
		return fmt.Errorf("store: error verificando tarea existente: %w", err)
	}
	if exists {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO public.agent_tasks (case_id, agent_role, objective, status, required)
		VALUES ($1, $2, $3, 'pending', true)
	`, caseID, string(role), objective); err != nil {
		return fmt.Errorf("store: error creando tarea %s: %w", role, err)
	}
	return nil
}

func insertActivity(ctx context.Context, tx pgx.Tx, caseID string, actorUserID *string, kind string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	payload, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("store: error serializando evento: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO public.activity_events (case_id, kind, actor_user_id, detail)
		VALUES ($1, $2, $3, $4::jsonb)
	`, caseID, kind, actorUserID, string(payload)); err != nil {
		return fmt.Errorf("store: error registrando actividad %s: %w", kind, err)
	}
	return nil
}
