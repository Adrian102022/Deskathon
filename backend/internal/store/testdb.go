package store

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// RequireIsolatedTestDatabaseURL enforces that Go integration tests ONLY run against a dedicated
// test database (never the shared local development "postgres" database or production databases).
func RequireIsolatedTestDatabaseURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("EXPEDIA_TEST_DATABASE_URL es obligatoria para pruebas de integración")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Host == "" {
		return errors.New("EXPEDIA_TEST_DATABASE_URL debe ser una URL válida de PostgreSQL")
	}
	dbName := strings.ToLower(strings.Trim(parsed.Path, "/"))
	switch dbName {
	case "", "postgres", "main", "dev", "development", "prod", "production", "staging":
		return fmt.Errorf("seguridad de pruebas: la base %q no está aislada; usa una base exclusiva de pruebas como expedia_test", dbName)
	}
	if !strings.Contains(dbName, "test") {
		return fmt.Errorf("seguridad de pruebas: el nombre de base %q debe contener 'test' (p. ej. expedia_test) para evitar mezclar pruebas con desarrollo", dbName)
	}
	return nil
}
