package daemon

import (
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// decisionReviewStep approves its head and judges every decision change
// unaffected.
type decisionReviewStep struct{}

func (decisionReviewStep) Name() types.StepName { return types.StepReview }
func (decisionReviewStep) Execute(sctx *pipeline.StepContext) (*pipeline.StepOutcome, error) {
	return &pipeline.StepOutcome{ReviewApprovedHeadSHA: sctx.Run.HeadSHA}, nil
}
func (decisionReviewStep) JudgeDecisionChanges(sctx *pipeline.StepContext, pending []db.DecisionChange, _ bool) ([]types.Finding, error) {
	var verdicts []db.DecisionVerdict
	for _, c := range pending {
		verdicts = append(verdicts, db.DecisionVerdict{Key: c.Key, Version: c.Version, Verdict: db.DecisionVerdictUnaffected, Reason: "fine"})
	}
	_, err := sctx.DB.RecordDecisionVerdicts(sctx.Run.ID, verdicts)
	return nil, err
}

const csvDecision = `{"key":"csv","text":"Also export CSV","source":"captain-in-window","outcome":"change","finding":"","recorded_at":"2026-12-28T10:00:00Z"}` + "\n"

// A completed run is reopened at Review for a change and completes again; the
// same list sent again stores nothing; a branch with commits the run never saw
// and a merged PR are refused with nothing stored.
func TestChangeDecisions_ReopensACompletedRunAndRefusesWhatNeedsANewRun(t *testing.T) {
	p, d := startTestDaemonWithSteps(t, func() []pipeline.Step { return []pipeline.Step{decisionReviewStep{}} })
	repo, head := setupTestGitRepo(t, p, d, "decision-changes-repo")
	client, err := ipc.Dial(p.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var started ipc.StartFreshRunResult
	if err := client.Call(ipc.MethodStartFreshRun, &ipc.StartFreshRunParams{RepoID: repo.ID, Branch: "main", HeadSHA: head, Intent: "goal", LaunchNonce: "n1", ValidationGeneration: "g"}, &started); err != nil {
		t.Fatal(err)
	}
	runID := started.Receipt.RunID
	if run := waitForRunTerminalState(t, d, runID); run.Status != types.RunCompleted {
		t.Fatalf("run = %s", run.Status)
	}
	change := func(callerHead string) ipc.ChangeDecisionsResult {
		t.Helper()
		var result ipc.ChangeDecisionsResult
		if err := client.Call(ipc.MethodChangeDecisions, &ipc.ChangeDecisionsParams{RepoID: repo.ID, Branch: "main", CallerHeadSHA: callerHead, Decisions: csvDecision}, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}

	// A commit the run never validated needs a new run.
	gitCmd(t, repo.WorkingPath, "commit", "--allow-empty", "-m", "unvalidated")
	if got := change(gitOutput(t, repo.WorkingPath, "rev-parse", "HEAD")); got.Outcome != ipc.ChangeDecisionsRefused || got.Refusal != ipc.RefusalNewCommits {
		t.Fatalf("new commits = %+v", got)
	}

	got := change(head)
	if got.Outcome != ipc.ChangeDecisionsReopened || len(got.Stored) != 1 || got.Stored[0].Version != 1 {
		t.Fatalf("reopen = %+v", got)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		pending, _ := d.PendingDecisionChanges(runID)
		run, _ := d.GetRun(runID)
		if len(pending) == 0 && run.Status == types.RunCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reopened run never completed: %s, pending %v", run.Status, pending)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := change(head); got.Outcome != ipc.ChangeDecisionsUnchanged || len(got.Stored) != 0 {
		t.Fatalf("identical resend = %+v", got)
	}

	if err := d.UpdateRunPRState(runID, "merged"); err != nil {
		t.Fatal(err)
	}
	var merged ipc.ChangeDecisionsResult
	if err := client.Call(ipc.MethodChangeDecisions, &ipc.ChangeDecisionsParams{RepoID: repo.ID, Branch: "main", CallerHeadSHA: head, Decisions: ""}, &merged); err != nil {
		t.Fatal(err)
	}
	if merged.Outcome != ipc.ChangeDecisionsRefused || merged.Refusal != ipc.RefusalPRMerged {
		t.Fatalf("merged PR = %+v", merged)
	}
	if all, _ := d.DecisionChanges(runID); len(all) != 1 {
		t.Fatalf("a refusal stored a change: %+v", all)
	}
}
