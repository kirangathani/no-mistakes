package pipeline

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// judgingReviewStep stands in for the review step: execute is its review turn
// and verdict answers each verdict turn, recording what the reviewer returned.
type judgingReviewStep struct {
	execute func(sctx *StepContext) (*StepOutcome, error)
	verdict func(c db.DecisionChange, again bool) string // "" omits the verdict

	mu    sync.Mutex
	runs  int
	asked [][]string
}

func (s *judgingReviewStep) Name() types.StepName { return types.StepReview }

func (s *judgingReviewStep) Execute(sctx *StepContext) (*StepOutcome, error) {
	s.mu.Lock()
	s.runs++
	s.mu.Unlock()
	if s.execute != nil {
		return s.execute(sctx)
	}
	return &StepOutcome{ReviewApprovedHeadSHA: sctx.Run.HeadSHA}, nil
}

func (s *judgingReviewStep) JudgeDecisionChanges(sctx *StepContext, pending []db.DecisionChange, again bool) ([]types.Finding, error) {
	var asked []string
	var verdicts []db.DecisionVerdict
	for _, c := range pending {
		asked = append(asked, fmt.Sprintf("%s@%d", c.Key, c.Version))
		v := db.DecisionVerdictUnaffected
		if s.verdict != nil {
			v = s.verdict(c, again)
		}
		if v != "" {
			verdicts = append(verdicts, db.DecisionVerdict{Key: c.Key, Version: c.Version, Verdict: v, Reason: "because"})
		}
	}
	s.mu.Lock()
	s.asked = append(s.asked, asked)
	s.mu.Unlock()
	stored, err := sctx.DB.RecordDecisionVerdicts(sctx.Run.ID, verdicts)
	var findings []types.Finding
	for _, v := range stored {
		if v.Verdict == db.DecisionVerdictNeedsChange {
			findings = append(findings, types.Finding{Severity: "error", Description: "Decision change [" + v.Key + "] needs a code change", Action: types.ActionAutoFix})
		}
	}
	return findings, err
}

func (s *judgingReviewStep) askedTurns() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.asked...)
}

func (s *judgingReviewStep) runCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs
}

func decisionFile(items ...string) *decisions.Record {
	rec := &decisions.Record{Items: []decisions.Decision{}, Supplied: true}
	for _, item := range items {
		key, text, _ := strings.Cut(item, "=")
		rec.Items = append(rec.Items, decisions.Decision{Key: key, Text: text, Source: "captain-in-window", Outcome: "change", RecordedAt: "2026-12-28T00:00:00Z"})
	}
	return rec
}

func storeChange(t *testing.T, database *db.DB, run *db.Run, items ...string) []db.DecisionChange {
	t.Helper()
	stored, _, err := StoreDecisionChanges(database, run, decisionFile(items...), "")
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

// stepFunc lets a non-review step act at its turn (store a change, count).
type stepFunc struct {
	name  types.StepName
	fn    func(sctx *StepContext)
	mu    sync.Mutex
	calls int
}

func (s *stepFunc) Name() types.StepName { return s.name }
func (s *stepFunc) Execute(sctx *StepContext) (*StepOutcome, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if s.fn != nil {
		s.fn(sctx)
	}
	return &StepOutcome{}, nil
}
func (s *stepFunc) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func decisionPipeline(review *judgingReviewStep, document func(*StepContext)) (*stepFunc, *stepFunc, *stepFunc, []Step) {
	doc := &stepFunc{name: types.StepDocument, fn: document}
	push := &stepFunc{name: types.StepPush}
	lint := &stepFunc{name: types.StepLint}
	return lint, doc, push, []Step{lint, review, doc, push}
}

func runToEnd(t *testing.T, exec *Executor, run *db.Run, repo *db.Repo) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- exec.Execute(context.Background(), run, repo, t.TempDir()) }()
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("executor timed out")
		return nil
	}
}

func reviewStatus(t *testing.T, database *db.DB, runID string) *db.StepResult {
	t.Helper()
	steps, err := database.GetStepsByRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.StepName == types.StepReview {
			return s
		}
	}
	t.Fatal("no review step")
	return nil
}

