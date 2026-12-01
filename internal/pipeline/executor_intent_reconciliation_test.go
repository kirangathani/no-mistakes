package pipeline

import (
	"context"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// The intent step records a reconciliation; every later step must score
// against it while runs.intent keeps the dispatch text a rerun inherits.
func TestExecutor_LaterStepsReceiveTheReconciledIntent(t *testing.T) {
	database, p, run, repo := setupTest(t)
	dispatch := "dispatch goal"
	if err := database.UpdateRunIntent(run.ID, db.RunIntent{Summary: dispatch, Source: db.RunIntentSourceAgent, Score: 1}); err != nil {
		t.Fatal(err)
	}
	run.Intent = &dispatch
	source := db.RunIntentSourceAgent
	run.IntentSource = &source

	seen := map[types.StepName]string{}
	intentStep := &adaptiveCallStep{name: types.StepIntent, fn: func(sctx *StepContext) (*StepOutcome, error) {
		seen[types.StepIntent] = sctx.UserIntent
		if sctx.ConversationDir == "" {
			t.Error("the intent step must be told where conversations are captured")
		}
		return &StepOutcome{}, database.RecordIntentReconciliation(db.IntentReconciliation{
			RunID: run.ID, RepoID: repo.ID, Branch: run.Branch, DispatchDigest: "d", ConversationID: "c",
			ConversationSHA256: "s", TurnDigestsJSON: "[]", ReconciledIntent: "reconciled goal", RecordJSON: "{}",
		})
	}}
	reviewStep := &adaptiveCallStep{name: types.StepReview, fn: func(sctx *StepContext) (*StepOutcome, error) {
		seen[types.StepReview] = sctx.UserIntent
		if sctx.IntentSource != db.RunIntentSourceAgent {
			t.Errorf("IntentSource = %q; the reconciled intent stays authoritative", sctx.IntentSource)
		}
		return &StepOutcome{}, nil
	}}
	exec := NewExecutor(database, p, nil, nil, []Step{intentStep, reviewStep}, nil)
	if err := exec.Execute(context.Background(), run, repo, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if seen[types.StepIntent] != dispatch || seen[types.StepReview] != "reconciled goal" {
		t.Fatalf("intents seen = %v", seen)
	}
	stored, _ := database.GetRun(run.ID)
	if stored.Intent == nil || *stored.Intent != dispatch {
		t.Fatal("runs.intent must keep the dispatch text")
	}
}
