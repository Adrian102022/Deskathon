package engine

import "context"

// Runner defines the lifecycle of the autonomous background worker pool.
type Runner interface {
	Start(ctx context.Context) error
	Wake()
	CancelCase(caseID string)
}

// NoopRunner is a safe placeholder used when ENGINE_MODE=api runs without local workers.
type NoopRunner struct{}

// Start blocks until ctx is cancelled.
func (NoopRunner) Start(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Wake is a no-op when no local workers are running.
func (NoopRunner) Wake() {}

// CancelCase is a no-op when no local workers are running.
func (NoopRunner) CancelCase(string) {}
