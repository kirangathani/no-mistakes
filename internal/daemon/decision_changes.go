package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/forgecontext"
	"github.com/kunchenguid/no-mistakes/internal/git"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps"
	"github.com/kunchenguid/no-mistakes/internal/scm"
	"github.com/kunchenguid/no-mistakes/internal/telemetry"
	"github.com/kunchenguid/no-mistakes/internal/types"
	"github.com/kunchenguid/no-mistakes/internal/worktrees"
)

// HandleChangeDecisions gives the branch's run a decision change: the caller's
// whole current decisions list, of which the differences from the run's
// current decisions are stored as new versions (pipeline.StoreDecisionChanges).
//
// An active run judges them itself: at its reviewer's checkpoints, at
// Review's completion, or before its next outward step. A completed run is
// reopened straight at Review with the same reviewer, but only while its code
// is unchanged apart from the Document step's commit and its PR is open; any
// other case is refused and stores nothing. User-facing contract:
// docs/src/content/docs/reference/cli.md (change-decisions).
func (m *RunManager) HandleChangeDecisions(ctx context.Context, p ipc.ChangeDecisionsParams) (*ipc.ChangeDecisionsResult, error) {
	file, err := decisions.Parse([]byte(p.Decisions))
	if err != nil {
		return nil, err
	}
	repo, err := m.db.GetRepo(p.RepoID)
	if err != nil {
		return nil, err
	}
	if repo == nil {
		return nil, fmt.Errorf("repository %s is not registered", p.RepoID)
	}
	branch := strings.TrimSpace(p.Branch)
	var result *ipc.ChangeDecisionsResult
	_, err = m.withBranchLock(repo.ID, branch, func() (string, error) {
		result, err = m.changeDecisionsLocked(ctx, repo, branch, p.CallerHeadSHA, file)
		return "", err
	})
	return result, err
}

func (m *RunManager) changeDecisionsLocked(ctx context.Context, repo *db.Repo, branch, callerHead string, file *decisions.Record) (*ipc.ChangeDecisionsResult, error) {
	run, err := m.db.GetActiveRun(repo.ID, branch)
	if err != nil {
		return nil, err
	}
	if run == nil {
		// The branch's newest run: run IDs are ULIDs, so every one sorts
		// below this bound.
		if run, err = m.db.GetPreviousRun(repo.ID, branch, "\U0010FFFF"); err != nil {
			return nil, err
		}
	}
	if run == nil {
		return refused("", "", ipc.RefusalNoRun, "no run on this branch to give decisions to; start one with `no-mistakes axi run --decisions <file>`"), nil
	}
	if run.Status == types.RunPending || run.Status == types.RunRunning {
		m.mu.Lock()
		exec := m.executors[run.ID]
		m.mu.Unlock()
		evidence := ""
		if exec != nil {
			evidence = exec.EvidenceDir(run.ID)
		}
		stored, status, err := pipeline.StoreDecisionChanges(m.db, run, file, evidence)
		if err != nil {
			return nil, err
		}
		if len(stored) == 0 {
			return &ipc.ChangeDecisionsResult{RunID: run.ID, RunStatus: status, Outcome: ipc.ChangeDecisionsUnchanged}, nil
		}
		if status != string(types.RunCompleted) {
			return &ipc.ChangeDecisionsResult{RunID: run.ID, RunStatus: status, Outcome: ipc.ChangeDecisionsStored, Stored: versions(stored),
				Note: "the run's reviewer gives a verdict on each before Review completes, or before the run's next push, PR or CI outcome"}, nil
		}
		// The run completed between the lookup and the store: the store read
		// it completed, so this is the after-finish path.
		run, err = m.db.GetRun(run.ID)
		if err != nil {
			return nil, err
		}
		res, err := m.reopenForDecisionChanges(ctx, repo, run, callerHead, nil)
		if res != nil && res.Outcome == ipc.ChangeDecisionsRefused {
			res.Outcome, res.Stored = ipc.ChangeDecisionsStored, versions(stored)
			res.Note = "stored, but the run finished meanwhile and cannot be reopened (" + res.Refusal + "): " + res.Note
			res.Refusal = ""
		}
		return res, err
	}
	if run.Status != types.RunCompleted {
		return refused(run.ID, string(run.Status), ipc.RefusalRunEnded, fmt.Sprintf("run %s ended %s, so there is no review to reopen; start a new run with the decisions file (`no-mistakes axi run --decisions <file>`), which reviews every decision no review has checked", run.ID, run.Status)), nil
	}
	return m.reopenForDecisionChanges(ctx, repo, run, callerHead, file)
}

func refused(runID, status, code, note string) *ipc.ChangeDecisionsResult {
	return &ipc.ChangeDecisionsResult{RunID: runID, RunStatus: status, Outcome: ipc.ChangeDecisionsRefused, Refusal: code, Note: note}
}

