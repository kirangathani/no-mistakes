package db

import (
	"errors"
	"sync"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

func seedDecisionRun(t *testing.T, d *DB) (*Run, *StepResult) {
	t.Helper()
	repo, err := d.InsertRepo(t.TempDir(), "https://example.invalid/repo", "main")
	if err != nil {
		t.Fatal(err)
	}
	run, err := d.InsertRun(repo.ID, "feature", "head", "base")
	if err != nil {
		t.Fatal(err)
	}
	sr, err := d.InsertStepResult(run.ID, types.StepReview)
	if err != nil {
		t.Fatal(err)
	}
	return run, sr
}

func set(key, body string) DecisionChangeInput {
	return DecisionChangeInput{Key: key, Kind: DecisionChangeSet, Body: body}
}

func TestStoreDecisionChanges_VersionsPerKeyAndIdenticalResendIsANoOp(t *testing.T) {
	d := openTestDB(t)
	run, _ := seedDecisionRun(t, d)

	stored, status, err := d.StoreDecisionChanges(run.ID, []DecisionChangeInput{set("a", "A1"), set("b", "B1")})
	if err != nil || len(stored) != 2 || stored[0].Version != 1 || stored[1].Version != 1 || status != types.RunPending {
		t.Fatalf("first store = %+v, %s, %v", stored, status, err)
	}
	stored, _, err = d.StoreDecisionChanges(run.ID, []DecisionChangeInput{set("a", "A1"), set("b", "B1")})
	if err != nil || len(stored) != 0 {
		t.Fatalf("identical resend stored %+v, %v", stored, err)
	}
	stored, _, err = d.StoreDecisionChanges(run.ID, []DecisionChangeInput{set("a", "A2")})
	if err != nil || len(stored) != 1 || stored[0].Version != 2 {
		t.Fatalf("changed key stored %+v, %v", stored, err)
	}
	stored, _, _ = d.StoreDecisionChanges(run.ID, []DecisionChangeInput{{Key: "a", Kind: DecisionChangeWithdraw, Body: "A2"}})
	if len(stored) != 1 || stored[0].Version != 3 {
		t.Fatalf("withdraw stored %+v", stored)
	}
	all, _ := d.DecisionChanges(run.ID)
	if len(all) != 4 {
		t.Fatalf("all = %+v", all)
	}
}

func TestPendingDecisionChanges_OnlyTheLatestVersionWithoutItsOwnVerdict(t *testing.T) {
	d := openTestDB(t)
	run, _ := seedDecisionRun(t, d)
	_, _, _ = d.StoreDecisionChanges(run.ID, []DecisionChangeInput{set("a", "A1"), set("b", "B1")})

	// A verdict on a version nobody stored is ignored.
	if got, _ := d.RecordDecisionVerdicts(run.ID, []DecisionVerdict{{Key: "a", Version: 9, Verdict: DecisionVerdictUnaffected, Reason: "x"}}); len(got) != 0 {
		t.Fatalf("recorded a verdict for an unknown version: %+v", got)
	}
	if got, _ := d.RecordDecisionVerdicts(run.ID, []DecisionVerdict{{Key: "a", Version: 1, Verdict: DecisionVerdictUnaffected, Reason: "x"}}); len(got) != 1 {
		t.Fatalf("verdict not recorded: %+v", got)
	}
	pending, _ := d.PendingDecisionChanges(run.ID)
	if len(pending) != 1 || pending[0].Key != "b" {
		t.Fatalf("pending = %+v", pending)
	}

	// A newer version of a judged key is pending again: the old verdict does
	// not cover it. A superseded unjudged version needs nothing of its own.
	_, _, _ = d.StoreDecisionChanges(run.ID, []DecisionChangeInput{set("a", "A2"), set("b", "B2")})
	pending, _ = d.PendingDecisionChanges(run.ID)
	if len(pending) != 2 || pending[0].Version != 2 || pending[1].Version != 2 {
		t.Fatalf("pending after new versions = %+v", pending)
	}
	_, _ = d.RecordDecisionVerdicts(run.ID, []DecisionVerdict{{Key: "a", Version: 2, Verdict: DecisionVerdictNeedsChange, Reason: "y"}, {Key: "b", Version: 2, Verdict: DecisionVerdictUnaffected, Reason: "z"}})
	if pending, _ = d.PendingDecisionChanges(run.ID); len(pending) != 0 {
		t.Fatalf("pending after verdicts = %+v", pending)
	}
	// The first verdict on a version stands.
	if got, _ := d.RecordDecisionVerdicts(run.ID, []DecisionVerdict{{Key: "a", Version: 2, Verdict: DecisionVerdictUnaffected, Reason: "late"}}); len(got) != 0 {
		t.Fatalf("a second verdict replaced the first: %+v", got)
	}
}

func TestCompleteReviewStep_RefusesWhileADecisionChangeIsPending(t *testing.T) {
	d := openTestDB(t)
	run, sr := seedDecisionRun(t, d)
	_, _, _ = d.StoreDecisionChanges(run.ID, []DecisionChangeInput{set("a", "A1")})
	if err := d.CompleteReviewStep(sr.ID, run.ID, "head", 0, 1, ""); !errors.Is(err, ErrDecisionChangesPending) {
		t.Fatalf("complete with a pending change = %v", err)
	}
	if got, _ := d.GetStepResult(sr.ID); got.Status == types.StepStatusCompleted {
		t.Fatal("review completed with a pending change")
	}
	_, _ = d.RecordDecisionVerdicts(run.ID, []DecisionVerdict{{Key: "a", Version: 1, Verdict: DecisionVerdictUnaffected, Reason: "x"}})
	if err := d.CompleteReviewStep(sr.ID, run.ID, "head", 0, 1, ""); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteRunUnlessDecisionsPending(run.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, _, _ = d.StoreDecisionChanges(run.ID, []DecisionChangeInput{set("a", "A2")})
	if ok, _ := d.ReopenCompletedRun(run.ID); !ok {
		t.Fatal("completed run not reopened")
	}
	if err := d.CompleteRunUnlessDecisionsPending(run.ID, ""); !errors.Is(err, ErrDecisionChangesPending) {
		t.Fatalf("run completed with a pending change: %v", err)
	}
}

// The completion boundary: a change stored concurrently with Review's
// completion is either seen by the completion (which refuses) or stored after
// it (the run reads completed review in the same transaction it stores in).
// Run under -race.
func TestCompleteReviewStep_RaceWithAStoredChangeLeavesNoneBetween(t *testing.T) {
	for i := 0; i < 40; i++ {
		d := openTestDB(t)
		run, sr := seedDecisionRun(t, d)
		var wg sync.WaitGroup
		var completeErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			completeErr = d.CompleteReviewStep(sr.ID, run.ID, "head", 0, 1, "")
		}()
		go func() {
			defer wg.Done()
			_, _, _ = d.StoreDecisionChanges(run.ID, []DecisionChangeInput{set("a", "A1")})
		}()
		wg.Wait()
		step, _ := d.GetStepResult(sr.ID)
		completed := step.Status == types.StepStatusCompleted
		if completed == (completeErr != nil) {
			t.Fatalf("status %s with error %v", step.Status, completeErr)
		}
		if !completed && !errors.Is(completeErr, ErrDecisionChangesPending) {
			t.Fatalf("refused for the wrong reason: %v", completeErr)
		}
		// Either way the change is pending, and only a completed review
		// leaves it to the after-Review path.
		if pending, _ := d.PendingDecisionChanges(run.ID); len(pending) != 1 {
			t.Fatalf("pending = %+v", pending)
		}
	}
}
