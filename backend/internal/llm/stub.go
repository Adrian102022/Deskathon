package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// StubOption configures deterministic behavior for local simulation and testing.
type StubOption func(*StubProvider)

// StubProvider simulates autonomous agent stages deterministically without OpenRouter or AI credits.
type StubProvider struct {
	stageDelay   time.Duration
	failByModel  map[string]int
	mu           sync.Mutex
	invocations  map[string]int
	beforeReturn func(ctx context.Context, req CompletionRequest) error
}

// WithStageDelay sets a deterministic simulated work delay (respects context cancellation).
func WithStageDelay(d time.Duration) StubOption {
	return func(s *StubProvider) {
		if d >= 0 {
			s.stageDelay = d
		}
	}
}

// WithRoleFailures injects deterministic errors for the first count calls matching role/model key.
func WithRoleFailures(role string, count int) StubOption {
	return func(s *StubProvider) {
		if count > 0 {
			s.failByModel[role] = count
		}
	}
}

// WithHook installs an optional deterministic test hook invoked during Complete.
func WithHook(fn func(ctx context.Context, req CompletionRequest) error) StubOption {
	return func(s *StubProvider) {
		s.beforeReturn = fn
	}
}

// NewStubProvider constructs a zero-credit deterministic provider for Phase 2.
func NewStubProvider(opts ...StubOption) *StubProvider {
	s := &StubProvider{
		failByModel: make(map[string]int),
		invocations: make(map[string]int),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// ID returns the provider identifier.
func (s *StubProvider) ID() string {
	return "deterministic-stub"
}

// Complete returns a deterministic, plain-Spanish stage summary without calling external APIs.
func (s *StubProvider) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	if s.stageDelay > 0 {
		timer := time.NewTimer(s.stageDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return CompletionResponse{}, ctx.Err()
		case <-timer.C:
		}
	}

	if s.beforeReturn != nil {
		if err := s.beforeReturn(ctx, req); err != nil {
			return CompletionResponse{}, err
		}
	}

	role := strings.TrimSpace(req.Model)
	if role == "" {
		role = "general"
	}

	s.mu.Lock()
	s.invocations[role]++
	callNum := s.invocations[role]
	remainingFailures := s.failByModel[role]
	if remainingFailures > 0 {
		s.failByModel[role] = remainingFailures - 1
		s.mu.Unlock()
		return CompletionResponse{}, errors.New("error simulado en etapa " + role)
	}
	s.mu.Unlock()

	var content string
	switch role {
	case "planner":
		content = "Plan de trabajo preparado: revisión de requisitos, análisis de documentos y verificación final."
	case "researcher":
		content = "Requisitos de referencia identificados en modo simulado."
	case "document_analyst":
		content = "Documentos disponibles y datos del expediente revisados en modo simulado."
	case "auditor":
		content = "Verificación simulada completada sin acciones externas pendientes."
	default:
		content = fmt.Sprintf("Etapa %s completada en modo simulado.", role)
	}

	return CompletionResponse{
		Content:           content,
		FinishReason:      "stop",
		ProviderRequestID: fmt.Sprintf("stub-%s-%d", role, callNum),
	}, nil
}

// Invocations returns how many times Complete was invoked for role (useful for idempotency tests).
func (s *StubProvider) Invocations(role string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invocations[role]
}
