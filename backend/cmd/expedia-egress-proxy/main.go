package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/web"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "Comprueba /healthz local y sale con código 0 o 1")
	flag.Parse()

	addr := strings.TrimSpace(os.Getenv("EGRESS_PROXY_ADDR"))
	if addr == "" {
		addr = ":3128"
	}

	if *healthcheck {
		if err := runHealthcheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}

	if err := run(addr); err != nil {
		slog.Error("egress_proxy_failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run(addr string) error {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLevel(os.Getenv("LOG_LEVEL")),
	}))
	slog.SetDefault(logger)

	rawDomains := strings.TrimSpace(os.Getenv("WEB_ALLOWED_DOMAINS"))
	if rawDomains == "" {
		rawDomains = "gob.mx"
	}
	parts := strings.Split(rawDomains, ",")
	domains := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			domains = append(domains, t)
		}
	}

	policy, err := web.NewDomainPolicy(web.PolicyConfig{
		AllowedDomains: domains,
	})
	if err != nil {
		return err
	}

	proxy, err := web.NewEgressProxy(web.EgressProxyConfig{
		Policy:      policy,
		DialTimeout: 10 * time.Second,
		IdleTimeout: 60 * time.Second,
		Logger:      logger,
	})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           proxy,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("egress_proxy_listening",
			slog.String("addr", addr),
			slog.Any("allowed_domains", policy.AllowedDomains()),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		logger.Info("egress_proxy_shutdown_signal")
	case err := <-errCh:
		if err != nil {
			return err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func runHealthcheck(addr string) error {
	target := addr
	if strings.HasPrefix(target, ":") {
		target = "127.0.0.1" + target
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + target + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz status %d", resp.StatusCode)
	}
	return nil
}

func parseLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
