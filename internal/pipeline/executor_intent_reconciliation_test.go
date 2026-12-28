package pipeline

import (
	"context"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func convAddition(key, text string) decisions.Decision {
	return decisions.Decision{Key: key, Text: text, Source: decisions.SourceIntentConversation, Outcome: "change",
		RecordedAt: "2026-12-28T10:00:00Z", Quote: "the captain's words", Role: "captain"}
}

// The intent step adds a decision the record lacks; every later step reads the
// task text exactly as given and the one list, record first, then the addition.
func TestExecutor_LaterStepsReceiveTheTaskTextAndTheOneDecisionsList(t *testing.T) {
	database, p, run, repo := setupTest(t)
	dispatch := "dispatch goal"
	if err := database.UpdateRunIntent(run.ID, db.RunIntent{Summary: dispatch, Source: db.RunIntentSourceAgent, Score: 1}); err != nil {
		t.Fatal(err)
	}
	run.Intent = &dispatch
	source := db.RunIntentSourceAgent
	run.IntentSource = &source
	if err := database.RecordRunDecisions(run.ID, dec("a", "A")+"\n"); err != nil {
		t.Fatal(err)
	}

	intentStep := &adaptiveCallStep{name: types.StepIntent, fn: func(sctx *StepContext) (*StepOutcome, error) {
		if sctx.UserIntent != dispatch || len(sctx.Decisions.Items) != 1 {
			t.Errorf("intent step saw intent %q and %d decisions", sctx.UserIntent, len(sctx.Decisions.Items))
		}
		_, err := AppendDecisionAdditions(database, run, []decisions.Decision{convAddition("conv-1", "B")})
		return &StepOutcome{}, err
	}}
	var seen *StepContext
	reviewStep := &adaptiveCallStep{name: types.StepReview, fn: func(sctx *StepContext) (*StepOutcome, error) {
		seen = sctx
		return &StepOutcome{}, nil
	}}
	exec := NewExecutor(database, p, nil, nil, []Step{intentStep, reviewStep}, nil)
	if err := exec.Execute(context.Background(), run, repo, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if seen == nil || seen.UserIntent != dispatch || seen.IntentSource != db.RunIntentSourceAgent {
		t.Fatalf("review saw intent %+v; the task text must reach it as given", seen)
	}
	if got := keyString(seen.Decisions.Items); got != "a,conv-1" {
		t.Fatalf("review saw decisions %q, want the record then the addition", got)
	}
	stored, _ := database.GetRun(run.ID)
	if stored.Intent == nil || *stored.Intent != dispatch {
		t.Fatal("runs.intent must keep the dispatch text")
	}
}