// No change sent: the review completes exactly as before and no verdict turn
// runs.
func TestDecisionChanges_NoneSentRunsNoVerdictTurn(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{}
	_, _, push, steps := decisionPipeline(review, nil)
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	if err := runToEnd(t, exec, run, repo); err != nil {
		t.Fatal(err)
	}
	if len(review.askedTurns()) != 0 || push.count() != 1 {
		t.Fatalf("asked %v, push ran %d", review.askedTurns(), push.count())
	}
}

// During review: the change is stored while the review turn runs and the turn
// gives it a verdict in its own output. That handles it: no extra turn.
func TestDecisionChanges_AVerdictGivenMidPassCausesNoExtraTurn(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{}
	review.execute = func(sctx *StepContext) (*StepOutcome, error) {
		stored := storeChange(t, database, sctx.Run, "a=use B")
		if _, err := database.RecordDecisionVerdicts(sctx.Run.ID, []db.DecisionVerdict{{Key: "a", Version: stored[0].Version, Verdict: db.DecisionVerdictUnaffected, Reason: "B already"}}); err != nil {
			t.Fatal(err)
		}
		return &StepOutcome{ReviewApprovedHeadSHA: sctx.Run.HeadSHA}, nil
	}
	_, _, push, steps := decisionPipeline(review, nil)
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	if err := runToEnd(t, exec, run, repo); err != nil {
		t.Fatal(err)
	}
	if got := review.askedTurns(); len(got) != 0 {
		t.Fatalf("verdict turns = %v, want none", got)
	}
	if push.count() != 1 || reviewStatus(t, database, run.ID).Status != types.StepStatusCompleted {
		t.Fatal("run did not carry on")
	}
}

// At the completion boundary: a change stored during the review turn with no
// verdict blocks Review's completion, the reviewer is resumed with exactly that
// change, and an unaffected verdict lets Review complete. Changing the same key
// again creates a new version the old verdict does not cover.
func TestDecisionChanges_CompletionBoundaryResumesWithOnlyThePendingChange(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{}
	review.execute = func(sctx *StepContext) (*StepOutcome, error) {
		storeChange(t, database, sctx.Run, "a=use B", "b=keep C")
		return &StepOutcome{ReviewApprovedHeadSHA: sctx.Run.HeadSHA}, nil
	}
	_, _, push, steps := decisionPipeline(review, nil)
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	if err := runToEnd(t, exec, run, repo); err != nil {
		t.Fatal(err)
	}
	if got := review.askedTurns(); len(got) != 1 || strings.Join(got[0], ",") != "a@1,b@1" {
		t.Fatalf("verdict turns = %v", got)
	}
	if review.runCount() != 1 || push.count() != 1 {
		t.Fatalf("review ran %d times, push %d", review.runCount(), push.count())
	}
}

// After review, before the next outward action: the change stored while
// Document runs holds the run before Push; an unaffected verdict reruns
// nothing else, and a judged change is never sent again.
func TestDecisionChanges_AfterReviewHoldsBeforePushAndRerunsNothing(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{}
	lint, doc, push, steps := decisionPipeline(review, func(sctx *StepContext) {
		storeChange(t, database, sctx.Run, "a=use B")
	})
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	if err := runToEnd(t, exec, run, repo); err != nil {
		t.Fatal(err)
	}
	if got := review.askedTurns(); len(got) != 1 || got[0][0] != "a@1" {
		t.Fatalf("verdict turns = %v", got)
	}
	if lint.count() != 1 || review.runCount() != 1 || doc.count() != 1 || push.count() != 1 {
		t.Fatalf("lint %d review %d doc %d push %d: unaffected must rerun nothing", lint.count(), review.runCount(), doc.count(), push.count())
	}
	if s := reviewStatus(t, database, run.ID); s.Status != types.StepStatusCompleted {
		t.Fatalf("review = %s", s.Status)
	}
	if got, _ := database.GetRun(run.ID); got.Status != types.RunCompleted {
		t.Fatalf("run = %s", got.Status)
	}
}

