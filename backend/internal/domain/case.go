package domain

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// CaseStatus mirrors the 13 values of public.case_status and src/features/cases/status.ts.
type CaseStatus string

const (
	StatusDraft            CaseStatus = "draft"
	StatusPlanning         CaseStatus = "planning"
	StatusResearching      CaseStatus = "researching"
	StatusAnalyzing        CaseStatus = "analyzing"
	StatusAwaitingInput    CaseStatus = "awaiting_input"
	StatusPreparing        CaseStatus = "preparing"
	StatusAwaitingApproval CaseStatus = "awaiting_approval"
	StatusApproved         CaseStatus = "approved"
	StatusExecuting        CaseStatus = "executing"
	StatusVerifying        CaseStatus = "verifying"
	StatusCompleted        CaseStatus = "completed"
	StatusBlocked          CaseStatus = "blocked"
	StatusFailed           CaseStatus = "failed"
)

// CaseStatuses exposes the canonical 13-status lifecycle in database enum order.
var CaseStatuses = []CaseStatus{
	StatusDraft,
	StatusPlanning,
	StatusResearching,
	StatusAnalyzing,
	StatusAwaitingInput,
	StatusPreparing,
	StatusAwaitingApproval,
	StatusApproved,
	StatusExecuting,
	StatusVerifying,
	StatusCompleted,
	StatusBlocked,
	StatusFailed,
}

// AgentRole mirrors the 6 roles defined in public.agent_tasks and src/features/agents/contracts.ts.
type AgentRole string

const (
	RolePlanner         AgentRole = "planner"
	RoleResearcher      AgentRole = "researcher"
	RoleDocumentAnalyst AgentRole = "document_analyst"
	RoleExecutor        AgentRole = "executor"
	RoleAuditor         AgentRole = "auditor"
	RoleFollowUp        AgentRole = "follow_up"
)

// TaskStatus mirrors public.agent_tasks.status.
type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"
	TaskRunning   TaskStatus = "running"
	TaskBlocked   TaskStatus = "blocked"
	TaskCompleted TaskStatus = "completed"
	TaskFailed    TaskStatus = "failed"
)

// RunStatus mirrors public.agent_runs.status.
type RunStatus string

const (
	RunRunning   RunStatus = "running"
	RunCompleted RunStatus = "completed"
	RunFailed    RunStatus = "failed"
	RunCancelled RunStatus = "cancelled"
)

var allowedTransitions = map[CaseStatus]map[CaseStatus]bool{
	StatusDraft:            setOf(StatusPlanning, StatusBlocked, StatusFailed),
	StatusPlanning:         setOf(StatusResearching, StatusAnalyzing, StatusAwaitingInput, StatusPreparing, StatusBlocked, StatusFailed),
	StatusResearching:      setOf(StatusAnalyzing, StatusAwaitingInput, StatusPreparing, StatusBlocked, StatusFailed),
	StatusAnalyzing:        setOf(StatusResearching, StatusAwaitingInput, StatusPreparing, StatusBlocked, StatusFailed),
	StatusAwaitingInput:    setOf(StatusPlanning, StatusResearching, StatusAnalyzing, StatusPreparing, StatusBlocked, StatusFailed),
	StatusPreparing:        setOf(StatusAwaitingInput, StatusAwaitingApproval, StatusExecuting, StatusVerifying, StatusBlocked, StatusFailed),
	StatusAwaitingApproval: setOf(StatusPreparing, StatusApproved, StatusBlocked, StatusFailed),
	StatusApproved:         setOf(StatusPreparing, StatusAwaitingApproval, StatusExecuting, StatusBlocked, StatusFailed),
	StatusExecuting:        setOf(StatusAwaitingInput, StatusVerifying, StatusBlocked, StatusFailed),
	StatusVerifying:        setOf(StatusPreparing, StatusCompleted, StatusBlocked, StatusFailed),
	StatusBlocked:          setOf(StatusPlanning, StatusResearching, StatusAnalyzing, StatusAwaitingInput, StatusPreparing, StatusAwaitingApproval, StatusVerifying, StatusFailed),
}

