package steps

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// noAgent fails the test if a step calls it: the Test step runs no agent.
func noAgent(t *testing.T) *mockAgent {
	return &mockAgent{name: "test", runFn: func(context.Context, agent.RunOpts) (*agent.Result, error) {
		t.Error("the Test step called an agent")
		return &agent.Result{}, nil
	}}
}

// deterministicTestContext runs the Test step in a plain directory with no
// recorded head, so a test spawns only the configured commands.
func deterministicTestContext(t *testing.T, cmds config.Commands) *pipeline.StepContext {
	t.Helper()
	return newTestContext(t, noAgent(t), t.TempDir(), "", "", cmds)
}

func parseOutcomeFindings(t *testing.T, outcome *pipeline.StepOutcome) types.Findings {
	t.Helper()
	findings, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatalf("parse findings %q: %v", outcome.Findings, err)
	}
	return findings
}

// Every configured command runs, so a red unit suite never hides the browser
// result; the failure is one test-command finding and the step parks.
func TestTestStep_FailingCommandParksWithATestCommandFinding(t *testing.T) {
	t.Parallel()
	sctx := deterministicTestContext(t, config.Commands{Test: "exit 3", TestBrowser: "exit 0"})

	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval || outcome.ExitCode != 3 {
		t.Fatalf("outcome = %+v, want a park with exit code 3", outcome)
	}
	findings := parseOutcomeFindings(t, outcome)
	if len(findings.Items) != 1 {
		t.Fatalf("findings = %+v, want exactly the failing command", findings.Items)
	}
	item := findings.Items[0]
	if item.Category != types.FindingCategoryTestCommand || item.Severity != types.FindingSeverityError || item.Action != types.ActionAutoFix || !strings.Contains(item.Description, "unit test command failed with exit code 3") {
		t.Fatalf("finding = %+v, want an auto-fix test-command error naming the unit command", item)
	}
	if findings.Verdict != types.TestVerdictNoGo {
		t.Fatalf("verdict = %q, want no-go", findings.Verdict)
	}
	if len(findings.Tested) != 2 || len(findings.Scenarios) != 2 {
		t.Fatalf("tested = %v scenarios = %+v, want both commands run", findings.Tested, findings.Scenarios)
	}
	unit, browser := findings.Scenarios[0], findings.Scenarios[1]
	if unit.Result != types.ScenarioResultFail || unit.Live || browser.Result != types.ScenarioResultPass || !browser.Live {
		t.Fatalf("scenarios = %+v, want a failed non-live unit run and a passed live browser run", findings.Scenarios)
	}
}

// The browser command gets an empty screenshot folder in the run's evidence
// directory, outside the worktree.
func TestTestStep_BrowserCommandGetsAnEmptyScreenshotDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	sctx := deterministicTestContext(t, config.Commands{
		TestBrowser: `printf '%s' "$NO_MISTAKES_SCREENSHOT_DIR" > seen.txt && touch "$NO_MISTAKES_SCREENSHOT_DIR/home.png"`,
	})
	want := filepath.Join(sctx.EvidenceDir, "screenshots")
	if err := os.MkdirAll(want, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(want, "stale.png")
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	seen, err := os.ReadFile(filepath.Join(sctx.WorkDir, "seen.txt"))
	if err != nil || string(seen) != want {
		t.Fatalf("NO_MISTAKES_SCREENSHOT_DIR = %q (%v), want %q", seen, err, want)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("the screenshot folder was not emptied before the run (stat err %v)", err)
	}
	if outcome.NeedsApproval {
		t.Fatalf("a passing browser command parked: %+v", outcome)
	}
	findings := parseOutcomeFindings(t, outcome)
	if findings.Verdict != types.TestVerdictGo || len(findings.Scenarios) != 1 || !findings.Scenarios[0].Live {
		t.Fatalf("findings = %+v, want a go verdict and one live scenario", findings)
	}
	if !strings.Contains(findings.TestingSummary, "saved 1 screenshot(s)") {
		t.Fatalf("TestingSummary = %q, want the screenshot count", findings.TestingSummary)
	}
}

func TestTestStep_NoConfiguredCommandIsSkipped(t *testing.T) {
	t.Parallel()
	outcome, err := (&TestStep{}).Execute(deterministicTestContext(t, config.Commands{}))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Skipped || !strings.Contains(outcome.SkipReason, "no test command configured") {
		t.Fatalf("outcome = %+v, want skipped with a reason", outcome)
	}

	// Weak mode with only the delegated suite configured still says so.
	sctx := deterministicTestContext(t, config.Commands{Test: "exit 1"})
	sctx.Config.Test.Mode = config.TestModeWeak
	outcome, err = (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Skipped || !strings.Contains(outcome.SkipReason, "delegated to CI") {
		t.Fatalf("outcome = %+v, want skipped naming the delegated suite", outcome)
	}
}

// test.mode weak runs commands.test_related with the changed files instead of
// commands.test, and the Testing summary says the suite was not run locally.
func TestTestStep_WeakModeRunsTheRelatedCommandInsteadOfTheSuite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContextWithDBRecords(t, noAgent(t), dir, baseSHA, headSHA, config.Commands{
		Test:        "touch suite.ran",
		TestRelated: `printf '%s' "$NO_MISTAKES_CHANGED_FILES" > related.log`,
	})
	sctx.Config.Test.Mode = config.TestModeWeak

	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "suite.ran")); !os.IsNotExist(err) {
		t.Fatal("weak mode ran commands.test locally")
	}
	related, err := os.ReadFile(filepath.Join(dir, "related.log"))
	want := gitCmd(t, dir, "diff", "--name-only", baseSHA+".."+headSHA)
	if err != nil || strings.TrimSpace(string(related)) != want {
		t.Fatalf("related command saw %q (%v), want the changed files %q", related, err, want)
	}
	findings := parseOutcomeFindings(t, outcome)
	if !strings.HasPrefix(findings.TestingSummary, "Full test suite (`touch suite.ran`) not run locally") {
		t.Fatalf("TestingSummary = %q, want the delegation note first", findings.TestingSummary)
	}
}