func versions(stored []db.DecisionChange) []ipc.DecisionChangeVersion {
	out := make([]ipc.DecisionChangeVersion, 0, len(stored))
	for _, c := range stored {
		out = append(out, ipc.DecisionChangeVersion{Key: c.Key, Version: c.Version, Kind: c.Kind})
	}
	return out
}

// reopenForDecisionChanges checks a completed run can be reopened, stores the
// file's changes (unless file is nil: they are stored already), and reopens
// the run at Review. Nothing is stored when it refuses.
func (m *RunManager) reopenForDecisionChanges(ctx context.Context, repo *db.Repo, run *db.Run, callerHead string, file *decisions.Record) (*ipc.ChangeDecisionsResult, error) {
	// A run is completed in the database before its goroutine removes its
	// worktree. Reopening inside that window would rebuild the worktree while
	// the cleanup deletes it, so wait for the finished run to let go of it.
	if err := m.waitForRunGoroutine(ctx, run.ID); err != nil {
		return nil, err
	}
	status := string(run.Status)
	if run.ReviewApprovedHeadSHA == nil || *run.ReviewApprovedHeadSHA == "" {
		return refused(run.ID, status, ipc.RefusalNoReview, fmt.Sprintf("run %s completed without a completed review, so there is no reviewer to judge the change; start a new run", run.ID)), nil
	}
	if run.PRState != nil && (*run.PRState == "merged" || *run.PRState == "closed") {
		code := ipc.RefusalPRMerged
		if *run.PRState == "closed" {
			code = ipc.RefusalPRClosed
		}
		return refused(run.ID, status, code, fmt.Sprintf("run %s's PR is %s; a decision change cannot reopen it", run.ID, *run.PRState)), nil
	}
	gateDir := m.paths.RepoDir(repo.ID)
	// The code must be what the run validated: the run's head (the reviewed
	// head plus at most the Document step's commit) contains the caller's
	// HEAD. A commit the run never saw needs a new run.
	head := strings.TrimSpace(callerHead)
	if head == "" {
		return nil, fmt.Errorf("the caller's HEAD is required")
	}
	if _, err := git.Run(ctx, gateDir, "merge-base", "--is-ancestor", head, run.HeadSHA); err != nil {
		return refused(run.ID, status, ipc.RefusalNewCommits, fmt.Sprintf("this branch has commits run %s did not validate (HEAD %s); push them to start a new run, which reviews the decisions", run.ID, shortRef(head))), nil
	}
	plan, err := m.prepareReopenedRun(ctx, repo, run)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = plan.agent.Close()
			m.removeRunWorktree(repo.ID, run.ID, plan.gateDir, plan.workDir, "reopen_refused")
		}
	}()
	prState, err := steps.LivePRState(plan.stepContext(ctx, m.db))
	if err != nil {
		return refused(run.ID, status, ipc.RefusalPRUnreadable, fmt.Sprintf("could not read run %s's PR state (%v); nothing was stored", run.ID, err)), nil
	}
	switch prState {
	case scm.PRStateMerged:
		return refused(run.ID, status, ipc.RefusalPRMerged, fmt.Sprintf("run %s's PR is merged; a decision change cannot reopen it", run.ID)), nil
	case scm.PRStateClosed:
		return refused(run.ID, status, ipc.RefusalPRClosed, fmt.Sprintf("run %s's PR is closed; a decision change cannot reopen it", run.ID)), nil
	}
	var stored []db.DecisionChange
	if file != nil {
		evidence := m.paths.RunEvidenceDir(plan.cfg.Test.Evidence.LocalRoot, run.ID)
		var storeStatus string
		stored, storeStatus, err = pipeline.StoreDecisionChanges(m.db, run, file, evidence)
		if err != nil {
			return nil, err
		}
		if len(stored) == 0 {
			return &ipc.ChangeDecisionsResult{RunID: run.ID, RunStatus: storeStatus, Outcome: ipc.ChangeDecisionsUnchanged}, nil
		}
	}
	keep = true
	m.launchReopenedRun(plan)
	return &ipc.ChangeDecisionsResult{RunID: run.ID, RunStatus: string(types.RunRunning), Outcome: ipc.ChangeDecisionsReopened, Stored: versions(stored),
		Note: "the run is reopened at Review; its reviewer gives a verdict on each change, then the run completes again, or stops at Review"}, nil
}

