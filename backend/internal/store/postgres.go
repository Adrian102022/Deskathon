package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Postgres wraps a pgxpool configured for Supabase PostgreSQL / Supavisor.
type Postgres struct {
	pool *pgxpool.Pool
}

// NewPostgres creates and validates a PostgreSQL connection pool.
func NewPostgres(ctx context.Context, cfg config.Config) (*Postgres, error) {
	poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("store: configuración de DATABASE_URL inválida: %w", err)
	}

	poolCfg.MaxConns = cfg.DBMaxConns
	poolCfg.MinConns = cfg.DBMinConns
	poolCfg.MaxConnLifetime = 30 * time.Minute
	poolCfg.MaxConnIdleTime = 5 * time.Minute
	poolCfg.HealthCheckPeriod = 30 * time.Second

	// Supavisor Transaction Mode does not preserve session-level prepared statements.
	if cfg.DBPoolMode == config.PoolModeTransaction {
		poolCfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("store: no se pudo crear el pool de PostgreSQL: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: no se pudo conectar con PostgreSQL: %w", err)
	}

	return &Postgres{pool: pool}, nil
}

// Pool exposes the underlying pgxpool for repositories in subsequent phases.
func (p *Postgres) Pool() *pgxpool.Pool {
	return p.pool
}

// Ping verifies live connectivity to PostgreSQL for readiness checks.
func (p *Postgres) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

// Close releases all pooled connections cleanly on shutdown.
func (p *Postgres) Close() {
	if p != nil && p.pool != nil {
		p.pool.Close()
	}
}
