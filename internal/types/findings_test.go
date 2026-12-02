package types

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestParseFindingsJSON_RiskFields(t *testing.T) {
	raw := `{"findings":[{"severity":"error","description":"bug"}],"risk_level":"high","risk_rationale":"Critical bug.","risk_scope":"source-or-external"}`
	f, err := ParseFindingsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.RiskLevel != "high" {
		t.Errorf("RiskLevel = %q, want %q", f.RiskLevel, "high")
	}
	if f.RiskRationale != "Critical bug." {
		t.Errorf("RiskRationale = %q, want %q", f.RiskRationale, "Critical bug.")
	}
	if f.RiskScope != FindingsRiskScopeSourceOrExternal {
		t.Errorf("RiskScope = %q, want %q", f.RiskScope, FindingsRiskScopeSourceOrExternal)
	}
	if len(f.Items) != 1 {
		t.Fatalf("Items count = %d, want 1", len(f.Items))
	}
}

func TestParseFindingsJSON_NoRiskFields(t *testing.T) {
	raw := `{"findings":[{"severity":"info","description":"note"}],"summary":"ok"}`
	f, err := ParseFindingsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.RiskLevel != "" {
		t.Errorf("RiskLevel = %q, want empty", f.RiskLevel)
	}
	if f.RiskRationale != "" {
		t.Errorf("RiskRationale = %q, want empty", f.RiskRationale)
	}
	if f.Summary != "ok" {
		t.Errorf("Summary = %q, want %q", f.Summary, "ok")
	}
}

func TestParseFindingsJSON_TestedDetails(t *testing.T) {
	raw := `{"findings":[],"summary":"ok","tested":["` + "`go test ./...`" + `"]}`
	f, err := ParseFindingsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Tested) != 1 {
		t.Fatalf("Tested count = %d, want 1", len(f.Tested))
	}
	if f.Tested[0] != "`go test ./...`" {
		t.Fatalf("Tested[0] = %q, want %q", f.Tested[0], "`go test ./...`")
	}
}

func TestParseFindingsJSON_TestingSummary(t *testing.T) {
	raw := `{"findings":[],"summary":"ok","testing_summary":"Validated CLI and config flows; all passed."}`
	f, err := ParseFindingsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.TestingSummary != "Validated CLI and config flows; all passed." {
		t.Fatalf("TestingSummary = %q", f.TestingSummary)
	}
}

func TestParseFindingsJSON_Action(t *testing.T) {
	raw := `{"findings":[{"severity":"warning","description":"design choice","action":"ask-user"},{"severity":"error","description":"bug","action":"auto-fix"}],"risk_level":"medium","risk_rationale":"Mixed."}`
	f, err := ParseFindingsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Items) != 2 {
		t.Fatalf("Items count = %d, want 2", len(f.Items))
	}
	if f.Items[0].Action != ActionAskUser {
		t.Errorf("Items[0].Action = %q, want %q", f.Items[0].Action, ActionAskUser)
	}
	if f.Items[1].Action != ActionAutoFix {
		t.Errorf("Items[1].Action = %q, want %q", f.Items[1].Action, ActionAutoFix)
	}
}

func TestParseFindingsJSON_RequiresHumanReviewCompatibility(t *testing.T) {
	raw := `{"findings":[{"severity":"warning","description":"design choice","requires_human_review":true},{"severity":"error","description":"bug","requires_human_review":false}]}`
	f, err := ParseFindingsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Items) != 2 {
		t.Fatalf("Items count = %d, want 2", len(f.Items))
	}
	if f.Items[0].Action != ActionAskUser {
		t.Errorf("Items[0].Action = %q, want %q", f.Items[0].Action, ActionAskUser)
	}
	if f.Items[1].Action != ActionAutoFix {
		t.Errorf("Items[1].Action = %q, want %q", f.Items[1].Action, ActionAutoFix)
	}
}

// A finding with no action field (a non-schema path that omits it) must fail
// closed: always caught as ask-user so it parks for a human.
func TestEmptyActionFindingFailsClosedToAskUser(t *testing.T) {
	raw := `{"findings":[{"severity":"error","description":"unclassified finding with no action"}]}`
	f, err := ParseFindingsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Items) != 1 {
		t.Fatalf("Items count = %d, want 1", len(f.Items))
	}
	if f.Items[0].Action != "" {
		t.Fatalf("expected action to remain empty on the wire, got %q", f.Items[0].Action)
	}
	if !HasAskUserFindings(f) {
		t.Error("empty-action finding must be caught as ask-user (park)")
	}
}

