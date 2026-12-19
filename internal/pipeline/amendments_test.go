package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// amended builds a one-line intent with an amendments block, the shape a
// caller that collapses its intent sends.
func amended(goal, block string) string {
	return goal + " " + amendmentsStartMarker + " " + block + " " + amendmentsEndMarker
}

func setIntent(t *testing.T, database *db.DB, runID, intent string) {
	t.Helper()
	if err := database.UpdateRunIntent(runID, db.RunIntent{Summary: intent, Source: db.RunIntentSourceAgent, Score: 1}); err != nil {
		t.Fatal(err)
	}
}

func TestEvaluateResume_IntentAmendments(t *testing.T) {
	t.Parallel()
	const s, e = amendmentsStartMarker, amendmentsEndMarker
	const head = "## Decisions These are part of the goal."
	for _, tc := range []struct {
		name, prev, next  string
		refuse            bool
		changed, replaced string
	}{
		{name: "identical", prev: amended("goal", head+" - A"), next: amended("goal", head+" - A")},
		{name: "first decision added", prev: "goal", next: amended("goal", head+" - F1 [k]: do X"), changed: head + "\n- F1 [k]: do X"},
		{name: "first decision added before a later section", prev: "goal ## Constraints - Keep codes.", next: "goal " + s + " " + head + " - A " + e + " ## Constraints - Keep codes.", changed: head + "\n- A"},
		{name: "decision appended", prev: amended("goal", head+" - A"), next: amended("goal", head+" - A - B"), changed: "- B"},
		{name: "decision revised in the middle", prev: amended("goal", head+" - A one - B old text - C"), next: amended("goal", head+" - A one - B new text - C"), changed: "- B new text", replaced: "- B old text"},
		{name: "decision withdrawn", prev: amended("goal", head+" - A - B - C"), next: amended("goal", head+" - A - C"), replaced: "- B"},
		{name: "multi-line intent", prev: "goal\n\n" + s + "\n- A\n" + e + "\n", next: "goal\n\n" + s + "\n- A\n- B\n" + e + "\n", changed: "- B"},
		{name: "goal rewritten", prev: amended("goal", "- A"), next: amended("other goal", "- A"), refuse: true},
		{name: "goal rewritten with a block change", prev: amended("goal", "- A"), next: amended("other goal", "- A - B"), refuse: true},
		{name: "goal rewritten after the block", prev: amended("goal", "- A") + " tail", next: amended("goal", "- A") + " other tail", refuse: true},
		{name: "goal rewritten without any block", prev: "goal", next: "other goal", refuse: true},
		{name: "malformed but identical", prev: "goal " + s + " - A", next: "goal " + s + " - A"},
		{name: "end marker missing", prev: "goal " + s + " - A", next: "goal " + s + " - A - B", refuse: true},
		{name: "end marker lost", prev: amended("goal", "- A"), next: "goal " + s + " - A", refuse: true},
		{name: "start marker missing", prev: "goal - A " + e, next: "goal - A - B " + e, refuse: true},
		{name: "markers reversed", prev: "goal " + e + " - A " + s, next: "goal " + e + " - B " + s, refuse: true},
		{name: "start marker duplicated", prev: "goal " + s + " " + s + " - A " + e, next: "goal " + s + " " + s + " - B " + e, refuse: true},
		{name: "two blocks", prev: amended(amended("goal", "- A"), "- B"), next: amended(amended("goal", "- A"), "- C"), refuse: true},
		{name: "malformed whitespace difference", prev: "goal " + s + " - A", next: "goal  " + s + " - A", refuse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResumeFixture(t)
			setIntent(t, f.database, f.prev.ID, tc.prev)
			setIntent(t, f.database, f.run.ID, tc.next)
			resume, reason := f.evaluate(t)
			if tc.refuse {
				if resume != nil || reason != "intent changed" {
					t.Fatalf("resume = %+v, reason %q, want a refusal with \"intent changed\"", resume, reason)
				}
				return
			}
			if resume == nil {
				t.Fatalf("refused: %s", reason)
			}
			if resume.ChangedAmendments != tc.changed || resume.ReplacedAmendments != tc.replaced {
				t.Fatalf("changed %q, replaced %q; want %q, %q", resume.ChangedAmendments, resume.ReplacedAmendments, tc.changed, tc.replaced)
			}
			if want := tc.changed != "" || tc.replaced != ""; resume.OwesAmendmentsCheck() != want || resume.IntentAmended != want {
				t.Fatalf("owes check %v, amended %v, want %v", resume.OwesAmendmentsCheck(), resume.IntentAmended, want)
			}
		})
	}
}

