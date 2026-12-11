package domain

import (
	"math"
	"testing"
	"time"
)

func TestCaseStatusesMatchCanonicalThirteen(t *testing.T) {
	expected := []CaseStatus{
		"draft", "planning", "researching", "analyzing", "awaiting_input", "preparing",
		"awaiting_approval", "approved", "executing", "verifying", "completed", "blocked", "failed",
	}
	if len(CaseStatuses) != len(expected) {
		t.Fatalf("expected %d statuses, got %d", len(expected), len(CaseStatuses))
	}
	for i, s := range expected {
		if CaseStatuses[i] != s {
			t.Fatalf("index %d: expected %q, got %q", i, s, CaseStatuses[i])
		}
		if !IsValidCaseStatus(string(s)) {
			t.Fatalf("expected %q to be valid", s)
		}
	}
	if IsValidCaseStatus("presented") || IsValidCaseStatus("") {
		t.Fatal("invalid status accepted")
	}
}

func TestCaseTransitionsMirrorGuardCase(t *testing.T) {
	if !CanTransition(StatusDraft, StatusPlanning) {
		t.Fatal("draft -> planning must be allowed")
	}
	if CanTransition(StatusDraft, StatusCompleted) {
		t.Fatal("draft -> completed must be forbidden")
	}
	if CanTransition(StatusBlocked, StatusExecuting) || CanTransition(StatusBlocked, StatusApproved) {
		t.Fatal("blocked -> executing/approved must be forbidden to enforce re-validation")
	}
	if !CanTransition(StatusBlocked, StatusPreparing) {
		t.Fatal("blocked -> preparing must be allowed")
	}
	if !CanTransition(StatusVerifying, StatusCompleted) {
		t.Fatal("verifying -> completed must be allowed")
	}
}

func TestValidateApprovalReviewInput(t *testing.T) {
	valid := ApprovalReviewInput{
		Fields: map[string]any{
			"Solicitante": "Persona",
			"Anexos":      float64(2),
			"Confirmado":  true,
			"Nota":        nil,
		},
		Attachments: []ApprovalAttachment{
			{Kind: "document", ID: "10000000-0000-4000-8000-000000000001"},
			{Kind: "artifact", ID: "10000000-0000-4000-8000-000000000002"},
		},
	}
	if err := ValidateApprovalReviewInput(valid); err != nil {
		t.Fatalf("expected valid approval input, got %v", err)
	}

	invalidCases := []ApprovalReviewInput{
		{Fields: nil, Attachments: []ApprovalAttachment{}},
		{Fields: map[string]any{"x": math.NaN()}, Attachments: []ApprovalAttachment{}},
		{Fields: map[string]any{"x": map[string]any{"nested": true}}, Attachments: []ApprovalAttachment{}},
		{Fields: map[string]any{}, Attachments: []ApprovalAttachment{{Kind: "other", ID: "10000000-0000-4000-8000-000000000001"}}},
		{Fields: map[string]any{}, Attachments: []ApprovalAttachment{
			{Kind: "document", ID: "10000000-0000-4000-8000-000000000001"},
			{Kind: "document", ID: "10000000-0000-4000-8000-000000000001"},
		}},
	}
	for i, tc := range invalidCases {
		if err := ValidateApprovalReviewInput(tc); err == nil {
			t.Fatalf("case %d: expected error for invalid approval input", i)
		}
	}
}

func TestCanStartExternalAction(t *testing.T) {
	now := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	base := ExternalActionPolicyContext{
		CaseID:          "20000000-0000-4000-8000-000000000001",
		CaseOwnerID:     "10000000-0000-4000-8000-000000000001",
		ActionCaseID:    "20000000-0000-4000-8000-000000000001",
		ActionID:        "40000000-0000-4000-8000-000000000001",
		ActionRevision:  1,
		ActionStatus:    "awaiting_approval",
		ActionToolID:    "portal",
		ActionEffect:    EffectIrreversible,
		RequiresApprove: true,
		AgentAllowed:    true,
		ToolID:          "portal",
		ToolEffect:      EffectIrreversible,
		Now:             now,
		Approval: &ApprovalSnapshot{
			CaseID:              "20000000-0000-4000-8000-000000000001",
			ActionID:            "40000000-0000-4000-8000-000000000001",
			ActionRevision:      1,
			RequestedFromUserID: "10000000-0000-4000-8000-000000000001",
			DecidedByUserID:     "10000000-0000-4000-8000-000000000001",
			Status:              "approved",
			RequestedAt:         now.Add(-10 * time.Minute),
			DecidedAt:           now.Add(-5 * time.Minute),
			ExpiresAt:           now.Add(30 * time.Minute),
		},
	}

	if !CanStartExternalAction(base) {
		t.Fatal("expected approved irreversible action to be allowed")
	}

	expired := base
	expApproval := *base.Approval
	expApproval.ExpiresAt = now.Add(-1 * time.Second)
	expired.Approval = &expApproval
	if CanStartExternalAction(expired) {
		t.Fatal("expected expired approval to be rejected")
	}

	wrongOwner := base
	otherApproval := *base.Approval
	otherApproval.DecidedByUserID = "10000000-0000-4000-8000-000000000002"
	wrongOwner.Approval = &otherApproval
	if CanStartExternalAction(wrongOwner) {
		t.Fatal("expected approval decided by another user to be rejected")
	}

	wrongRevision := base
	revApproval := *base.Approval
	revApproval.ActionRevision = 2
	wrongRevision.Approval = &revApproval
	if CanStartExternalAction(wrongRevision) {
		t.Fatal("expected mismatched revision to be rejected")
	}
}

func TestParseEventCursor(t *testing.T) {
	empty, err := ParseEventCursor("")
	if err != nil || !empty.Empty() {
		t.Fatalf("expected empty cursor, got (%+v, %v)", empty, err)
	}

	bare, err := ParseEventCursor("10000000-0000-4000-8000-000000000001")
	if err != nil || bare.Seq != 0 || bare.EventID != "10000000-0000-4000-8000-000000000001" {
		t.Fatalf("unexpected bare cursor: %+v err=%v", bare, err)
	}

	seqCur, err := ParseEventCursor("42:10000000-0000-4000-8000-000000000001")
	if err != nil || seqCur.Seq != 42 || seqCur.EventID != "10000000-0000-4000-8000-000000000001" {
		t.Fatalf("unexpected composite cursor: %+v err=%v", seqCur, err)
	}

	for _, bad := range []string{"0:10000000-0000-4000-8000-000000000001", "-1:10000000-0000-4000-8000-000000000001", "abc:10000000-0000-4000-8000-000000000001", "42:not-a-uuid", "not-a-uuid"} {
		if _, err := ParseEventCursor(bad); err == nil {
			t.Fatalf("expected cursor %q to be rejected", bad)
		}
	}
}
