package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// DecisionChangeJudge is the review step's verdict turn on decision changes
// stored after its turn started (steps/review_decision_changes.go). It returns
// a finding for each needs-change verdict it stored; a version it gave no
// valid verdict for simply stays pending.
type DecisionChangeJudge interface {
	JudgeDecisionChanges(sctx *StepContext, pending []db.DecisionChange, again bool) ([]types.Finding, error)
}

// maxDecisionChangeAsks bounds the verdict turns one version is sent to: it is
// asked once, and once more if that answer omitted it.
const maxDecisionChangeAsks = 2

// errStoppedAtReview marks a run stopped at Review over a decision change.
var errStoppedAtReview = errors.New("stopped at review")

// outwardSteps are the steps a run is held before while a decision change is
// pending: each publishes something.
var outwardSteps = []types.StepName{types.StepPush, types.StepPR, types.StepCI}

// settleDecisionChanges asks the judge for a verdict on every pending
// version until none is pending. Each turn sends only versions asked the same
// number of times, so a repeat ask names exactly what the last answer omitted.
// A version still without a verdict after maxDecisionChangeAsks is an error
// naming it: nothing passes by default, and the ask count is persisted, so a
// daemon restart cannot make the loop unbounded either.
func (e *Executor) settleDecisionChanges(sctx *StepContext, judge DecisionChangeJudge) ([]types.Finding, error) {
	var findings []types.Finding
	for {
		pending, err := e.db.PendingDecisionChanges(sctx.Run.ID)
		if err != nil {
			return findings, err
		}
		if len(pending) == 0 {
			return findings, nil
		}
		var exhausted []string
		least := maxDecisionChangeAsks
		for _, c := range pending {
			if c.Asks >= maxDecisionChangeAsks {
				exhausted = append(exhausted, fmt.Sprintf("[%s] version %d", c.Key, c.Version))
			}
			least = min(least, c.Asks)
		}
		if len(exhausted) > 0 {
			return findings, fmt.Errorf("the reviewer gave no verdict on decision change(s) %s after being asked %d times", strings.Join(exhausted, ", "), maxDecisionChangeAsks)
		}
		var ask []db.DecisionChange
		for _, c := range pending {
			if c.Asks == least {
				ask = append(ask, c)
			}
		}
		if err := e.db.CountDecisionChangeAsks(sctx.Run.ID, ask); err != nil {
			return findings, err
		}
		got, err := judge.JudgeDecisionChanges(sctx, ask, least > 0)
		if err != nil {
			return findings, err
		}
		findings = append(findings, got...)
	}
}

// judgeAtReview settles every pending decision change with the review step's
// reviewer. A needs-change verdict, a version left without a verdict, or a
// failed verdict turn stops the run at Review: the review step is failed with
// the reason and a round carrying the findings, and the returned error fails
// the run. The worker then fixes it and the next run reviews only that fix.
func (e *Executor) judgeAtReview(sctx *StepContext, step Step, sr *db.StepResult, round int, durationMS int64) error {
	judge, ok := step.(DecisionChangeJudge)
	if !ok {
		return e.stopAtReview(sctx, sr, round, durationMS, nil, fmt.Errorf("decision changes are pending and step %s cannot judge them", step.Name()))
	}
	findings, err := e.settleDecisionChanges(sctx, judge)
	if err == nil && len(findings) == 0 {
		return nil
	}
	return e.stopAtReview(sctx, sr, round, durationMS, findings, err)
}

func (e *Executor) stopAtReview(sctx *StepContext, sr *db.StepResult, round int, durationMS int64, findings []types.Finding, cause error) error {
	var reasons []string
	for _, f := range findings {
		reasons = append(reasons, f.Description)
	}
	if cause != nil {
		reasons = append(reasons, cause.Error())
	}
	msg := "decision change: " + strings.Join(reasons, "; ")
	payload := types.Findings{Items: findings, Summary: msg, RiskLevel: "high", RiskRationale: "a decision change stopped the review", RiskScope: types.FindingsRiskScopeSourceOrExternal}
	raw, _ := json.Marshal(payload)
	findingsJSON := normalizeFindingsJSON(string(raw), string(types.StepReview))
	sctx.Log("stopping at review: " + msg)
	if err := e.db.SetStepFindings(sr.ID, findingsJSON); err != nil {
		sctx.Log(fmt.Sprintf("failed to record the review findings: %v", err))
	}
	if _, err := e.db.InsertStepRound(sr.ID, round, "decision", &findingsJSON, nil, 0); err != nil {
		sctx.Log(fmt.Sprintf("failed to record the decision round: %v", err))
	}
	if err := e.db.FailStep(sr.ID, msg, durationMS); err != nil {
		sctx.Log(fmt.Sprintf("failed to mark review failed: %v", err))
	}
	e.emitStepEventWithFindingsAndError(ipc.EventStepCompleted, sctx.Run, sctx.Repo, types.StepReview, string(types.StepStatusFailed), findingsJSON, msg, &durationMS)
	return fmt.Errorf("%w: %s", errStoppedAtReview, msg)
}

