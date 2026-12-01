package db

import (
	"path/filepath"
	"testing"
)

func TestIntentReconciliationRoundTripAndBranchLookup(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	repo, err := d.InsertRepo(t.TempDir(), "git@example.com:o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := d.InsertRun(repo.ID, "fm/x", "h1", "b")
	second, _ := d.InsertRun(repo.ID, "fm/x", "h2", "b")
	other, _ := d.InsertRun(repo.ID, "fm/y", "h3", "b")

	if got, err := d.GetIntentReconciliation(first.ID); err != nil || got != nil {
		t.Fatalf("empty lookup = %+v, %v", got, err)
	}
	rec := IntentReconciliation{RunID: first.ID, RepoID: repo.ID, Branch: "fm/x", DispatchDigest: "d", ConversationID: "c", ConversationSHA256: "s", TurnDigestsJSON: `["a"]`, ReconciledIntent: "goal", RecordJSON: `{}`}
	if err := d.RecordIntentReconciliation(rec); err != nil {
		t.Fatal(err)
	}
	rec.ReconciledIntent = "goal v2"
	if err := d.RecordIntentReconciliation(rec); err != nil {
		t.Fatalf("a crash-resumed step must be able to replace its record: %v", err)
	}
	got, err := d.GetIntentReconciliation(first.ID)
	if err != nil || got == nil || got.ReconciledIntent != "goal v2" || got.ReusedFromRunID != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if prev, _ := d.LatestBranchIntentReconciliation(repo.ID, "fm/x", second.ID); prev == nil || prev.RunID != first.ID {
		t.Fatalf("branch lookup = %+v", prev)
	}
	if prev, _ := d.LatestBranchIntentReconciliation(repo.ID, "fm/x", first.ID); prev != nil {
		t.Fatalf("a run must not find its own record as the previous one: %+v", prev)
	}
	if prev, _ := d.LatestBranchIntentReconciliation(repo.ID, other.Branch, other.ID); prev != nil {
		t.Fatalf("another branch's record leaked: %+v", prev)
	}
}
