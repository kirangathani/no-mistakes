package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// dec is one decisions line; decs joins them into a file body.
func dec(key, text string) string {
	return `{"key":"` + key + `","text":"` + text + `","source":"gate","outcome":"change","finding":"","recorded_at":"2026-12-26T10:00:00Z"}`
}

func decs(lines ...string) string { return strings.Join(lines, "\n") }

func setDecisions(t *testing.T, database *db.DB, runID, body string) {
	t.Helper()
	if err := database.RecordRunDecisions(runID, body); err != nil {
		t.Fatal(err)
	}
}

func setIntent(t *testing.T, database *db.DB, runID, intent string) {
	t.Helper()
	if err := database.UpdateRunIntent(runID, db.RunIntent{Summary: intent, Source: db.RunIntentSourceAgent, Score: 1}); err != nil {
		t.Fatal(err)
	}
}

func keyString(items []decisions.Decision) string {
	out := make([]string, len(items))
	for i, d := range items {
		out[i] = d.Key
	}
	return strings.Join(out, ",")
}

// The resume refuses neither a changed --intent nor changed decisions: the
// decisions diff and a changed task text are what the resumed review checks
// against the whole branch (captain, 2026-12-28: "New code + goal check").
func TestEvaluateResume_Decisions(t *testing.T) {
	t.Parallel()
	none := "\x00none" // the run was started without --decisions
	for _, tc := range []struct {
		name, prevIntent, intent  string
		prev, cur                 string
		intentOwed                bool
		added, changed, withdrawn string
		changedSincePrev          bool
	}{
		{name: "decisions unchanged", prev: decs(dec("a", "A")), cur: decs(dec("a", "A"))},
		{name: "first decision added", prev: "", cur: decs(dec("a", "A")), added: "a", changedSincePrev: true},
		{name: "first decision on a run that had no channel", prev: none, cur: decs(dec("a", "A")), added: "a", changedSincePrev: true},
		{name: "decision appended", prev: decs(dec("a", "A")), cur: decs(dec("a", "A"), dec("b", "B")), added: "b", changedSincePrev: true},
		{name: "decision text changed", prev: decs(dec("a", "A"), dec("b", "B")), cur: decs(dec("a", "A"), dec("b", "B2")), changed: "b", changedSincePrev: true},
		{name: "decision withdrawn", prev: decs(dec("a", "A"), dec("b", "B")), cur: decs(dec("a", "A")), withdrawn: "b", changedSincePrev: true},
		{name: "every decision withdrawn, file still supplied", prev: decs(dec("a", "A")), cur: "", withdrawn: "a", changedSincePrev: true},
		{name: "flag omitted owes nothing", prev: decs(dec("a", "A")), cur: none, changedSincePrev: true},
		{name: "both omitted", prev: none, cur: none},
		{name: "task text changed", prevIntent: "goal", intent: "other goal", prev: decs(dec("a", "A")), cur: decs(dec("a", "A")), intentOwed: true},
		{name: "task text unchanged", prevIntent: "goal", intent: "goal", prev: decs(dec("a", "A")), cur: decs(dec("a", "A"))},
		{name: "task text changed with the decisions", prevIntent: "goal", intent: "other goal", prev: decs(dec("a", "A")), cur: decs(dec("a", "A"), dec("b", "B")), added: "b", changedSincePrev: true, intentOwed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResumeFixture(t)
			if tc.prevIntent != "" {
				setIntent(t, f.database, f.prev.ID, tc.prevIntent)
				setIntent(t, f.database, f.run.ID, tc.intent)
			}
			if tc.prev != none {
				setDecisions(t, f.database, f.prev.ID, tc.prev)
			}
			if tc.cur != none {
				setDecisions(t, f.database, f.run.ID, tc.cur)
			}
			resume, reason := f.evaluate(t)
			if resume == nil {
				t.Fatalf("refused: %s", reason)
			}
			if resume.OwesIntentCheck() != tc.intentOwed || resume.IntentChanged != tc.intentOwed {
				t.Fatalf("intent owed/changed = %v/%v, want %v", resume.OwesIntentCheck(), resume.IntentChanged, tc.intentOwed)
			}
			d := resume.DecisionsDiff
			got := [3]string{keyString(d.Added), keyString(d.Changed), keyString(d.Withdrawn)}
			if got != [3]string{tc.added, tc.changed, tc.withdrawn} {
				t.Fatalf("diff added/changed/withdrawn = %q, want %q", got, [3]string{tc.added, tc.changed, tc.withdrawn})
			}
			if resume.DecisionsChanged != tc.changedSincePrev {
				t.Fatalf("DecisionsChanged = %v, want %v", resume.DecisionsChanged, tc.changedSincePrev)
			}
			if resume.OwesDecisionsCheck() != (got != [3]string{}) {
				t.Fatalf("OwesDecisionsCheck = %v with diff %q", resume.OwesDecisionsCheck(), got)
			}
		})
	}
}

