package pipeline

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/telemetry"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func TestExecutor_AwaitingAgentMarkerSetOnGateClearedOnRespond(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()

	step := &adaptiveCallStep{
		name: types.StepReview,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			return &StepOutcome{
				NeedsApproval: true,
				Findings:      `{"findings":[{"severity":"warning","description":"needs a human","action":"ask-user"}],"summary":"1 issue"}`,
			}, nil
		},
	}

	exec := NewExecutor(database, p, nil, nil, []Step{step}, nil)

	done := make(chan error, 1)
	go func() {
		done <- exec.Execute(context.Background(), run, repo, workDir)
	}()

	// Entering the gate flips the pollable parked marker on.
	waitForStepStatus(t, database, run.ID, types.StepReview, types.StepStatusAwaitingApproval)
	parked, err := database.GetRun(run.ID)
	if err != nil {
		t.Fatalf("get run while parked: %v", err)
	}
	if parked.AwaitingAgentSince == nil {
		t.Fatal("AwaitingAgentSince = nil while parked at gate, want a timestamp")
	}

	// Responding clears it as the run resumes, so the marker is non-nil only
	// while the run is actually parked awaiting the agent.
	if err := exec.Respond(types.StepReview, types.ActionApprove); err != nil {
		t.Fatalf("respond: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("executor error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("executor timed out")
	}

	resumed, err := database.GetRun(run.ID)
	if err != nil {
		t.Fatalf("get run after respond: %v", err)
	}
	if resumed.AwaitingAgentSince != nil {
		t.Errorf("AwaitingAgentSince = %d after respond, want nil", *resumed.AwaitingAgentSince)
	}
}

// A review gate parked on its reviewer's open question survives a daemon
// restart: Resume re-parks it without re-running the completed review pass,
// and the answer re-enters the step as a finalize turn that resumes the
// persisted reviewer session. A legacy fixer session row left by an older
// daemon must not break recovery.
func TestExecutor_ResumeRestoresParkedGateAndReviewSessions(t *testing.T) {
	database, p, run, repo := setupTest(t)
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	stepResult, err := database.InsertStepResult(run.ID, types.StepReview)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.StartStep(stepResult.ID); err != nil {
		t.Fatal(err)
	}
	initial, err := database.GetStepResult(stepResult.ID)
	if err != nil || initial == nil || initial.StartedAt == nil {
		t.Fatalf("read initial step timing: step=%+v err=%v", initial, err)
	}
	initialStartedAt := *initial.StartedAt
	findings := `{"findings":[{"id":"question-q1","severity":"warning","description":"Review question awaiting an answer: keep the legacy route?","action":"ask-user","category":"review-question"}],"summary":"one open question"}`
	if err := database.SetStepFindings(stepResult.ID, findings); err != nil {
		t.Fatal(err)
	}
	if _, err := database.InsertReviewStepRound(stepResult.ID, 1, "initial", &findings, nil, "1111111111111111111111111111111111111111", 25); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateStepStatusWithDuration(stepResult.ID, types.StepStatusAwaitingApproval, 25); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunAwaitingAgent(run.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertRunAgentSession(run.ID, string(SessionRoleReviewer), "fake", "reviewer-session"); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertRunAgentSession(run.ID, "review-fixer", "fake", "fixer-session"); err != nil {
		t.Fatal(err)
	}
	run, err = database.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}

	fake := newFakeSessionAgent()
	finalizeStarted := make(chan struct{})
	releaseFinalize := make(chan struct{})
	step := &adaptiveCallStep{
		name: types.StepReview,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			if !sctx.FinalizingAnswers {
				return nil, fmt.Errorf("recovered gate must not rerun its completed review pass")
			}
			close(finalizeStarted)
			<-releaseFinalize
			if _, err := sctx.RunAgentSession(SessionRoleReviewer, agent.RunOpts{Prompt: "finalize"}); err != nil {
				return nil, err
			}
			return &StepOutcome{ReviewApprovedHeadSHA: "2222222222222222222222222222222222222222"}, nil
		},
	}
	exec := NewExecutor(database, p, &config.Config{SessionReuse: true}, fake, []Step{step}, nil)
	// The finalize turn goes through the no-write guard, which needs a repository.
	workDir := t.TempDir()
	initGitRepo(t, workDir)
	done := make(chan error, 1)
	released := false
	finished := false
	defer func() {
		if !released {
			close(releaseFinalize)
		}
		if finished {
			return
		}
		select {
		case err := <-done:
			if err != nil && !t.Failed() {
				t.Errorf("resume: %v", err)
			}
		case <-time.After(5 * time.Second):
			if !t.Failed() {
				t.Error("recovered executor timed out")
			}
		}
	}()
	for time.Now().Unix() <= initialStartedAt {
		time.Sleep(10 * time.Millisecond)
	}
	go func() {
		done <- exec.Resume(context.Background(), run, repo, workDir)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		err := exec.Respond(types.StepReview, types.ActionAnswer)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("recovered gate never accepted a response: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-finalizeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("recovered finalize turn did not start")
	}
	running, err := database.GetStepResult(stepResult.ID)
	if err != nil || running == nil {
		t.Fatalf("read recovered running step: step=%+v err=%v", running, err)
	}
	if running.Status != types.StepStatusRunning {
		t.Errorf("recovered finalize step status = %s, want %s", running.Status, types.StepStatusRunning)
	}
	if running.StartedAt == nil || *running.StartedAt != initialStartedAt {
		t.Errorf("recovered finalize step started_at = %v, want preserved %d", running.StartedAt, initialStartedAt)
	}
	close(releaseFinalize)
	released = true
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
		finished = true
	case <-time.After(5 * time.Second):
		t.Fatal("recovered executor timed out")
	}

	if len(fake.calls) != 1 {
		t.Fatalf("agent invocations = %d, want the finalize turn only", len(fake.calls))
	}
	if fake.calls[0].session == nil || fake.calls[0].session.ID != "reviewer-session" {
		t.Fatalf("finalize session = %+v, want the persisted reviewer-session", fake.calls[0].session)
	}
	resumed, err := database.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != types.RunCompleted || resumed.AwaitingAgentSince != nil {
		t.Fatalf("recovered run = status %s awaiting %v, want completed and unparked", resumed.Status, resumed.AwaitingAgentSince)
	}
	if resumed.ReviewApprovedHeadSHA == nil || *resumed.ReviewApprovedHeadSHA != "2222222222222222222222222222222222222222" {
		t.Fatalf("recovered finalize approval = %#v", resumed.ReviewApprovedHeadSHA)
	}
}

