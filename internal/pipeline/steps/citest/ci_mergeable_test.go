package citest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps/internal/stepstest"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func TestCIStep_TimeoutWithOpenPRNeedsApprovalAndDoesNotSleepPastDeadline(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := stepstest.SetupGitRepo(t)

	env := stepstest.FakeCIGH(t, "OPEN", "[]")

	prURL := "https://github.com/test/repo/pull/42"
	ag := &stepstest.MockAgent{AgentName: "test"}
	sctx := stepstest.NewTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 2 * time.Second

	started := time.Unix(1700000000, 0)
	now := started
	var intervals []time.Duration

	step := (&steps.CIStep{}).SetNow(func() time.Time {
		return now
	}).SetWaitForNextPoll(func(ctx context.Context, interval time.Duration) error {
		intervals = append(intervals, interval)
		now = now.Add(interval)
		return nil
	})
	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval {
		t.Fatal("expected approval when CI monitoring times out before PR is merged or closed")
	}
	var findings types.Findings
	if err := json.Unmarshal([]byte(outcome.Findings), &findings); err != nil {
		t.Fatalf("unmarshal findings: %v", err)
	}
	if !strings.Contains(findings.Summary, "timed out") {
		t.Fatalf("expected timeout finding summary, got %+v", findings)
	}
	if len(intervals) != 1 {
		t.Fatalf("expected exactly one poll wait before timeout, got %d", len(intervals))
	}
	if intervals[0] != 2*time.Second {
		t.Fatalf("wait interval = %v, want clipped timeout %v", intervals[0], 2*time.Second)
	}
}

func TestCIStep_UnknownMergeableStateDoesNotExitCleanly(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := stepstest.SetupGitRepo(t)

	checksJSON := `[{"name":"build","state":"SUCCESS","bucket":"pass"}]`
	env := stepstest.FakeCIGHMergeable(t, "OPEN", checksJSON, "UNKNOWN")

	prURL := "https://github.com/test/repo/pull/42"
	ag := &stepstest.MockAgent{AgentName: "test"}
	sctx := stepstest.NewTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 10 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sctx.Ctx = ctx

	var logs []string
	sctx.Log = func(s string) { logs = append(logs, s) }

	step := (&steps.CIStep{}).SetWaitForNextPoll(func(ctx context.Context, interval time.Duration) error {
		cancel()
		return ctx.Err()
	})

	_, err := step.Execute(sctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected polling to continue until canceled, got %v", err)
	}

	for _, l := range logs {
		if strings.Contains(l, "all CI checks passed") {
			t.Fatalf("expected UNKNOWN mergeability to block clean exit, got logs: %v", logs)
		}
	}
}

func TestCIStep_MergeableLookupErrorDoesNotReportReadyWhenChecksPass(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := stepstest.SetupGitRepo(t)

	checksJSON := `[{"name":"build","state":"SUCCESS","bucket":"pass"}]`
	env := stepstest.FakeCIGHMergeableError(t, "OPEN", checksJSON, "gh mergeable failed")

	prURL := "https://github.com/test/repo/pull/42"
	ag := &stepstest.MockAgent{AgentName: "test"}
	sctx := stepstest.NewTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 10 * time.Second

	var logs []string
	sctx.Log = func(s string) { logs = append(logs, s) }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sctx.Ctx = ctx

	step := (&steps.CIStep{}).SetWaitForNextPoll(func(ctx context.Context, interval time.Duration) error {
		cancel()
		return ctx.Err()
	})

	_, err := step.Execute(sctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected polling to continue after passing checks, got %v", err)
	}

	foundWarning := false
	for _, l := range logs {
		if strings.Contains(l, "could not check mergeable state") {
			foundWarning = true
		}
		if strings.Contains(l, "all CI checks passed - still monitoring until merged or closed") {
			t.Fatalf("expected mergeable lookup error to block ready log, got logs: %v", logs)
		}
	}
	if !foundWarning {
		t.Fatalf("expected mergeable lookup warning, got logs: %v", logs)
	}
}

