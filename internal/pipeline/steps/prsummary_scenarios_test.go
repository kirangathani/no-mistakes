package steps

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/scm"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// The fixtures below are the three run shapes the live-validation contract has
// to render, taken from the shapes the scout's audit found on real pipeline
// runs: a run that drove everything live and shipped, a run that drove part of
// its list and had to report the rest untested because this machine lacked the
// capability, and a run whose scenario failed.

func liveValidatedFindingsJSON(t *testing.T, scenarios []types.TestScenario, verdict string, testedHead ...string) string {
	t.Helper()
	headSHA := testPipelineHeadSHA
	if len(testedHead) > 0 {
		headSHA = testedHead[0]
	}
	raw, err := json.Marshal(types.Findings{
		Summary:        "",
		Tested:         []string{"`npm run e2e -- checkout`"},
		TestingSummary: "drove the checkout scenarios against a running app",
		Scenarios:      scenarios,
		Verdict:        verdict,
		TestedHeadSHA:  headSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func testStepWithFindings(t *testing.T, findingsJSON string) ([]*db.StepResult, map[string][]*db.StepRound) {
	t.Helper()
	steps := []*db.StepResult{{ID: "s1", StepName: types.StepTest, Status: types.StepStatusCompleted, FindingsJSON: &findingsJSON}}
	rounds := map[string][]*db.StepRound{
		"s1": {{Round: 1, Trigger: "initial", DurationMS: 400, FindingsJSON: &findingsJSON}},
	}
	return steps, rounds
}

func TestBuildTestingSummary_RendersScenarioTableAndVerdict(t *testing.T) {
	t.Parallel()
	findingsJSON := liveValidatedFindingsJSON(t, []types.TestScenario{
		{Name: "user reaches the success screen", Result: types.ScenarioResultPass, Live: true, Evidence: "checkout.png"},
		{Name: "declined payment shows the retry copy", Result: types.ScenarioResultUntested, Reason: "no card sandbox credential on this machine"},
	}, types.TestVerdictGo)
	steps, rounds := testStepWithFindings(t, findingsJSON)

	md := BuildTestingSummary(steps, rounds)

	for _, want := range []string{
		"Live validation: ✅ go - 1 of 2 scenarios driven live against the product",
		"| Scenario | Result | Live | Evidence |",
		"| user reaches the success screen | ✅ pass | live | checkout.png |",
		// An untested scenario appears with the capability that stopped it,
		// which is the whole point of reporting it instead of hiding it.
		"| declined payment shows the retry copy | ⏸️ untested | no | no card sandbox credential on this machine |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("expected Testing section to contain %q, got:\n%s", want, md)
		}
	}
}

func TestBuildTestingSummary_NoGoVerdictIsVisible(t *testing.T) {
	t.Parallel()
	findingsJSON := liveValidatedFindingsJSON(t, []types.TestScenario{
		{Name: "user reaches the success screen", Result: types.ScenarioResultFail, Live: true, Evidence: "checkout.png"},
	}, types.TestVerdictNoGo)
	steps, rounds := testStepWithFindings(t, findingsJSON)

	md := BuildTestingSummary(steps, rounds)
	if !strings.Contains(md, "Live validation: ❌ no-go - 1 of 1 scenarios driven live against the product") {
		t.Errorf("expected the no-go verdict rendered, got:\n%s", md)
	}
	if !strings.Contains(md, "| user reaches the success screen | ❌ fail | live | checkout.png |") {
		t.Errorf("expected the failing scenario row, got:\n%s", md)
	}
}

func TestBuildTestingSummary_NoSurfaceVerdictIsVisible(t *testing.T) {
	t.Parallel()
	findingsJSON := liveValidatedFindingsJSON(t, []types.TestScenario{
		{Name: "Windows git-heavy shard runs the git-backed packages", Result: types.ScenarioResultUntested, Reason: "CI workflow YAML has no running product no-mistakes can drive"},
	}, types.TestVerdictNoSurface)
	steps, rounds := testStepWithFindings(t, findingsJSON)

	md := BuildTestingSummary(steps, rounds)
	if !strings.Contains(md, "Live validation: ⚠️ no-surface - 0 of 1 scenarios driven live against the product") {
		t.Errorf("expected the no-surface verdict rendered, got:\n%s", md)
	}
	if !strings.Contains(md, "| Windows git-heavy shard runs the git-backed packages | ⏸️ untested | no | CI workflow YAML has no running product no-mistakes can drive |") {
		t.Errorf("expected the untested no-surface row, got:\n%s", md)
	}
}

// A run recorded before the contract existed carries neither scenarios nor a
// verdict. It must render exactly as it always did rather than growing an
// empty table or claiming "no verdict recorded" where there is nothing to say.
func TestBuildTestingSummary_PreContractRunRendersUnchanged(t *testing.T) {
	t.Parallel()
	legacy := `{"findings":[],"summary":"","tested":["` + "`go test ./...`" + `"],"testing_summary":"unit tests passed"}`
	steps, rounds := testStepWithFindings(t, legacy)

	md := BuildTestingSummary(steps, rounds)
	if strings.Contains(md, "Live validation") || strings.Contains(md, "| Scenario |") {
		t.Errorf("pre-contract run must render no live-validation surface, got:\n%s", md)
	}
	if !strings.Contains(md, "unit tests passed") {
		t.Errorf("expected the recorded testing summary, got:\n%s", md)
	}
}

// The Pipeline fold is the per-round story, so it carries the table too.
func TestBuildPipelineSummary_OmitsLiveValidationAfterHeadChanges(t *testing.T) {
	t.Parallel()
	findingsJSON := liveValidatedFindingsJSON(t, []types.TestScenario{
		{Name: "user reaches the success screen", Result: types.ScenarioResultPass, Live: true, Evidence: "checkout.png"},
	}, types.TestVerdictGo)
	steps, rounds := testStepWithFindings(t, findingsJSON)

	attestation := newPipelineAttestation(steps, rounds, strings.Repeat("ab", 20), pipelineAttestationPolicy{})
	if attestation.LiveValidation != nil {
		t.Fatalf("later head carried stale live validation: %+v", attestation.LiveValidation)
	}
}

func TestBuildPipelineSummary_StepFoldCarriesScenarioTable(t *testing.T) {
	t.Parallel()
	findingsJSON := liveValidatedFindingsJSON(t, []types.TestScenario{
		{Name: "user reaches the success screen", Result: types.ScenarioResultPass, Live: true, Evidence: "checkout.png"},
	}, types.TestVerdictGo)
	steps, rounds := testStepWithFindings(t, findingsJSON)

	md, _ := BuildPipelineSummary(steps, rounds, testPipelineHeadSHA)
	if !strings.Contains(md, "Live validation: ✅ go") {
		t.Errorf("expected the verdict inside the Pipeline fold, got:\n%s", md)
	}
	if !strings.Contains(md, "| user reaches the success screen | ✅ pass | live | checkout.png |") {
		t.Errorf("expected the scenario table inside the Pipeline fold, got:\n%s", md)
	}
}

// A scenario name is agent-authored text landing inside a markdown table, so a
// pipe in it must not invent a column and a newline must not end the row.
func TestBuildTestingSummary_ScenarioCellsCannotBreakTheTable(t *testing.T) {
	t.Parallel()
	findingsJSON := liveValidatedFindingsJSON(t, []types.TestScenario{
		{Name: "user runs `a | b`\nand sees output", Result: types.ScenarioResultPass, Live: true, Evidence: "x | y"},
	}, types.TestVerdictGo)
	steps, rounds := testStepWithFindings(t, findingsJSON)

	md := BuildTestingSummary(steps, rounds)
	var row string
	for _, line := range strings.Split(md, "\n") {
		if strings.Contains(line, "user runs") {
			row = line
		}
	}
	if row == "" {
		t.Fatalf("scenario row missing from:\n%s", md)
	}
	if strings.Count(row, "|")-strings.Count(row, "\\|") != 5 {
		t.Fatalf("scenario row has an unescaped pipe: %q", row)
	}
}

// Bitbucket Cloud PR descriptions carry no HTML; a markdown table is portable,
// so the same contract renders there.
func TestBuildPipelineSummary_ScenarioTableRendersOnBitbucket(t *testing.T) {
	t.Parallel()
	findingsJSON := liveValidatedFindingsJSON(t, []types.TestScenario{
		{Name: "user reaches the success screen", Result: types.ScenarioResultPass, Live: true, Evidence: "checkout.png"},
	}, types.TestVerdictGo)
	steps, rounds := testStepWithFindings(t, findingsJSON)

	md, _ := BuildPipelineSummaryFor(steps, rounds, testPipelineHeadSHA, scm.ProviderBitbucket)
	if strings.Contains(md, "<details>") {
		t.Fatalf("bitbucket body must carry no HTML, got:\n%s", md)
	}
	if !strings.Contains(md, "| user reaches the success screen | ✅ pass | live | checkout.png |") {
		t.Errorf("expected the scenario table on bitbucket, got:\n%s", md)
	}
}

// The Testing section and the attestation read the Screenshots step alongside
// the Test step: its table rows and images appear under the commands, and a
// failed screenshot turns the attested verdict no-go.
func TestBuildTestingSummary_IncludesScreenshotResults(t *testing.T) {
	t.Parallel()
	testJSON := liveValidatedFindingsJSON(t, []types.TestScenario{
		{Name: "browser tests: npm run e2e", Result: types.ScenarioResultPass, Live: true, Evidence: "exit code 0"},
	}, types.TestVerdictGo)
	shotJSON, err := json.Marshal(types.Findings{
		Items:          []types.Finding{{Severity: "error", Action: types.ActionAutoFix, File: "cart.png", Description: "screenshot does not match"}},
		TestingSummary: "Screenshot check: 1 of 2 screenshot(s) matched their expectations.",
		Scenarios: []types.TestScenario{
			{Name: "the banner is visible", Result: types.ScenarioResultPass, Live: true, Evidence: "home.png: banner shown"},
			{Name: "the cart total reads $42", Result: types.ScenarioResultFail, Live: true, Evidence: "cart.png: total reads $40"},
		},
		Artifacts:     []types.TestArtifact{{Kind: "screenshot", Label: "the cart total reads $42", URL: "https://example.com/cart.png"}},
		Verdict:       types.TestVerdictNoGo,
		TestedHeadSHA: testPipelineHeadSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	shots := string(shotJSON)
	steps, rounds := testStepWithFindings(t, testJSON)
	steps = append(steps, &db.StepResult{ID: "s2", StepName: types.StepScreenshots, Status: types.StepStatusCompleted, FindingsJSON: &shots})
	rounds["s2"] = []*db.StepRound{{Round: 1, Trigger: "initial", DurationMS: 300, FindingsJSON: &shots}}

	md := BuildTestingSummary(steps, rounds)
	for _, want := range []string{
		"Screenshot check: 1 of 2 screenshot(s) matched their expectations.",
		"| the cart total reads $42 | ❌ fail | live | cart.png: total reads $40 |",
		"| the banner is visible | ✅ pass | live | home.png: banner shown |",
		"the cart total reads $42](https://example.com/cart.png)",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Testing section is missing %q:\n%s", want, md)
		}
	}
	got := newPipelineAttestation(steps, rounds, testPipelineHeadSHA, pipelineAttestationPolicy{}).LiveValidation
	if got == nil || got.Verdict != types.TestVerdictNoGo || got.Live != 3 || got.Total != 3 {
		t.Fatalf("live_validation = %+v, want no-go over 3 of 3 live scenarios", got)
	}
}
