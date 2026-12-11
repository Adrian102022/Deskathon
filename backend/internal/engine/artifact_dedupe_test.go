package engine_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/storage"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
)

// countingObjectStore wraps MemoryObjectStore to count exact Upload/Remove calls,
// inject realistic upload latency, and inspect live object counts for orphan detection.
type countingObjectStore struct {
	mu          sync.Mutex
	objects     map[string][]byte
	uploadDelay time.Duration
	uploads     atomic.Int32
	removes     atomic.Int32
}

func newCountingObjectStore(delay time.Duration) *countingObjectStore {
	return &countingObjectStore{
		objects:     make(map[string][]byte),
		uploadDelay: delay,
	}
}

func (c *countingObjectStore) Upload(ctx context.Context, objectKey, _ string, data []byte) error {
	c.uploads.Add(1)
	if c.uploadDelay > 0 {
		timer := time.NewTimer(c.uploadDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	c.mu.Lock()
	c.objects[objectKey] = cp
	c.mu.Unlock()
	return nil
}

func (c *countingObjectStore) Remove(_ context.Context, objectKey string) error {
	c.removes.Add(1)
	c.mu.Lock()
	delete(c.objects, objectKey)
	c.mu.Unlock()
	return nil
}

func (c *countingObjectStore) ObjectCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.objects)
}

func (c *countingObjectStore) HasKey(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.objects[key]
	return ok
}

func runConcurrentArtifactDedupeTest(t *testing.T, workers int) {
	t.Helper()
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Expediente prueba deduplicación atómica")

	caseStore := store.NewPostgresCaseStore(pg)
	taskStore := store.NewPostgresTaskStore(pg)
	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatalf("StartCase falló: %v", err)
	}

	pdfBytes := storage.RenderWorkplanPDF(storage.WorkplanTemplate{
		Title:        "Plan concurrente atómico",
		Institution:  "Universidad Nacional Autónoma de México",
		Program:      "Maestría en Física",
		Summary:      "Contenido idéntico sometido a escrituras simultáneas.",
		Requirements: []string{"CURP", "Constancia de estudios"},
		NextSteps:    []string{"Validar convocatoria"},
	})
	objStore := newCountingObjectStore(40 * time.Millisecond)

	startGate := make(chan struct{})
	recs := make([]domain.ArtifactRecord, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			recs[idx], errs[idx] = taskStore.CreateCaseArtifact(ctx, store.ArtifactCreateSpec{
				Kind:        "report",
				FileName:    "plan-atomico.pdf",
				MediaType:   "application/pdf",
				Title:       "Plan concurrente atómico",
				Data:        pdfBytes,
				CaseID:      f.caseID,
				OwnerID:     f.userID,
				ObjectStore: objStore,
			})
		}(i)
	}
	close(startGate)
	wg.Wait()

	var firstID string
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d devolvió error inesperado: %v", i, errs[i])
		}
		if recs[i].StorageState != "ready" {
			t.Fatalf("worker %d recibió storage_state=%q, esperado ready", i, recs[i].StorageState)
		}
		if firstID == "" {
			firstID = recs[i].ID
		} else if recs[i].ID != firstID {
			t.Fatalf("worker %d recibió artifact_id distinto (%s != %s)", i, recs[i].ID, firstID)
		}
	}

	var dbCount int
	if err := pg.Pool().QueryRow(ctx, `SELECT count(*)::int FROM public.artifacts WHERE case_id = $1`, f.caseID).Scan(&dbCount); err != nil {
		t.Fatal(err)
	}
	if dbCount != 1 {
		t.Fatalf("esperado exactamente 1 registro en public.artifacts para %d workers, obtenidos %d", workers, dbCount)
	}
	if uploads := objStore.uploads.Load(); uploads != 1 {
		t.Fatalf("esperada exactamente 1 carga a Storage para %d workers, obtenidas %d", workers, uploads)
	}
	if objCount := objStore.ObjectCount(); objCount != 1 {
		t.Fatalf("esperado exactamente 1 archivo en Storage, obtenidos %d", objCount)
	}
}

// 1. Dos ejecuciones simultáneas con el mismo contenido.
func TestAtomicArtifactDedupe_TwoConcurrentExecutions(t *testing.T) {
	runConcurrentArtifactDedupeTest(t, 2)
}

// 2. Cinco ejecuciones concurrentes con el mismo contenido (sin registros ni archivos duplicados).
func TestAtomicArtifactDedupe_FiveConcurrentExecutions(t *testing.T) {
	runConcurrentArtifactDedupeTest(t, 5)
}