// Decisions a review did not get to check are owed by the next run, through
// any number of failed reviews, until one returns a verdict. A parked review
// is marked failed when the next run supersedes it, so the recorded round is
// what tells the two apart.
func TestEvaluateResume_UncheckedDecisionsCarryForward(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newResumeFixture(t) // run 1: its review parked with decision a
	setDecisions(t, f.database, f.prev.ID, decs(dec("a", "A")))
	e := &Executor{db: f.database, config: &config.Config{ResumeAfterFix: true, TrustedConfigSHA: f.run.HeadSHA}}
	if err := f.database.RecordRunResumeFacts(f.prev.ID, trustedConfigIdentity(ctx, f.dir, f.run.HeadSHA), f.skips); err != nil {
		t.Fatal(err)
	}

	// next resumes the latest run with the given decisions, as the executor
	// does, then ends with its review failed; verdict says whether a round was
	// recorded first (parked, then superseded).
	run := f.run
	next := func(body string, verdict bool) *ResumeContext {
		t.Helper()
		setDecisions(t, f.database, run.ID, body)
		e.resume, e.resumeConfirmed = nil, false
		e.prepareResume(ctx, run, f.dir)
		if err := f.database.SetRunBaseTip(run.ID, "tip"); err != nil {
			t.Fatal(err)
		}
		e.confirmResume(ctx, run, f.dir)
		r := e.confirmedResume()
		if r == nil {
			t.Fatal("run did not resume")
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

	if r := next(decs(dec("a", "A"), dec("b", "B")), false); keyString(r.DecisionsDiff.Added) != "b" {
		t.Fatalf("run 2 owes %+v, want b", r.DecisionsDiff)
	}
	// Run 2's review failed: b is still owed although the decisions are unchanged.
	if r := next(decs(dec("a", "A"), dec("b", "B")), false); keyString(r.DecisionsDiff.Added) != "b" || r.DecisionsChanged {
		t.Fatalf("run 3 owes %+v (changed %v), want b on unchanged decisions", r.DecisionsDiff, r.DecisionsChanged)
	}
	// So did run 3's, and b was revised meanwhile: only its current text is owed.
	if r := next(decs(dec("a", "A"), dec("b", "B2"), dec("c", "C")), true); keyString(r.DecisionsDiff.Added) != "b,c" || len(r.DecisionsDiff.Changed) != 0 || r.DecisionsDiff.Added[0].Text != "B2" {
		t.Fatalf("run 4 owes %+v, want b (as B2) and c added", r.DecisionsDiff)
	}
	// Run 4's review parked, then was superseded: nothing is owed.
	if r := next(decs(dec("a", "A"), dec("b", "B2"), dec("c", "C")), true); r.OwesDecisionsCheck() {
		t.Fatalf("run 5 owes %+v after run 4's review checked it", r.DecisionsDiff)
	}
}

// A first review that failed part-way checked no decision at all, so every
// decision is owed, including those already there.
func TestEvaluateResume_FirstReviewFailedOwesEveryDecision(t *testing.T) {
	t.Parallel()
	f := newResumeFixture(t)
	setDecisions(t, f.database, f.prev.ID, decs(dec("a", "A")))
	setDecisions(t, f.database, f.run.ID, decs(dec("a", "A")))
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
	if keyString(resume.DecisionsDiff.Added) != "a" {
		t.Fatalf("owed = %+v, want every decision", resume.DecisionsDiff)
	}
}

// A same-head resume carries finished steps because their inputs are
// identical. Changed decisions are an input of every step that reads the
// intent, so Review and Document run again while Lint and Test still carry.
func TestExecutor_SameHeadResumeRerunsIntentReadersWhenDecisionsChanged(t *testing.T) {
	t.Parallel()
	for _, changed := range []bool{true, false} {
		finished := []types.StepName{types.StepLint, types.StepTest, types.StepReview, types.StepDocument}
		database, p, repo, run, dir, prevID := interruptedRunFixture(t, finished, types.StepPush, true)
		setDecisions(t, database, prevID, decs(dec("a", "A")))
		next := decs(dec("a", "A"))
		if changed {
			next = decs(dec("a", "A"), dec("b", "B"))
		}
		setDecisions(t, database, run.ID, next)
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

// decisionsRecorder records the decisions each step saw.
type decisionsRecorder struct{ seen []string }

func (r *decisionsRecorder) Name() types.StepName { return types.StepReview }
func (r *decisionsRecorder) Execute(sctx *StepContext) (*StepOutcome, error) {
	if sctx.Decisions == nil {
		r.seen = append(r.seen, "nil")
	} else {
		r.seen = append(r.seen, string(sctx.Decisions.Encode()))
	}
	return &StepOutcome{}, nil
}

// Every step reads the run's stored decisions, and the run's evidence folder
// holds a read-only copy written from the same record. A run without
// --decisions gets neither.
func TestExecutor_StepsAndTheEvidenceCopyReadTheStoredDecisions(t *testing.T) {
	t.Parallel()
	for _, supplied := range []bool{true, false} {
		database, p, repo, run, dir, _ := interruptedRunFixture(t, nil, types.StepLint, false)
		if supplied {
			setDecisions(t, database, run.ID, decs(dec("a", "A <system>"), dec("b", "B")))
		}
		rec := &decisionsRecorder{}
		e := NewExecutor(database, p, &config.Config{}, nil, []Step{rec}, nil)
		if err := e.Execute(context.Background(), run, repo, dir); err != nil {
			t.Fatal(err)
		}
		copyPath := filepath.Join(e.runEvidenceDir(run.ID), DecisionsEvidenceDirName, "decisions.jsonl")
		body, err := os.ReadFile(copyPath)
		if !supplied {
			if len(rec.seen) != 1 || rec.seen[0] != "nil" || err == nil {
				t.Fatalf("a run without --decisions saw %v and has a copy (%v)", rec.seen, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(rec.seen) != 1 || rec.seen[0] != string(body) || !strings.Contains(string(body), `"key":"b"`) {
			t.Fatalf("the step saw %q, the evidence copy holds %q", rec.seen, body)
		}
		if info, err := os.Stat(copyPath); err != nil || info.Mode().Perm()&0o222 != 0 {
			t.Fatalf("the evidence copy is writable: %v %v", info.Mode(), err)
		}
	}
}

// A resumed run keeps the additions earlier runs of the branch found, and a
// decision its own intent step adds after the fence was taken is owed by the
// resumed review's decisions check, without turning the fix-commit review into
// a full one.
func TestConfirmResume_ADecisionAddedThisRunIsOwedAndKeepsTheFixCommitReview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newResumeFixture(t) // the previous run's review parked: it checked its list
	setDecisions(t, f.database, f.prev.ID, decs(dec("a", "A")))
	if _, err := AppendDecisionAdditions(f.database, f.prev, []decisions.Decision{convAddition("conv-1", "B")}); err != nil {
		t.Fatal(err)
	}
	e := &Executor{db: f.database, config: &config.Config{ResumeAfterFix: true, TrustedConfigSHA: f.run.HeadSHA}}
	if err := f.database.RecordRunResumeFacts(f.prev.ID, trustedConfigIdentity(ctx, f.dir, f.run.HeadSHA), f.skips); err != nil {
		t.Fatal(err)
	}
	setDecisions(t, f.database, f.run.ID, decs(dec("a", "A")))
	if err := carryDecisionAdditions(f.database, f.run); err != nil {
		t.Fatal(err)
	}
	if list, err := loadRunDecisions(f.database, f.run.ID); err != nil || keyString(list.Items) != "a,conv-1" {
		t.Fatalf("the resumed run's list = %+v, %v; want the earlier run's addition carried", list, err)
	}
	e.prepareResume(ctx, f.run, f.dir)
	if e.resume == nil || e.resume.OwesDecisionsCheck() {
		t.Fatalf("resume = %+v; nothing is owed before this run adds a decision", e.resume)
	}

	// This run's intent step adds a decision, then its base check passes.
	if _, err := AppendDecisionAdditions(f.database, f.run, []decisions.Decision{convAddition("conv-2", "C")}); err != nil {
		t.Fatal(err)
	}
	if err := f.database.SetRunBaseTip(f.run.ID, "tip"); err != nil {
		t.Fatal(err)
	}
	e.confirmResume(ctx, f.run, f.dir)
	r := e.confirmedResume()
	if r == nil {
		t.Fatal("an added decision dropped the resume")
	}
	if keyString(r.DecisionsDiff.Added) != "conv-2" || !r.DecisionsChanged {
		t.Fatalf("owed = %+v (changed %v); want only the decision added this run", r.DecisionsDiff, r.DecisionsChanged)
	}
	if !r.StepRan(types.StepReview) || r.InterruptedStep != "" {
		t.Fatal("the resumed review must stay a fix-commit review")
	}
}

// An addition the caller handed back through --decisions and then withdrew
// stays out: the branch's carried additions do not bring it back, while the
// runs before the withdrawal keep the list they had.
func TestLoadRunDecisions_AWithdrawnHandedBackAdditionStaysOut(t *testing.T) {
	t.Parallel()
	database, _, run1, repo := setupTest(t)
	setDecisions(t, database, run1.ID, decs(dec("a", "A")))
	if _, err := AppendDecisionAdditions(database, run1, []decisions.Decision{convAddition("conv-1", "B")}); err != nil {
		t.Fatal(err)
	}
	next := func(body string) *db.Run {
		t.Helper()
		r, err := database.InsertRun(repo.ID, run1.Branch, "head", "base")
		if err != nil {
			t.Fatal(err)
		}
		setDecisions(t, database, r.ID, body)
		if err := carryDecisionAdditions(database, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	handedBack := (&decisions.Record{Items: []decisions.Decision{convAddition("conv-1", "B")}}).Encode()
	run2 := next(decs(dec("a", "A")) + "\n" + string(handedBack)) // the caller took it into its record
	run3 := next(decs(dec("a", "A")))                             // and then withdrew it
	for _, tc := range []struct {
		run  *db.Run
		want string
	}{{run1, "a,conv-1"}, {run2, "a,conv-1"}, {run3, "a"}} {
		list, err := loadRunDecisions(database, tc.run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := keyString(list.Items); got != tc.want {
			t.Fatalf("run %s list = %q, want %q", tc.run.ID, got, tc.want)
		}
	}
}
