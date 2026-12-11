package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/config"
	"github.com/Adrian102022/Deskathon/backend/internal/domain"
)

func TestRequireIsolatedTestDatabaseURL(t *testing.T) {
	if err := RequireIsolatedTestDatabaseURL("postgres://postgres:postgres@127.0.0.1:55322/expedia_test?sslmode=disable"); err != nil {
		t.Fatalf("esperada URL de pruebas válida, error: %v", err)
	}
	for _, bad := range []string{
		"",
		"postgres://postgres:postgres@127.0.0.1:55322/postgres?sslmode=disable",
		"postgres://postgres:postgres@127.0.0.1:55322/production",
		"postgres://postgres:postgres@127.0.0.1:55322/expedia_dev",
	} {
		if err := RequireIsolatedTestDatabaseURL(bad); err == nil {
			t.Fatalf("se esperaba rechazo de seguridad para %q", bad)
		}
	}
}

func TestPostgresIntegrationExistingSchemaAndOwnershipRead(t *testing.T) {
	dbURL := os.Getenv("EXPEDIA_TEST_DATABASE_URL")
	if dbURL == "" {
		if os.Getenv("DATABASE_URL") != "" {
			t.Fatal("seguridad de pruebas: configura EXPEDIA_TEST_DATABASE_URL apuntando a una base aislada (p. ej. expedia_test); las pruebas no pueden usar DATABASE_URL compartida")
		}
		t.Skip("omitida: configura EXPEDIA_TEST_DATABASE_URL (p. ej. .../expedia_test) para ejecutar pruebas contra PostgreSQL")
	}
	if err := RequireIsolatedTestDatabaseURL(dbURL); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cfg := config.Config{
		DatabaseURL: dbURL,
		DBPoolMode:  config.PoolModeTransaction,
		DBMaxConns:  4,
		DBMinConns:  1,
	}
	pg, err := NewPostgres(ctx, cfg)
	if err != nil {
		t.Fatalf("no se pudo conectar a PostgreSQL: %v", err)
	}
	defer pg.Close()

	if err := pg.Ping(ctx); err != nil {
		t.Fatalf("ping a PostgreSQL falló: %v", err)
	}

	// Verify all 10 existing ExpedIA tables exist without creating or modifying anything.
	expectedTables := []string{
		"cases", "agent_tasks", "agent_runs", "sources", "case_documents",
		"artifacts", "external_actions", "approvals", "activity_events", "information_requests",
	}
	for _, table := range expectedTables {
		var exists bool
		err := pg.Pool().QueryRow(
			ctx,
			`SELECT to_regclass('public.' || $1) IS NOT NULL`,
			table,
		).Scan(&exists)
		if err != nil {
			t.Fatalf("error verificando tabla %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("tabla esperada public.%s no existe en la base de datos", table)
		}
	}

	// Verify public.case_status enum values match Go domain.CaseStatuses exactly.
	rows, err := pg.Pool().Query(ctx, `SELECT unnest(enum_range(NULL::public.case_status))::text`)
	if err != nil {
		t.Fatalf("error leyendo enum public.case_status: %v", err)
	}
	defer rows.Close()

	var dbStatuses []domain.CaseStatus
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("error escaneando enum: %v", err)
		}
		dbStatuses = append(dbStatuses, domain.CaseStatus(s))
	}
	if len(dbStatuses) != len(domain.CaseStatuses) {
		t.Fatalf("el enum public.case_status tiene %d valores, se esperaban %d", len(dbStatuses), len(domain.CaseStatuses))
	}
	for i, s := range domain.CaseStatuses {
		if dbStatuses[i] != s {
			t.Fatalf("enum[%d]: esperado %q, obtenido %q", i, s, dbStatuses[i])
		}
	}

	// Verify ownership query returns ErrNotFound cleanly for unknown UUIDs (zero mutations).
	repo := NewPostgresCaseStore(pg)
	_, err = repo.GetCaseRuntime(
		ctx,
		"99999999-9999-4999-8999-999999999999",
		"88888888-8888-4888-8888-888888888888",
	)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("esperado domain.ErrNotFound para expediente inexistente, obtenido: %v", err)
	}
}
