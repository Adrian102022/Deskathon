package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/Adrian102022/Deskathon/backend/internal/auth"
	"github.com/Adrian102022/Deskathon/backend/internal/browser"
	"github.com/Adrian102022/Deskathon/backend/internal/config"
	"github.com/Adrian102022/Deskathon/backend/internal/engine"
	"github.com/Adrian102022/Deskathon/backend/internal/httpapi"
	"github.com/Adrian102022/Deskathon/backend/internal/llm"
	"github.com/Adrian102022/Deskathon/backend/internal/storage"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
	"github.com/Adrian102022/Deskathon/backend/internal/tools"
	"github.com/Adrian102022/Deskathon/backend/internal/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("expedia_engine_failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("starting_expedia_engine", slog.Any("config", cfg))

	pg, err := store.NewPostgres(ctx, cfg)
	if err != nil {
		return err
	}
	defer pg.Close()

	taskStore := store.NewPostgresTaskStore(pg)
	hasLeases, err := taskStore.DetectTaskLeases(ctx)
	if err != nil {
		return err
	}
	caseStore := store.NewPostgresCaseStore(pg).WithTaskLeaseDetector(taskStore.HasTaskLeases)
	hasStreamSeq, err := caseStore.DetectEventStreamSeq(ctx)
	if err != nil {
		return err
	}
	logger.Info("database_schema_detected",
		slog.Bool("has_task_leases", hasLeases),
		slog.Bool("has_event_stream_seq", hasStreamSeq),
	)
	if !hasStreamSeq {
		logger.Warn("sse_stream_seq_missing", slog.String("detail", "Aplica la migración 20261211004500_secuencia_eventos_sse.sql para orden estricto por confirmación en SSE."))
	}

	broker := httpapi.NewEventBroker()

	var provider llm.Provider
	var orchestrator *engine.Orchestrator
	var browserSessions *browser.RunSessionManager
	defer func() {
		if browserSessions != nil {
			_ = browserSessions.CloseAll(context.Background())
		}
	}()

	switch cfg.LLMProvider {
	case config.LLMProviderOpenRouter:
		orProvider, err := llm.NewOpenRouterProvider(llm.OpenRouterConfig{
			APIKey:          cfg.OpenRouterAPIKey,
			Model:           cfg.OpenRouterModel,
			BaseURL:         cfg.OpenRouterBaseURL,
			MaxOutputTokens: cfg.OpenRouterMaxOutputToken,
			CallTimeout:     cfg.AgentTimeout,
			MaxRetries:      cfg.OpenRouterMaxRetries,
			ReasoningEffort: cfg.OpenRouterReasoning,
			HTTPReferer:     cfg.OpenRouterHTTPReferer,
			AppTitle:        cfg.OpenRouterAppTitle,
			Logger:          logger,
		})
		if err != nil {
			return err
		}
		provider = orProvider

		var objStore storage.ObjectStore
		if cfg.SupabaseServiceRoleKey != "" {
			st, err := storage.NewSupabaseObjectStore(cfg.SupabaseURL, cfg.SupabaseServiceRoleKey, nil)
			if err != nil {
				return err
			}
			objStore = st
		} else {
			logger.Warn("storage_object_store_disabled", slog.String("detail", "SUPABASE_SERVICE_ROLE_KEY no está configurada; read_document y create_artifact no podrán acceder al bucket privado expedia-files."))
		}

		toolReg := tools.NewRegistry()
		if err := tools.RegisterBuiltinTools(toolReg, taskStore, objStore); err != nil {
			return err
		}

		webPolicy, err := web.NewDomainPolicy(web.PolicyConfig{
			AllowedDomains: cfg.WebAllowedDomains,
		})
		if err != nil {
			return err
		}
		var searchProv web.SearchProvider = web.NewStubSearchProvider(webPolicy, nil)
		if cfg.SearchProvider == config.SearchProviderTavily {
			tp, err := web.NewTavilyProvider(web.TavilyConfig{
				APIKey:  cfg.TavilyAPIKey,
				BaseURL: cfg.TavilyBaseURL,
				Timeout: cfg.SearchTimeout,
				Policy:  webPolicy,
			})
			if err != nil {
				return err
			}
			searchProv = tp
		}
		if cfg.SearchProvider != config.SearchProviderDisabled {
			if err := tools.RegisterSearchTool(toolReg, searchProv, webPolicy); err != nil {
				return err
			}
		}

		if cfg.BrowserWorkerURL != "" {
			bwClient, err := browser.NewClient(browser.ClientConfig{
				BaseURL:       cfg.BrowserWorkerURL,
				InternalToken: cfg.BrowserInternalToken,
				Timeout:       cfg.BrowserTimeout,
			})
			if err != nil {
				return err
			}
			bwSessions, err := browser.NewRunSessionManager(bwClient, webPolicy, cfg.BrowserSessionTTL, cfg.BrowserTimeout)
			if err != nil {
				return err
			}
			if err := tools.RegisterBrowserTools(toolReg, bwSessions, webPolicy, taskStore, objStore); err != nil {
				return err
			}
			browserSessions = bwSessions
			logger.Info("browser_worker_integration_enabled", slog.Any("browser_client", bwClient))
		}

		orchestrator = engine.NewOrchestrator(taskStore, provider).WithAutonomousAgent(
			engine.AgentConfig{
				Enabled:         true,
				Model:           cfg.OpenRouterModel,
				MaxSteps:        cfg.AgentMaxSteps,
				MaxModelCalls:   cfg.AgentMaxModelCalls,
				MaxOutputTokens: cfg.OpenRouterMaxOutputToken,
				MaxInputChars:   cfg.AgentMaxInputChars,
				CallTimeout:     cfg.AgentTimeout,
			},
			toolReg,
			taskStore,
			broker.Publish,
			logger,
		)
		if browserSessions != nil {
			orchestrator = orchestrator.WithBrowserSessionCloser(browserSessions)
		}
	default:
		provider = llm.NewStubProvider(llm.WithStageDelay(cfg.StubStageDelay))
		orchestrator = engine.NewOrchestrator(taskStore, provider)
	}

	var runner engine.Runner = engine.NoopRunner{}
	if cfg.Mode == config.ModeWorker || cfg.Mode == config.ModeAll {
		runner = engine.NewWorkerPool(taskStore, orchestrator, engine.PoolConfig{
			WorkerPrefix:      "expedia-worker",
			Concurrency:       cfg.WorkerConcurrency,
			PollInterval:      cfg.WorkerPollInterval,
			LeaseDuration:     cfg.WorkerLeaseDuration,
			HeartbeatInterval: cfg.WorkerHeartbeatInterval,
			SweepInterval:     cfg.WorkerSweepInterval,
			MaxAttempts:       cfg.WorkerMaxAttempts,
			OnCaseChange:      broker.Publish,
		}, logger)
	}

	jwks := auth.NewJWKSProvider(cfg.SupabaseJWKSURL, cfg.JWKSRefreshInterval, nil)
	verifier := auth.NewVerifier(auth.VerifierConfig{
		SupabaseURL:         cfg.SupabaseURL,
		PublishableKey:      cfg.SupabasePublishableKey,
		Issuer:              cfg.SupabaseJWTIssuer,
		JWKS:                jwks,
		LegacyJWTSecret:     cfg.SupabaseJWTSecret,
		VerifyActiveSession: cfg.VerifyActiveSession,
	})

	handler := httpapi.NewHandler(httpapi.Dependencies{
		Config:    cfg,
		Logger:    logger,
		Verifier:  verifier,
		Cases:     caseStore,
		Runner:    runner,
		Broker:    broker,
		DBReady:   httpapi.ReadinessFunc(pg.Ping),
		AuthReady: verifier,
	})
	srv := httpapi.NewServerWithContext(ctx, cfg, handler)

	var workerWG sync.WaitGroup
	if cfg.Mode == config.ModeWorker || cfg.Mode == config.ModeAll {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			logger.Info("worker_pool_started", slog.Int("concurrency", cfg.WorkerConcurrency))
			if err := runner.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
				logger.Error("worker_runner_stopped", slog.String("error", err.Error()))
			}
			logger.Info("worker_pool_stopped")
		}()
	}

	errCh := make(chan error, 1)
	if cfg.Mode == config.ModeAPI || cfg.Mode == config.ModeAll {
		go func() {
			logger.Info("http_server_listening", slog.String("addr", srv.Addr))
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
			close(errCh)
		}()
	}

	select {
	case <-ctx.Done():
		logger.Info("shutdown_signal_received")
	case err := <-errCh:
		if err != nil {
			stop()
			workerWG.Wait()
			return err
		}
	}

	if cfg.Mode == config.ModeAPI || cfg.Mode == config.ModeAll {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("http_shutdown_error", slog.String("error", err.Error()))
			workerWG.Wait()
			return err
		}
		logger.Info("http_server_stopped")
	}

	workerWG.Wait()
	return nil
}
