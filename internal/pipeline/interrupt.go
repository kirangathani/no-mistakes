package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/netprobe"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// A step can stop part-way when the network drops (R23). The executor then
// neither fails the run nor goes back to an earlier step: it waits for the
// network on the same step and runs it again, and the step resumes from the
// progress it recorded (its results ledger, coverage record, review or
// screenshot journal, or the Document step's pre-turn tree).
//
// While a step runs, a monitor probes the network every monitorInterval. An
// attempt is interrupted when:
//   - it returned an error and the network is down now, or went down at any
//     point during the attempt (this catches an agent that hung on a dead
//     connection and only timed out after the network came back);
//   - an agent turn is in flight and the network has been down for
//     cancelAfterDownProbes probes in a row: the attempt is cancelled at once
//     rather than left to run into the agent's own timeout. Only a running
//     agent turn is cut short, never a commit or a push in progress;
//   - it is a command step (Lint, Test) that parked on a failure, the network
//     was up when the attempt started, and it went down during it (a failure
//     that started offline is a result: working offline must still report
//     real failures);
//   - an agent call failed with a transport error while the network is up,
//     at most maxTransportRetries times.
// A no-write guard violation, a cancelled run, and every other failure are
// results, exactly as before.

// interruptSeams are the probe and timings, set by tests on one executor so
// parallel tests never share them.
type interruptSeams struct {
	reachable        func(ctx context.Context, hosts []string) bool
	pollInterval     time.Duration
	monitorInterval  time.Duration
	transportBackoff time.Duration
}

const (
	maxTransportRetries = 3
	// cancelAfterDownProbes consecutive failed probes cancel an agent step's
	// attempt: one failed probe can be a blip the agent's own retries ride out.
	cancelAfterDownProbes = 2
)

var errNetworkDidNotReturn = errors.New("the network did not return within network_wait")

func (s interruptSeams) probe(ctx context.Context, hosts []string) bool {
	if s.reachable != nil {
		return s.reachable(ctx, hosts)
	}
	// Unit tests never dial the real network: a failing step would add a
	// dial to every test, and on an offline machine wait out network_wait.
	// Tests that exercise interruptions set the seam.
	if testing.Testing() {
		return true
	}
	return netprobe.Reachable(ctx, hosts, 5*time.Second)
}

func (s interruptSeams) poll() time.Duration {
	if s.pollInterval > 0 {
		return s.pollInterval
	}
	return 15 * time.Second
}

func (s interruptSeams) monitor() time.Duration {
	if s.monitorInterval > 0 {
		return s.monitorInterval
	}
	return 30 * time.Second
}

func (s interruptSeams) backoff() time.Duration {
	if s.transportBackoff > 0 {
		return s.transportBackoff
	}
	return 30 * time.Second
}

// commandStep reports whether a step parks on configured command failures.
func commandStep(name types.StepName) bool {
	return name == types.StepLint || name == types.StepTest
}

// networkWatch is one attempt's view of the network.
type networkWatch struct {
	wentDown atomic.Bool
	stop     chan struct{}
	done     chan struct{}
}

// watchNetwork probes the network every monitor interval until stopped,
// recording whether it went down, and cancels the attempt when it has been
// down cancelAfterDownProbes times in a row while an agent turn is in flight.
func (e *Executor) watchNetwork(ctx context.Context, hosts []string, cancelAttempt func()) *networkWatch {
	w := &networkWatch{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		streak := 0
		for {
			select {
			case <-w.stop:
				return
			case <-ctx.Done():
				return
			case <-time.After(e.interrupt.monitor()):
			}
			if e.interrupt.probe(ctx, hosts) {
				streak = 0
				continue
			}
			if ctx.Err() != nil {
				return // a probe the attempt's end cut short says nothing
			}
			w.wentDown.Store(true)
			streak++
			if streak >= cancelAfterDownProbes && e.agentTurns.Load() > 0 {
				cancelAttempt()
			}
		}
	}()
	return w
}

// finish stops the watch and reports whether the network went down.
func (w *networkWatch) finish() bool {
	close(w.stop)
	<-w.done
	return w.wentDown.Load()
}

