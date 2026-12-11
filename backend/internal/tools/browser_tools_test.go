package tools_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/Adrian102022/Deskathon/backend/internal/browser"
	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/storage"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
	"github.com/Adrian102022/Deskathon/backend/internal/tools"
	"github.com/Adrian102022/Deskathon/backend/internal/web"
)

type stubBrowserExec struct {
	lastScope   browser.SessionScope
	navResult   browser.NavigateResult
	insResult   browser.InspectResult
	extResult   browser.ExtractResult
	capResult   browser.CaptureResult
	dlResult    browser.DownloadResult
	navCalls    int
	dlCalls     int
	errToReturn error
}

func (s *stubBrowserExec) Navigate(_ context.Context, scope browser.SessionScope, _ string, _ string) (browser.NavigateResult, error) {
	s.lastScope = scope
	s.navCalls++
	if s.errToReturn != nil {
		return browser.NavigateResult{}, s.errToReturn
	}
	return s.navResult, nil
}

func (s *stubBrowserExec) Inspect(_ context.Context, scope browser.SessionScope, _ browser.InspectRequest) (browser.InspectResult, error) {
	s.lastScope = scope
	if s.errToReturn != nil {
		return browser.InspectResult{}, s.errToReturn
	}
	return s.insResult, nil
}

func (s *stubBrowserExec) Extract(_ context.Context, scope browser.SessionScope, _ browser.ExtractRequest) (browser.ExtractResult, error) {
	s.lastScope = scope
	if s.errToReturn != nil {
		return browser.ExtractResult{}, s.errToReturn
	}
	return s.extResult, nil
}

func (s *stubBrowserExec) Capture(_ context.Context, scope browser.SessionScope, _ bool) (browser.CaptureResult, error) {
	s.lastScope = scope
	if s.errToReturn != nil {
		return browser.CaptureResult{}, s.errToReturn
	}
	return s.capResult, nil
}

func (s *stubBrowserExec) Download(_ context.Context, scope browser.SessionScope, _ string) (browser.DownloadResult, error) {
	s.lastScope = scope
	s.dlCalls++
	if s.errToReturn != nil {
		return browser.DownloadResult{}, s.errToReturn
	}
	return s.dlResult, nil
}

type stubArtifactStore struct {
	created []store.ArtifactCreateSpec
}

func (s *stubArtifactStore) GetCaseContextSnapshot(context.Context, string, string) (domain.CaseContextSnapshot, error) {
	return domain.CaseContextSnapshot{}, nil
}
func (s *stubArtifactStore) ListOwnedDocuments(context.Context, string, string) ([]domain.CaseDocumentRecord, error) {
	return nil, nil
}
func (s *stubArtifactStore) GetOwnedDocument(context.Context, string, string, string) (domain.CaseDocumentRecord, error) {
	return domain.CaseDocumentRecord{}, domain.ErrNotFound
}
func (s *stubArtifactStore) CreateInformationRequest(context.Context, domain.ClaimedTask, string, string, string) (string, error) {
	return "", nil
}
func (s *stubArtifactStore) YieldForUserInput(context.Context, domain.ClaimedTask, string) error {
	return nil
}
func (s *stubArtifactStore) CreateCaseArtifact(_ context.Context, spec store.ArtifactCreateSpec) (domain.ArtifactRecord, error) {
	s.created = append(s.created, spec)
	return domain.ArtifactRecord{
		ID:           "99999999-9999-4999-8999-999999999999",
		CaseID:       spec.CaseID,
		TaskID:       &spec.TaskID,
		Kind:         spec.Kind,
		FileName:     spec.FileName,
		MediaType:    spec.MediaType,
		ByteSize:     len(spec.Data),
		StorageState: "ready",
	}, nil
}