var progressByStatus = map[CaseStatus]struct {
	Percent int
	Label   string
}{
	StatusDraft:            {Percent: 15, Label: "Borrador"},
	StatusPlanning:         {Percent: 28, Label: "Planificación"},
	StatusResearching:      {Percent: 40, Label: "Investigación"},
	StatusAnalyzing:        {Percent: 52, Label: "Análisis"},
	StatusAwaitingInput:    {Percent: 58, Label: "Requiere datos"},
	StatusPreparing:        {Percent: 68, Label: "En preparación"},
	StatusAwaitingApproval: {Percent: 76, Label: "Por autorizar"},
	StatusApproved:         {Percent: 84, Label: "Autorizado"},
	StatusExecuting:        {Percent: 90, Label: "En ejecución"},
	StatusVerifying:        {Percent: 96, Label: "En verificación"},
	StatusCompleted:        {Percent: 100, Label: "Completado"},
	StatusBlocked:          {Percent: 50, Label: "En pausa"},
	StatusFailed:           {Percent: 100, Label: "Con incidencia"},
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func setOf(statuses ...CaseStatus) map[CaseStatus]bool {
	m := make(map[CaseStatus]bool, len(statuses))
	for _, s := range statuses {
		m[s] = true
	}
	return m
}

// IsValidCaseStatus checks whether raw matches one of the 13 canonical statuses.
func IsValidCaseStatus(raw string) bool {
	for _, s := range CaseStatuses {
		if string(s) == raw {
			return true
		}
	}
	return false
}

// CanTransition mirrors expedia_private.guard_case transition rules.
func CanTransition(from, to CaseStatus) bool {
	if from == to {
		return true
	}
	next, ok := allowedTransitions[from]
	return ok && next[to]
}

// CaseProgress returns the human-readable stage label and estimated percent aligned with Next.js.
func CaseProgress(status CaseStatus) (int, string) {
	if entry, ok := progressByStatus[status]; ok {
		return entry.Percent, entry.Label
	}
	return 0, "Registrado"
}

// ValidateUUID validates and normalizes a UUID string to lowercase.
func ValidateUUID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !uuidPattern.MatchString(trimmed) {
		return "", fmt.Errorf("%w: identificador UUID no válido", ErrInvalidInput)
	}
	return strings.ToLower(trimmed), nil
}

