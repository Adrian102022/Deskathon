package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
)

// PoolConfig controls concurrency, lease timing, and recovery sweeps.
type PoolConfig struct {
	WorkerPrefix      string
	Concurrency       int
	PollInterval      time.Duration
	LeaseDuration     time.Duration
	HeartbeatInterval time.Duration
	SweepInterval     time.Duration
	MaxAttempts       int
	OnCaseChange      func(caseID string)
}

type activeRunHandle struct {
	cancel  context.CancelFunc
	onPause func()
}

// WorkerPool runs concurrent claim/execute workers plus an abandoned-run recovery sweeper.
type WorkerPool struct {
	tasks        store.TaskStore
	orchestrator *Orchestrator
	cfg          PoolConfig
	logger       *slog.Logger

	wakeCh chan struct{}

	mu           sync.Mutex
	activeByCase map[string]map[string]activeRunHandle
}

// NewWorkerPool constructs a durable background WorkerPool.
func NewWorkerPool(tasks store.TaskStore, orchestrator *Orchestrator, cfg PoolConfig, logger *slog.Logger) *WorkerPool {
	if cfg.Concurrency < 1 {
		cfg.Concurrency = 1
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = 45 * time.Second
	}
	if cfg.HeartbeatInterval <= 0 || cfg.HeartbeatInterval >= cfg.LeaseDuration {
		cfg.HeartbeatInterval = cfg.LeaseDuration / 3
		if cfg.HeartbeatInterval <= 0 {
			cfg.HeartbeatInterval = 5 * time.Millisecond
		}
	}
	if cfg.SweepInterval <= 0 {
		cfg.SweepInterval = 20 * time.Second
	}
	if cfg.MaxAttempts < 1 {
		cfg.MaxAttempts = 3
	}
	if cfg.WorkerPrefix == "" {
		cfg.WorkerPrefix = "worker"
	}
	if logger == nil {
		logger = slog.Default()
	}

	return &WorkerPool{
		tasks:        tasks,
		orchestrator: orchestrator,
		cfg:          cfg,
		logger:       logger,
		wakeCh:       make(chan struct{}, 1),
		activeByCase: make(map[string]map[string]activeRunHandle),
	}
}

// Wake nudges idle workers immediately when a case starts or resumes.
func (p *WorkerPool) Wake() {
	select {
	case p.wakeCh <- struct{}{}:
	default:
	}
}

// CancelCase cooperatively cancels any in-flight run on this instance for caseID (used by /pause).
func (p *WorkerPool) CancelCase(caseID string) {
	p.mu.Lock()
	handles := make([]activeRunHandle, 0, len(p.activeByCase[caseID]))
	for _, h := range p.activeByCase[caseID] {
		handles = append(handles, h)
	}
	p.mu.Unlock()

	for _, h := range handles {
		if h.onPause != nil {
			h.onPause()
		}
		h.cancel()
	}
}

// Start runs all worker goroutines and the recovery sweeper until ctx is cancelled,
// waiting for in-flight runs to finish clean teardown before returning.
func (p *WorkerPool) Start(ctx context.Context) error {
	var wg sync.WaitGroup

	// Sweeper goroutine for abandoned leases after crashes.
	wg.Add(1)
	go func() {
		defer wg.Done()
		p.sweepLoop(ctx)
	}()

	// Worker goroutines.
	for i := 0; i < p.cfg.Concurrency; i++ {
		workerID := fmt.Sprintf("%s-%d", p.cfg.WorkerPrefix, i+1)
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			p.workerLoop(ctx, id)
		}(workerID)
	}

	wg.Wait()
	return nil
}

// RunOnce claims and executes at most one pending task synchronously (useful for deterministic tests).
func (p *WorkerPool) RunOnce(ctx context.Context, workerID string) (bool, error) {
	claim, err := p.tasks.ClaimNextTask(ctx, workerID, p.cfg.LeaseDuration, p.cfg.MaxAttempts)
	if err != nil {
		return false, err
	}
	if claim == nil {
		return false, nil
	}
	p.notify(claim.CaseID)
	p.executeClaimed(ctx, *claim)
	return true, nil
}

func (p *WorkerPool) workerLoop(ctx context.Context, workerID string) {
	ticker := time.NewTicker(p.cfg.PollInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}

		claimed, err := p.RunOnce(ctx, workerID)
		if err != nil && !errors.Is(err, context.Canceled) {
			p.logger.Error("worker_claim_error",
				slog.String("worker_id", workerID),
				slog.String("error", err.Error()),
			)
		}
		if claimed {
			// Immediately try next pending task without sleeping.
			continue
		}

		select {
		case <-ctx.Done():
			return
		case <-p.wakeCh:
		case <-ticker.C:
		}
	}
}

func (p *WorkerPool) sweepLoop(ctx context.Context) {
	// Run an initial recovery pass shortly after startup to recover runs left behind by a prior crash.
	p.runSweep(ctx)

	ticker := time.NewTicker(p.cfg.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.runSweep(ctx)
		}
	}
}

