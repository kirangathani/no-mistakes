package steps

import (
	"context"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Lint is purely deterministic: no agent ever runs, with or without a
// configured command.
func refusingLintAgent(t *testing.T) *mockAgent {
	return &mockAgent{
		name: "test",
		runFn: func(context.Context, agent.RunOpts) (*agent.Result, error) {
			t.Error("lint must never invoke an agent")
			return &agent.Result{}, nil
		},
	}
}

func TestLintStep_NoConfiguredLintIsSkippedWithReason(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContextWithDBRecords(t, refusingLintAgent(t), dir, baseSHA, headSHA, config.Commands{})

	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Skipped || outcome.SkipReason == "" || outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, want skipped with a reason and no gate", outcome)
	}
}

func TestLintStep_FailingConfiguredCommandParksWithWarning(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContextWithDBRecords(t, refusingLintAgent(t), dir, baseSHA, headSHA, config.Commands{Lint: "exit 3"})

	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval {
		t.Fatal("a failing configured lint command must park the lint step")
	}
	if outcome.ExitCode != 3 {
		t.Fatalf("exit code = %d, want 3", outcome.ExitCode)
	}
	findings, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings.Items) != 1 || findings.Items[0].Severity != types.FindingSeverityWarning {
		t.Fatalf("findings = %+v, want one warning", findings.Items)
	}
}