func TestCIStep_PRStateLookupErrorDoesNotReportReadyWhenChecksPass(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := stepstest.SetupGitRepo(t)

	checksJSON := `[{"name":"build","state":"SUCCESS","bucket":"pass"}]`
	env := stepstest.FakeCIGHStateError(t, "gh state failed", checksJSON)

	prURL := "https://github.com/test/repo/pull/42"
	ag := &stepstest.MockAgent{AgentName: "test"}
	sctx := stepstest.NewTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 10 * time.Second

	var logs []string
	sctx.Log = func(s string) { logs = append(logs, s) }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sctx.Ctx = ctx

	step := (&steps.CIStep{}).SetWaitForNextPoll(func(ctx context.Context, interval time.Duration) error {
		cancel()
		return ctx.Err()
	})

	_, err := step.Execute(sctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected polling to continue after passing checks, got %v", err)
	}

	foundWarning := false
	for _, l := range logs {
		if strings.Contains(l, "could not check PR state") {
			foundWarning = true
		}
		if strings.Contains(l, "all CI checks passed - still monitoring until merged or closed") {
			t.Fatalf("expected PR state lookup error to block ready log, got logs: %v", logs)
		}
	}
	if !foundWarning {
		t.Fatalf("expected PR state lookup warning, got logs: %v", logs)
	}
}

func TestCIStep_TimeoutWithUnknownMergeableState_NeedsApproval(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := stepstest.SetupGitRepo(t)

	checksJSON := `[{"name":"build","state":"SUCCESS","bucket":"pass"}]`
	env := stepstest.FakeCIGHMergeable(t, "OPEN", checksJSON, "UNKNOWN")

	prURL := "https://github.com/test/repo/pull/42"
	ag := &stepstest.MockAgent{AgentName: "test"}
	sctx := stepstest.NewTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 2 * time.Second

	started := time.Unix(1700000000, 0)
	now := started
	step := (&steps.CIStep{}).SetNow(func() time.Time {
		return now
	}).SetWaitForNextPoll(func(ctx context.Context, interval time.Duration) error {
		now = now.Add(interval)
		return nil
	})

	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval {
		t.Fatal("expected NeedsApproval when mergeability stays unknown until timeout")
	}

	var findings types.Findings
	if err := json.Unmarshal([]byte(outcome.Findings), &findings); err != nil {
		t.Fatalf("unmarshal findings: %v", err)
	}

	found := false
	for _, item := range findings.Items {
		if strings.Contains(strings.ToLower(item.Description), "mergeable") || strings.Contains(strings.ToLower(item.Description), "mergeability") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected unresolved mergeability finding, got %+v", findings.Items)
	}
}

func TestCIStep_TimeoutWithKnownFailureAndPendingCheck_NeedsApproval(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := stepstest.SetupGitRepo(t)

	checksJSON := `[{"name":"build","state":"FAILURE","bucket":"fail"},{"name":"test","state":"PENDING","bucket":"pending"}]`
	env := stepstest.FakeCIGHMergeable(t, "OPEN", checksJSON, "CONFLICTING")

	prURL := "https://github.com/test/repo/pull/42"
	ag := &stepstest.MockAgent{AgentName: "test"}
	sctx := stepstest.NewTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 2 * time.Second

	started := time.Unix(1700000000, 0)
	now := started
	step := (&steps.CIStep{}).SetNow(func() time.Time {
		return now
	}).SetWaitForNextPoll(func(ctx context.Context, interval time.Duration) error {
		now = now.Add(interval)
		return nil
	})

	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval {
		t.Fatal("expected NeedsApproval when known CI issues remain at timeout")
	}

	var findings types.Findings
	if err := json.Unmarshal([]byte(outcome.Findings), &findings); err != nil {
		t.Fatalf("unmarshal findings: %v", err)
	}

	foundFailure := false
	foundConflict := false
	for _, item := range findings.Items {
		desc := strings.ToLower(item.Description)
		if strings.Contains(desc, "build") {
			foundFailure = true
		}
		if strings.Contains(desc, "merge conflict") {
			foundConflict = true
		}
	}
	if !foundFailure || !foundConflict {
		t.Fatalf("expected failing check and merge conflict findings, got %+v", findings.Items)
	}
}