func (p *WorkerPool) runSweep(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	sweepCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	recovered, err := p.tasks.RecoverAbandonedRuns(sweepCtx, p.cfg.LeaseDuration, p.cfg.MaxAttempts)
	if err != nil && !errors.Is(err, context.Canceled) {
		p.logger.Error("sweeper_error", slog.String("error", err.Error()))
		return
	}
	if recovered > 0 {
		p.logger.Info("sweeper_recovered_runs", slog.Int("count", recovered))
		p.Wake()
	}
}

func (p *WorkerPool) executeClaimed(parentCtx context.Context, claim domain.ClaimedTask) {
	runCtx, cancelRun := context.WithCancel(parentCtx)
	defer cancelRun()

	var pausedByControl atomic.Bool
	var leaseLost atomic.Bool

	p.registerActive(claim.CaseID, claim.RunID, activeRunHandle{
		cancel:  cancelRun,
		onPause: func() { pausedByControl.Store(true) },
	})
	defer p.unregisterActive(claim.CaseID, claim.RunID)

	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		ticker := time.NewTicker(p.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				hbCtx, hbCancel := context.WithTimeout(context.Background(), 3*time.Second)
				outcome, err := p.tasks.HeartbeatRun(hbCtx, claim.RunID, claim.WorkerID, p.cfg.LeaseDuration)
				hbCancel()
				if err != nil {
					p.logger.Warn("heartbeat_error", slog.String("run_id", claim.RunID), slog.String("error", err.Error()))
					continue
				}
				switch outcome {
				case store.HeartbeatActive:
				case store.HeartbeatPaused:
					pausedByControl.Store(true)
					cancelRun()
					return
				case store.HeartbeatLeaseLost:
					leaseLost.Store(true)
					cancelRun()
					return
				}
			}
		}
	}()

	err := p.orchestrator.ExecuteTask(runCtx, claim)
	cancelRun()
	<-hbDone

	if err == nil {
		p.notify(claim.CaseID)
		p.Wake()
		return
	}

	// Ownership lost (recovered or reassigned to another worker): stop locally and NEVER mutate task/case state.
	if leaseLost.Load() || errors.Is(err, domain.ErrConflict) {
		p.logger.Warn("run_ownership_lost",
			slog.String("case_id", claim.CaseID),
			slog.String("task_id", claim.TaskID),
			slog.String("run_id", claim.RunID),
			slog.String("worker_id", claim.WorkerID),
		)
		return
	}

	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cleanupCancel()

	// Legitimate pause or graceful server shutdown.
	if pausedByControl.Load() || errors.Is(err, context.Canceled) {
		markBlocked := pausedByControl.Load()
		if cancelErr := p.tasks.CancelRun(cleanupCtx, claim, markBlocked); cancelErr != nil {
			if errors.Is(cancelErr, domain.ErrConflict) {
				// Run was already cancelled by PauseCase or recovered concurrently; fencing prevented mutation.
				return
			}
			p.logger.Warn("cancel_run_error", slog.String("run_id", claim.RunID), slog.String("error", cancelErr.Error()))
		}
		p.notify(claim.CaseID)
		return
	}

	// Execution failure: record error, requeue if attempts remain or fail case safely (never false completion).
	summary := fmt.Sprintf("No se pudo completar la etapa «%s». %s", claim.Objective, "Se registró la incidencia para seguimiento.")
	requeued, failErr := p.tasks.FailRun(cleanupCtx, claim, summary)
	if failErr != nil {
		if errors.Is(failErr, domain.ErrConflict) {
			p.logger.Warn("stale_worker_fail_fenced",
				slog.String("case_id", claim.CaseID),
				slog.String("task_id", claim.TaskID),
				slog.String("run_id", claim.RunID),
			)
			return
		}
		p.logger.Error("fail_run_error", slog.String("run_id", claim.RunID), slog.String("error", failErr.Error()))
		return
	}
	p.logger.Warn("task_run_failed",
		slog.String("case_id", claim.CaseID),
		slog.String("task_id", claim.TaskID),
		slog.String("run_id", claim.RunID),
		slog.Int("attempt", claim.Attempt),
		slog.Bool("requeued", requeued),
	)
	p.notify(claim.CaseID)
	if requeued {
		p.Wake()
	}
}

func (p *WorkerPool) registerActive(caseID, runID string, handle activeRunHandle) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.activeByCase[caseID] == nil {
		p.activeByCase[caseID] = make(map[string]activeRunHandle)
	}
	p.activeByCase[caseID][runID] = handle
}

func (p *WorkerPool) unregisterActive(caseID, runID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if runs := p.activeByCase[caseID]; runs != nil {
		delete(runs, runID)
		if len(runs) == 0 {
			delete(p.activeByCase, caseID)
		}
	}
}

func (p *WorkerPool) notify(caseID string) {
	if p.cfg.OnCaseChange != nil {
		p.cfg.OnCaseChange(caseID)
	}
}
