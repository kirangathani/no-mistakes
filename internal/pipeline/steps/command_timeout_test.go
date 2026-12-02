package steps

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// NM-G: a configured command that runs past command_timeout is incomplete -
// the step parks on a finding that refuses approval and accepts retry - and a
// second timeout of the same command fails the step as infrastructure.
func TestLintStep_CommandTimeoutIsIncompleteAndASecondTimeoutFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := lintProngRepo(t)
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{Lint: "sleep 5"})
	sctx.Config.CommandTimeout = 200 * time.Millisecond
	sr, err := sctx.DB.InsertStepResult(sctx.Run.ID, types.StepLint)
	if err != nil {
		t.Fatal(err)
	}
	sctx.StepResultID = sr.ID

	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil {
		t.Fatalf("a timeout failed the step instead of parking: %v", err)
	}
	if !outcome.NeedsApproval || !pipeline.HasCommandTimeout(outcome.Findings) || !pipeline.RetryAllowed(outcome.Findings) {
		t.Fatalf("timeout park = %+v", outcome)
	}

	if _, err := sctx.DB.InsertStepRound(sr.ID, 1, "initial", &outcome.Findings, nil, 0); err != nil {
		t.Fatal(err)
	}
	_, err = (&LintStep{}).Execute(sctx)
	if err == nil || !strings.Contains(err.Error(), "infrastructure problem") || !strings.Contains(err.Error(), "timed out twice") {
		t.Fatalf("err = %v, want the second timeout to fail as infrastructure", err)
	}
}
