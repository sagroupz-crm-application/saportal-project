package handler

import (
	"testing"
	"time"
)

func stringPointer(value string) *string { return &value }

func TestNormalizeLeadRequest(t *testing.T) {
	lead := leadRequest{CompanyName: "  Acme Industries  "}
	if err := normalizeLeadRequest(&lead); err != nil {
		t.Fatalf("valid lead rejected: %v", err)
	}
	if lead.CompanyName != "Acme Industries" || lead.Source != "manual" || lead.Status != "new" || lead.Rating != "warm" {
		t.Fatalf("unexpected normalized lead: %+v", lead)
	}
}

func TestNormalizeLeadRequestValidation(t *testing.T) {
	score := 101
	negative := -1.0
	cases := []struct {
		name string
		lead leadRequest
	}{
		{"company required", leadRequest{}},
		{"manual conversion blocked", leadRequest{CompanyName: "Acme", Status: "converted"}},
		{"unknown status", leadRequest{CompanyName: "Acme", Status: "archived"}},
		{"unknown rating", leadRequest{CompanyName: "Acme", Rating: "unknown"}},
		{"score range", leadRequest{CompanyName: "Acme", Score: score}},
		{"negative value", leadRequest{CompanyName: "Acme", EstimatedValue: &negative}},
		{"invalid email", leadRequest{CompanyName: "Acme", Email: stringPointer("not-an-email")}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if err := normalizeLeadRequest(&test.lead); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestParseLeadTimeRequiresDateAndTime(t *testing.T) {
	valid := "2026-12-01T15:30:00+05:30"
	parsed, err := parseLeadTime(&valid)
	if err != nil || parsed == nil {
		t.Fatalf("valid timestamp rejected: %v", err)
	}
	if parsed.Format(time.RFC3339) != valid {
		t.Fatalf("timestamp changed: %s", parsed.Format(time.RFC3339))
	}
	invalid := "2026-12-01"
	if _, err := parseLeadTime(&invalid); err == nil {
		t.Fatal("date-only value must be rejected")
	}
}

func TestLeadStatusesDoNotShareUserRoles(t *testing.T) {
	for _, status := range []string{"new", "contacted", "qualified", "unqualified", "converted"} {
		if !leadStatuses[status] {
			t.Fatalf("missing lifecycle status %s", status)
		}
	}
	if leadStatuses["marketing_user"] || leadStatuses["lead"] {
		t.Fatal("CRM lead statuses must remain distinct from user roles")
	}
}