// Needs-change after review stops the run at Review, before Push, with the
// finding.
func TestDecisionChanges_NeedsChangeStopsBeforePush(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{verdict: func(db.DecisionChange, bool) string { return db.DecisionVerdictNeedsChange }}
	_, _, push, steps := decisionPipeline(review, func(sctx *StepContext) {
		storeChange(t, database, sctx.Run, "a=use B")
	})
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	err := runToEnd(t, exec, run, repo)
	if err == nil || !strings.Contains(err.Error(), "needs a code change") {
		t.Fatalf("run error = %v", err)
	}
	if push.count() != 0 {
		t.Fatal("push ran after a needs-change verdict")
	}
	s := reviewStatus(t, database, run.ID)
	if s.Status != types.StepStatusFailed || s.FindingsJSON == nil || !strings.Contains(*s.FindingsJSON, "Decision change [a]") {
		t.Fatalf("review = %s findings %v", s.Status, s.FindingsJSON)
	}
}

// A verdict omitted by a resumed turn is asked for once more, alone; still
// missing, the run stops at Review naming it. Never a third ask, never a pass.
func TestDecisionChanges_MissingVerdictIsAskedOnceMoreThenStops(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{verdict: func(c db.DecisionChange, again bool) string {
		if c.Key == "b" {
			return ""
		}
		return db.DecisionVerdictUnaffected
	}}
	_, _, push, steps := decisionPipeline(review, func(sctx *StepContext) {
		storeChange(t, database, sctx.Run, "a=use B", "b=keep C")
	})
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	err := runToEnd(t, exec, run, repo)
	if err == nil || !strings.Contains(err.Error(), "[b] version 1") {
		t.Fatalf("run error = %v", err)
	}
	got := review.askedTurns()
	if len(got) != 2 || strings.Join(got[0], ",") != "a@1,b@1" || strings.Join(got[1], ",") != "b@1" {
		t.Fatalf("verdict turns = %v, want both then only the missing one", got)
	}
	if push.count() != 0 {
		t.Fatal("pushed past a change with no verdict")
	}
}

// An old version's verdict never covers a newer one: the second version of a
// key is asked for even though the first was judged.
func TestDecisionChanges_SameKeyChangedTwiceNeedsTheNewVersionJudged(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{}
	review.execute = func(sctx *StepContext) (*StepOutcome, error) {
		stored := storeChange(t, database, sctx.Run, "a=use B")
		_, _ = database.RecordDecisionVerdicts(sctx.Run.ID, []db.DecisionVerdict{{Key: "a", Version: stored[0].Version, Verdict: db.DecisionVerdictUnaffected, Reason: "ok"}})
		storeChange(t, database, sctx.Run, "a=use D")
		// Identical content again stores nothing.
		if again := storeChange(t, database, sctx.Run, "a=use D"); len(again) != 0 {
			t.Errorf("identical resend stored %v", again)
		}
		return &StepOutcome{ReviewApprovedHeadSHA: sctx.Run.HeadSHA}, nil
	}
	_, _, _, steps := decisionPipeline(review, nil)
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	if err := runToEnd(t, exec, run, repo); err != nil {
		t.Fatal(err)
	}
	if got := review.askedTurns(); len(got) != 1 || got[0][0] != "a@2" {
		t.Fatalf("verdict turns = %v, want only version 2", got)
	}
	rec, _ := LoadRunDecisions(database, run.ID)
	if rec == nil || len(rec.Items) != 1 || rec.Items[0].Text != "use D" {
		t.Fatalf("run decisions = %+v, want the newest version", rec)
	}
}

// After the run finished: Reopen judges the change straight at Review and,
// unaffected, completes the run again with no other step re-run.
func TestDecisionChanges_ReopenAFinishedRunJudgesAtReviewOnly(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{}
	lint, doc, push, steps := decisionPipeline(review, nil)
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	if err := runToEnd(t, exec, run, repo); err != nil {
		t.Fatal(err)
	}
	run, _ = database.GetRun(run.ID)
	storeChange(t, database, run, "a=use B")

	reopen := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	if err := reopen.Reopen(context.Background(), run, repo, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := review.askedTurns(); len(got) != 1 || got[0][0] != "a@1" {
		t.Fatalf("verdict turns = %v", got)
	}
	if lint.count() != 1 || review.runCount() != 1 || doc.count() != 1 || push.count() != 1 {
		t.Fatal("reopen re-ran a step")
	}
	if got, _ := database.GetRun(run.ID); got.Status != types.RunCompleted {
		t.Fatalf("run = %s", got.Status)
	}
	if s := reviewStatus(t, database, run.ID); s.Status != types.StepStatusCompleted {
		t.Fatalf("review = %s", s.Status)
	}

	// Needs-change on a reopened run fails it at Review.
	review.verdict = func(db.DecisionChange, bool) string { return db.DecisionVerdictNeedsChange }
	storeChange(t, database, run, "a=use E")
	run, _ = database.GetRun(run.ID)
	if err := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil).Reopen(context.Background(), run, repo, t.TempDir()); err == nil {
		t.Fatal("needs-change on a reopened run passed")
	}
	if got, _ := database.GetRun(run.ID); got.Status != types.RunFailed {
		t.Fatalf("run = %s", got.Status)
	}
}

