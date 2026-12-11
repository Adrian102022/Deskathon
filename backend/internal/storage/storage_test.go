package storage

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGenerateAndExtractPDFRoundTripSpanish(t *testing.T) {
	pdf := GenerateSimplePDF(
		"Plan de solicitud de beca de posgrado",
		"1. Revisar CURP y constancia de estudios.\n2. Confirmar programa académico e institución.\nNota: información verificada en español (áéíóúñ).",
	)
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) {
		t.Fatal("expected valid %PDF-1.4 header")
	}

	extracted := ExtractDocumentText("application/pdf", pdf)
	if !extracted.Extractable {
		t.Fatalf("expected extractable PDF text, got notice: %s", extracted.Notice)
	}
	for _, want := range []string{"beca de posgrado", "CURP", "constancia de estudios", "español"} {
		if !strings.Contains(extracted.Text, want) {
			t.Fatalf("expected extracted text to contain %q, got:\n%s", want, extracted.Text)
		}
	}
}

func TestExtractFlateDecodedPDFAndScannedFallback(t *testing.T) {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, _ = zw.Write([]byte("BT /F1 12 Tf (Constancia de estudios vigente - Promedio 9.4) Tj ET"))
	_ = zw.Close()

	pdf := fmt.Sprintf("%%PDF-1.4\n1 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream\nendobj\n%%%%EOF\n",
		compressed.Len(), compressed.String())

	res := ExtractDocumentText("application/pdf", []byte(pdf))
	if !res.Extractable || !strings.Contains(res.Text, "Promedio 9.4") {
		t.Fatalf("expected compressed PDF text extraction, got %+v", res)
	}

	scanned := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	resScanned := ExtractDocumentText("application/pdf", scanned)
	if resScanned.Extractable || resScanned.Notice == "" {
		t.Fatalf("expected honest non-extractable notice for scanned PDF, got %+v", resScanned)
	}
}

func TestSupabaseObjectStoreUploadDownloadRemoveAndValidation(t *testing.T) {
	stored := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer srv-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/storage/v1/object/expedia-files/")
		switch r.Method {
		case http.MethodPost:
			b, _ := io.ReadAll(r.Body)
			stored[key] = b
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			b, ok := stored[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(b)
		case http.MethodDelete:
			delete(stored, key)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	st, err := NewSupabaseObjectStore(srv.URL, "srv-key", srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if err := st.Upload(ctx, "case-1/artifacts/art-1", "application/pdf", []byte("%PDF-1.4\n")); err != nil {
		t.Fatalf("Upload failed: %v", err)
	}
	got, err := st.Download(ctx, "case-1/artifacts/art-1")
	if err != nil || !bytes.Equal(got, []byte("%PDF-1.4\n")) {
		t.Fatalf("Download mismatch: got=%q err=%v", got, err)
	}
	if err := st.Remove(ctx, "case-1/artifacts/art-1"); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if _, err := st.Download(ctx, "case-1/artifacts/art-1"); err != ErrObjectNotFound {
		t.Fatalf("expected ErrObjectNotFound after remove, got %v", err)
	}
	if _, err := st.Download(ctx, "../etc/passwd"); err == nil {
		t.Fatal("expected path traversal rejection")
	}
}