func TestCIStep_TimeoutWithMergeConflictAndCheckLookupError_NeedsApproval(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := stepstest.SetupGitRepo(t)

	env := stepstest.FakeCIGHChecksError(t, "OPEN", "CONFLICTING", "gh checks failed")

	prURL := "https://github.com/test/repo/pull/42"
	ag := &stepstest.MockAgent{AgentName: "test"}
	sctx := stepstest.NewTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 2 * time.Second

	started := time.Unix(1700000000, 0)
	now := started
	step := (&steps.CIStep{}).SetNow(func() time.Time {
		return now
	}).SetWaitForNextPoll(func(ctx context.Context, interval time.Duration) error {
		now = now.Add(interval)
		return nil
	})

	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval {
		t.Fatal("expected NeedsApproval when merge conflict remains known but checks lookup fails")
	}

	var findings types.Findings
	if err := json.Unmarshal([]byte(outcome.Findings), &findings); err != nil {
		t.Fatalf("unmarshal findings: %v", err)
	}

	foundConflict := false
	for _, item := range findings.Items {
		if strings.Contains(strings.ToLower(item.Description), "merge conflict") {
			foundConflict = true
			break
		}
	}
	if !foundConflict {
		t.Fatalf("expected merge conflict finding, got %+v", findings.Items)
	}
}

func TestCIStep_WaitsForPendingChecksBeforeParking(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := stepstest.SetupGitRepo(t)

	// Poll 1: build failing, test still pending -> should NOT park yet
	// Poll 2: build failing, test also failing -> settled, parks now
	checksSequence := []string{
		`[{"name":"build","bucket":"fail"},{"name":"test","bucket":"pending"}]`,
		`[{"name":"build","bucket":"fail"},{"name":"test","bucket":"fail"}]`,
	}
	env := stepstest.FakeCIGHSequenceMergeable(t, "OPEN", checksSequence, "MERGEABLE")

	ag := &stepstest.MockAgent{AgentName: "test"}
	prURL := "https://github.com/test/repo/pull/42"
	sctx := stepstest.NewTestContext(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Run.PRURL = &prURL
	sctx.Config.CITimeout = 30 * time.Second

	var logs []string
	sctx.Log = func(s string) { logs = append(logs, s) }

	pollCount := 0
	step := (&steps.CIStep{}).SetWaitForNextPoll(func(ctx context.Context, interval time.Duration) error {
		pollCount++
		if pollCount >= 2 {
			return errors.New("CI monitor polled again instead of parking on the settled observation")
		}
		return nil
	})
	pinCIMonitorClock(step)
	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !outcome.NeedsApproval {
		t.Fatal("expected the settled failures to park")
	}
	if pollCount != 1 {
		t.Fatalf("expected one wait for the pending check before parking, got %d", pollCount)
	}
	if len(ag.Calls) != 0 {
		t.Fatalf("CI monitor called an agent: %+v", ag.Calls)
	}
	if !strings.Contains(outcome.Findings, "build") || !strings.Contains(outcome.Findings, "test") {
		t.Fatalf("findings = %s, want both failing checks named", outcome.Findings)
	}

	// Should have logged about waiting for pending checks
	foundWaiting := false
	for _, l := range logs {
		if strings.Contains(l, "waiting for") && strings.Contains(l, "pending") {
			foundWaiting = true
			break
		}
	}
	if !foundWaiting {
		t.Fatalf("expected log about waiting for pending checks, got: %v", logs)
	}
}
