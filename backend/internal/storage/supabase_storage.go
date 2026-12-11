package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// MaxObjectBytes matches public.case_documents and public.artifacts 15 MB limit.
const MaxObjectBytes = 15_000_000

// ErrObjectNotFound indicates the private storage object does not exist.
var ErrObjectNotFound = errors.New("storage: objeto no encontrado")

// SupabaseObjectStore accesses the private Supabase Storage bucket using the server service role key.
type SupabaseObjectStore struct {
	baseURL        string
	serviceRoleKey string
	bucket         string
	client         *http.Client
}

// NewSupabaseObjectStore constructs an ObjectStore backed by Supabase Storage REST API.
func NewSupabaseObjectStore(supabaseURL, serviceRoleKey string, httpClient *http.Client) (*SupabaseObjectStore, error) {
	base := strings.TrimRight(strings.TrimSpace(supabaseURL), "/")
	if base == "" {
		return nil, errors.New("storage: SUPABASE_URL es obligatoria")
	}
	key := strings.TrimSpace(serviceRoleKey)
	if key == "" {
		return nil, errors.New("storage: SUPABASE_SERVICE_ROLE_KEY es obligatoria")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	return &SupabaseObjectStore{
		baseURL:        base,
		serviceRoleKey: key,
		bucket:         BucketName,
		client:         httpClient,
	}, nil
}

func validateObjectKey(objectKey string) (string, error) {
	trimmed := strings.TrimSpace(objectKey)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, "..") || strings.Contains(trimmed, "\\") {
		return "", errors.New("storage: clave de objeto inválida")
	}
	return trimmed, nil
}

func (s *SupabaseObjectStore) objectURL(objectKey string) (string, error) {
	clean, err := validateObjectKey(objectKey)
	if err != nil {
		return "", err
	}
	parts := strings.Split(clean, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("storage: segmento de clave inválido")
		}
		parts[i] = url.PathEscape(part)
	}
	return fmt.Sprintf("%s/storage/v1/object/%s/%s", s.baseURL, url.PathEscape(s.bucket), strings.Join(parts, "/")), nil
}

// Download fetches a private file from expedia-files with a strict 15 MB cap.
func (s *SupabaseObjectStore) Download(ctx context.Context, objectKey string) ([]byte, error) {
	endpoint, err := s.objectURL(objectKey)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.serviceRoleKey)
	req.Header.Set("apikey", s.serviceRoleKey)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("storage: error descargando objeto: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest {
		return nil, ErrObjectNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("storage: descarga rechazada con HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxObjectBytes+1))
	if err != nil {
		return nil, fmt.Errorf("storage: error leyendo cuerpo: %w", err)
	}
	if len(data) > MaxObjectBytes {
		return nil, errors.New("storage: el archivo supera el tamaño máximo permitido")
	}
	return data, nil
}

// Upload stores a new private artifact in expedia-files without overwriting existing objects.
func (s *SupabaseObjectStore) Upload(ctx context.Context, objectKey, mediaType string, data []byte) error {
	if len(data) == 0 || len(data) > MaxObjectBytes {
		return errors.New("storage: tamaño de archivo fuera de rango")
	}
	endpoint, err := s.objectURL(objectKey)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.serviceRoleKey)
	req.Header.Set("apikey", s.serviceRoleKey)
	req.Header.Set("Content-Type", mediaType)
	req.Header.Set("x-upsert", "false")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("storage: error subiendo objeto: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("storage: carga rechazada con HTTP %d", resp.StatusCode)
	}
	return nil
}

// Remove deletes an object (used to clean up failed reservations).
func (s *SupabaseObjectStore) Remove(ctx context.Context, objectKey string) error {
	endpoint, err := s.objectURL(objectKey)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.serviceRoleKey)
	req.Header.Set("apikey", s.serviceRoleKey)

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("storage: error eliminando objeto: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("storage: eliminación rechazada con HTTP %d", resp.StatusCode)
	}
	return nil
}

// MemoryObjectStore is a thread-safe in-memory ObjectStore for deterministic unit/integration tests.
type MemoryObjectStore struct {
	mu      sync.RWMutex
	objects map[string][]byte
}

// NewMemoryObjectStore creates an empty in-memory ObjectStore.
func NewMemoryObjectStore() *MemoryObjectStore {
	return &MemoryObjectStore{
		objects: make(map[string][]byte),
	}
}

// Download returns a defensive copy of the stored bytes.
func (m *MemoryObjectStore) Download(_ context.Context, objectKey string) ([]byte, error) {
	clean, err := validateObjectKey(objectKey)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	raw, ok := m.objects[clean]
	if !ok {
		return nil, ErrObjectNotFound
	}
	out := make([]byte, len(raw))
	copy(out, raw)
	return out, nil
}

// Upload saves bytes under objectKey.
func (m *MemoryObjectStore) Upload(_ context.Context, objectKey, _ string, data []byte) error {
	clean, err := validateObjectKey(objectKey)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > MaxObjectBytes {
		return errors.New("storage: tamaño de archivo fuera de rango")
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	m.mu.Lock()
	m.objects[clean] = cp
	m.mu.Unlock()
	return nil
}

// Remove deletes objectKey from memory.
func (m *MemoryObjectStore) Remove(_ context.Context, objectKey string) error {
	clean, err := validateObjectKey(objectKey)
	if err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.objects, clean)
	m.mu.Unlock()
	return nil
}
