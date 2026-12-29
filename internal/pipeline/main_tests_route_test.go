package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/maintests"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// The direct route past Test (main_tests_route.go). steps/test_main_test.go
// owns the Test step's side, steps/deepreview/main_tests_test.go Review's.

var routeBlob = strings.Repeat("c", 40)

type routeFixture struct {
	db     *db.DB
	p      *paths.Paths
	repo   *db.Repo
	dir    string
	head   string
	prevID string
}

// stoppedRunFixture records a run on head whose branch tests passed and whose
// Test stopped with maintests.Flag on old test "beta", against base tip "tip".
func stoppedRunFixture(t *testing.T) routeFixture {
	t.Helper()
	dir := t.TempDir()
	initGitRepo(t, dir)
	head := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	p := paths.WithRoot(t.TempDir())
	if err := p.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(p.Root(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	repo, err := database.InsertRepo(dir, "https://example.com/o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	prev, err := database.InsertRun(repo.ID, "feature", head, "base")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []types.StepName{types.StepRebase, types.StepLint} {
		sr, _ := database.InsertStepResult(prev.ID, name)
		if err := database.CompleteStepWithStatus(sr.ID, types.StepStatusCompleted, 0, 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	test, _ := database.InsertStepResult(prev.ID, types.StepTest)
	stopped, _ := json.Marshal(types.Findings{
		Items:          []types.Finding{{Severity: "error", Action: "auto-fix", Category: types.FindingCategoryOldMainTest, File: "tests/x.test.sh", Description: "beta missing"}},
		TestingSummary: "Unit tests passed.",
		Verdict:        types.TestVerdictNoGo,
	})
	if err := database.SetStepFindings(test.ID, string(stopped)); err != nil {
		t.Fatal(err)
	}
	if err := database.FailStep(test.ID, maintests.Flag+": ...", 1); err != nil {
		t.Fatal(err)
	}
	rec := maintests.Record{Version: 1, RunID: prev.ID, Head: head, BaseTip: "tip", BranchTestsPassed: true, Tests: []types.MainTest{
		{File: "tests/x.test.sh", Name: "alpha", Status: maintests.StatusPass, MainBlob: routeBlob},
		{File: "tests/x.test.sh", Name: "beta", Status: maintests.StatusMissing, MainBlob: routeBlob},
	}}
	raw, _ := json.Marshal(rec)
	if err := database.PutMainTestRecord(prev.ID, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateRunStatus(prev.ID, types.RunFailed); err != nil {
		t.Fatal(err)
	}
	if err := database.RecordRunResumeFacts(prev.ID, trustedConfigIdentity(context.Background(), dir, head), encodeSkips(nil)); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunBaseTip(prev.ID, "tip"); err != nil {
		t.Fatal(err)
	}
	return routeFixture{db: database, p: p, repo: repo, dir: dir, head: head, prevID: prev.ID}
}

// newRun starts the next run on head with the given overrides.
func (f routeFixture) newRun(t *testing.T, head string, ovs ...types.MainTestOverride) *db.Run {
	t.Helper()
	run, err := f.db.InsertRun(f.repo.ID, "feature", head, "base")
	if err != nil {
		t.Fatal(err)
	}
	intent := "a strain carries several constructs"
	run.Intent = &intent
	if err := f.db.RecordRunMainTestOverrides(run.ID, string(maintests.EncodeOverrides(ovs))); err != nil {
		t.Fatal(err)
	}
	return run
}

func betaOverride() types.MainTestOverride {
	return types.MainTestOverride{File: "tests/x.test.sh", Name: "beta", Status: "missing", MainBlob: routeBlob, Reason: "beta asserted one construct", Task: "several constructs"}
}

func (f routeFixture) execute(t *testing.T, run *db.Run, tip string) (lint, test, review *mockStep) {
	t.Helper()
	lint, test, review = newPassStep(types.StepLint), newPassStep(types.StepTest), newPassStep(types.StepReview)
	cfg := &config.Config{ResumeAfterFix: true, TrustedConfigSHA: f.head}
	e := NewExecutor(f.db, f.p, cfg, nil, []Step{baseTipStep{tip: tip}, lint, test, review}, nil)
	if err := e.Execute(context.Background(), run, f.repo, f.dir); err != nil {
		t.Fatal(err)
	}
	return lint, test, review
}

func stepStatus(t *testing.T, d *db.DB, runID string, name types.StepName) *db.StepResult {
	t.Helper()
	steps, err := d.GetStepsByRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.StepName == name {
			return s
		}
	}
	t.Fatalf("no %s step", name)
	return nil
}

// Same head, same base tip, branch tests passed, every stopped-on old test
// overridden: Lint and Test are carried, no test command runs, Review runs,
// and the run's record carries the override for Review to judge.
func TestMainTestsRoute_GoesStraightToReview(t *testing.T) {
	t.Parallel()
	f := stoppedRunFixture(t)
	run := f.newRun(t, f.head, betaOverride())
	lint, test, review := f.execute(t, run, "tip")
	if lint.callCount() != 0 || test.callCount() != 0 || review.callCount() != 1 {
		t.Fatalf("lint %d, test %d, review %d: want Lint and Test carried and Review run", lint.callCount(), test.callCount(), review.callCount())
	}
	sr := stepStatus(t, f.db, run.ID, types.StepTest)
	if sr.Status != types.StepStatusCompleted || sr.FindingsJSON == nil || !strings.Contains(*sr.FindingsJSON, "no test ran again") {
		t.Fatalf("Test = %+v", sr)
	}
	pending, err := f.db.PendingMainTestOverrides(run.ID)
	if err != nil || len(pending) != 1 || pending[0].Name != "beta" {
		t.Fatalf("pending = %+v, %v, want beta awaiting Review", pending, err)
	}
}

// The base moving closes the route: Test runs.
func TestMainTestsRoute_AMovedBaseClosesIt(t *testing.T) {
	t.Parallel()
	f := stoppedRunFixture(t)
	run := f.newRun(t, f.head, betaOverride())
	_, test, _ := f.execute(t, run, "moved-tip")
	if test.callCount() != 1 {
		t.Fatalf("test ran %d time(s), want once on a moved base", test.callCount())
	}
}

// A code change is a new head: the route is closed and today's rules apply.
func TestMainTestsRoute_ACodeChangeClosesIt(t *testing.T) {
	t.Parallel()
	f := stoppedRunFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, "code.txt"), []byte("fix\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, f.dir, "add", "-A")
	gitOutput(t, f.dir, "commit", "-q", "-m", "fix")
	newHead := strings.TrimSpace(gitOutput(t, f.dir, "rev-parse", "HEAD"))
	run := f.newRun(t, newHead, betaOverride())
	_, test, _ := f.execute(t, run, "tip")
	if test.callCount() != 1 {
		t.Fatalf("test ran %d time(s), want once after a code change", test.callCount())
	}
}

// Overrides that leave a stopped-on test uncovered, or one that is refused,
// close the route.
func TestMainTestsRoute_IncompleteOrRefusedOverridesCloseIt(t *testing.T) {
	t.Parallel()
	for name, ovs := range map[string][]types.MainTestOverride{
		"none":     nil,
		"refused":  {betaOverride(), {File: "tests/x.test.sh", Name: "alpha", Status: "failing", MainBlob: routeBlob, Reason: "r", Task: "several constructs"}},
		"void":     {{File: "tests/x.test.sh", Name: "beta", Status: "missing", MainBlob: strings.Repeat("d", 40), Reason: "r", Task: "several constructs"}},
		"bad cite": {{File: "tests/x.test.sh", Name: "beta", Status: "missing", MainBlob: routeBlob, Reason: "r", Task: "words nobody wrote"}},
	} {
		f := stoppedRunFixture(t)
		run := f.newRun(t, f.head, ovs...)
		_, test, _ := f.execute(t, run, "tip")
		if test.callCount() != 1 {
			t.Fatalf("%s: test ran %d time(s), want once", name, test.callCount())
		}
	}
}

// A run interrupted on the direct route (daemon restart at Review) resumes on
// the same head carrying Test and its record, so Review still judges the
// override.
func TestMainTestsRoute_SurvivesAnInterruptedReview(t *testing.T) {
	t.Parallel()
	f := stoppedRunFixture(t)
	run := f.newRun(t, f.head, betaOverride())
	f.execute(t, run, "tip")
	if err := f.db.UpdateRunStatus(run.ID, types.RunFailed); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetRunInterruptedStep(run.ID, string(types.StepReview)); err != nil {
		t.Fatal(err)
	}
	rev := stepStatus(t, f.db, run.ID, types.StepReview)
	if err := f.db.UpdateStepStatus(rev.ID, types.StepStatusFailed); err != nil {
		t.Fatal(err)
	}
	next, err := f.db.InsertRun(f.repo.ID, "feature", f.head, "base")
	if err != nil {
		t.Fatal(err)
	}
	_, test, review := f.execute(t, next, "tip")
	if test.callCount() != 0 || review.callCount() != 1 {
		t.Fatalf("test %d, review %d: want Test carried and Review run", test.callCount(), review.callCount())
	}
	pending, err := f.db.PendingMainTestOverrides(next.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %+v, %v: the resumed run lost the override Review must judge", pending, err)
	}
}

// A run interrupted after its Review judged the overrides carries Review on
// the same head with those verdicts, so Review's completion does not refuse.
func TestMainTestsRoute_ACarriedReviewCarriesItsVerdicts(t *testing.T) {
	t.Parallel()
	f := stoppedRunFixture(t)
	run := f.newRun(t, f.head, betaOverride())
	f.execute(t, run, "tip")
	if _, err := f.db.RecordMainTestVerdicts(run.ID, []db.MainTestVerdict{{File: "tests/x.test.sh", Name: "beta", Status: "missing", MainBlob: routeBlob, Verdict: "approved", Reason: "the task changes it"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.UpdateRunReviewApprovedHeadSHA(run.ID, f.head); err != nil {
		t.Fatal(err)
	}
	if err := f.db.UpdateRunStatus(run.ID, types.RunFailed); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetRunInterruptedStep(run.ID, string(types.StepDocument)); err != nil {
		t.Fatal(err)
	}
	next, err := f.db.InsertRun(f.repo.ID, "feature", f.head, "base")
	if err != nil {
		t.Fatal(err)
	}
	review, doc := newPassStep(types.StepReview), newPassStep(types.StepDocument)
	cfg := &config.Config{ResumeAfterFix: true, TrustedConfigSHA: f.head}
	e := NewExecutor(f.db, f.p, cfg, nil, []Step{baseTipStep{tip: "tip"}, newPassStep(types.StepLint), newPassStep(types.StepTest), review, doc}, nil)
	if err := e.Execute(context.Background(), next, f.repo, f.dir); err != nil {
		t.Fatal(err)
	}
	if review.callCount() != 0 || doc.callCount() != 1 {
		t.Fatalf("review %d, document %d: want Review carried and Document run", review.callCount(), doc.callCount())
	}
	if pending, err := f.db.PendingMainTestOverrides(next.ID); err != nil || len(pending) != 0 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
}

// mergingStep is a Merge step that merged the base: it records tip and moves
// the run's head to merged.
type mergingStep struct{ tip, merged string }

func (m mergingStep) Name() types.StepName { return types.StepRebase }
func (m mergingStep) Execute(sctx *StepContext) (*StepOutcome, error) {
	sctx.Run.HeadSHA = m.merged
	if err := sctx.DB.UpdateRunHeadSHA(sctx.Run.ID, m.merged); err != nil {
		return nil, err
	}
	return &StepOutcome{}, sctx.DB.SetRunBaseTip(sctx.Run.ID, m.tip)
}

// A head the Merge step moved closes the route, even on the same base tip:
// the old tests ran against another commit.
func TestMainTestsRoute_AHeadTheMergeStepMovedClosesIt(t *testing.T) {
	t.Parallel()
	f := stoppedRunFixture(t)
	run := f.newRun(t, f.head, betaOverride())
	test := newPassStep(types.StepTest)
	cfg := &config.Config{ResumeAfterFix: true, TrustedConfigSHA: f.head}
	e := NewExecutor(f.db, f.p, cfg, nil, []Step{mergingStep{tip: "tip", merged: "merged-head"}, newPassStep(types.StepLint), test, newPassStep(types.StepReview)}, nil)
	if err := e.Execute(context.Background(), run, f.repo, f.dir); err != nil {
		t.Fatal(err)
	}
	if test.callCount() != 1 {
		t.Fatalf("test ran %d time(s), want once on a moved head", test.callCount())
	}
}