func TestExecutor_ResumePromotesDurableReviewedCandidateOnApproval(t *testing.T) {
	database, p, run, repo := setupTest(t)
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	stepResult, err := database.InsertStepResult(run.ID, types.StepReview)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.StartStep(stepResult.ID); err != nil {
		t.Fatal(err)
	}
	findings := `{"findings":[{"id":"review-1","severity":"warning","description":"decision","action":"ask-user"}]}`
	const reviewedHead = "3333333333333333333333333333333333333333"
	if err := database.SetStepFindings(stepResult.ID, findings); err != nil {
		t.Fatal(err)
	}
	if _, err := database.InsertReviewStepRound(stepResult.ID, 1, "initial", &findings, nil, reviewedHead, 10); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateStepStatusWithDuration(stepResult.ID, types.StepStatusAwaitingApproval, 10); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunAwaitingAgent(run.ID); err != nil {
		t.Fatal(err)
	}
	run, err = database.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}

	exec := NewExecutor(database, p, &config.Config{}, nil, []Step{newApprovalStep(types.StepReview, findings)}, nil)
	workDir := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- exec.Resume(context.Background(), run, repo, workDir) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := exec.Respond(types.StepReview, types.ActionApprove); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("recovered review never accepted approval")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got, err := database.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ReviewApprovedHeadSHA == nil || *got.ReviewApprovedHeadSHA != reviewedHead {
		t.Fatalf("recovered approval = %#v, want %s", got.ReviewApprovedHeadSHA, reviewedHead)
	}
}

func TestExecutor_CustomGateTelemetryRedactsLabel(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()
	stepName := types.CustomGateStepName(types.StepReview, "private-policy")

	recorder := &telemetryRecorder{}
	restore := telemetry.SetDefaultForTesting(recorder)
	defer restore()

	callCount := 0
	step := &adaptiveCallStep{
		name: stepName,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			callCount++
			if callCount == 1 {
				return &StepOutcome{NeedsApproval: true, Findings: `{"findings":[{"severity":"error","description":"bug one","action":"auto-fix"},{"severity":"warn","description":"bug two","action":"ask-user"}],"summary":"2 issues"}`}, nil
			}
			return &StepOutcome{ExitCode: 0}, nil
		},
	}

	exec := NewExecutor(database, p, &config.Config{Agent: types.AgentClaude}, nil, []Step{step}, nil)

	done := make(chan error, 1)
	go func() {
		done <- exec.Execute(context.Background(), run, repo, workDir)
	}()

	waitForStepStatus(t, database, run.ID, stepName, types.StepStatusAwaitingApproval)

	if err := exec.Respond(stepName, types.ActionApprove); err != nil {
		t.Fatalf("respond error: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("executor timed out")
	}

	approvalEvent := recorder.find("approval", "action", "approve")
	if approvalEvent == nil {
		t.Fatal("expected approval telemetry event")
	}
	if got := approvalEvent.fields["step"]; got != "gate" {
		t.Fatalf("approval step = %v, want gate", got)
	}

	stepEvent := recorder.find("step", "status", string(types.StepStatusAwaitingApproval))
	if stepEvent == nil {
		t.Fatal("expected awaiting approval step telemetry event")
	}
	if got := stepEvent.fields["step"]; got != "gate" {
		t.Fatalf("step telemetry step = %v, want gate", got)
	}
	if got := stepEvent.fields["findings_count"]; fmt.Sprint(got) != "2" {
		t.Fatalf("step findings_count = %v, want 2", got)
	}
	if got := stepEvent.fields["agent"]; got != string(types.AgentClaude) {
		t.Fatalf("step agent = %v, want %q", got, types.AgentClaude)
	}
}
