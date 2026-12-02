package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/netprobe"
)

// A step can stop part-way when the network drops (R23). The executor then
// neither fails the run nor goes back to an earlier step: it waits for the
// network on the same step and runs it again, and the step resumes from the
// progress it recorded (its results ledger, coverage record, review or
// screenshot journal, or the Document step's pre-turn tree).
//
// A failure is an interruption when the network probe cannot reach any probe
// host, or when an agent call failed with a transport error (after the
// adapter's own short retries). A configured command's exit code is a result,
// never an interruption, and a no-write guard violation always fails.

// interruptSeams are the probe and timings, set by tests on one executor so
// parallel tests never share them.
type interruptSeams struct {
	reachable        func(ctx context.Context, hosts []string) bool
	pollInterval     time.Duration
	transportBackoff time.Duration
}

const maxTransportRetries = 3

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

func (s interruptSeams) backoff() time.Duration {
	if s.transportBackoff > 0 {
		return s.transportBackoff
	}
	return 30 * time.Second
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
	transportRetries := 0
	var waitingSince time.Time
	for {
		outcome, err := step.Execute(sctx)
		if err == nil || ctx.Err() != nil || errors.Is(err, ErrAgentWroteWorktree) {
			return outcome, err
		}
		if !e.interrupt.probe(ctx, hosts) {
			if waitingSince.IsZero() {
				waitingSince = time.Now()
			}
			sctx.Log(fmt.Sprintf("%s was interrupted: the network is unreachable (%v). Waiting for it to come back; earlier steps stay done and this step resumes from its recorded progress", step.Name(), err))
			if werr := e.waitForNetwork(ctx, hosts, waitingSince.Add(wait)); werr != nil {
				if errors.Is(werr, errNetworkDidNotReturn) {
					e.recordInterruptedStep(sctx, step)
					return outcome, fmt.Errorf("%s: %w (%s); the run can resume this step from its progress when re-attached on the same head: %v", step.Name(), werr, wait, err)
				}
				return outcome, err
			}
			sctx.Log(fmt.Sprintf("the network is back; re-running %s from its recorded progress", step.Name()))
			sctx.Interruptions++
			transportRetries = 0
			continue
		}
		label, transport := agent.IsTransportError(err)
		if !transport || transportRetries >= maxTransportRetries {
			return outcome, err
		}
		transportRetries++
		delay := time.Duration(transportRetries) * e.interrupt.backoff()
		sctx.Log(fmt.Sprintf("%s was interrupted by a dropped agent call (%s); retrying in %s (%d of %d) from its recorded progress", step.Name(), label, delay, transportRetries, maxTransportRetries))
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