// A daemon restart with a change pending at a parked review gate: approving
// the recovered gate resumes the reviewer for the change before Review
// completes.
func TestDecisionChanges_RestartWithAPendingChangeJudgesBeforeReviewCompletes(t *testing.T) {
	database, p, run, repo := setupTest(t)
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	sr, _ := database.InsertStepResult(run.ID, types.StepReview)
	if err := database.StartStep(sr.ID); err != nil {
		t.Fatal(err)
	}
	findings := `{"findings":[{"id":"f-1","severity":"warning","description":"x","action":"ask-user"}],"summary":"1"}`
	_ = database.SetStepFindings(sr.ID, findings)
	if _, err := database.InsertReviewStepRound(sr.ID, 1, "initial", &findings, nil, run.HeadSHA, 10); err != nil {
		t.Fatal(err)
	}
	_ = database.UpdateStepStatusWithDuration(sr.ID, types.StepStatusAwaitingApproval, 10)
	_ = database.SetRunAwaitingAgent(run.ID)
	storeChange(t, database, run, "a=use B")
	run, _ = database.GetRun(run.ID)

	review := &judgingReviewStep{}
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), []Step{review}, nil)
	done := make(chan error, 1)
	go func() { done <- exec.Resume(context.Background(), run, repo, t.TempDir()) }()
	deadline := time.Now().Add(5 * time.Second)
	for exec.Respond(types.StepReview, types.ActionApprove) != nil {
		if time.Now().After(deadline) {
			t.Fatal("recovered gate never accepted approve")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("resume timed out")
	}
	if got := review.askedTurns(); len(got) != 1 || got[0][0] != "a@1" {
		t.Fatalf("verdict turns = %v", got)
	}
	if s := reviewStatus(t, database, run.ID); s.Status != types.StepStatusCompleted {
		t.Fatalf("review = %s", s.Status)
	}
}

// The ask bound is persisted: a restart cannot buy a third ask.
func TestDecisionChanges_AskBoundSurvivesARestart(t *testing.T) {
	database, p, run, repo := setupTest(t)
	stored := storeChange(t, database, run, "a=use B")
	_ = database.CountDecisionChangeAsks(run.ID, stored)
	_ = database.CountDecisionChangeAsks(run.ID, stored)
	review := &judgingReviewStep{}
	_, _, push, steps := decisionPipeline(review, nil)
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	err := runToEnd(t, exec, run, repo)
	if err == nil || !strings.Contains(err.Error(), "after being asked 2 times") {
		t.Fatalf("run error = %v", err)
	}
	if len(review.askedTurns()) != 0 || push.count() != 0 {
		t.Fatal("asked a third time or pushed")
	}
}

// A change judged at Review's completion is never sent again: the hold before
// Push sends only the change stored after it.
func TestDecisionChanges_AJudgedChangeIsNeverSentAgain(t *testing.T) {
	database, p, run, repo := setupTest(t)
	review := &judgingReviewStep{}
	review.execute = func(sctx *StepContext) (*StepOutcome, error) {
		storeChange(t, database, sctx.Run, "a=use B")
		return &StepOutcome{ReviewApprovedHeadSHA: sctx.Run.HeadSHA}, nil
	}
	_, _, push, steps := decisionPipeline(review, func(sctx *StepContext) {
		storeChange(t, database, sctx.Run, "a=use B", "b=keep C")
	})
	exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), steps, nil)
	if err := runToEnd(t, exec, run, repo); err != nil {
		t.Fatal(err)
	}
	got := review.askedTurns()
	if len(got) != 2 || strings.Join(got[0], ",") != "a@1" || strings.Join(got[1], ",") != "b@1" {
		t.Fatalf("verdict turns = %v, want a@1 then only b@1", got)
	}
	if push.count() != 1 {
		t.Fatal("push did not run")
	}
}

