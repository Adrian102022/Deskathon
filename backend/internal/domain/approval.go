package domain

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Domain sentinel errors mapped cleanly to HTTP responses.
var (
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
	ErrConflict     = errors.New("conflict")
	ErrUnavailable  = errors.New("service unavailable")
)

// ActionEffect mirrors external_actions.effect and src/types/actions.ts.
type ActionEffect string

const (
	EffectReadOnly     ActionEffect = "read_only"
	EffectReversible   ActionEffect = "reversible"
	EffectIrreversible ActionEffect = "irreversible"
)

// ApprovalAttachment mirrors ReviewAttachment in src/features/cases/approval-review.ts.
type ApprovalAttachment struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// ApprovalReviewInput mirrors the exact two-key contract expected by resolveApprovalReview.
type ApprovalReviewInput struct {
	Fields      map[string]any       `json:"fields"`
	Attachments []ApprovalAttachment `json:"attachments"`
}

// ValidateApprovalReviewInput enforces the cross-language contract with Next.js resolveApprovalReview.
func ValidateApprovalReviewInput(in ApprovalReviewInput) error {
	if in.Fields == nil {
		return fmt.Errorf("%w: fields es obligatorio", ErrInvalidInput)
	}
	if in.Attachments == nil {
		return fmt.Errorf("%w: attachments es obligatorio", ErrInvalidInput)
	}
	if len(in.Fields) > 20 {
		return fmt.Errorf("%w: máximo 20 campos en revisión", ErrInvalidInput)
	}
	if len(in.Attachments) > 30 {
		return fmt.Errorf("%w: máximo 30 adjuntos en revisión", ErrInvalidInput)
	}
	for label, value := range in.Fields {
		if strings.TrimSpace(label) == "" || len(label) > 100 {
			return fmt.Errorf("%w: etiqueta de campo inválida", ErrInvalidInput)
		}
		switch v := value.(type) {
		case nil, bool:
		case string:
			if len(v) > 2000 {
				return fmt.Errorf("%w: valor de texto excede 2000 caracteres", ErrInvalidInput)
			}
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("%w: valor numérico no finito", ErrInvalidInput)
			}
		case int, int64:
		default:
			return fmt.Errorf("%w: tipo de valor no permitido para %q", ErrInvalidInput, label)
		}
	}

	seen := make(map[string]struct{}, len(in.Attachments))
	for _, att := range in.Attachments {
		if att.Kind != "document" && att.Kind != "artifact" {
			return fmt.Errorf("%w: tipo de adjunto inválido %q", ErrInvalidInput, att.Kind)
		}
		normID, err := ValidateUUID(att.ID)
		if err != nil {
			return err
		}
		key := att.Kind + ":" + normID
		if _, dup := seen[key]; dup {
			return fmt.Errorf("%w: adjunto duplicado %s", ErrInvalidInput, key)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// ExternalActionPolicyContext mirrors src/lib/orchestrator/authorization.ts.
type ExternalActionPolicyContext struct {
	CaseID          string
	CaseOwnerID     string
	ActionCaseID    string
	ActionID        string
	ActionRevision  int
	ActionStatus    string
	ActionToolID    string
	ActionEffect    ActionEffect
	RequiresApprove bool
	AgentAllowed    bool
	ToolID          string
	ToolEffect      ActionEffect
	Approval        *ApprovalSnapshot
	Now             time.Time
}

// ApprovalSnapshot holds the approval record needed to evaluate start authorization.
type ApprovalSnapshot struct {
	CaseID              string
	ActionID            string
	ActionRevision      int
	RequestedFromUserID string
	DecidedByUserID     string
	Status              string
	RequestedAt         time.Time
	DecidedAt           time.Time
	ExpiresAt           time.Time
}

// CanStartExternalAction enforces defense-in-depth authorization before claiming any external action.
func CanStartExternalAction(ctx ExternalActionPolicyContext) bool {
	if ctx.ActionStatus != "pending" && ctx.ActionStatus != "awaiting_approval" {
		return false
	}
	if ctx.ActionCaseID != ctx.CaseID || ctx.ActionToolID != ctx.ToolID || !ctx.AgentAllowed {
		return false
	}
	if ctx.ActionEffect != ctx.ToolEffect {
		return false
	}
	if !ctx.RequiresApprove && ctx.ToolEffect != EffectIrreversible && ctx.ActionStatus != "awaiting_approval" {
		return true
	}
	a := ctx.Approval
	if a == nil || a.Status != "approved" {
		return false
	}
	if a.CaseID != ctx.ActionCaseID || a.ActionID != ctx.ActionID || a.ActionRevision != ctx.ActionRevision {
		return false
	}
	if a.RequestedFromUserID != ctx.CaseOwnerID || a.DecidedByUserID != ctx.CaseOwnerID {
		return false
	}
	return !a.RequestedAt.After(a.DecidedAt) && !a.DecidedAt.After(ctx.Now) && ctx.Now.Before(a.ExpiresAt)
}
