package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/llm"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
	"github.com/Adrian102022/Deskathon/backend/internal/tools"
)

// BrowserSessionCloser closes any isolated browser session owned by a run_id when the run ends.
type BrowserSessionCloser interface {
	CloseRunSession(ctx context.Context, runID string) error
}

// Orchestrator executes a single claimed task using either the Phase 3A autonomous tool-calling loop
// or the deterministic Phase 2 simulated workflow (preserved for zero-credit automated tests).
type Orchestrator struct {
	tasks         store.TaskStore
	provider      llm.Provider
	toolStore     store.AgentToolStore
	registry      *tools.Registry
	agentCfg      AgentConfig
	logger        *slog.Logger
	onCaseChange  func(caseID string)
	browserCloser BrowserSessionCloser
}

// NewOrchestrator constructs a stage orchestrator backed by TaskStore and an llm.Provider.
func NewOrchestrator(tasks store.TaskStore, provider llm.Provider) *Orchestrator {
	return &Orchestrator{
		tasks:    tasks,
		provider: provider,
	}
}

// WithAutonomousAgent enables the Phase 3A tool-calling autonomous loop inside the existing
// Orchestrator and WorkerPool without introducing any parallel execution engine.
func (o *Orchestrator) WithAutonomousAgent(
	cfg AgentConfig,
	registry *tools.Registry,
	toolStore store.AgentToolStore,
	onCaseChange func(caseID string),
	logger *slog.Logger,
) *Orchestrator {
	cfg.Enabled = true
	o.agentCfg = normalizeAgentConfig(cfg)
	o.registry = registry
	o.toolStore = toolStore
	o.onCaseChange = onCaseChange
	o.logger = logger
	return o
}

// WithBrowserSessionCloser attaches per-run browser session cleanup so no browser session
// can leak after completion, pause, error, timeout, cancellation, or worker fencing loss.
func (o *Orchestrator) WithBrowserSessionCloser(closer BrowserSessionCloser) *Orchestrator {
	o.browserCloser = closer
	return o
}

// ExecuteTask runs the autonomous decision loop (when enabled) or the deterministic workflow stage
// for claim and persists progress atomically.
func (o *Orchestrator) ExecuteTask(ctx context.Context, claim domain.ClaimedTask) error {
	if o.provider == nil {
		return errors.New("engine: proveedor LLM no configurado")
	}

	if o.agentCfg.Enabled && o.registry != nil && o.toolStore != nil {
		return o.executeAutonomousTask(ctx, claim)
	}

	switch claim.Role {
	case domain.RolePlanner:
		resp, err := o.provider.Complete(ctx, llm.CompletionRequest{
			Model:        string(domain.RolePlanner),
			SystemPrompt: "Organiza las etapas del expediente sin ejecutar acciones externas.",
			Messages:     []llm.Message{{Role: "user", Content: claim.CaseRequest}},
		})
		if err != nil {
			return err
		}
		return o.tasks.AdvanceStage(ctx, claim, store.NextStageSpec{
			NextRole:      domain.RoleResearcher,
			NextObjective: "Consultar requisitos y referencias del trámite",
			StatusSteps:   []domain.CaseStatus{domain.StatusResearching},
			Summary:       resp.Content,
		})

	case domain.RoleResearcher:
		resp, err := o.provider.Complete(ctx, llm.CompletionRequest{
			Model:        string(domain.RoleResearcher),
			SystemPrompt: "Identifica requisitos de referencia para el expediente.",
			Messages:     []llm.Message{{Role: "user", Content: claim.CaseRequest}},
		})
		if err != nil {
			return err
		}
		return o.tasks.AdvanceStage(ctx, claim, store.NextStageSpec{
			NextRole:      domain.RoleDocumentAnalyst,
			NextObjective: "Revisar documentos y consistencia del expediente",
			StatusSteps:   []domain.CaseStatus{domain.StatusAnalyzing},
			Summary:       resp.Content,
			ReferenceSource: &store.ReferenceSource{
				URL:       fmt.Sprintf("https://expedia.local/simulador/requisitos/%s", claim.CaseID),
				Title:     "Guía simulada de requisitos del trámite",
				Publisher: "Simulador ExpedIA (Fase 2)",
			},
		})

	case domain.RoleDocumentAnalyst:
		docCount, err := o.tasks.CountReadyDocuments(ctx, claim.CaseID)
		if err != nil {
			return err
		}
		resp, err := o.provider.Complete(ctx, llm.CompletionRequest{
			Model:        string(domain.RoleDocumentAnalyst),
			SystemPrompt: "Revisa la preparación del expediente.",
			Messages: []llm.Message{{
				Role:    "user",
				Content: fmt.Sprintf("Solicitud: %s (documentos listos: %d)", claim.CaseRequest, docCount),
			}},
		})
		if err != nil {
			return err
		}
		summary := fmt.Sprintf("%s Documentos listos revisados: %d.", resp.Content, docCount)
		return o.tasks.AdvanceStage(ctx, claim, store.NextStageSpec{
			NextRole:      domain.RoleAuditor,
			NextObjective: "Verificar etapas completadas y preparar cierre",
			StatusSteps:   []domain.CaseStatus{domain.StatusPreparing, domain.StatusVerifying},
			Summary:       summary,
		})

	case domain.RoleAuditor:
		resp, err := o.provider.Complete(ctx, llm.CompletionRequest{
			Model:        string(domain.RoleAuditor),
			SystemPrompt: "Verifica consistencia del expediente antes de cerrar.",
			Messages:     []llm.Message{{Role: "user", Content: claim.CaseRequest}},
		})
		if err != nil {
			return err
		}
		return o.tasks.CompleteCase(ctx, claim, store.CompletionSpec{
			URL:              fmt.Sprintf("https://expedia.local/simulador/verificacion/%s", claim.CaseID),
			Title:            "Verificación simulada de cierre (Fase 2)",
			Publisher:        "Motor ExpedIA (Simulador determinista)",
			VerificationNote: resp.Content,
			Summary:          resp.Content,
		})

	case domain.RoleExecutor:
		// External actions remain strictly disabled in Phase 3A.
		return errors.New("la ejecución de acciones externas está deshabilitada en la Fase 3A")

	default:
		resp, err := o.provider.Complete(ctx, llm.CompletionRequest{
			Model:        string(claim.Role),
			SystemPrompt: "Seguimiento interno del expediente.",
			Messages:     []llm.Message{{Role: "user", Content: claim.Objective}},
		})
		if err != nil {
			return err
		}
		return o.tasks.AdvanceStage(ctx, claim, store.NextStageSpec{
			Summary: resp.Content,
		})
	}
}
