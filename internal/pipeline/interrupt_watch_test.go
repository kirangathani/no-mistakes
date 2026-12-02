package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// scriptedStep runs attempt(n, sctx) for its nth execution (from 0).
type scriptedStep struct {
	name     types.StepName
	attempt  func(n int, sctx *StepContext) (*StepOutcome, error)
	attempts atomic.Int32
	seen     []int
}

func (s *scriptedStep) Name() types.StepName { return s.name }
func (s *scriptedStep) Execute(sctx *StepContext) (*StepOutcome, error) {
	n := int(s.attempts.Add(1)) - 1
	s.seen = append(s.seen, sctx.Interruptions)
	return s.attempt(n, sctx)
}

// fakeNetwork is a network tests switch on and off.
func fakeNetwork(e *Executor) *atomic.Bool {
	var up atomic.Bool
	up.Store(true)
	e.interrupt = interruptSeams{
		reachable:        func(context.Context, []string) bool { return up.Load() },
		pollInterval:     time.Millisecond,
		monitorInterval:  2 * time.Millisecond,
		transportBackoff: time.Millisecond,
	}
	return &up
}

func runInterruptible(t *testing.T, e *Executor, step Step) (*StepOutcome, error) {
	t.Helper()
	sctx := &StepContext{Ctx: context.Background(), Log: func(string) {}}
	return e.executeInterruptible(context.Background(), step, sctx)
}

// An agent turn hanging on a dead connection is cancelled once the network
// has been down for cancelAfterDownProbes probes, instead of running into the
// agent's own timeout, and is re-run when the network is back. Without an
// agent turn in flight (a commit, a push) nothing is cancelled.
func TestExecuteInterruptible_CancelsAHangingAgentTurnWhenTheNetworkDrops(t *testing.T) {
	t.Parallel()
	for _, turnInFlight := range []bool{true, false} {
		e := &Executor{}
		up := fakeNetwork(e)
		var hung time.Duration
		step := &scriptedStep{name: types.StepReview, attempt: func(n int, sctx *StepContext) (*StepOutcome, error) {
			if n > 0 {
				return &StepOutcome{}, nil
			}
			if turnInFlight {
				e.agentTurns.Add(1)
				defer e.agentTurns.Add(-1)
			}
			up.Store(false)
			go func() { time.Sleep(100 * time.Millisecond); up.Store(true) }()
			start := time.Now()
			select {
			case <-sctx.Ctx.Done():
			case <-time.After(time.Second):
			}
			hung = time.Since(start)
			if err := sctx.Ctx.Err(); err != nil {
				return nil, fmt.Errorf("agent review: %w", err)
			}
			return nil, errors.New("agent review: timed out")
		}}
		if _, err := runInterruptible(t, e, step); err != nil {
			t.Fatal(err)
		}
		cancelled := hung < 900*time.Millisecond
		if cancelled != turnInFlight || step.attempts.Load() != 2 || step.seen[1] != 1 {
			t.Fatalf("turn in flight %v: hung %s, attempts %d, interruptions %v", turnInFlight, hung, step.attempts.Load(), step.seen)
		}
	}
}

// A failure whose cause was a drop that ended before the post-failure probe
// is still an interruption: the monitor saw the network go down.
func TestExecuteInterruptible_ADropThatEndedBeforeTheFailureStillCounts(t *testing.T) {
	t.Parallel()
	e := &Executor{}
	up := fakeNetwork(e)
	step := &scriptedStep{name: types.StepPush, attempt: func(n int, sctx *StepContext) (*StepOutcome, error) {
		if n > 0 {
			return &StepOutcome{}, nil
		}
		up.Store(false)
		time.Sleep(30 * time.Millisecond)
		up.Store(true)
		return nil, errors.New("git push: exit status 128")
	}}
	if _, err := runInterruptible(t, e, step); err != nil || step.attempts.Load() != 2 {
		t.Fatalf("err %v, attempts %d", err, step.attempts.Load())
	}
}

// A Lint or Test failure is an interruption only when the network was up as
// the attempt started and dropped during it; one that began offline, or with
// the network up throughout, is a result.
func TestExecuteInterruptible_CommandFailuresWaitOnlyWhenTheNetworkDroppedMidAttempt(t *testing.T) {
	t.Parallel()
	park := &StepOutcome{NeedsApproval: true, Findings: `{"findings":[{"severity":"error","description":"tests failed"}]}`}
	for _, tc := range []struct {
		name      string
		startUp   bool
		dropMid   bool
		wantTries int32
	}{
		{"dropped mid-attempt", true, true, 2},
		{"offline from the start", false, false, 1},
		{"up throughout", true, false, 1},
	} {
		e := &Executor{}
		up := fakeNetwork(e)
		up.Store(tc.startUp)
		step := &scriptedStep{name: types.StepTest, attempt: func(n int, sctx *StepContext) (*StepOutcome, error) {
			if n > 0 {
				return &StepOutcome{}, nil
			}
			if tc.dropMid {
				up.Store(false)
				time.Sleep(30 * time.Millisecond)
				up.Store(true)
			}
			return park, nil
		}}
		outcome, err := runInterruptible(t, e, step)
		if err != nil || step.attempts.Load() != tc.wantTries {
			t.Fatalf("%s: err %v, attempts %d, want %d", tc.name, err, step.attempts.Load(), tc.wantTries)
		}
		if tc.wantTries == 1 && outcome != park {
			t.Fatalf("%s: the park did not stand", tc.name)
		}
	}
}

// A cancelled run never waits, even while the network is down.
func TestExecuteInterruptible_ACancelledRunNeverWaits(t *testing.T) {
	t.Parallel()
	e := &Executor{}
	up := fakeNetwork(e)
	up.Store(false)
	ctx, cancel := context.WithCancel(context.Background())
	step := &scriptedStep{name: types.StepReview, attempt: func(int, *StepContext) (*StepOutcome, error) {
		cancel()
		return nil, context.Canceled
	}}
	sctx := &StepContext{Ctx: ctx, Log: func(string) {}}
	if _, err := e.executeInterruptible(ctx, step, sctx); err == nil || step.attempts.Load() != 1 {
		t.Fatalf("err %v, attempts %d", err, step.attempts.Load())
	}
}
