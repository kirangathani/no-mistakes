package db

import (
	"testing"
	"time"
)

// setIDClock replaces newID's clock until the test ends.
func setIDClock(t *testing.T, now func() time.Time) {
	t.Helper()
	entropyMu.Lock()
	saved := idClock
	idClock = now
	entropyMu.Unlock()
	t.Cleanup(func() {
		entropyMu.Lock()
		idClock = saved
		entropyMu.Unlock()
	})
}

// A wall clock that steps backwards between two inserts (seen on WSL, where
// the clock was stepped back 38 times in half an hour) must not order the
// newer run before the older one: GetPreviousRun reads that order, and
// TestConfirmResume_DropsTheResumeWhenTheBaseMoved once failed with "no
// previous run" exactly this way.
func TestGetPreviousRunSurvivesABackwardClockStep(t *testing.T) {
	d := openTestDB(t)
	repo, err := d.InsertRepo("/work/repo", "https://example.com/repo.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	setIDClock(t, func() time.Time { return base })
	prev, err := d.InsertRun(repo.ID, "feature", "old", "base")
	if err != nil {
		t.Fatal(err)
	}
	setIDClock(t, func() time.Time { return base.Add(-5 * time.Second) })
	run, err := d.InsertRun(repo.ID, "feature", "new", "base")
	if err != nil {
		t.Fatal(err)
	}
	if run.ID <= prev.ID {
		t.Fatalf("the run inserted after a backward clock step sorts first: %s <= %s", run.ID, prev.ID)
	}
	got, err := d.GetPreviousRun(repo.ID, "feature", run.ID)
	if err != nil || got == nil || got.ID != prev.ID {
		t.Fatalf("previous run = %+v, %v; want %s", got, err, prev.ID)
	}
}