// CaseRecord represents the authenticated owner's case metadata read from public.cases.
type CaseRecord struct {
	ID          string
	OwnerID     string
	Request     string
	Status      CaseStatus
	CompletedAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// CaseRuntime is the sanitized operational view returned by GET /v1/cases/{id}/runtime.
// It intentionally excludes internal prompts, token usage, RAM metrics, or raw reasoning traces.
type CaseRuntime struct {
	CaseID              string     `json:"case_id"`
	Status              CaseStatus `json:"status"`
	StageLabel          string     `json:"stage_label"`
	ProgressPercent     int        `json:"progress_percent"`
	Paused              bool       `json:"paused"`
	HasActiveRun        bool       `json:"has_active_run"`
	PendingTasks        int        `json:"pending_tasks"`
	RunningTasks        int        `json:"running_tasks"`
	CompletedTasks      int        `json:"completed_tasks"`
	TotalTasks          int        `json:"total_tasks"`
	PendingApprovals    int        `json:"pending_approvals"`
	PendingInfoRequests int        `json:"pending_info_requests"`
	UpdatedAt           time.Time  `json:"updated_at"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
}

// ActivityEvent represents a sanitized persisted event from public.activity_events.
type ActivityEvent struct {
	ID          string         `json:"id"`
	StreamSeq   int64          `json:"stream_seq,omitempty"`
	CaseID      string         `json:"case_id"`
	Kind        string         `json:"kind"`
	Message     string         `json:"message"`
	ActorUserID *string        `json:"actor_user_id,omitempty"`
	Detail      map[string]any `json:"detail,omitempty"`
	OccurredAt  time.Time      `json:"occurred_at"`
}

// Cursor returns the stable SSE Last-Event-ID value for this event.
// When stream_seq is available it encodes "<stream_seq>:<uuid>", otherwise "<uuid>".
func (e ActivityEvent) Cursor() string {
	if e.StreamSeq > 0 {
		return fmt.Sprintf("%d:%s", e.StreamSeq, e.ID)
	}
	return e.ID
}

// EventCursor represents a validated SSE / activity pagination cursor.
type EventCursor struct {
	Seq     int64
	EventID string
}

// Empty reports whether no cursor was provided.
func (c EventCursor) Empty() bool {
	return c.Seq == 0 && c.EventID == ""
}

// ParseEventCursor parses "<stream_seq>:<uuid>" or legacy bare "<uuid>".
func ParseEventCursor(raw string) (EventCursor, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return EventCursor{}, nil
	}
	if seqPart, idPart, hasColon := strings.Cut(trimmed, ":"); hasColon {
		seq, err := strconv.ParseInt(seqPart, 10, 64)
		if err != nil || seq <= 0 {
			return EventCursor{}, fmt.Errorf("%w: secuencia de cursor no válida", ErrInvalidInput)
		}
		normID, err := ValidateUUID(idPart)
		if err != nil {
			return EventCursor{}, err
		}
		return EventCursor{Seq: seq, EventID: normID}, nil
	}
	normID, err := ValidateUUID(trimmed)
	if err != nil {
		return EventCursor{}, err
	}
	return EventCursor{EventID: normID}, nil
}

// DescribeEvent translates persisted activity_events into plain Spanish understandable by any user.
func DescribeEvent(kind string, detail map[string]any) string {
	if msg, ok := detail["summary"].(string); ok && strings.TrimSpace(msg) != "" {
		return msg
	}
	switch kind {
	case "case.created":
		return "Se creó el expediente."
	case "case.status_changed":
		if to, ok := detail["to"].(string); ok && IsValidCaseStatus(to) {
			_, label := CaseProgress(CaseStatus(to))
			return fmt.Sprintf("El estado cambió a «%s».", label)
		}
		return "Cambió el estado del expediente."
	case "document.ready":
		return "Se guardó un documento."
	case "artifact.ready":
		return "Se guardó un resultado."
	case "action.status_recorded":
		return "Se actualizó una gestión del trámite."
	case "approval.requested":
		return "Se pidió tu autorización."
	case "approval.status_recorded":
		if status, ok := detail["status"].(string); ok {
			if status == "approved" {
				return "Se registró tu autorización."
			}
			if status == "rejected" {
				return "Se registró tu rechazo."
			}
		}
		return "Se guardó tu decisión."
	case "information.requested":
		return "Se solicitó información para continuar."
	case "information.submitted":
		return "Se guardó tu respuesta a la solicitud de información."
	case "engine.started":
		return "El asistente inició la organización del trámite."
	case "engine.paused":
		return "La ejecución del asistente quedó en pausa."
	case "engine.resumed":
		return "Se reanudó la ejecución del asistente."
	case "task.started":
		return "El asistente comenzó una etapa del trámite."
	case "task.completed":
		return "El asistente completó una etapa del trámite."
	case "task.recovered":
		return "Se retomó automáticamente una etapa interrumpida."
	case "task.failed":
		return "Ocurrió un problema en una etapa del trámite."
	case "case.completed_verified":
		return "El expediente se cerró con verificación registrada."
	case "agent.started":
		return "El asistente comenzó a trabajar en esta etapa."
	case "agent.thinking":
		return "El asistente está analizando la información del expediente."
	case "agent.tool_started":
		return "El asistente está consultando o preparando información del trámite."
	case "agent.tool_completed":
		return "El asistente completó una consulta o acción interna."
	case "agent.waiting_for_user":
		return "El asistente necesita información adicional tuya para continuar."
	case "agent.completed":
		return "El asistente completó esta etapa del trámite."
	case "agent.failed":
		return "El asistente encontró un problema al avanzar en esta etapa."
	default:
		return "Se registró una actualización del trámite."
	}
}

// ClaimedTask carries the active lease/run context claimed atomically by a worker.
type ClaimedTask struct {
	TaskID      string
	RunID       string
	CaseID      string
	OwnerID     string
	Role        AgentRole
	Objective   string
	CaseRequest string
	CaseStatus  CaseStatus
	Attempt     int
	MaxAttempts int
	WorkerID    string
}

// CaseDocumentRecord represents a ready private document belonging to an owned case.
type CaseDocumentRecord struct {
	ID           string    `json:"document_id"`
	CaseID       string    `json:"case_id"`
	FileName     string    `json:"file_name"`
	MediaType    string    `json:"media_type"`
	ByteSize     int       `json:"byte_size"`
	ObjectKey    string    `json:"-"`
	StorageState string    `json:"storage_state"`
	CreatedAt    time.Time `json:"created_at"`
}

// InformationRequestRecord represents a persisted question/document request on a case.
type InformationRequestRecord struct {
	ID           string     `json:"request_id"`
	CaseID       string     `json:"case_id"`
	Question     string     `json:"question"`
	Reason       string     `json:"reason"`
	ResponseKind string     `json:"response_kind"`
	ResponseText *string    `json:"response_text,omitempty"`
	DocumentID   *string    `json:"document_id,omitempty"`
	SubmittedAt  *time.Time `json:"submitted_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// ArtifactRecord represents a persisted work artifact belonging to an owned case.
type ArtifactRecord struct {
	ID           string    `json:"artifact_id"`
	CaseID       string    `json:"case_id"`
	TaskID       *string   `json:"task_id,omitempty"`
	Kind         string    `json:"kind"`
	FileName     string    `json:"file_name"`
	MediaType    string    `json:"media_type"`
	ByteSize     int       `json:"byte_size"`
	ObjectKey    string    `json:"-"`
	StorageState string    `json:"storage_state"`
	CreatedAt    time.Time `json:"created_at"`
}

// TaskSummary represents a sanitized task entry inside a case context snapshot.
type TaskSummary struct {
	ID        string     `json:"task_id"`
	Role      AgentRole  `json:"role"`
	Objective string     `json:"objective"`
	Status    TaskStatus `json:"status"`
	CreatedAt time.Time  `json:"created_at"`
}

// CaseContextSnapshot is the tenant-isolated context exposed to autonomous agent tools.
type CaseContextSnapshot struct {
	Case                CaseRecord                 `json:"case"`
	Tasks               []TaskSummary              `json:"tasks"`
	Documents           []CaseDocumentRecord       `json:"documents"`
	InformationRequests []InformationRequestRecord `json:"information_requests"`
	Artifacts           []ArtifactRecord           `json:"artifacts"`
}