func TestBrowserTools_PermissionsStrictSchemasAllowlistAndUntrustedTagging(t *testing.T) {
	policy, err := web.NewDomainPolicy(web.PolicyConfig{AllowedDomains: []string{"gob.mx"}})
	if err != nil {
		t.Fatalf("NewDomainPolicy: %v", err)
	}

	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d}
	pngSum := sha256.Sum256(pngBytes)
	pdfBytes := []byte("%PDF-1.4\n%%EOF\n")
	pdfSum := sha256.Sum256(pdfBytes)

	exec := &stubBrowserExec{
		navResult: browser.NavigateResult{
			FinalURL:        "https://www.gob.mx/pasaporte",
			Status:          200,
			Title:           "Pasaporte Mexicano",
			FetchedAt:       "2026-12-11T00:00:00Z",
			CaptchaDetected: false,
		},
		insResult: browser.InspectResult{
			URL:      "https://www.gob.mx/pasaporte",
			Title:    "Pasaporte Mexicano",
			Headings: []browser.PageHeading{{Level: "h1", Text: "Requisitos"}},
			Links: []browser.PageLink{
				{Text: "Oficial", URL: "https://www.gob.mx/pasaporte/formato.pdf"},
				{Text: "Malicioso", URL: "https://evil.example.com/steal"},
			},
			UntrustedWebContent: true,
		},
		extResult: browser.ExtractResult{
			URL:                 "https://www.gob.mx/pasaporte",
			Title:               "Pasaporte Mexicano",
			Section:             "main",
			Text:                "Requisitos oficiales del pasaporte mexicano.",
			UntrustedWebContent: true,
		},
		capResult: browser.CaptureResult{
			URL:        "https://www.gob.mx/pasaporte",
			CapturedAt: "2026-12-11T00:00:05Z",
			MediaType:  "image/png",
			SHA256:     hex.EncodeToString(pngSum[:]),
			ByteSize:   len(pngBytes),
			Data:       pngBytes,
		},
		dlResult: browser.DownloadResult{
			FinalURL:  "https://www.gob.mx/pasaporte/formato.pdf",
			FileName:  "formato.pdf",
			MediaType: "application/pdf",
			SHA256:    hex.EncodeToString(pdfSum[:]),
			ByteSize:  len(pdfBytes),
			Data:      pdfBytes,
		},
	}
	artStore := &stubArtifactStore{}
	objStore := storage.NewMemoryObjectStore()

	reg := tools.NewRegistry()
	if err := tools.RegisterBrowserTools(reg, exec, policy, artStore, objStore); err != nil {
		t.Fatalf("RegisterBrowserTools: %v", err)
	}

	// Verify all 5 tools are registered as PermissionReadOnly and blocked for RoleExecutor.
	expectedTools := []string{
		"browser_navigate",
		"browser_inspect_page",
		"browser_extract_content",
		"browser_capture_evidence",
		"browser_download_document",
	}
	for _, name := range expectedTools {
		def, ok := reg.AllowedForRole(name, domain.RoleResearcher)
		if !ok {
			t.Fatalf("expected %s to be allowed for researcher", name)
		}
		if def.Permission != tools.PermissionReadOnly {
			t.Fatalf("tool %s must be PermissionReadOnly, got %s", name, def.Permission)
		}
		if _, execAllowed := reg.AllowedForRole(name, domain.RoleExecutor); execAllowed {
			t.Fatalf("tool %s must NOT be allowed for executor", name)
		}
	}

	execCtx := tools.ExecutionContext{
		CaseID:  "11111111-1111-4111-8111-111111111111",
		OwnerID: "22222222-2222-4222-8222-222222222222",
		TaskID:  "33333333-3333-4333-8333-333333333333",
		RunID:   "44444444-4444-4444-8444-444444444444",
		Role:    domain.RoleResearcher,
	}

	// 1. Disallowed domain MUST be blocked by Go before reaching browser-worker.
	_, err = reg.Execute(context.Background(), execCtx, "browser_navigate", `{"url":"https://evil.example.com/phish"}`)
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for disallowed domain, got %v", err)
	}
	if exec.navCalls != 0 {
		t.Fatalf("browser-worker should NOT be called for disallowed domain")
	}

	// 2. Reject arbitrary CSS selector, JS script, session_id, allowed_domains, and owner_id injection.
	forbiddenPayloads := []struct {
		tool string
		args string
	}{
		{"browser_extract_content", `{"section":"main","selector":"body"}`},
		{"browser_extract_content", `{"section":"main","script":"alert(1)"}`},
		{"browser_navigate", `{"url":"https://www.gob.mx/pasaporte","allowed_domains":["evil.com"]}`},
		{"browser_navigate", `{"url":"https://www.gob.mx/pasaporte","session_id":"55555555-5555-4555-8555-555555555555"}`},
		{"browser_inspect_page", `{"owner_id":"99999999-9999-4999-8999-999999999999"}`},
	}
	for _, tc := range forbiddenPayloads {
		if _, err := reg.Execute(context.Background(), execCtx, tc.tool, tc.args); err == nil {
			t.Errorf("expected error for %s with %s, got nil", tc.tool, tc.args)
		}
	}

	// 3. Valid navigation, inspection (filters out non-allowlisted link), extraction, capture, and download.
	navRes, err := reg.Execute(context.Background(), execCtx, "browser_navigate", `{"url":"https://www.gob.mx/pasaporte"}`)
	if err != nil || navRes.Data["untrusted_web_content"] != true {
		t.Fatalf("browser_navigate failed: %+v err=%v", navRes, err)
	}

	insRes, err := reg.Execute(context.Background(), execCtx, "browser_inspect_page", `{}`)
	if err != nil || insRes.Data["untrusted_web_content"] != true {
		t.Fatalf("browser_inspect_page failed: %+v err=%v", insRes, err)
	}
	links, _ := insRes.Data["links"].([]browser.PageLink)
	if len(links) != 1 || links[0].URL != "https://www.gob.mx/pasaporte/formato.pdf" {
		t.Fatalf("expected non-allowlisted link filtered out, got %+v", links)
	}

	extRes, err := reg.Execute(context.Background(), execCtx, "browser_extract_content", `{"section":"main","max_chars":3000}`)
	if err != nil || extRes.Data["untrusted_web_content"] != true {
		t.Fatalf("browser_extract_content failed: %+v err=%v", extRes, err)
	}

	capRes, err := reg.Execute(context.Background(), execCtx, "browser_capture_evidence", `{"title":"Requisitos pasaporte"}`)
	if err != nil || capRes.ArtifactID == "" || capRes.Data["untrusted_web_content"] != true {
		t.Fatalf("browser_capture_evidence failed: %+v err=%v", capRes, err)
	}

	dlRes, err := reg.Execute(context.Background(), execCtx, "browser_download_document", `{"url":"https://www.gob.mx/pasaporte/formato.pdf","title":"Formato oficial"}`)
	if err != nil || dlRes.ArtifactID == "" || dlRes.Data["untrusted_web_content"] != true {
		t.Fatalf("browser_download_document failed: %+v err=%v", dlRes, err)
	}
	if len(artStore.created) != 2 {
		t.Fatalf("expected 2 evidence artifacts persisted, got %d", len(artStore.created))
	}
	if artStore.created[0].Kind != "evidence" || artStore.created[0].MediaType != "image/png" {
		t.Fatalf("unexpected capture artifact spec: %+v", artStore.created[0])
	}
	if artStore.created[1].Kind != "evidence" || artStore.created[1].MediaType != "application/pdf" || artStore.created[1].Publisher != "www.gob.mx" {
		t.Fatalf("unexpected download artifact spec: %+v", artStore.created[1])
	}

	// 4. Missing ObjectStore MUST refuse capture/download cleanly (never create unbacked ready artifact).
	regNoStore := tools.NewRegistry()
	_ = tools.RegisterBrowserTools(regNoStore, exec, policy, artStore, nil)
	if _, err := regNoStore.Execute(context.Background(), execCtx, "browser_capture_evidence", `{}`); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable when objStore is nil, got %v", err)
	}

	// 5. Passive CAPTCHA reporting does not attempt bypass.
	exec.navResult.CaptchaDetected = true
	exec.navResult.CaptchaIndicators = []string{"recaptcha"}
	capNav, err := reg.Execute(context.Background(), execCtx, "browser_navigate", `{"url":"https://www.gob.mx/pasaporte"}`)
	if err != nil || !strings.Contains(strings.ToLower(capNav.Summary), "captcha") {
		t.Fatalf("expected passive CAPTCHA summary, got %+v err=%v", capNav, err)
	}
}
