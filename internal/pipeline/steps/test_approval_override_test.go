package steps

import (
	"runtime"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func persistTestStepFindings(t *testing.T, sctx *pipeline.StepContext, exitCode int, findings string) {
	t.Helper()
	sr, err := sctx.DB.InsertStepResult(sctx.Run.ID, types.StepTest)
	if err != nil {
		t.Fatal(err)
	}
	sctx.StepResultID = sr.ID
	if err := sctx.DB.ParkStepForApproval(sctx.Run.ID, sr.ID, types.StepStatusAwaitingApproval, exitCode, 1, &findings); err != nil {
		t.Fatal(err)
	}
}

func TestTestStep_VerifyApprovalOverride_FailingConfiguredCommand(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	testCmd := "printf 'configured command broke'; exit 7"
	if runtime.GOOS == "windows" {
		testCmd = "echo configured command broke && exit /b 7"
	}
	sctx := newTestContextWithDBRecords(t, noAgent(t), dir, baseSHA, headSHA, config.Commands{Test: testCmd})

	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.ExitCode != 7 || !outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, want a parked failing configured command", outcome)
	}
	persistTestStepFindings(t, sctx, outcome.ExitCode, outcome.Findings)

	unresolved, err := (&TestStep{}).VerifyApprovalOverride(sctx)
	if err != nil {
		t.Fatalf("VerifyApprovalOverride() error = %v", err)
	}
	if !strings.Contains(unresolved, "configured unit test command failed with exit code 7") {
		t.Fatalf("unresolved = %q, want the configured-command failure reason", unresolved)
	}
}

func TestTestStep_VerifyApprovalOverride_PassingCommandLeavesNoMark(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContextWithDBRecords(t, noAgent(t), dir, baseSHA, headSHA, config.Commands{Test: "exit 0"})

	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0 from the passing configured command", outcome.ExitCode)
	}
	persistTestStepFindings(t, sctx, outcome.ExitCode, outcome.Findings)

	unresolved, err := (&TestStep{}).VerifyApprovalOverride(sctx)
	if err != nil {
		t.Fatalf("VerifyApprovalOverride() error = %v", err)
	}
	if unresolved != "" {
		t.Fatalf("unresolved = %q, want \"\" when the configured command passed", unresolved)
	}
}

func TestTestStep_VerifyApprovalOverride_ConfigRemovedAfterFailureStillMarksOverride(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{})
	persistTestStepFindings(t, sctx, 7, `{"findings":[{"severity":"error","category":"test-command","description":"configured test command failed with exit code 7"}]}`)

	unresolved, err := (&TestStep{}).VerifyApprovalOverride(sctx)
	if err != nil {
		t.Fatalf("VerifyApprovalOverride() error = %v", err)
	}
	if unresolved != "configured test command failed with exit code 7" {
		t.Fatalf("unresolved = %q, want persisted configured-command failure", unresolved)
	}
}

func TestTestStep_VerifyApprovalOverride_MissingStepResultFailsClosed(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{Test: "exit 1"})

	unresolved, err := (&TestStep{}).VerifyApprovalOverride(sctx)
	if err != nil {
		t.Fatalf("VerifyApprovalOverride() error = %v", err)
	}
	if unresolved == "" {
		t.Fatal("unresolved = \"\", want a fail-closed reason when the parked findings cannot be read")
	}
}

func containsLog(logs []string, want string) bool {
	for _, line := range logs {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}