// Amendments a review did not get to check are owed by the next run, through
// any number of failed reviews, until one returns a verdict. A parked review
// is marked failed when the next run supersedes it, so the recorded round is
// what tells the two apart.
func TestEvaluateResume_UncheckedAmendmentsCarryForward(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newResumeFixture(t) // run 1: its review parked on intent "goal, A"
	setIntent(t, f.database, f.prev.ID, amended("goal", "- A"))
	e := &Executor{db: f.database, config: &config.Config{ResumeAfterFix: true, TrustedConfigSHA: f.run.HeadSHA}}
	identity := trustedConfigIdentity(ctx, f.dir, f.run.HeadSHA)
	if err := f.database.RecordRunResumeFacts(f.prev.ID, identity, f.skips); err != nil {
		t.Fatal(err)
	}

	// next resumes the latest run with the given intent, as the executor does,
	// then ends with its review failed; verdict says whether a round was
	// recorded first (parked, then superseded).
	run := f.run
	next := func(intent string, verdict bool) *ResumeContext {
		t.Helper()
		setIntent(t, f.database, run.ID, intent)
		run, _ = f.database.GetRun(run.ID)
		e.resume, e.resumeConfirmed = nil, false
		e.prepareResume(ctx, run, f.dir)
		if err := f.database.SetRunBaseTip(run.ID, "tip"); err != nil {
			t.Fatal(err)
		}
		e.confirmResume(ctx, run, f.dir)
		r := e.confirmedResume()
		if r == nil {
			t.Fatalf("run with intent %q did not resume", intent)
		}
		base, err := f.database.InsertStepResult(run.ID, types.StepRebase)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.database.CompleteStepWithStatus(base.ID, types.StepStatusCompleted, 0, 1, ""); err != nil {
			t.Fatal(err)
		}
		review, err := f.database.InsertStepResult(run.ID, types.StepReview)
		if err != nil {
			t.Fatal(err)
		}
		if verdict {
			findings := `{"findings":[]}`
			if _, err := f.database.InsertReviewStepRound(review.ID, 1, "initial", &findings, nil, run.HeadSHA, 1); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.database.FailStep(review.ID, "context canceled", 1); err != nil {
			t.Fatal(err)
		}
		if err := f.database.UpdateRunStatus(run.ID, types.RunCancelled); err != nil {
			t.Fatal(err)
		}
		execGit(t, f.dir, "commit", "--allow-empty", "-m", "next fix")
		if run, err = f.database.InsertRun(f.repo.ID, "feature", strings.TrimSpace(gitOutput(t, f.dir, "rev-parse", "HEAD")), "base"); err != nil {
			t.Fatal(err)
		}
		return r
	}

	if r := next(amended("goal", "- A - B"), false); r.ChangedAmendments != "- B" {
		t.Fatalf("run 2 owes %q, want B", r.ChangedAmendments)
	}
	// Run 2's review failed: B is still owed although the intent is unchanged.
	if r := next(amended("goal", "- A - B"), false); r.ChangedAmendments != "- B" || r.IntentAmended {
		t.Fatalf("run 3 owes %q (amended %v), want B on an unchanged intent", r.ChangedAmendments, r.IntentAmended)
	}
	// So did run 3's, and B was revised meanwhile: only its current text is owed.
	if r := next(amended("goal", "- A - B2 - C"), true); r.ChangedAmendments != "- B2\n- C" || r.ReplacedAmendments != "" {
		t.Fatalf("run 4 owes %q replacing %q, want B2 and C", r.ChangedAmendments, r.ReplacedAmendments)
	}
	// Run 4's review parked, then was superseded: nothing is owed.
	if r := next(amended("goal", "- A - B2 - C"), true); r.OwesAmendmentsCheck() {
		t.Fatalf("run 5 owes %q after run 4's review checked it", r.ChangedAmendments)
	}
}

// A first review that failed part-way checked no amendment at all, so the
// whole block is owed, including what was already in it.
func TestEvaluateResume_FirstReviewFailedOwesEveryAmendment(t *testing.T) {
	t.Parallel()
	f := newResumeFixture(t)
	setIntent(t, f.database, f.prev.ID, amended("goal", "- A"))
	setIntent(t, f.database, f.run.ID, amended("goal", "- A"))
	steps, err := f.database.GetStepsByRun(f.prev.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range steps {
		if step.StepName == types.StepReview {
			if err := f.database.FailStep(step.ID, "review agent timeout", 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	resume, reason := f.evaluate(t)
	if resume == nil {
		t.Fatalf("refused: %s", reason)
	}
	if resume.ChangedAmendments != "- A" {
		t.Fatalf("owed = %q, want the whole block", resume.ChangedAmendments)
	}
}

// A same-head resume carries finished steps because their inputs are
// identical. Changed amendments are an input of every step that reads the
// intent, so Review and Document run again while Lint and Test still carry.
func TestExecutor_SameHeadResumeRerunsIntentReadersWhenAmendmentsChanged(t *testing.T) {
	t.Parallel()
	for _, changed := range []bool{true, false} {
		finished := []types.StepName{types.StepLint, types.StepTest, types.StepReview, types.StepDocument}
		database, p, repo, run, dir, prevID := interruptedRunFixture(t, finished, types.StepPush, true)
		setIntent(t, database, prevID, amended("goal", "- A"))
		next := amended("goal", "- A")
		if changed {
			next = amended("goal", "- A - B")
		}
		setIntent(t, database, run.ID, next)
		run, err := database.GetRun(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		lint, test, review, document := newPassStep(types.StepLint), newPassStep(types.StepTest), newPassStep(types.StepReview), newPassStep(types.StepDocument)
		cfg := &config.Config{ResumeAfterFix: true, TrustedConfigSHA: run.HeadSHA}
		e := NewExecutor(database, p, cfg, nil, []Step{baseTipStep{tip: "tip"}, lint, test, review, document, newPassStep(types.StepPush)}, nil)
		if err := e.Execute(context.Background(), run, repo, dir); err != nil {
			t.Fatal(err)
		}
		want := 0
		if changed {
			want = 1
		}
		if lint.callCount() != 0 || test.callCount() != 0 {
			t.Fatalf("changed=%v: lint ran %d times, test %d, want both carried", changed, lint.callCount(), test.callCount())
		}
		if review.callCount() != want || document.callCount() != want {
			t.Fatalf("changed=%v: review ran %d times, document %d, want %d", changed, review.callCount(), document.callCount(), want)
		}
	}
}
