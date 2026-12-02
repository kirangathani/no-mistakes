package steps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func stepNames(steps []pipeline.Step) []string {
	names := make([]string, 0, len(steps))
	for _, step := range steps {
		names = append(names, string(step.Name()))
	}
	return names
}

// The core sequence must survive gate insertion intact: same members, same
// relative order. A gate can lengthen a run, never reshape it.
func TestWithCustomGates_InsertsAfterAnchorAndPreservesCore(t *testing.T) {
	got := stepNames(WithCustomGates(AllSteps(), []config.Gate{
		{Name: "mutation-budget", After: types.StepTest, Command: "make mutation"},
		{Name: "arch-fitness", After: types.StepReview, Command: "make arch-fitness"},
	}))
	want := []string{
		"intent", "rebase", "lint", "test", "gate.test.mutation-budget",
		"review", "gate.review.arch-fitness", "screenshots", "document", "push", "pr", "ci",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("sequence =\n %v\nwant\n %v", got, want)
	}
}

func TestWithCustomGates_KeepsDeclarationOrderOnSharedAnchor(t *testing.T) {
	got := stepNames(WithCustomGates(AllSteps(), []config.Gate{
		{Name: "first", After: types.StepLint, Command: "a"},
		{Name: "second", After: types.StepLint, Command: "b"},
	}))
	joined := strings.Join(got, ",")
	if !strings.Contains(joined, "lint,gate.lint.first,gate.lint.second,test") {
		t.Fatalf("sequence = %v, want the two lint gates in declaration order", got)
	}
}

func TestWithCustomGates_NoGatesReturnsCore(t *testing.T) {
	if got, want := len(WithCustomGates(AllSteps(), nil)), len(AllSteps()); got != want {
		t.Fatalf("step count = %d, want the core %d", got, want)
	}
}

func TestCustomGateStep_CommandPassRunsClean(t *testing.T) {
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContext(t, &mockAgent{name: "mock"}, dir, baseSHA, headSHA, config.Commands{})

	step := &CustomGateStep{Gate: config.Gate{Name: "always-pass", After: types.StepTest, Command: "exit 0"}}
	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatalf("Execute() = %v", err)
	}
	if outcome.NeedsApproval || outcome.ExitCode != 0 || outcome.Findings != "" {
		t.Fatalf("outcome = %+v, want a clean pass", outcome)
	}
}

// A failing gate parks for a decision: the pipeline never repairs it; the
// coding agent fixes, commits, and re-attaches.
func TestCustomGateStep_CommandFailureParksForHuman(t *testing.T) {
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContext(t, &mockAgent{name: "mock"}, dir, baseSHA, headSHA, config.Commands{})

	step := &CustomGateStep{Gate: config.Gate{Name: "always-fail", After: types.StepTest, Command: "exit 3"}}
	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatalf("Execute() = %v", err)
	}
	if !outcome.NeedsApproval {
		t.Error("NeedsApproval = false, want the gate to park")
	}
	if outcome.ExitCode != 3 {
		t.Errorf("ExitCode = %d, want 3", outcome.ExitCode)
	}
	var findings Findings
	if err := json.Unmarshal([]byte(outcome.Findings), &findings); err != nil {
		t.Fatalf("findings did not parse: %v", err)
	}
	if len(findings.Items) != 1 || findings.Items[0].Action != types.ActionAskUser {
		t.Fatalf("findings = %+v, want one ask-user finding", findings.Items)
	}
}

// fileGateCommand builds a gate command that fails until name exists in the
// worktree.
func fileGateCommand(name string) string {
	if runtime.GOOS == "windows" {
		return "if exist " + name + " (exit 0) else (exit 7)"
	}
	return "test -f " + name + " || exit 7"
}

// A gate never repairs anything: the step runs its check and nothing else.
func TestCustomGateStep_RunsNoAgentTurn(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	gitCmd(t, dir, "checkout", "--detach", headSHA)

	ag := &mockAgent{name: "mock", runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
		if err := os.WriteFile(filepath.Join(dir, "gate-satisfied.txt"), []byte("ok"), 0o644); err != nil {
			return nil, err
		}
		return &agent.Result{Output: json.RawMessage(`{"summary":"should not run"}`)}, nil
	}}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})

	step := &CustomGateStep{Gate: config.Gate{
		Name:    "mutation-budget",
		After:   types.StepTest,
		Command: fileGateCommand("gate-satisfied.txt"),
	}}
	outcome, err := step.Execute(sctx)
	if err != nil {
		t.Fatalf("Execute() = %v", err)
	}
	if len(ag.calls) != 0 {
		t.Fatalf("agent calls = %d, want none", len(ag.calls))
	}
	if !outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, want a parked gate", outcome)
	}
}

// A gate runs immediately AFTER its anchor and shares its step order, so the
// published attestation has to place it there. A lexicographic tie-break put
// every gate ahead of the core step it actually ran after.
func TestBuildPipelineAttestation_ListsAGateAfterItsAnchor(t *testing.T) {
	t.Parallel()
	steps := []*db.StepResult{
		{StepName: types.StepReview, Status: types.StepStatusCompleted},
		{StepName: types.CustomGateStepName(types.StepReview, "arch-fitness"), Status: types.StepStatusCompleted},
		{StepName: types.CustomGateStepName(types.StepReview, "budget"), Status: types.StepStatusCompleted},
		{StepName: types.StepTest, Status: types.StepStatusCompleted},
		{StepName: types.CustomGateStepName(types.StepTest, "mutation"), Status: types.StepStatusCompleted},
		{StepName: types.StepDocument, Status: types.StepStatusCompleted},
	}

	raw := buildPipelineAttestation(steps, nil, testPipelineHeadSHA)
	payload := strings.TrimSuffix(strings.TrimPrefix(raw, pipelineAttestationCommentPrefix), pipelineAttestationCommentClosingToken)
	var decoded pipelineAttestation
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatalf("attestation payload did not parse: %v (%s)", err, payload)
	}

	got := make([]string, 0, len(decoded.Steps))
	for _, s := range decoded.Steps {
		got = append(got, string(s.Step))
	}
	want := []string{
		"test", "gate.test.mutation",
		"review", "gate.review.arch-fitness", "gate.review.budget", "document",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("attestation order =\n %v\nwant\n %v", got, want)
	}
}
