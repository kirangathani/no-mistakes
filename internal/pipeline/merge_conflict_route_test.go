package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/basemerge"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// conflictStopFixture records a run on the repo's head whose Intent passed
// and whose Merge step stopped with basemerge.Flag, with task text intent,
// then commits the coding agent's next commit and returns its head.
func conflictStopFixture(t *testing.T, intent string) (routeFixture, string) {
	t.Helper()
	f := stoppedRunFixture(t)
	prev, err := f.db.InsertRun(f.repo.ID, "feature", f.head, "base")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.UpdateRunIntent(prev.ID, db.RunIntent{Summary: intent, Source: "agent"}); err != nil {
		t.Fatal(err)
	}
	in, _ := f.db.InsertStepResult(prev.ID, types.StepIntent)
	if err := f.db.CompleteStepWithStatus(in.ID, types.StepStatusCompleted, 0, 1, ""); err != nil {
		t.Fatal(err)
	}
	merge, _ := f.db.InsertStepResult(prev.ID, types.StepRebase)
	stopped, _ := json.Marshal(types.Findings{
		Items:   []types.Finding{{Severity: "error", Action: "auto-fix", Category: types.FindingCategoryBaseMergeConflict, File: "shared.txt", Description: "conflicts"}},
		Summary: basemerge.Summary("origin/main", "merging origin/main conflicts"),
	})
	if err := f.db.SetStepFindings(merge.ID, string(stopped)); err != nil {
		t.Fatal(err)
	}
	if err := f.db.FailStep(merge.ID, basemerge.Flag+": ...", 1); err != nil {
		t.Fatal(err)
	}
	if err := f.db.UpdateRunStatus(prev.ID, types.RunFailed); err != nil {
		t.Fatal(err)
	}
	if err := f.db.RecordRunResumeFacts(prev.ID, trustedConfigIdentity(context.Background(), f.dir, f.head), encodeSkips(nil)); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, f.dir, "resolved.txt", "resolved\n")
	execGit(t, f.dir, "add", ".")
	execGit(t, f.dir, "commit", "-m", "the agent's merge")
	return f, strings.TrimSpace(gitOutput(t, f.dir, "rev-parse", "HEAD"))
}

func runAfterConflict(t *testing.T, f routeFixture, head, intent string) (*db.Run, *mockStep) {
	t.Helper()
	run, err := f.db.InsertRun(f.repo.ID, "feature", head, "base")
	if err != nil {
		t.Fatal(err)
	}
	run.Intent = &intent
	if err := f.db.UpdateRunIntent(run.ID, db.RunIntent{Summary: intent, Source: "agent"}); err != nil {
		t.Fatal(err)
	}
	source := "agent"
	run.IntentSource = &source
	intentStep := newPassStep(types.StepIntent)
	cfg := &config.Config{ResumeAfterFix: true, TrustedConfigSHA: f.head}
	e := NewExecutor(f.db, f.p, cfg, nil, []Step{intentStep, baseTipStep{tip: "tip"}}, nil)
	if err := e.Execute(context.Background(), run, f.repo, f.dir); err != nil {
		t.Fatal(err)
	}
	return run, intentStep
}

// The coding agent resolved the conflict and committed: its next run goes on
// from the Merge step, carrying Intent instead of repeating it.
func TestMergeConflictRoute_CarriesIntentAfterTheAgentsMerge(t *testing.T) {
	t.Parallel()
	f, head := conflictStopFixture(t, "ship the widget")
	run, intent := runAfterConflict(t, f, head, "ship the widget")
	if intent.callCount() != 0 {
		t.Fatalf("Intent ran %d time(s), want it carried", intent.callCount())
	}
	if sr := stepStatus(t, f.db, run.ID, types.StepIntent); sr.Status != types.StepStatusCompleted {
		t.Fatalf("Intent = %s, want completed (carried)", sr.Status)
	}
}

// Changed task text, or a head that is not the stopped one plus the agent's
// commits, runs Intent again.
func TestMergeConflictRoute_RunsIntentWhenItsInputsChanged(t *testing.T) {
	t.Parallel()
	f, head := conflictStopFixture(t, "ship the widget")
	if _, intent := runAfterConflict(t, f, head, "ship a different widget"); intent.callCount() != 1 {
		t.Fatalf("changed task text: Intent ran %d time(s), want once", intent.callCount())
	}

	f, _ = conflictStopFixture(t, "ship the widget")
	if _, intent := runAfterConflict(t, f, f.head, "ship the widget"); intent.callCount() != 1 {
		t.Fatalf("same head: Intent ran %d time(s), want once", intent.callCount())
	}
}
