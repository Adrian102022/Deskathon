package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/llm"
)

// Transport mirrors src/lib/execution/contracts.ts ToolDefinition.transport.
type Transport string

const (
	TransportAPI      Transport = "api"
	TransportWeb      Transport = "web"
	TransportMCP      Transport = "mcp"
	TransportInternal Transport = "internal"
)

// PermissionLevel classifies the security boundary of each registered tool.
type PermissionLevel string

const (
	PermissionReadOnly          PermissionLevel = "read_only"
	PermissionCaseWrite         PermissionLevel = "case_write"
	PermissionUserInteraction   PermissionLevel = "user_interaction"
	PermissionExternalSensitive PermissionLevel = "external_sensitive"
)

// ExecutionContext carries immutable server-verified identity and active run scope.
// Tools MUST ALWAYS use CaseID and OwnerID from this struct, never from LLM arguments.
type ExecutionContext struct {
	CaseID        string
	OwnerID       string
	TaskID        string
	RunID         string
	Role          domain.AgentRole
	CaseRequest   string
	EvidenceCount int
}

// Result is the structured outcome returned by any registered tool.
type Result struct {
	OK            bool           `json:"ok"`
	Summary       string         `json:"summary"`
	Data          map[string]any `json:"data,omitempty"`
	Error         string         `json:"error,omitempty"`
	WaitForUser   bool           `json:"-"`
	FinishTask    bool           `json:"-"`
	FinalSummary  string         `json:"-"`
	ArtifactID    string         `json:"-"`
	InfoRequestID string         `json:"-"`
}

// HandlerFunc executes an authorized tool with validated server-side identity.
type HandlerFunc func(ctx context.Context, execCtx ExecutionContext, rawArgs json.RawMessage) (Result, error)

// Definition declares tool metadata, JSON schema, permission boundary, and optional executor.
type Definition struct {
	ID               string
	Description      string
	ParametersSchema map[string]any
	Permission       PermissionLevel
	Transport        Transport
	Effect           domain.ActionEffect
	AllowedRoles     []domain.AgentRole
	UserActivityNote string
	Execute          HandlerFunc
}

// Registry stores declared tool definitions, enforces role/permission security, and dispatches calls.
type Registry struct {
	defs map[string]Definition
}

// NewRegistry builds an empty tool registry.
func NewRegistry() *Registry {
	return &Registry{defs: make(map[string]Definition)}
}

// Register adds a tool definition after validating basic invariants.
func (r *Registry) Register(def Definition) error {
	if strings.TrimSpace(def.ID) == "" {
		return fmt.Errorf("%w: tool id es obligatorio", domain.ErrInvalidInput)
	}
	if _, exists := r.defs[def.ID]; exists {
		return fmt.Errorf("%w: tool %q ya está registrada", domain.ErrConflict, def.ID)
	}
	if def.Permission == "" {
		switch def.Effect {
		case domain.EffectIrreversible:
			def.Permission = PermissionExternalSensitive
		case domain.EffectReversible:
			def.Permission = PermissionCaseWrite
		default:
			def.Permission = PermissionReadOnly
		}
	}
	if def.ParametersSchema == nil {
		def.ParametersSchema = map[string]any{
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": false,
		}
	}
	r.defs[def.ID] = def
	return nil
}

// AllowedForRole reports whether role is explicitly authorized to use toolID.
func (r *Registry) AllowedForRole(toolID string, role domain.AgentRole) (Definition, bool) {
	def, ok := r.defs[toolID]
	if !ok {
		return Definition{}, false
	}
	for _, allowed := range def.AllowedRoles {
		if allowed == role {
			return def, true
		}
	}
	return Definition{}, false
}

// SpecsForRole returns deterministic LLM tool specifications for all executable tools allowed for role.
func (r *Registry) SpecsForRole(role domain.AgentRole) []llm.ToolSpec {
	names := make([]string, 0, len(r.defs))
	for name, def := range r.defs {
		if def.Execute == nil {
			continue
		}
		if def.Permission == PermissionExternalSensitive || def.Effect == domain.EffectIrreversible {
			continue
		}
		if _, ok := r.AllowedForRole(name, role); ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	specs := make([]llm.ToolSpec, 0, len(names))
	for _, name := range names {
		def := r.defs[name]
		specs = append(specs, llm.ToolSpec{
			Name:        def.ID,
			Description: def.Description,
			JSONSchema:  def.ParametersSchema,
		})
	}
	return specs
}

// ActivityNote returns a plain-Spanish user-facing status note for toolID.
func (r *Registry) ActivityNote(toolID string) string {
	if def, ok := r.defs[toolID]; ok && strings.TrimSpace(def.UserActivityNote) != "" {
		return def.UserActivityNote
	}
	return "El asistente está consultando información interna del expediente."
}

// Execute validates authorization, permission boundaries, tenant isolation, and JSON syntax
// before invoking the registered tool handler.
func (r *Registry) Execute(ctx context.Context, execCtx ExecutionContext, toolName string, rawArgs string) (Result, error) {
	if _, err := domain.ValidateUUID(execCtx.CaseID); err != nil {
		return Result{}, fmt.Errorf("%w: contexto de expediente inválido", domain.ErrInvalidInput)
	}
	if _, err := domain.ValidateUUID(execCtx.OwnerID); err != nil {
		return Result{}, fmt.Errorf("%w: propietario autenticado requerido", domain.ErrUnauthorized)
	}

	def, ok := r.AllowedForRole(toolName, execCtx.Role)
	if !ok {
		return Result{}, fmt.Errorf("%w: herramienta %q no autorizada para el rol %s", domain.ErrForbidden, toolName, execCtx.Role)
	}
	if def.Permission == PermissionExternalSensitive || def.Effect == domain.EffectIrreversible {
		return Result{}, fmt.Errorf("%w: las acciones externas sensibles están bloqueadas y requieren autorización explícita", domain.ErrForbidden)
	}
	if def.Execute == nil {
		return Result{}, fmt.Errorf("%w: la herramienta %q no tiene ejecutor habilitado", domain.ErrForbidden, toolName)
	}

	trimmed := strings.TrimSpace(rawArgs)
	if trimmed == "" {
		trimmed = "{}"
	}
	var argMap map[string]any
	if err := json.Unmarshal([]byte(trimmed), &argMap); err != nil || argMap == nil {
		return Result{}, fmt.Errorf("%w: argumentos JSON inválidos para %s", domain.ErrInvalidInput, toolName)
	}

	// Defense-in-depth: never let the model inject owner_id or cross-case case_id overrides.
	if _, hasOwner := argMap["owner_id"]; hasOwner {
		return Result{}, fmt.Errorf("%w: el modelo no puede especificar owner_id", domain.ErrForbidden)
	}
	if rawCase, hasCase := argMap["case_id"]; hasCase {
		if strCase, ok := rawCase.(string); !ok || strings.ToLower(strings.TrimSpace(strCase)) != strings.ToLower(execCtx.CaseID) {
			return Result{}, fmt.Errorf("%w: no se permite acceder a otro expediente", domain.ErrForbidden)
		}
	}

	return def.Execute(ctx, execCtx, json.RawMessage(trimmed))
}
