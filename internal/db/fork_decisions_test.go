package db

import (
	"path/filepath"
	"testing"
)

// A run's additions are found by the next run on the same branch only, newest
// earlier run first.
func TestDecisionAdditionsAreFoundByTheBranchsNextRun(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	repo, err := d.InsertRepo(t.TempDir(), "https://example.com/o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := d.InsertRun(repo.ID, "fm/x", "h1", "b")
	second, _ := d.InsertRun(repo.ID, "fm/x", "h2", "b")
	third, _ := d.InsertRun(repo.ID, "fm/x", "h3", "b")
	other, _ := d.InsertRun(repo.ID, "fm/y", "h4", "b")
	if body, err := d.LatestBranchDecisionAdditions(repo.ID, "fm/x", third.ID); err != nil || body != "" {
		t.Fatalf("empty lookup = %q, %v", body, err)
	}
	if err := d.SetRunDecisionAdditions(first.ID, repo.ID, "fm/x", "one\n"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetRunDecisionAdditions(second.ID, repo.ID, "fm/x", "one\ntwo\n"); err != nil {
		t.Fatal(err)
	}
	if body, _ := d.LatestBranchDecisionAdditions(repo.ID, "fm/x", third.ID); body != "one\ntwo\n" {
		t.Fatalf("latest = %q, want the newest earlier run's", body)
	}
	if body, _ := d.LatestBranchDecisionAdditions(repo.ID, "fm/x", second.ID); body != "one\n" {
		t.Fatalf("latest before the second run = %q", body)
	}
	if body, _ := d.LatestBranchDecisionAdditions(repo.ID, "fm/y", other.ID); body != "" {
		t.Fatalf("another branch's additions leaked: %q", body)
	}
	if body, _ := d.GetRunDecisionAdditions(second.ID); body != "one\ntwo\n" {
		t.Fatalf("own = %q", body)
	}
}
