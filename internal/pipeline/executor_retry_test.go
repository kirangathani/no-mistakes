package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// The gate is announced by status alone. The working-tree diff is derived
// state served on demand (ipc.MethodGetStepDiff); it is deliberately not
// attached to the gate event, because it is unbounded and a single oversized
// frame would break the whole subscription.
func TestExecutor_GateEventDoesNotStreamTheWorktreeDiff(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()
	initGitRepo(t, workDir)

	step := &adaptiveCallStep{
		name: types.StepDocument,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			writeTestFile(t, workDir, "big.txt", strings.Repeat("worktree change\n", 4096))
			return &StepOutcome{NeedsApproval: true, Findings: `{"items":[]}`}, nil
		},
	}
	exec := NewExecutor(database, p, nil, nil, []Step{step}, nil)
	events := collectEvents(exec)
	done, _ := startExecutor(t, exec, run, repo, workDir)

	gate := waitForEvent(t, events, ipc.EventStepCompleted, string(types.StepStatusAwaitingApproval))
	if gate.StepName == nil || *gate.StepName != types.StepDocument {
		t.Errorf("gate event step = %v, want document", gate.StepName)
	}
	if encoded, err := json.Marshal(gate); err != nil {
		t.Fatal(err)
	} else if len(encoded) > 4096 {
		t.Errorf("gate frame is %d bytes; the gate event must stay small enough that no worktree change can overflow it", len(encoded))
	}

	if err := exec.Respond(types.StepDocument, types.ActionApprove); err != nil {
		t.Fatal(err)
	}
	waitExecutorDone(t, done)
}

// A protected-path refusal is retried, never fixed: retry re-runs the step from
// the top with nothing handed to an agent, returns it to running before the
// re-run, persists the re-run as a "retry" round (never a fix round), and a
// clean re-run clears the refusal's findings.
func TestExecutor_RetryReRunsAProtectedPathRefusal(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()

	retryStarted := make(chan struct{})
	releaseRetry := make(chan struct{})
	calls := 0
	step := &adaptiveCallStep{
		name: types.StepDocument,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			calls++
			if calls == 1 {
				return nil, &ProtectedPathError{Path: "package.lock", Rule: "*.lock"}
			}
			if sctx.FinalizingAnswers || sctx.CarriedFindings != "" {
				return nil, errors.New("a retry must not re-enter the step as an answer round")
			}
			close(retryStarted)
			<-releaseRetry
			return &StepOutcome{}, nil
		},
	}
	exec := NewExecutor(database, p, nil, nil, []Step{step}, nil)
	done, _ := startExecutor(t, exec, run, repo, workDir)

	waitForStepStatus(t, database, run.ID, types.StepDocument, types.StepStatusAwaitingApproval)
	if err := exec.Respond(types.StepDocument, types.ActionRetry); err != nil {
		t.Fatalf("retry at a protected-path refusal: %v", err)
	}
	select {
	case <-retryStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("retry never re-ran the step")
	}
	// The durable status leaves the gate before the re-run returns.
	waitForStepStatus(t, database, run.ID, types.StepDocument, types.StepStatusRunning)
	close(releaseRetry)
	waitExecutorDone(t, done)

	if calls != 2 {
		t.Fatalf("step executions = %d, want the retry to re-run the step once", calls)
	}
	steps, err := database.GetStepsByRun(run.ID)
	if err != nil || len(steps) != 1 {
		t.Fatalf("steps = %+v, %v", steps, err)
	}
	if steps[0].FindingsJSON != nil {
		t.Fatalf("expected the refusal's findings cleared after a clean retry, got %q", *steps[0].FindingsJSON)
	}
	rounds, err := database.GetRoundsByStep(steps[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rounds) != 2 || rounds[0].Trigger != "initial" || rounds[1].Trigger != "retry" {
		t.Fatalf("round triggers = %+v, want initial then retry", rounds)
	}
	if rounds[1].IsFixRound() {
		t.Fatal("a retry round reads as a fix round")
	}
	if rounds[0].SelectedFindingIDs != nil {
		t.Fatalf("a retry recorded a selection %q; it is not a verdict on the round", *rounds[0].SelectedFindingIDs)
	}
}

