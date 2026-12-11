package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/jackc/pgx/v5"
)

// ArtifactCreateSpec defines validated metadata and binary payload for creating a case artifact.
type ArtifactCreateSpec struct {
	Kind        string
	FileName    string
	MediaType   string
	Title       string
	Data        []byte
	SourceURL   string
	Publisher   string
	TaskID      string
	RunID       string
	CaseID      string
	OwnerID     string
	ObjectStore interface {
		Upload(ctx context.Context, objectKey, mediaType string, data []byte) error
		Remove(ctx context.Context, objectKey string) error
	}
}

// AgentToolStore defines strict owner-scoped and fenced persistence operations for autonomous tools.
type AgentToolStore interface {
	GetCaseContextSnapshot(ctx context.Context, caseID, ownerID string) (domain.CaseContextSnapshot, error)
	ListOwnedDocuments(ctx context.Context, caseID, ownerID string) ([]domain.CaseDocumentRecord, error)
	GetOwnedDocument(ctx context.Context, caseID, ownerID, documentID string) (domain.CaseDocumentRecord, error)
	CreateInformationRequest(ctx context.Context, claim domain.ClaimedTask, question, reason, responseKind string) (string, error)
	YieldForUserInput(ctx context.Context, claim domain.ClaimedTask, summary string) error
	CreateCaseArtifact(ctx context.Context, spec ArtifactCreateSpec) (domain.ArtifactRecord, error)
}

