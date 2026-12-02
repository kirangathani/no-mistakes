package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// flakyStep fails its first failFirst executions with err, recording the
// Interruptions count each execution saw.
type flakyStep struct {
	name      types.StepName
	failFirst int
	err       error
	mu        sync.Mutex
	seen      []int
}

func (f *flakyStep) Name() types.StepName { return f.name }
func (f *flakyStep) Execute(sctx *StepContext) (*StepOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, sctx.Interruptions)
	if len(f.seen) <= f.failFirst {
		return nil, f.err
	}
	return &StepOutcome{}, nil
}

func (f *flakyStep) executions() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

// probeSequence answers the network probe from answers, then true.
func probeSequence(answers ...bool) func(context.Context, []string) bool {
	var i atomic.Int64
	return func(context.Context, []string) bool {
		n := int(i.Add(1)) - 1
		if n < len(answers) {
			return answers[n]
		}
		return true
	}
}

func interruptExecutor(t *testing.T, cfg *config.Config, reachable func(context.Context, []string) bool, steps ...Step) (*Executor, func() error) {
	t.Helper()
	database, p, run, repo := setupTest(t)
	e := NewExecutor(database, p, cfg, nil, steps, nil)
	e.interrupt = interruptSeams{reachable: reachable, pollInterval: time.Millisecond, transportBackoff: time.Millisecond}
	return e, func() error { return e.Execute(context.Background(), run, repo, t.TempDir()) }
}

// R23 / NM-I1: a step that failed while the network was down waits for it
// and runs again, resuming (Interruptions > 0); no earlier step re-runs.
func TestExecutor_NetworkDropWaitsAndReRunsOnlyTheInterruptedStep(t *testing.T) {
	t.Parallel()
	lint := newPassStep(types.StepLint)
	review := &flakyStep{name: types.StepReview, failFirst: 1, err: errors.New("agent review: exit status 1")}
	_, run := interruptExecutor(t, nil, probeSequence(false, false), lint, review)
	if err := run(); err != nil {
		t.Fatalf("a network drop failed the run: %v", err)
	}
	if lint.callCount() != 1 {
		t.Fatalf("an earlier step re-ran %d times", lint.callCount())
	}
	if got := review.executions(); !slices.Equal(got, []int{0, 1}) {
		t.Fatalf("review executions saw interruptions %v, want [0 1]", got)
	}
}

// A failure while the network is up is a result, never an interruption.
func TestExecutor_AFailureWithTheNetworkUpNeverWaits(t *testing.T) {
	t.Parallel()
	review := &flakyStep{name: types.StepReview, failFirst: 1, err: errors.New("whole-program lint failed with exit code 2")}
	_, run := interruptExecutor(t, nil, probeSequence(), review)
	if err := run(); err == nil {
		t.Fatal("a code failure did not fail the run")
	}
	if got := review.executions(); len(got) != 1 {
		t.Fatalf("a code failure re-ran the step: %v", got)
	}
}

// A dropped agent call with the network up is retried a bounded number of
// times, then fails as before.
func TestExecutor_TransportErrorsRetryBoundedWithTheNetworkUp(t *testing.T) {
	t.Parallel()
	review := &flakyStep{name: types.StepReview, failFirst: 100, err: fmt.Errorf("agent review: %w", errors.New("read tcp: connection reset by peer"))}
	_, run := interruptExecutor(t, nil, probeSequence(), review)
	if err := run(); err == nil {
		t.Fatal("endless transport errors did not fail the run")
	}
	if got := review.executions(); len(got) != 1+maxTransportRetries {
		t.Fatalf("executions = %d, want %d", len(got), 1+maxTransportRetries)
	}
}

// A no-write guard violation always fails, whatever the network says.
func TestExecutor_GuardViolationNeverWaits(t *testing.T) {
	t.Parallel()
	review := &flakyStep{name: types.StepReview, failFirst: 1, err: fmt.Errorf("%w in step review", ErrAgentWroteWorktree)}
	_, run := interruptExecutor(t, nil, func(context.Context, []string) bool { return false }, review)
	if err := run(); err == nil || len(review.executions()) != 1 {
		t.Fatalf("guard violation: err=%v executions=%v", err, review.executions())
	}
}

// The wait is bounded by network_wait; giving up records the interrupted
// step so a later run on the same head can resume it.
func TestExecutor_NetworkWaitBoundsTheWaitAndRecordsTheStep(t *testing.T) {
	t.Parallel()
	review := &flakyStep{name: types.StepReview, failFirst: 100, err: errors.New("agent review: exit status 1")}
	cfg := &config.Config{NetworkWait: 20 * time.Millisecond}
	e, run := interruptExecutor(t, cfg, func(context.Context, []string) bool { return false }, review)
	err := run()
	if err == nil || !strings.Contains(err.Error(), "did not return within network_wait") {
		t.Fatalf("err = %v", err)
	}
	runs, _ := e.db.GetRunsByRepo("testrepo")
	facts, ferr := e.db.GetRunResumeFacts(runs[0].ID)
	if ferr != nil || facts == nil || facts.InterruptedStep != string(types.StepReview) {
		t.Fatalf("interrupted step not recorded: %+v, %v", facts, ferr)
	}
}
