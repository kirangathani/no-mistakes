package pipeline

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// FirstReviewRound is the only door to the deep first review, so it must be
// true on exactly one execution: a live run's first review round. A re-entry
// at the review's own gate (an answer round) keeps the single-review contract.
func TestExecutor_FirstReviewRoundIsOnlyTheLiveFirstRound(t *testing.T) {
	database, p, run, repo := setupTest(t)
	var mu sync.Mutex
	var seen []bool
	round := 0
	step := &adaptiveCallStep{
		name: types.StepReview,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			mu.Lock()
			seen = append(seen, sctx.FirstReviewRound)
			mu.Unlock()
			round++
			if round == 1 {
				return &StepOutcome{
					NeedsApproval:   true,
					Findings:        `{"findings":[{"id":"question-q1","severity":"warning","description":"Review question awaiting an answer: intended?","action":"ask-user","category":"review-question"}],"summary":"1"}`,
					ReviewedPaths:   []string{"a.go"},
					ReviewablePaths: []string{"a.go"},
				}, nil
			}
			return &StepOutcome{ReviewedPaths: []string{"a.go"}, ReviewablePaths: []string{"a.go"}}, nil
		},
	}
	exec := NewExecutor(database, p, &config.Config{}, nil, []Step{step}, nil)
	done, _ := startExecutor(t, exec, run, repo, t.TempDir())
	waitForStepStatus(t, database, run.ID, types.StepReview, types.StepStatusAwaitingApproval)
	if err := exec.Respond(types.StepReview, types.ActionAnswer); err != nil {
		t.Fatalf("answer: %v", err)
	}
	waitExecutorDone(t, done)

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || !seen[0] || seen[1] {
		t.Fatalf("FirstReviewRound per round = %v, want [true false]: only the first live round may take the deep review", seen)
	}
}

// A run re-entered through crash recovery started under an earlier daemon, so
// a review step it reaches afterwards keeps the contract the run started with.
func TestExecutor_RecoveredRunNeverGetsAFirstReviewRound(t *testing.T) {
	database, p, run, repo := setupTest(t)
	if err := database.UpdateRunStatus(run.ID, types.RunRunning); err != nil {
		t.Fatal(err)
	}
	gateResult, err := database.InsertStepResult(run.ID, types.StepRebase)
	if err != nil {
		t.Fatal(err)
	}
	reviewResult, err := database.InsertStepResult(run.ID, types.StepReview)
	if err != nil {
		t.Fatal(err)
	}
	_ = reviewResult
	if err := database.StartStep(gateResult.ID); err != nil {
		t.Fatal(err)
	}
	findings := `{"findings":[{"id":"rebase-1","severity":"warning","description":"conflict needs a decision","action":"ask-user"}],"summary":"1"}`
	if err := database.SetStepFindings(gateResult.ID, findings); err != nil {
		t.Fatal(err)
	}
	if _, err := database.InsertStepRound(gateResult.ID, 1, "initial", &findings, nil, 25); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateStepStatusWithDuration(gateResult.ID, types.StepStatusAwaitingApproval, 25); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunAwaitingAgent(run.ID); err != nil {
		t.Fatal(err)
	}
	run, err = database.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}

	gate := &mockStep{name: types.StepRebase}
	var mu sync.Mutex
	var seen []bool
	review := &adaptiveCallStep{
		name: types.StepReview,
		fn: func(sctx *StepContext) (*StepOutcome, error) {
			mu.Lock()
			seen = append(seen, sctx.FirstReviewRound)
			mu.Unlock()
			return &StepOutcome{}, nil
		},
	}
	exec := NewExecutor(database, p, &config.Config{}, nil, []Step{gate, review}, nil)
	done := make(chan error, 1)
	go func() { done <- exec.Resume(context.Background(), run, repo, t.TempDir()) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := exec.Respond(types.StepRebase, types.ActionApprove); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the recovered gate never became respondable")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("recovered executor timed out")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] {
		t.Fatalf("FirstReviewRound on the recovered run = %v, want [false]", seen)
	}
}