func TestHasAskUserFindings(t *testing.T) {
	tests := []struct {
		name   string
		items  []Finding
		expect bool
	}{
		{"has ask-user", []Finding{{Action: ActionAskUser}}, true},
		{"only auto-fix", []Finding{{Action: ActionAutoFix}}, false},
		{"only no-op", []Finding{{Action: ActionNoOp}}, false},
		{"mixed", []Finding{{Action: ActionAutoFix}, {Action: ActionAskUser}}, true},
		{"empty action defaults to ask-user", []Finding{{Action: ""}}, true},
		{"mixed with empty action", []Finding{{Action: ActionAutoFix}, {Action: ""}}, true},
		{"empty", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := Findings{Items: tt.items}
			if got := HasAskUserFindings(f); got != tt.expect {
				t.Errorf("HasAskUserFindings() = %v, want %v", got, tt.expect)
			}
		})
	}
}

func TestHasActionableFindings(t *testing.T) {
	tests := []struct {
		name   string
		items  []Finding
		expect bool
	}{
		{"has ask-user", []Finding{{Action: ActionAskUser}}, true},
		{"has auto-fix", []Finding{{Action: ActionAutoFix}}, true},
		{"empty action defaults to ask-user (still actionable)", []Finding{{Action: ""}}, true},
		{"only no-op", []Finding{{Action: ActionNoOp}}, false},
		{"all no-op", []Finding{{Action: ActionNoOp}, {Action: ActionNoOp}}, false},
		{"mixed no-op and ask-user", []Finding{{Action: ActionNoOp}, {Action: ActionAskUser}}, true},
		{"empty", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := Findings{Items: tt.items}
			if got := HasActionableFindings(f); got != tt.expect {
				t.Errorf("HasActionableFindings() = %v, want %v", got, tt.expect)
			}
		})
	}
}

func TestMarshalFindingsJSON_AlwaysIncludesRiskFields(t *testing.T) {
	f := Findings{
		Items:   []Finding{{Severity: "info", Description: "note"}},
		Summary: "ok",
	}
	raw, err := MarshalFindingsJSON(f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"risk_level"`) {
		t.Errorf("expected risk_level to be present even when empty, got %s", raw)
	}
	if !strings.Contains(raw, `"risk_rationale"`) {
		t.Errorf("expected risk_rationale to be present even when empty, got %s", raw)
	}
}

func TestMarshalFindingsJSON_IncludesTestedDetails(t *testing.T) {
	f := Findings{Tested: []string{"`go test ./internal/cli`"}}
	raw, err := MarshalFindingsJSON(f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"tested":["\u0060go test ./internal/cli\u0060"]`) && !strings.Contains(raw, `"tested":["`+"`go test ./internal/cli`"+`"]`) {
		t.Fatalf("expected tested details to be encoded, got %s", raw)
	}
}

func TestMarshalFindingsJSON_IncludesTestingSummary(t *testing.T) {
	f := Findings{TestingSummary: "Validated CLI and config flows; all passed."}
	raw, err := MarshalFindingsJSON(f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"testing_summary":"Validated CLI and config flows; all passed."`) {
		t.Fatalf("expected testing summary to be encoded, got %s", raw)
	}
}

func TestFinding_Action_SerializedWhenEmpty(t *testing.T) {
	f := Finding{Severity: "error", Description: "bug", Action: ""}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, `"action":`) {
		t.Errorf("expected action to be present, got %s", s)
	}
}

func TestParseFindingsJSON_SourceAndUserInstructions(t *testing.T) {
	raw := `{"findings":[{"severity":"error","description":"bug","source":"user","user_instructions":"focus on handler.go"}]}`
	f, err := ParseFindingsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Items) != 1 {
		t.Fatalf("Items count = %d, want 1", len(f.Items))
	}
	if f.Items[0].Source != FindingSourceUser {
		t.Errorf("Source = %q, want %q", f.Items[0].Source, FindingSourceUser)
	}
	if f.Items[0].UserInstructions != "focus on handler.go" {
		t.Errorf("UserInstructions = %q", f.Items[0].UserInstructions)
	}
}

func TestMarshalFindingsJSON_OmitsEmptySourceAndInstructions(t *testing.T) {
	f := Findings{Items: []Finding{{Severity: "error", Description: "bug"}}}
	raw, err := MarshalFindingsJSON(f)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, `"source"`) {
		t.Errorf("expected source to be omitted, got %s", raw)
	}
	if strings.Contains(raw, `"user_instructions"`) {
		t.Errorf("expected user_instructions to be omitted, got %s", raw)
	}
}

func TestFinding_Action_Values(t *testing.T) {
	for _, action := range []string{ActionNoOp, ActionAutoFix, ActionAskUser} {
		f := Finding{Severity: "error", Description: "test", Action: action}
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(raw)
		if !strings.Contains(s, fmt.Sprintf(`"action":"%s"`, action)) {
			t.Errorf("expected action %q in output, got %s", action, s)
		}
	}
}