// The completion boundary under -race: a change stored concurrently with
// Review's completion is judged whichever side wins, and the run never
// completes with a change pending.
func TestDecisionChanges_ConcurrentChangeAtTheCompletionBoundaryIsAlwaysJudged(t *testing.T) {
	for i := 0; i < 15; i++ {
		database, p, run, repo := setupTest(t)
		release := make(chan struct{})
		stored := make(chan struct{})
		review := &judgingReviewStep{}
		review.execute = func(sctx *StepContext) (*StepOutcome, error) {
			go func() {
				<-release
				storeChange(t, database, sctx.Run, "a=use B")
				close(stored)
			}()
			close(release)
			return &StepOutcome{ReviewApprovedHeadSHA: sctx.Run.HeadSHA}, nil
		}
		exec := NewExecutor(database, p, &config.Config{}, newFakeSessionAgent(), []Step{review, &stepFunc{name: types.StepDocument, fn: func(*StepContext) { <-stored }}, &stepFunc{name: types.StepPush}}, nil)
		if err := runToEnd(t, exec, run, repo); err != nil {
			t.Fatal(err)
		}
		if pending, _ := database.PendingDecisionChanges(run.ID); len(pending) != 0 {
			t.Fatalf("iteration %d: run finished with %v pending", i, pending)
		}
		if got := review.askedTurns(); len(got) != 1 {
			t.Fatalf("iteration %d: verdict turns = %v", i, got)
		}
	}
}

// A needs-change verdict on a run that already pushed stops it at Review, and
// the coding agent's fix continues from the head its review passed: only the
// fix is reviewed, and the whole branch is checked against the decision
// version the reviewer found unmet. An unaffected verdict leaves nothing owed.
func TestDecisionChanges_ANeedsChangeFixAfterAPushContinuesFromTheReviewedHead(t *testing.T) {
	for _, verdict := range []string{db.DecisionVerdictNeedsChange, db.DecisionVerdictUnaffected} {
		t.Run(verdict, func(t *testing.T) {
			c := newCertFixture(t)
			reviewed := c.commit(t, "feature.go", "f\n")
			green := c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
			setDecisions(t, c.database, green.ID, decs(dec("a", "A")))
			if err := c.database.CompleteReviewStep(reviewStatus(t, c.database, green.ID).ID, green.ID, reviewed, 0, 1, ""); err != nil {
				t.Fatal(err)
			}
			green, _ = c.database.GetRun(green.ID)
			if _, _, err := StoreDecisionChanges(c.database, green, &decisions.Record{Supplied: true, Items: []decisions.Decision{{Key: "a", Text: "A2", Source: "gate", Outcome: "change", RecordedAt: "2026-12-28T10:00:00Z"}}}, ""); err != nil {
				t.Fatal(err)
			}

			review := &judgingReviewStep{verdict: func(db.DecisionChange, bool) string { return verdict }}
			exec := NewExecutor(c.database, paths.WithRoot(t.TempDir()), &config.Config{}, newFakeSessionAgent(), []Step{review}, nil)
			err := exec.Reopen(context.Background(), green, c.repo, c.dir)
			if (err != nil) != (verdict == db.DecisionVerdictNeedsChange) {
				t.Fatalf("reopen = %v", err)
			}
			stopped, _ := c.database.GetRun(green.ID)
			if verdict == db.DecisionVerdictNeedsChange && (stopped.Status != types.RunFailed || reviewStatus(t, c.database, green.ID).Status != types.StepStatusFailed) {
				t.Fatalf("run %s, review %s: want stopped at Review", stopped.Status, reviewStatus(t, c.database, green.ID).Status)
			}

			fix := c.newRun(t, "feature", c.commit(t, "fix.go", "fixed\n"))
			setDecisions(t, c.database, fix.ID, decs(dec("a", "A2")))
			resume, reason := c.evaluate(t, fix)
			mustContinue(t, resume, reason, green, reviewed)
			owed := resume.OwesDecisionsCheck() && keyString(resume.DecisionsDiff.Changed) == "a"
			if owed != (verdict == db.DecisionVerdictNeedsChange) {
				t.Fatalf("decisions diff = %+v", resume.DecisionsDiff)
			}
		})
	}
}