// GetCaseContextSnapshot reads a single consistent read-only snapshot of an owned case for the agent.
func (s *PostgresTaskStore) GetCaseContextSnapshot(ctx context.Context, caseID, ownerID string) (domain.CaseContextSnapshot, error) {
	normCaseID, err := domain.ValidateUUID(caseID)
	if err != nil {
		return domain.CaseContextSnapshot{}, err
	}
	normOwnerID, err := domain.ValidateUUID(ownerID)
	if err != nil {
		return domain.CaseContextSnapshot{}, err
	}

	tx, err := s.pg.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return domain.CaseContextSnapshot{}, fmt.Errorf("store: error iniciando snapshot de contexto: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var snap domain.CaseContextSnapshot
	var rawStatus string
	err = tx.QueryRow(ctx, `
		SELECT id::text, owner_id::text, request, status::text, completed_at, created_at, updated_at
		FROM public.cases
		WHERE id = $1 AND owner_id = $2
	`, normCaseID, normOwnerID).Scan(
		&snap.Case.ID,
		&snap.Case.OwnerID,
		&snap.Case.Request,
		&rawStatus,
		&snap.Case.CompletedAt,
		&snap.Case.CreatedAt,
		&snap.Case.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CaseContextSnapshot{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CaseContextSnapshot{}, fmt.Errorf("store: error leyendo expediente: %w", err)
	}
	snap.Case.Status = domain.CaseStatus(rawStatus)

	// Tasks
	taskRows, err := tx.Query(ctx, `
		SELECT id::text, agent_role, objective, status, created_at
		FROM public.agent_tasks
		WHERE case_id = $1
		ORDER BY created_at ASC, id ASC
	`, normCaseID)
	if err != nil {
		return domain.CaseContextSnapshot{}, fmt.Errorf("store: error leyendo tareas: %w", err)
	}
	snap.Tasks = make([]domain.TaskSummary, 0)
	for taskRows.Next() {
		var item domain.TaskSummary
		var rawRole, rawTaskStatus string
		if err := taskRows.Scan(&item.ID, &rawRole, &item.Objective, &rawTaskStatus, &item.CreatedAt); err != nil {
			taskRows.Close()
			return domain.CaseContextSnapshot{}, err
		}
		item.Role = domain.AgentRole(rawRole)
		item.Status = domain.TaskStatus(rawTaskStatus)
		snap.Tasks = append(snap.Tasks, item)
	}
	taskRows.Close()
	if err := taskRows.Err(); err != nil {
		return domain.CaseContextSnapshot{}, err
	}

	// Ready documents
	docRows, err := tx.Query(ctx, `
		SELECT id::text, case_id::text, file_name, media_type, byte_size, object_key, storage_state, created_at
		FROM public.case_documents
		WHERE case_id = $1 AND storage_state = 'ready'
		ORDER BY created_at ASC, id ASC
	`, normCaseID)
	if err != nil {
		return domain.CaseContextSnapshot{}, fmt.Errorf("store: error leyendo documentos: %w", err)
	}
	snap.Documents = make([]domain.CaseDocumentRecord, 0)
	for docRows.Next() {
		var d domain.CaseDocumentRecord
		if err := docRows.Scan(&d.ID, &d.CaseID, &d.FileName, &d.MediaType, &d.ByteSize, &d.ObjectKey, &d.StorageState, &d.CreatedAt); err != nil {
			docRows.Close()
			return domain.CaseContextSnapshot{}, err
		}
		snap.Documents = append(snap.Documents, d)
	}
	docRows.Close()
	if err := docRows.Err(); err != nil {
		return domain.CaseContextSnapshot{}, err
	}

	// Information requests (pending & answered)
	reqRows, err := tx.Query(ctx, `
		SELECT id::text, case_id::text, question, reason, response_kind, response_text, document_id::text, submitted_at, created_at
		FROM public.information_requests
		WHERE case_id = $1
		ORDER BY created_at ASC, id ASC
	`, normCaseID)
	if err != nil {
		return domain.CaseContextSnapshot{}, fmt.Errorf("store: error leyendo solicitudes de información: %w", err)
	}
	snap.InformationRequests = make([]domain.InformationRequestRecord, 0)
	for reqRows.Next() {
		var r domain.InformationRequestRecord
		if err := reqRows.Scan(&r.ID, &r.CaseID, &r.Question, &r.Reason, &r.ResponseKind, &r.ResponseText, &r.DocumentID, &r.SubmittedAt, &r.CreatedAt); err != nil {
			reqRows.Close()
			return domain.CaseContextSnapshot{}, err
		}
		snap.InformationRequests = append(snap.InformationRequests, r)
	}
	reqRows.Close()
	if err := reqRows.Err(); err != nil {
		return domain.CaseContextSnapshot{}, err
	}

	// Ready artifacts
	artRows, err := tx.Query(ctx, `
		SELECT id::text, case_id::text, task_id::text, kind, file_name, media_type, byte_size, object_key, storage_state, created_at
		FROM public.artifacts
		WHERE case_id = $1 AND storage_state = 'ready'
		ORDER BY created_at ASC, id ASC
	`, normCaseID)
	if err != nil {
		return domain.CaseContextSnapshot{}, fmt.Errorf("store: error leyendo documentos generados: %w", err)
	}
	snap.Artifacts = make([]domain.ArtifactRecord, 0)
	for artRows.Next() {
		var a domain.ArtifactRecord
		if err := artRows.Scan(&a.ID, &a.CaseID, &a.TaskID, &a.Kind, &a.FileName, &a.MediaType, &a.ByteSize, &a.ObjectKey, &a.StorageState, &a.CreatedAt); err != nil {
			artRows.Close()
			return domain.CaseContextSnapshot{}, err
		}
		snap.Artifacts = append(snap.Artifacts, a)
	}
	artRows.Close()
	if err := artRows.Err(); err != nil {
		return domain.CaseContextSnapshot{}, err
	}

	return snap, nil
}

// ListOwnedDocuments lists ready private documents strictly for an owned case.
func (s *PostgresTaskStore) ListOwnedDocuments(ctx context.Context, caseID, ownerID string) ([]domain.CaseDocumentRecord, error) {
	normCaseID, err := domain.ValidateUUID(caseID)
	if err != nil {
		return nil, err
	}
	normOwnerID, err := domain.ValidateUUID(ownerID)
	if err != nil {
		return nil, err
	}

	var exists bool
	if err := s.pg.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM public.cases WHERE id = $1 AND owner_id = $2)
	`, normCaseID, normOwnerID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("store: error verificando propiedad del expediente: %w", err)
	}
	if !exists {
		return nil, domain.ErrNotFound
	}

	rows, err := s.pg.pool.Query(ctx, `
		SELECT d.id::text, d.case_id::text, d.file_name, d.media_type, d.byte_size, d.object_key, d.storage_state, d.created_at
		FROM public.case_documents d
		JOIN public.cases c ON c.id = d.case_id
		WHERE d.case_id = $1 AND c.owner_id = $2 AND d.storage_state = 'ready'
		ORDER BY d.created_at ASC, d.id ASC
	`, normCaseID, normOwnerID)
	if err != nil {
		return nil, fmt.Errorf("store: error listando documentos del expediente: %w", err)
	}
	defer rows.Close()

	docs := make([]domain.CaseDocumentRecord, 0)
	for rows.Next() {
		var d domain.CaseDocumentRecord
		if err := rows.Scan(&d.ID, &d.CaseID, &d.FileName, &d.MediaType, &d.ByteSize, &d.ObjectKey, &d.StorageState, &d.CreatedAt); err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return docs, nil
}

// GetOwnedDocument retrieves a single ready document strictly verifying both case_id and owner_id.
func (s *PostgresTaskStore) GetOwnedDocument(ctx context.Context, caseID, ownerID, documentID string) (domain.CaseDocumentRecord, error) {
	normCaseID, err := domain.ValidateUUID(caseID)
	if err != nil {
		return domain.CaseDocumentRecord{}, err
	}
	normOwnerID, err := domain.ValidateUUID(ownerID)
	if err != nil {
		return domain.CaseDocumentRecord{}, err
	}
	normDocID, err := domain.ValidateUUID(documentID)
	if err != nil {
		return domain.CaseDocumentRecord{}, err
	}

	var d domain.CaseDocumentRecord
	err = s.pg.pool.QueryRow(ctx, `
		SELECT d.id::text, d.case_id::text, d.file_name, d.media_type, d.byte_size, d.object_key, d.storage_state, d.created_at
		FROM public.case_documents d
		JOIN public.cases c ON c.id = d.case_id
		WHERE d.id = $3 AND d.case_id = $1 AND c.owner_id = $2 AND d.storage_state = 'ready'
	`, normCaseID, normOwnerID, normDocID).Scan(
		&d.ID, &d.CaseID, &d.FileName, &d.MediaType, &d.ByteSize, &d.ObjectKey, &d.StorageState, &d.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CaseDocumentRecord{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CaseDocumentRecord{}, fmt.Errorf("store: error consultando documento: %w", err)
	}
	return d, nil
}

// CreateInformationRequest atomically verifies ownership and active run fencing, moves the case
// into awaiting_input, and persists a structured information_requests row via public.request_case_information.
func (s *PostgresTaskStore) CreateInformationRequest(ctx context.Context, claim domain.ClaimedTask, question, reason, responseKind string) (string, error) {
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentStatus string
	err = tx.QueryRow(ctx, `
		SELECT status::text FROM public.cases WHERE id = $1 AND owner_id = $2 FOR UPDATE
	`, claim.CaseID, claim.OwnerID).Scan(&currentStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: error bloqueando expediente para solicitud de información: %w", err)
	}
	if currentStatus == string(domain.StatusCompleted) || currentStatus == string(domain.StatusFailed) || currentStatus == string(domain.StatusBlocked) {
		return "", domain.ErrConflict
	}

	if claim.RunID != "" {
		var runActive bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM public.agent_runs
				WHERE id = $1 AND case_id = $2 AND status = 'running'
			)
		`, claim.RunID, claim.CaseID).Scan(&runActive); err != nil {
			return "", err
		}
		if !runActive {
			return "", domain.ErrConflict
		}
	}

	if currentStatus != string(domain.StatusAwaitingInput) {
		if _, err := tx.Exec(ctx, `
			UPDATE public.cases SET status = 'awaiting_input' WHERE id = $1
		`, claim.CaseID); err != nil {
			return "", fmt.Errorf("store: error transicionando expediente a awaiting_input: %w", err)
		}
	}

	var reqID string
	if err := tx.QueryRow(ctx, `
		SELECT public.request_case_information($1::uuid, $2::text, $3::text, $4::text)::text
	`, claim.CaseID, strings.TrimSpace(question), strings.TrimSpace(reason), responseKind).Scan(&reqID); err != nil {
		return "", fmt.Errorf("store: error creando solicitud de información: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("store: error confirmando solicitud de información: %w", err)
	}
	return reqID, nil
}