func shortRef(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// prepareReopenedRun rebuilds a completed run's worktree at its recorded path
// (where its reviewer session was made), its config and its agent, as
// recovery does for a parked run.
func (m *RunManager) prepareReopenedRun(ctx context.Context, repo *db.Repo, run *db.Run) (*recoveredRunPlan, error) {
	gateDir := m.paths.RepoDir(repo.ID)
	workDir := worktrees.RecordedDir(m.paths, run.WorktreePath(), repo.ID, run.ID)
	if _, err := os.Stat(workDir); err != nil {
		if err := git.WorktreeAdd(ctx, gateDir, workDir, run.HeadSHA); err != nil {
			return nil, fmt.Errorf("recreate the run's worktree: %w", err)
		}
	}
	if headSHA, err := git.HeadSHA(ctx, workDir); err != nil || headSHA != run.HeadSHA {
		m.removeRunWorktree(repo.ID, run.ID, gateDir, workDir, "reopen_failed")
		return nil, fmt.Errorf("the run's worktree is not at the run's head")
	}
	fail := func(err error) (*recoveredRunPlan, error) {
		m.removeRunWorktree(repo.ID, run.ID, gateDir, workDir, "reopen_failed")
		return nil, err
	}
	cfg, err := m.loadRecoveredConfig(ctx, run, repo, workDir)
	if err != nil {
		return fail(err)
	}
	forgeCtx, err := forgecontext.Resolve(ctx, cfg.ForgeProfiles, repo.UpstreamURL, repo.ForkURL)
	if err != nil {
		return fail(fmt.Errorf("resolve forge profile: %w", err))
	}
	ag, err := newPipelineAgent(ctx, cfg, m.paths.EvidenceRoot(cfg.Test.Evidence.LocalRoot), exec.LookPath, forgeEnvironment(forgeCtx))
	if err != nil {
		return fail(err)
	}
	return &recoveredRunPlan{run: run, repo: repo, workDir: workDir, gateDir: gateDir, cfg: cfg, agent: ag,
		steps: steps.WithCustomGates(m.steps(), cfg.Gates), forge: forgeCtx}, nil
}

func (p *recoveredRunPlan) stepContext(ctx context.Context, database *db.DB) *pipeline.StepContext {
	return &pipeline.StepContext{Ctx: ctx, Run: p.run, Repo: p.repo, WorkDir: p.workDir, Config: p.cfg, ForgeContext: p.forge, DB: database,
		Log: func(string) {}, LogChunk: func(string) {}, LogFile: func(string) {}}
}

// launchReopenedRun runs Executor.Reopen in the background, tracked like any
// active run so a new push supersedes it.
func (m *RunManager) launchReopenedRun(plan *recoveredRunPlan) {
	runCtx, cancel := context.WithCancelCause(context.Background())
	executor := pipeline.NewExecutor(m.db, m.paths, plan.cfg, plan.agent, plan.steps, m.broadcast)
	executor.SetForgeContext(plan.forge)
	done := make(chan struct{})
	m.mu.Lock()
	m.executors[plan.run.ID] = executor
	m.cancels[plan.run.ID] = cancel
	m.dones[plan.run.ID] = done
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		startedAt := time.Now()
		defer m.wg.Done()
		defer close(done)
		defer func() {
			if recovered := recover(); recovered != nil {
				errMsg := fmt.Sprintf("internal panic: %v", recovered)
				if err := m.db.UpdateRunErrorStatus(plan.run.ID, errMsg, types.RunFailed); err != nil {
					slog.Error("failed to update reopened run after panic", "run_id", plan.run.ID, "error", err)
				}
			}
			cancel(nil)
			_ = plan.agent.Close()
			m.closeSubscribers(plan.run.ID)
			m.removeRunWorktree(plan.repo.ID, plan.run.ID, plan.gateDir, plan.workDir, "reopened_run_finished")
			m.cleanupRunEvidence(plan.cfg, plan.run.ID)
			m.mu.Lock()
			delete(m.executors, plan.run.ID)
			delete(m.cancels, plan.run.ID)
			delete(m.dones, plan.run.ID)
			m.mu.Unlock()
		}()
		if err := executor.Reopen(runCtx, plan.run, plan.repo, plan.workDir); err != nil {
			slog.Error("reopened run stopped", "run_id", plan.run.ID, "error", err)
		}
		telemetry.Track("run", telemetry.Fields{
			"action":      "finished",
			"trigger":     "decision_change",
			"agent":       string(plan.cfg.Agent),
			"branch_role": telemetryBranchRole(plan.run.Branch, plan.repo.DefaultBranch),
			"status":      string(plan.run.Status),
			"duration_ms": time.Since(startedAt).Milliseconds(),
		})
	}()
}

// reopenWaitLimit bounds the wait for a finished run's goroutine, which after
// the pipeline still captures eval cases (evalAutoCaptureTimeout) and removes
// the worktree.
const reopenWaitLimit = evalAutoCaptureTimeout + time.Minute

// waitForRunGoroutine returns once the run has no executor goroutine left.
func (m *RunManager) waitForRunGoroutine(ctx context.Context, runID string) error {
	m.mu.Lock()
	done := m.dones[runID]
	m.mu.Unlock()
	if done == nil {
		return nil
	}
	timer := time.NewTimer(reopenWaitLimit)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fmt.Errorf("run %s is still finishing; send the decisions again shortly", runID)
	}
}