// Retry exists only where the removed fix action meant "try again". At any
// other gate it is refused, and "fix" itself is refused with the instruction
// that the coding agent fixes, commits, and re-attaches. Neither refusal
// consumes the gate.
func TestExecutor_RespondRefusesRetryOutsideARetryGateAndRefusesFix(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()

	step := newApprovalStep(types.StepReview, `{"findings":[{"severity":"warning","description":"needs a human","action":"ask-user"}],"summary":"1 issue"}`)
	exec := NewExecutor(database, p, nil, nil, []Step{step}, nil)
	done, _ := startExecutor(t, exec, run, repo, workDir)
	waitForStepStatus(t, database, run.ID, types.StepReview, types.StepStatusAwaitingApproval)

	err := exec.Respond(types.StepReview, types.ActionRetry)
	if err == nil || !strings.Contains(err.Error(), "retry applies only") || !strings.Contains(err.Error(), types.FixActionRemoved) {
		t.Fatalf("retry at an ordinary gate: err = %v, want the retry refusal naming %q", err, types.FixActionRemoved)
	}
	if err := exec.Respond(types.StepReview, types.ApprovalAction("fix")); err == nil || err.Error() != types.FixActionRemoved {
		t.Fatalf("fix: err = %v, want %q", err, types.FixActionRemoved)
	}
	if err := exec.RespondWithOverrides(types.StepReview, types.ApprovalAction("fix"), ""); err == nil || err.Error() != types.FixActionRemoved {
		t.Fatalf("fix via RespondWithOverrides: err = %v, want %q", err, types.FixActionRemoved)
	}

	select {
	case err := <-done:
		t.Fatalf("executor returned %v after refused responses, want the gate still parked", err)
	case <-time.After(50 * time.Millisecond):
	}
	if n := step.callCount(); n != 1 {
		t.Fatalf("step executed %d times, want 1: a refused response must not re-run it", n)
	}
	if err := exec.Respond(types.StepReview, types.ActionApprove); err != nil {
		t.Fatalf("approve after refusals: %v", err)
	}
	waitExecutorDone(t, done)
}