// 3. Recuperación de una carga interrumpida (pending vencida + objeto huérfano en Storage).
func TestAtomicArtifactDedupe_RecoverInterruptedUploadNoOrphan(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	f := createFixture(t, pg, "Expediente recuperación de carga interrumpida")

	caseStore := store.NewPostgresCaseStore(pg)
	taskStore := store.NewPostgresTaskStore(pg)
	if _, err := caseStore.StartCase(ctx, f.caseID, f.userID); err != nil {
		t.Fatalf("StartCase falló: %v", err)
	}

	pdfBytes := storage.RenderWorkplanPDF(storage.WorkplanTemplate{
		Title:   "Plan tras caída",
		Summary: "Simulación de carga interrumpida antes de marcar ready.",
	})
	sum := sha256.Sum256(pdfBytes)
	shaHex := hex.EncodeToString(sum[:])

	// Simulate a crashed worker that reserved a pending artifact and uploaded a partial/orphan Storage object.
	var srcID, staleArtID, staleKey string
	if err := pg.Pool().QueryRow(ctx, `
		INSERT INTO public.sources (case_id, url, title, publisher, purpose, consulted_at)
		VALUES ($1, 'https://expedia.local/test/stale', 'Fuente interrumpida', 'Asistente ExpedIA', 'reference', clock_timestamp())
		RETURNING id::text
	`, f.caseID).Scan(&srcID); err != nil {
		t.Fatal(err)
	}
	if err := pg.Pool().QueryRow(ctx, `
		INSERT INTO public.artifacts (case_id, source_id, kind, file_name, media_type, byte_size, sha256, storage_state, updated_at)
		VALUES ($1, $2, 'report', 'plan-interrumpido.pdf', 'application/pdf', $3, $4, 'pending', clock_timestamp() - interval '5 seconds')
		RETURNING id::text, object_key
	`, f.caseID, srcID, len(pdfBytes), shaHex).Scan(&staleArtID, &staleKey); err != nil {
		t.Fatal(err)
	}

	objStore := newCountingObjectStore(0)
	_ = objStore.Upload(ctx, staleKey, "application/pdf", []byte("%PDF-1.4 partial-orphan"))
	objStore.uploads.Store(0) // Reset counter after seeding the crashed upload.

	rec, err := taskStore.CreateCaseArtifact(ctx, store.ArtifactCreateSpec{
		Kind:            "report",
		FileName:        "plan-interrumpido.pdf",
		MediaType:       "application/pdf",
		Title:           "Plan tras caída",
		Data:            pdfBytes,
		CaseID:          f.caseID,
		OwnerID:         f.userID,
		StalePendingAge: 50 * time.Millisecond,
		ObjectStore:     objStore,
	})
	if err != nil {
		t.Fatalf("recuperación de carga interrumpida falló: %v", err)
	}
	if rec.StorageState != "ready" || rec.ID == staleArtID {
		t.Fatalf("esperado nuevo artefacto ready reemplazando %s, obtenido %+v", staleArtID, rec)
	}
	if objStore.HasKey(staleKey) {
		t.Fatalf("objeto huérfano %s permaneció en Storage tras la recuperación", staleKey)
	}
	if !objStore.HasKey(rec.ObjectKey) || objStore.ObjectCount() != 1 {
		t.Fatalf("esperado exactamente 1 objeto válido (%s) en Storage, total=%d", rec.ObjectKey, objStore.ObjectCount())
	}
	var dbCount int
	_ = pg.Pool().QueryRow(ctx, `SELECT count(*)::int FROM public.artifacts WHERE case_id = $1`, f.caseID).Scan(&dbCount)
	if dbCount != 1 {
		t.Fatalf("esperado 1 registro válido en public.artifacts tras recuperación, obtenidos %d", dbCount)
	}
}

// 4. Aislamiento entre expedientes: dos usuarios con el mismo contenido PDF obtienen artefactos independientes.
func TestAtomicArtifactDedupe_IsolatedAcrossCases(t *testing.T) {
	pg := openTestDB(t)
	ctx := context.Background()
	alice := createFixture(t, pg, "Expediente Alice")
	bob := createFixture(t, pg, "Expediente Bob")

	caseStore := store.NewPostgresCaseStore(pg)
	taskStore := store.NewPostgresTaskStore(pg)
	_, _ = caseStore.StartCase(ctx, alice.caseID, alice.userID)
	_, _ = caseStore.StartCase(ctx, bob.caseID, bob.userID)

	samePDF := storage.RenderWorkplanPDF(storage.WorkplanTemplate{
		Title:   "Guía estándar de requisitos",
		Summary: "Mismo contenido en dos expedientes distintos.",
	})
	objStore := newCountingObjectStore(0)

	recAlice, err := taskStore.CreateCaseArtifact(ctx, store.ArtifactCreateSpec{
		Kind: "report", FileName: "guia.pdf", MediaType: "application/pdf",
		Title: "Guía", Data: samePDF, CaseID: alice.caseID, OwnerID: alice.userID, ObjectStore: objStore,
	})
	if err != nil {
		t.Fatalf("CreateCaseArtifact Alice falló: %v", err)
	}
	recBob, err := taskStore.CreateCaseArtifact(ctx, store.ArtifactCreateSpec{
		Kind: "report", FileName: "guia.pdf", MediaType: "application/pdf",
		Title: "Guía", Data: samePDF, CaseID: bob.caseID, OwnerID: bob.userID, ObjectStore: objStore,
	})
	if err != nil {
		t.Fatalf("CreateCaseArtifact Bob falló: %v", err)
	}
	if recAlice.ID == recBob.ID || recAlice.ObjectKey == recBob.ObjectKey {
		t.Fatalf("fuga de aislamiento entre expedientes: alice=%+v bob=%+v", recAlice, recBob)
	}

	// Bob cannot create or read Alice's artifact via Alice's case_id.
	if _, err := taskStore.CreateCaseArtifact(ctx, store.ArtifactCreateSpec{
		Kind: "report", FileName: "guia.pdf", MediaType: "application/pdf",
		Title: "Guía", Data: samePDF, CaseID: alice.caseID, OwnerID: bob.userID, ObjectStore: objStore,
	}); err != domain.ErrNotFound {
		t.Fatalf("esperado ErrNotFound para acceso cruzado de Bob al expediente de Alice, obtenido %v", err)
	}
}