// holdForDecisionChanges is the after-Review path: before an outward step, and
// before the run completes, a pending decision change re-enters the review
// step to judge it with the same reviewer. Nothing else re-runs.
func (e *Executor) holdForDecisionChanges(ctx context.Context, run *db.Run, repo *db.Repo) error {
	pending, err := e.db.PendingDecisionChanges(run.ID)
	if err != nil || len(pending) == 0 {
		return err
	}
	index := slices.IndexFunc(e.steps, func(s Step) bool { return s.Name() == types.StepReview })
	if index < 0 {
		return fmt.Errorf("decision changes are pending and this run has no review step to judge them")
	}
	results, err := e.db.GetStepsByRun(run.ID)
	if err != nil {
		return err
	}
	var sr *db.StepResult
	for _, r := range results {
		if r.StepName == types.StepReview {
			sr = r
		}
	}
	if sr == nil {
		return fmt.Errorf("decision changes are pending and the review step has no record")
	}
	state, err := e.durableExecutionState(sr.ID)
	if err != nil {
		return err
	}
	state.reentering = true
	state.judgeDecisions = true
	state.judgePrevStatus = sr.Status
	state.executionMS = recoveredStepDuration(sr)
	if run.ReviewApprovedHeadSHA != nil {
		state.judgeApprovedHead = *run.ReviewApprovedHeadSHA
	}
	_, err = e.executeStep(ctx, e.steps[index], sr, run, repo, e.workDir, e.paths.RunLogDir(run.ID), state)
	return err
}

// judgeOnlyReview is the review step re-entered only to judge pending
// decision changes (holdForDecisionChanges, a recovered approval, a reopened
// run). It returns the step to its previous standing once every verdict is
// unaffected, completing Review in the same transaction that finds nothing
// pending.
func (e *Executor) judgeOnlyReview(sctx *StepContext, step Step, sr *db.StepResult, state stepExecutionState, markRunning func() error, logPath string) error {
	if err := markRunning(); err != nil {
		sctx.Log(err.Error())
	}
	sctx.Log("decision change(s) stored after this review: resuming the reviewer for its verdict")
	round := state.roundNum + 1
	for {
		if err := e.judgeAtReview(sctx, step, sr, round, state.executionMS); err != nil {
			return err
		}
		var err error
		switch {
		case state.judgePrevStatus == types.StepStatusSkipped:
			err = e.db.CompleteStepWithStatus(sr.ID, types.StepStatusSkipped, 0, state.executionMS, logPath)
		case state.judgeApprovedHead != "":
			err = e.db.CompleteReviewStep(sr.ID, sctx.Run.ID, state.judgeApprovedHead, 0, state.executionMS, logPath)
		default:
			err = e.db.CompleteStepWithStatus(sr.ID, types.StepStatusCompleted, 0, state.executionMS, logPath)
		}
		if errors.Is(err, db.ErrDecisionChangesPending) {
			continue
		}
		if err != nil {
			return fmt.Errorf("complete step %s: %w", step.Name(), err)
		}
		status := types.StepStatusCompleted
		if state.judgePrevStatus == types.StepStatusSkipped {
			status = types.StepStatusSkipped
		}
		e.emitStepEventWithFindingsAndError(ipc.EventStepCompleted, sctx.Run, sctx.Repo, step.Name(), string(status), "", "", &state.executionMS)
		return nil
	}
}

// finishRun completes the run, holding it first for any pending decision
// change: completion and the pending check share one transaction, so a change
// stored at that moment is either judged here or stored on a completed run,
// which the reopen path takes.
func (e *Executor) finishRun(ctx context.Context, run *db.Run, repo *db.Repo) error {
	for {
		err := e.completeRun(run, repo)
		if !errors.Is(err, db.ErrDecisionChangesPending) {
			if err != nil {
				return e.failRun(run, repo, fmt.Errorf("update run status: %w", err), ctx)
			}
			return nil
		}
		if err := e.holdForDecisionChanges(ctx, run, repo); err != nil {
			return e.failRun(run, repo, err, ctx)
		}
	}
}

// Reopen judges decision changes stored on a completed run, straight at
// Review with the same reviewer and nothing else re-run. The caller has
// checked that the code is unchanged and the PR is open. Every verdict
// unaffected completes the run again; anything else fails it at Review.
func (e *Executor) Reopen(ctx context.Context, run *db.Run, repo *db.Repo, workDir string) error {
	e.workDir = workDir
	ctx = e.runContext(ctx)
	if err := os.MkdirAll(e.paths.RunLogDir(run.ID), 0o755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}
	reopened, err := e.db.ReopenCompletedRun(run.ID)
	if err != nil {
		return err
	}
	if !reopened {
		return fmt.Errorf("run %s is no longer completed", run.ID)
	}
	run.Status = types.RunRunning
	e.emitRunEvent(ipc.EventRunUpdated, run, repo)
	e.initializeRunScopes(run.ID)
	if err := e.holdForDecisionChanges(ctx, run, repo); err != nil {
		return e.failRun(run, repo, err, ctx)
	}
	return e.finishRun(ctx, run, repo)
}