// A protected-path refusal parked across a daemon restart is retried through
// Resume the same way: approval stays refused, the step re-runs once, and the
// round reads "retry".
func TestExecutor_RecoveredProtectedPathRefusalIsRetried(t *testing.T) {
	database, p, run, repo := setupTest(t)
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	sr, err := database.InsertStepResult(run.ID, types.StepDocument)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.StartStep(sr.ID); err != nil {
		t.Fatal(err)
	}
	refusal := ProtectedPathOutcome(&ProtectedPathError{Path: "package.lock", Rule: "*.lock"})
	if _, err := database.InsertStepRound(sr.ID, 1, "initial", &refusal.Findings, nil, 1); err != nil {
		t.Fatal(err)
	}
	if err := database.ParkStepForApproval(run.ID, sr.ID, types.StepStatusAwaitingApproval, refusal.ExitCode, 1, &refusal.Findings); err != nil {
		t.Fatal(err)
	}
	run, err = database.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}

	calls := 0
	step := &adaptiveCallStep{
		name: types.StepDocument,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			calls++
			if sctx.FinalizingAnswers {
				return nil, errors.New("a recovered retry must not re-enter the step as an answer round")
			}
			return &StepOutcome{}, nil
		},
	}
	exec := NewExecutor(database, p, nil, nil, []Step{step}, nil)
	done := make(chan error, 1)
	go func() { done <- exec.Resume(context.Background(), run, repo, t.TempDir()) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		err := exec.Respond(types.StepDocument, types.ActionApprove)
		if err != nil && strings.Contains(err.Error(), "use retry") {
			break
		}
		if err == nil {
			t.Fatal("approval accepted at a recovered protected-path refusal")
		}
		if time.Now().After(deadline) {
			t.Fatalf("recovered refusal never parked: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := exec.Respond(types.StepDocument, types.ActionRetry); err != nil {
		t.Fatalf("retry at a recovered protected-path refusal: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("recovered executor timed out")
	}

	if calls != 1 {
		t.Fatalf("step executions = %d, want the retry to re-run the step once", calls)
	}
	rounds, err := database.GetRoundsByStep(sr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rounds) != 2 || rounds[1].Trigger != "retry" {
		t.Fatalf("round triggers = %+v, want the recovered re-run labelled retry", rounds)
	}
	got, err := database.GetRun(run.ID)
	if err != nil || got.Status != types.RunCompleted {
		t.Fatalf("run = %+v, %v; want completed after a clean retry", got, err)
	}
}

func TestExecutor_AssignsFindingIDsBeforePersistingAndEmitting(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()

	step := &adaptiveCallStep{
		name: types.StepReview,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			return &StepOutcome{
				NeedsApproval: true,
				Findings:      `{"findings":[{"severity":"error","description":"first","action":"auto-fix"},{"severity":"warning","description":"second","action":"auto-fix"}],"summary":"2 findings"}`,
			}, nil
		},
	}

	exec := NewExecutor(database, p, nil, nil, []Step{step}, nil)
	events := collectEvents(exec)

	done := make(chan error, 1)
	go func() {
		done <- exec.Execute(context.Background(), run, repo, workDir)
	}()

	waitForStepStatus(t, database, run.ID, types.StepReview, types.StepStatusAwaitingApproval)

	paused := waitForStepEvent(t, events, ipc.EventStepCompleted, types.StepReview)
	if paused.Findings == nil {
		t.Fatal("expected paused step event with findings")
	}

	items := mustParseFindingItems(t, *paused.Findings)
	if len(items) != 2 {
		t.Fatalf("expected 2 findings, got %d", len(items))
	}
	if items[0].ID != "review-1" || items[1].ID != "review-2" {
		t.Fatalf("unexpected finding IDs: %#v", items)
	}

	steps, err := database.GetStepsByRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if steps[0].FindingsJSON == nil {
		t.Fatal("expected findings stored in DB")
	}
	storedItems := mustParseFindingItems(t, *steps[0].FindingsJSON)
	if len(storedItems) != 2 {
		t.Fatalf("expected 2 stored findings, got %d", len(storedItems))
	}
	if storedItems[0].ID != "review-1" || storedItems[1].ID != "review-2" {
		t.Fatalf("unexpected stored finding IDs: %#v", storedItems)
	}

	if err := exec.Respond(types.StepReview, types.ActionAbort); err != nil {
		t.Fatal(err)
	}
	<-done
}

func firstStepID(t *testing.T, database *db.DB, runID string) string {
	t.Helper()
	steps, err := database.GetStepsByRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) == 0 {
		t.Fatal("no steps persisted")
	}
	return steps[0].ID
}

func TestRoundInsertIDClearsOnInsertFailure(t *testing.T) {
	round := &db.StepRound{ID: "round-2"}
	if got := roundInsertID("round-1", round, nil); got != "round-2" {
		t.Fatalf("roundInsertID success = %q, want %q", got, "round-2")
	}
	if got := roundInsertID("round-1", nil, context.Canceled); got != "" {
		t.Fatalf("roundInsertID failure = %q, want empty", got)
	}
}

func TestExecutor_StepResultIDIsExposedToSteps(t *testing.T) {
	database, p, run, repo := setupTest(t)
	workDir := t.TempDir()

	var capturedStepResultID string
	step := &adaptiveCallStep{
		name: types.StepReview,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			capturedStepResultID = sctx.StepResultID
			return &StepOutcome{}, nil
		},
	}

	exec := NewExecutor(database, p, nil, nil, []Step{step}, nil)
	if err := exec.Execute(context.Background(), run, repo, workDir); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if capturedStepResultID == "" {
		t.Fatal("expected StepContext.StepResultID to be populated")
	}
	dbSteps, err := database.GetStepsByRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(dbSteps) != 1 || dbSteps[0].ID != capturedStepResultID {
		t.Fatalf("StepResultID did not match the step's DB row (got %q, want %q)", capturedStepResultID, dbSteps[0].ID)
	}
}
