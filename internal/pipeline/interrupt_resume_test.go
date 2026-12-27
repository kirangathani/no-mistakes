package pipeline

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// baseTipStep stands in for the base check: it records the base tip the
// resume fence compares.
type baseTipStep struct{ tip string }

func (b baseTipStep) Name() types.StepName { return types.StepRebase }
func (b baseTipStep) Execute(sctx *StepContext) (*StepOutcome, error) {
	return &StepOutcome{}, sctx.DB.SetRunBaseTip(sctx.Run.ID, b.tip)
}

// resumeRecorder records the resume each execution saw.
type resumeRecorder struct {
	name types.StepName
	seen []*ResumeContext
}

func (r *resumeRecorder) Name() types.StepName { return r.name }
func (r *resumeRecorder) Execute(sctx *StepContext) (*StepOutcome, error) {
	r.seen = append(r.seen, sctx.Resume)
	return &StepOutcome{}, nil
}

// interruptedRunFixture records a previous run on head that finished the
// given steps and was interrupted at interrupted, plus a new run on the same
// head.
func interruptedRunFixture(t *testing.T, finished []types.StepName, interrupted types.StepName, approvedHead bool) (*db.DB, *paths.Paths, *db.Repo, *db.Run, string, string) {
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
	for _, name := range append([]types.StepName{types.StepRebase}, finished...) {
		sr, err := database.InsertStepResult(prev.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.CompleteStepWithStatus(sr.ID, types.StepStatusCompleted, 0, 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	sr, err := database.InsertStepResult(prev.ID, interrupted)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.FailStep(sr.ID, "the network did not return", 1); err != nil {
		t.Fatal(err)
	}
	if approvedHead {
		if err := database.UpdateRunReviewApprovedHeadSHA(prev.ID, head); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.UpdateRunStatus(prev.ID, types.RunFailed); err != nil {
		t.Fatal(err)
	}
	skips := encodeSkips(nil)
	if err := database.RecordRunResumeFacts(prev.ID, trustedConfigIdentity(context.Background(), dir, head), skips); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunBaseTip(prev.ID, "tip"); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunInterruptedStep(prev.ID, string(interrupted)); err != nil {
		t.Fatal(err)
	}
	run, err := database.InsertRun(repo.ID, "feature", head, "base")
	if err != nil {
		t.Fatal(err)
	}
	return database, p, repo, run, dir, prev.ID
}

// R23 / NM-I3: a new run on the same head as a run interrupted at Review
// re-runs the base check, carries every step that run finished, and starts
// Review with the interrupted run's progress.
func TestExecutor_SameHeadResumeCarriesFinishedStepsAndResumesTheInterruptedOne(t *testing.T) {
	t.Parallel()
	database, p, repo, run, dir, prevID := interruptedRunFixture(t, []types.StepName{types.StepLint, types.StepTest}, types.StepReview, false)
	lint, test := newPassStep(types.StepLint), newPassStep(types.StepTest)
	review := &resumeRecorder{name: types.StepReview}
	cfg := &config.Config{ResumeAfterFix: true, TrustedConfigSHA: run.HeadSHA}
	e := NewExecutor(database, p, cfg, nil, []Step{baseTipStep{tip: "tip"}, lint, test, review}, nil)
	if err := e.Execute(context.Background(), run, repo, dir); err != nil {
		t.Fatal(err)
	}
	if lint.callCount() != 0 || test.callCount() != 0 {
		t.Fatalf("finished steps re-ran: lint %d, test %d", lint.callCount(), test.callCount())
	}
	if len(review.seen) != 1 || review.seen[0] == nil || review.seen[0].InterruptedStep != types.StepReview || review.seen[0].FromRunID != prevID {
		t.Fatalf("review did not resume the interrupted run: %+v", review.seen)
	}
	steps, err := database.GetStepsByRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.Status != types.StepStatusCompleted {
			t.Fatalf("step %s = %s, want completed", s.StepName, s.Status)
		}
	}
}

// A carried Review keeps its approved head, which Push requires; without
// one recorded it is not carried and runs again.
func TestExecutor_SameHeadResumeCarriesReviewOnlyWithItsApprovedHead(t *testing.T) {
	t.Parallel()
	for _, approved := range []bool{true, false} {
		database, p, repo, run, dir, _ := interruptedRunFixture(t, []types.StepName{types.StepReview}, types.StepDocument, approved)
		review := newPassStep(types.StepReview)
		cfg := &config.Config{ResumeAfterFix: true, TrustedConfigSHA: run.HeadSHA}
		e := NewExecutor(database, p, cfg, nil, []Step{baseTipStep{tip: "tip"}, review, newPassStep(types.StepDocument)}, nil)
		if err := e.Execute(context.Background(), run, repo, dir); err != nil {
			t.Fatal(err)
		}
		wantCalls := 1
		if approved {
			wantCalls = 0
		}
		if review.callCount() != wantCalls {
			t.Fatalf("approved=%v: review ran %d times, want %d", approved, review.callCount(), wantCalls)
		}
		got, err := database.GetRun(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if approved && (got.ReviewApprovedHeadSHA == nil || *got.ReviewApprovedHeadSHA != run.HeadSHA) {
			t.Fatalf("carried review lost its approved head: %v", got.ReviewApprovedHeadSHA)
		}
	}
}

// A moved base drops the same-head resume like any other.
func TestExecutor_SameHeadResumeDropsWhenTheBaseMoved(t *testing.T) {
	t.Parallel()
	database, p, repo, run, dir, _ := interruptedRunFixture(t, []types.StepName{types.StepLint}, types.StepReview, false)
	lint := newPassStep(types.StepLint)
	cfg := &config.Config{ResumeAfterFix: true, TrustedConfigSHA: run.HeadSHA}
	e := NewExecutor(database, p, cfg, nil, []Step{baseTipStep{tip: "moved"}, lint, newPassStep(types.StepReview)}, nil)
	if err := e.Execute(context.Background(), run, repo, dir); err != nil {
		t.Fatal(err)
	}
	if lint.callCount() != 1 {
		t.Fatalf("lint ran %d times after the base moved, want 1", lint.callCount())
	}
}

// A daemon restart records the step each active run was running.
func TestMarkActiveRunsInterruptedRecordsTheRunningStep(t *testing.T) {
	t.Parallel()
	database, _, run, _ := setupTest(t)
	if err := database.RecordRunResumeFacts(run.ID, "trusted", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	sr, err := database.InsertStepResult(run.ID, types.StepReview)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.StartStep(sr.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkActiveRunsInterrupted(nil); err != nil {
		t.Fatal(err)
	}
	facts, err := database.GetRunResumeFacts(run.ID)
	if err != nil || facts == nil || facts.InterruptedStep != string(types.StepReview) {
		t.Fatalf("facts = %+v, %v", facts, err)
	}
}