// YieldForUserInput cleanly finishes the active agent_run, sets the task to blocked (resumable
// once the user answers via ResumeCase), and records agent.waiting_for_user.
func (s *PostgresTaskStore) YieldForUserInput(ctx context.Context, claim domain.ClaimedTask, summary string) error {
	tx, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentStatus string
	err = tx.QueryRow(ctx, `
		SELECT status::text FROM public.cases WHERE id = $1 AND owner_id = $2 FOR UPDATE
	`, claim.CaseID, claim.OwnerID).Scan(&currentStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	if err != nil {
		return err
	}
	if currentStatus == string(domain.StatusCompleted) || currentStatus == string(domain.StatusFailed) || currentStatus == string(domain.StatusBlocked) {
		return domain.ErrConflict
	}

	cmdRun, err := tx.Exec(ctx, `
		UPDATE public.agent_runs
		SET status = 'completed', finished_at = GREATEST(clock_timestamp(), started_at)
		WHERE id = $1 AND case_id = $2 AND status = 'running'
	`, claim.RunID, claim.CaseID)
	if err != nil {
		return err
	}
	if cmdRun.RowsAffected() != 1 {
		return domain.ErrConflict
	}

	cmdTask, err := tx.Exec(ctx, `
		UPDATE public.agent_tasks
		SET status = 'blocked'
		WHERE id = $1 AND case_id = $2 AND status = 'running'
	`, claim.TaskID, claim.CaseID)
	if err != nil {
		return err
	}
	if cmdTask.RowsAffected() != 1 {
		return domain.ErrConflict
	}

	if s.hasTaskLeases.Load() {
		if _, err := tx.Exec(ctx, `DELETE FROM expedia_private.task_leases WHERE run_id = $1`, claim.RunID); err != nil {
			return err
		}
	}

	if currentStatus != string(domain.StatusAwaitingInput) {
		if _, err := tx.Exec(ctx, `UPDATE public.cases SET status = 'awaiting_input' WHERE id = $1`, claim.CaseID); err != nil {
			return err
		}
	}

	if strings.TrimSpace(summary) == "" {
		summary = "El asistente necesita información adicional tuya para continuar."
	}
	if err := insertActivity(ctx, tx, claim.CaseID, nil, "agent.waiting_for_user", map[string]any{
		"task_id": claim.TaskID,
		"run_id":  claim.RunID,
		"summary": summary,
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// CreateCaseArtifact follows the exact ExpedIA reserve -> upload -> ready protocol
// with strict owner_id verification and active-run fencing.
func (s *PostgresTaskStore) CreateCaseArtifact(ctx context.Context, spec ArtifactCreateSpec) (domain.ArtifactRecord, error) {
	if spec.ObjectStore == nil {
		return domain.ArtifactRecord{}, fmt.Errorf("%w: el almacenamiento privado de archivos no está configurado", domain.ErrUnavailable)
	}
	if len(spec.Data) == 0 || len(spec.Data) > 15_000_000 {
		return domain.ArtifactRecord{}, fmt.Errorf("%w: el tamaño del documento generado está fuera de rango", domain.ErrInvalidInput)
	}
	if spec.Kind != "report" && spec.Kind != "export" {
		return domain.ArtifactRecord{}, fmt.Errorf("%w: solo se permiten documentos de trabajo tipo report o export", domain.ErrInvalidInput)
	}
	if spec.MediaType != "application/pdf" && spec.MediaType != "image/jpeg" && spec.MediaType != "image/png" {
		return domain.ArtifactRecord{}, fmt.Errorf("%w: tipo de archivo no soportado", domain.ErrInvalidInput)
	}

	sum := sha256.Sum256(spec.Data)
	shaHex := hex.EncodeToString(sum[:])

	// Phase 1: Reserve source + pending artifact inside a fenced transaction.
	tx1, err := s.pg.pool.Begin(ctx)
	if err != nil {
		return domain.ArtifactRecord{}, err
	}
	defer func() { _ = tx1.Rollback(ctx) }()

	var currentStatus string
	err = tx1.QueryRow(ctx, `
		SELECT status::text FROM public.cases WHERE id = $1 AND owner_id = $2 FOR UPDATE
	`, spec.CaseID, spec.OwnerID).Scan(&currentStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ArtifactRecord{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.ArtifactRecord{}, err
	}
	if currentStatus == string(domain.StatusCompleted) || currentStatus == string(domain.StatusFailed) || currentStatus == string(domain.StatusBlocked) {
		return domain.ArtifactRecord{}, domain.ErrConflict
	}

	if spec.RunID != "" {
		var runActive bool
		if err := tx1.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM public.agent_runs
				WHERE id = $1 AND case_id = $2 AND status = 'running'
			)
		`, spec.RunID, spec.CaseID).Scan(&runActive); err != nil {
			return domain.ArtifactRecord{}, err
		}
		if !runActive {
			return domain.ArtifactRecord{}, domain.ErrConflict
		}
	}

	sourceURL := strings.TrimSpace(spec.SourceURL)
	if sourceURL == "" {
		sourceURL = fmt.Sprintf("https://expedia.local/expedientes/%s/documentos-trabajo", spec.CaseID)
	}
	publisher := strings.TrimSpace(spec.Publisher)
	if publisher == "" {
		publisher = "Asistente ExpedIA"
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = spec.FileName
	}

	var sourceID string
	if err := tx1.QueryRow(ctx, `
		INSERT INTO public.sources (case_id, url, title, publisher, purpose, consulted_at)
		VALUES ($1, $2, $3, $4, 'reference', clock_timestamp())
		RETURNING id::text
	`, spec.CaseID, sourceURL, title, publisher).Scan(&sourceID); err != nil {
		return domain.ArtifactRecord{}, fmt.Errorf("store: error registrando fuente del documento: %w", err)
	}

	var taskIDPtr *string
	if strings.TrimSpace(spec.TaskID) != "" {
		t := spec.TaskID
		taskIDPtr = &t
	}

	var rec domain.ArtifactRecord
	if err := tx1.QueryRow(ctx, `
		INSERT INTO public.artifacts (case_id, task_id, source_id, kind, file_name, media_type, byte_size, sha256, storage_state)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'pending')
		RETURNING id::text, case_id::text, task_id::text, kind, file_name, media_type, byte_size, object_key, storage_state, created_at
	`, spec.CaseID, taskIDPtr, sourceID, spec.Kind, spec.FileName, spec.MediaType, len(spec.Data), shaHex).Scan(
		&rec.ID, &rec.CaseID, &rec.TaskID, &rec.Kind, &rec.FileName, &rec.MediaType, &rec.ByteSize, &rec.ObjectKey, &rec.StorageState, &rec.CreatedAt,
	); err != nil {
		return domain.ArtifactRecord{}, fmt.Errorf("store: error reservando documento generado: %w", err)
	}

	if err := tx1.Commit(ctx); err != nil {
		return domain.ArtifactRecord{}, fmt.Errorf("store: error confirmando reserva de documento: %w", err)
	}

	// Phase 2: Upload bytes outside DB transaction.
	if err := spec.ObjectStore.Upload(ctx, rec.ObjectKey, spec.MediaType, spec.Data); err != nil {
		_, _ = s.pg.pool.Exec(context.Background(), `DELETE FROM public.artifacts WHERE id = $1 AND storage_state = 'pending'`, rec.ID)
		return domain.ArtifactRecord{}, fmt.Errorf("store: error subiendo documento generado: %w", err)
	}

	// Phase 3: Mark ready inside a fenced transaction (fires guard_file & audit_artifact).
	tx2, err := s.pg.pool.Begin(ctx)
	if err != nil {
		_ = spec.ObjectStore.Remove(context.Background(), rec.ObjectKey)
		_, _ = s.pg.pool.Exec(context.Background(), `DELETE FROM public.artifacts WHERE id = $1 AND storage_state = 'pending'`, rec.ID)
		return domain.ArtifactRecord{}, err
	}
	defer func() { _ = tx2.Rollback(ctx) }()

	if spec.RunID != "" {
		var runActive bool
		if err := tx2.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM public.agent_runs
				WHERE id = $1 AND case_id = $2 AND status = 'running'
			)
		`, spec.RunID, spec.CaseID).Scan(&runActive); err != nil {
			_ = spec.ObjectStore.Remove(context.Background(), rec.ObjectKey)
			return domain.ArtifactRecord{}, err
		}
		if !runActive {
			_ = spec.ObjectStore.Remove(context.Background(), rec.ObjectKey)
			_, _ = s.pg.pool.Exec(context.Background(), `DELETE FROM public.artifacts WHERE id = $1 AND storage_state = 'pending'`, rec.ID)
			return domain.ArtifactRecord{}, domain.ErrConflict
		}
	}

	cmd, err := tx2.Exec(ctx, `
		UPDATE public.artifacts
		SET storage_state = 'ready'
		WHERE id = $1 AND case_id = $2 AND storage_state = 'pending'
	`, rec.ID, spec.CaseID)
	if err != nil || cmd.RowsAffected() != 1 {
		_ = spec.ObjectStore.Remove(context.Background(), rec.ObjectKey)
		if err != nil {
			return domain.ArtifactRecord{}, fmt.Errorf("store: error marcando documento como listo: %w", err)
		}
		return domain.ArtifactRecord{}, domain.ErrConflict
	}

	if err := tx2.Commit(ctx); err != nil {
		_ = spec.ObjectStore.Remove(context.Background(), rec.ObjectKey)
		return domain.ArtifactRecord{}, err
	}

	rec.StorageState = "ready"
	return rec, nil
}