// executeInterruptible runs the step and, while its failures are
// interruptions, waits and runs it again with sctx.Interruptions counting the
// interrupted attempts. It returns the first non-interruption result.
func (e *Executor) executeInterruptible(ctx context.Context, step Step, sctx *StepContext) (*StepOutcome, error) {
	if sctx.Memo == nil {
		sctx.Memo = map[string]string{}
	}
	hosts := netprobe.Hosts(e.networkProbeHosts(), os.Getenv)
	wait := config.DefaultNetworkWait
	if e.config != nil && e.config.NetworkWait > 0 {
		wait = e.config.NetworkWait
	}
	name := step.Name()
	transportRetries := 0
	var waitingSince time.Time
	interrupted := func(reason string) error {
		if waitingSince.IsZero() {
			waitingSince = time.Now()
		}
		sctx.Log(fmt.Sprintf("%s was interrupted: %s. Waiting for the network; earlier steps stay done and this step resumes from its recorded progress", name, reason))
		if !e.interrupt.probe(ctx, hosts) {
			if werr := e.waitForNetwork(ctx, hosts, waitingSince.Add(wait)); werr != nil {
				return werr
			}
		}
		sctx.Log(fmt.Sprintf("the network is back; re-running %s from its recorded progress", name))
		sctx.Interruptions++
		transportRetries = 0
		return nil
	}
	giveUp := func(outcome *StepOutcome, waitErr, stepErr error) (*StepOutcome, error) {
		if errors.Is(waitErr, errNetworkDidNotReturn) {
			e.recordInterruptedStep(sctx, step)
			return outcome, fmt.Errorf("%s: %w (%s); the run can resume this step from its progress when re-attached on the same head: %v", name, waitErr, wait, stepErr)
		}
		return outcome, stepErr
	}
	for {
		upAtStart := !commandStep(name) || e.interrupt.probe(ctx, hosts)
		attemptCtx, cancelAttempt := context.WithCancel(ctx)
		sctx.Ctx = attemptCtx
		watch := e.watchNetwork(attemptCtx, hosts, cancelAttempt)
		outcome, err := step.Execute(sctx)
		cancelAttempt()
		wentDown := watch.finish()
		sctx.Ctx = ctx
		if ctx.Err() != nil {
			return outcome, err
		}
		if err == nil {
			if outcome == nil || !(outcome.NeedsApproval || outcome.Stop != "") || !commandStep(name) || !upAtStart {
				return outcome, nil
			}
			if !wentDown && e.interrupt.probe(ctx, hosts) {
				return outcome, nil
			}
			if interrupted("its commands failed while the network dropped") != nil {
				return outcome, nil // the network never came back: the park stands
			}
			continue
		}
		if errors.Is(err, ErrAgentWroteWorktree) {
			return outcome, err
		}
		if wentDown || !e.interrupt.probe(ctx, hosts) {
			if werr := interrupted(fmt.Sprintf("the network dropped (%v)", err)); werr != nil {
				return giveUp(outcome, werr, err)
			}
			continue
		}
		label, transport := agent.IsTransportError(err)
		if !transport || transportRetries >= maxTransportRetries {
			return outcome, err
		}
		transportRetries++
		delay := time.Duration(transportRetries) * e.interrupt.backoff()
		sctx.Log(fmt.Sprintf("%s was interrupted by a dropped agent call (%s); retrying in %s (%d of %d) from its recorded progress", name, label, delay, transportRetries, maxTransportRetries))
		select {
		case <-ctx.Done():
			return outcome, err
		case <-time.After(delay):
		}
		sctx.Interruptions++
	}
}

// waitForNetwork polls the probe until a host answers, the deadline passes
// (errNetworkDidNotReturn), or ctx ends (its error).
func (e *Executor) waitForNetwork(ctx context.Context, hosts []string, deadline time.Time) error {
	lastLog := time.Now()
	for {
		if time.Now().After(deadline) {
			return errNetworkDidNotReturn
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(e.interrupt.poll()):
		}
		if e.interrupt.probe(ctx, hosts) {
			return nil
		}
		if time.Since(lastLog) >= 10*time.Minute {
			slog.Info("still waiting for the network", "hosts", hosts)
			lastLog = time.Now()
		}
	}
}

func (e *Executor) networkProbeHosts() []string {
	if e.config == nil {
		return nil
	}
	return e.config.NetworkProbeHosts
}

// recordInterruptedStep marks the run as interrupted at step, so a later run
// on the same head can resume it there (resume.go).
func (e *Executor) recordInterruptedStep(sctx *StepContext, step Step) {
	if e.db == nil || sctx.Run == nil {
		return
	}
	if err := e.db.SetRunInterruptedStep(sctx.Run.ID, string(step.Name())); err != nil {
		slog.Warn("failed to record the interrupted step", "run_id", sctx.Run.ID, "error", err)
	}
}
