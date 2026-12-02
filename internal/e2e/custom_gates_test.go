//go:build e2e

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

const gateRegistryStep = types.StepName("gate.test.package-registry")

// architectureRegistry is the file the maintainer's command gate enforces:
// every directory under internal/ has to be listed here.
const architectureRegistry = `# Architecture

## Registered packages
`

// packageRegistryCheck is the maintainer's own fitness function. It is an
// ordinary shell script in the repository - the point of a command gate is that
// the check the repository already has becomes a pipeline verdict.
const packageRegistryCheck = `#!/bin/sh
status=0
for dir in internal/*/; do
    [ -d "$dir" ] || continue
    pkg=$(basename "$dir")
    if ! grep -q "^- internal/$pkg$" ARCHITECTURE.md; then
        echo "unregistered package: internal/$pkg is missing from ARCHITECTURE.md"
        status=1
    fi
done
if [ "$status" -eq 0 ]; then
    echo "all internal/ packages are registered in ARCHITECTURE.md"
fi
exit $status
`

// trustedRepoConfigWithGates is what the maintainer commits to the default
// branch: one command gate after test.
// allow_repo_commands is deliberately false, because gates are honored from the
// trusted copy regardless of that opt-in.
const trustedRepoConfigWithGates = `ignore_patterns:
  - 'vendor/**'
allow_repo_commands: false
gates:
  - name: package-registry
    after: test
    command: sh scripts/package-registry.sh
`

// pushedRepoConfigAttemptingToAuthorItsOwnGates is what a contributor ships on
// their own branch: it drops the maintainer's gate and declares its own shell
// gate.
const pushedRepoConfigAttemptingToAuthorItsOwnGates = `ignore_patterns:
  - 'vendor/**'
gates:
  - name: contributor-shell
    after: review
    command: touch contributor-gate-ran.txt
`

// TestCustomGatesJourney is the end-to-end proof of repository-declared gates:
// a maintainer commits an extra check to the default branch, a contributor
// pushes a branch that violates it, and the real pipeline runs the gate
// immediately after its anchor core step and parks for a decision. The coding
// agent then repairs the branch itself and re-submits, and the new run
// supersedes the parked one and passes the gate on the repaired head.
//
// It also covers the boundary the feature is only safe with: gates come from
// the TRUSTED default-branch copy regardless of allow_repo_commands, so a
// contributor can neither delete the maintainer's gates nor author their own.
func TestCustomGatesJourney(t *testing.T) {
	t.Run("trusted_gates_run_park_and_pass_after_the_coding_agent_repairs", func(t *testing.T) {
		h := NewHarness(t, SetupOpts{Agent: "claude"})

		// The maintainer's default branch: the registry, the fitness script that
		// enforces it, and the gate declarations that make both a pipeline verdict.
		h.CommitChange("main", "ARCHITECTURE.md", architectureRegistry, "maintainer: add the package registry")
		h.CommitChange("main", "scripts/package-registry.sh", packageRegistryCheck, "maintainer: add the package registry fitness check")
		pushMainRepoConfig(t, h, trustedRepoConfigWithGates)

		if out, err := h.Run("init"); err != nil {
			t.Fatalf("nm init: %v\n%s", err, out)
		}

		// The contributor's branch: a new package that is registered nowhere, plus
		// a .no-mistakes.yaml that drops the maintainer's gates and declares its own.
		const branch = "feature/custom-gates"
		h.CommitChange(branch, "internal/pricing/pricing.go", "package pricing\n\nfunc Quote() int { return 1 }\n", "add pricing package")
		h.CommitChange(branch, ".no-mistakes.yaml", pushedRepoConfigAttemptingToAuthorItsOwnGates,
			"contributor: replace the maintainer's gates with my own")
		h.PushToGate(branch)

		fw := h.AddWorktree(branch)
		atRegistry := waitForStepStatus(t, h, branch, gateRegistryStep, types.StepStatusAwaitingApproval, 180*time.Second)
		if atRegistry == nil {
			t.Fatalf("run never parked at %s", gateRegistryStep)
		}
		// No test command is configured, so Test finishes as skipped; what
		// matters is that it finished before its gate ran.
		testStep, ok := findStep(atRegistry.Steps, types.StepTest)
		if !ok || (testStep.Status != types.StepStatusCompleted && testStep.Status != types.StepStatusSkipped) {
			t.Errorf("%s parked before test finished (test status=%v)", gateRegistryStep, testStep.Status)
		}

		// The gate's own failure output is readable through the step log the
		// truncation marker points operators at.
		gateLog, err := h.RunInDir(fw, "axi", "logs", "--step", string(gateRegistryStep), "--full")
		if err != nil {
			t.Fatalf("axi logs --step %s: %v\n%s", gateRegistryStep, err, gateLog)
		}
		// The rendered log escapes the quotes around the gate name, so the
		// command line is asserted without them.
		for _, want := range []string{
			"running gate",
			"sh scripts/package-registry.sh",
			"unregistered package: internal/pricing is missing from ARCHITECTURE.md",
		} {
			if !strings.Contains(gateLog, want) {
				t.Errorf("gate step log is missing %q\n%s", want, gateLog)
			}
		}
		t.Logf("EVIDENCE axi logs --step %s --full:\n%s", gateRegistryStep, gateLog)

		// The coding agent repairs the branch itself, commits, and re-submits;
		// the new run supersedes the parked one and re-runs the gate's command
		// against the repaired head.
		if err := os.WriteFile(filepath.Join(fw, "ARCHITECTURE.md"), []byte(architectureRegistry+"\n- internal/pricing\n"), 0o644); err != nil {
			t.Fatalf("register the package: %v", err)
		}
		gitIn(t, h, fw, "add", "ARCHITECTURE.md")
		gitIn(t, h, fw, "commit", "-m", "register internal/pricing in ARCHITECTURE.md")
		repairOut, err := h.RunInDir(fw, "axi", "run", "--intent", "register the pricing package")
		if err != nil {
			t.Fatalf("axi run after the repair: %v\n%s", err, repairOut)
		}
		t.Logf("EVIDENCE axi run after the coding agent's repair ->\n%s", repairOut)
		waitForRunIDStatus(t, h, atRegistry.ID, types.RunCancelled, 60*time.Second)

		final := h.WaitForRun(branch, 180*time.Second)
		if final.ID == atRegistry.ID || final.Status != types.RunCompleted {
			t.Fatalf("run %s status = %s, want a new completed run (error=%q)", final.ID, final.Status, deref(final.Error))
		}

		// The core sequence is intact and each gate sits immediately after its
		// anchor: configuring gates lengthens what a pass means, never shortens it.
		assertGatedPipelineOrder(t, final.Steps)
		for _, name := range []types.StepName{gateRegistryStep} {
			step, ok := findStep(final.Steps, name)
			if !ok {
				t.Fatalf("completed run has no %s step", name)
			}
			if step.Status != types.StepStatusCompleted {
				t.Errorf("%s status = %s, want completed", name, step.Status)
			}
		}

		// The contributor's own gates never became steps.
		for _, step := range final.Steps {
			if strings.Contains(string(step.StepName), "contributor") {
				t.Errorf("SECURITY REGRESSION: a gate declared by the pushed branch ran as step %s", step.StepName)
			}
		}

		// The published branch carries the coding agent's repair, and the
		// registry now satisfies the maintainer's own script.
		assertPushedHead(t, final.HeadSHA, h.UpstreamBranchSHA(branch))
		log := upstreamLog(t, h, branch)
		if !strings.Contains(log, "register internal/pricing in ARCHITECTURE.md") {
			t.Errorf("pushed branch is missing the repair commit:\n%s", log)
		}
		registry := upstreamFile(t, h, branch, "ARCHITECTURE.md")
		if !strings.Contains(registry, "- internal/pricing") {
			t.Errorf("pushed ARCHITECTURE.md is missing the registration:\n%s", registry)
		}
		t.Logf("EVIDENCE pushed branch history:\n%s\nEVIDENCE pushed ARCHITECTURE.md:\n%s", log, registry)

		// The run pinned the gates it executed, so a later default-branch edit
		// cannot retarget its recovery at a sequence it never ran.
		pinnedJSON := pinnedGatesJSON(t, h, final.ID)
		t.Logf("EVIDENCE runs.gates_json for %s:\n%s", final.ID, pinnedJSON)
		pinned, err := config.ParseGates(pinnedJSON)
		if err != nil {
			t.Fatalf("parse pinned gates: %v", err)
		}
		if len(pinned) != 1 || pinned[0].Name != "package-registry" {
			t.Errorf("pinned gates = %+v, want the trusted package-registry gate", pinned)
		}
	})

	// A malformed gates block has to fail the run that carries it, not the runs
	// that come after it merges. The delivery tail is the interesting case: a
	// gate anchored after push would validate a branch the world already has.
	t.Run("gate_anchored_in_the_delivery_tail_fails_its_own_run", func(t *testing.T) {
		h := NewHarness(t, SetupOpts{Agent: "claude"})
		if out, err := h.Run("init"); err != nil {
			t.Fatalf("nm init: %v\n%s", err, out)
		}

		const branch = "feature/gate-after-push"
		h.CommitChange(branch, ".no-mistakes.yaml", `ignore_patterns:
  - 'vendor/**'
gates:
  - name: too-late
    after: push
    command: echo too late
`, "declare a gate after push")
		h.PushToGate(branch)

		run := h.WaitForRun(branch, 180*time.Second)
		if run.Status != types.RunFailed {
			t.Fatalf("run status = %s, want failed", run.Status)
		}
		gotErr := deref(run.Error)
		for _, want := range []string{"too-late", "push", "rebase, lint, test, review, document"} {
			if !strings.Contains(gotErr, want) {
				t.Errorf("run error %q does not name %q", gotErr, want)
			}
		}
		t.Logf("EVIDENCE run error for a gate anchored after push:\n%s", gotErr)
	})

	t.Run("gates_declared_only_by_the_pushed_branch_never_run", func(t *testing.T) {
		h := NewHarness(t, SetupOpts{Agent: "claude"})
		if out, err := h.Run("init"); err != nil {
			t.Fatalf("nm init: %v\n%s", err, out)
		}

		const branch = "feature/pushed-gates-only"
		h.CommitChange(branch, "notes.txt", "a note\n", "add a note")
		h.CommitChange(branch, ".no-mistakes.yaml", pushedRepoConfigAttemptingToAuthorItsOwnGates,
			"contributor: declare my own gates on my own branch")
		h.PushToGate(branch)

		run := h.WaitForRun(branch, 180*time.Second)
		if run.Status != types.RunCompleted {
			t.Fatalf("run status = %s, want completed (error=%q)", run.Status, deref(run.Error))
		}
		assertPipelineStepsInOrder(t, run.Steps)
	})
}

// assertGatedPipelineOrder asserts the run's step sequence is the fixed core
// pipeline with each declared gate immediately after its anchor, and that every
// gate carries its anchor's step order.
func assertGatedPipelineOrder(t *testing.T, steps []ipc.StepResultInfo) {
	t.Helper()
	expected := []types.StepName{
		types.StepIntent,
		types.StepRebase,
		types.StepLint,
		types.StepTest,
		gateRegistryStep,
		types.StepReview,
		types.StepScreenshots,
		types.StepDocument,
		types.StepPush,
		types.StepPR,
		types.StepCI,
	}
	got := make([]types.StepName, 0, len(steps))
	for _, step := range steps {
		got = append(got, step.StepName)
	}
	if len(got) != len(expected) {
		t.Fatalf("pipeline recorded steps %v, want %v", got, expected)
	}
	for i := range expected {
		if got[i] != expected[i] {
			t.Fatalf("pipeline recorded steps %v, want %v", got, expected)
		}
	}
	for _, gate := range []struct {
		gate   types.StepName
		anchor types.StepName
	}{{gateRegistryStep, types.StepTest}} {
		gateStep, _ := findStep(steps, gate.gate)
		anchorStep, _ := findStep(steps, gate.anchor)
		if gateStep.StepOrder != anchorStep.StepOrder {
			t.Errorf("%s step_order = %d, want its anchor %s order %d",
				gate.gate, gateStep.StepOrder, gate.anchor, anchorStep.StepOrder)
		}
	}
}

// pinnedGatesJSON reads the gate list the run recorded at creation.
func pinnedGatesJSON(t *testing.T, h *Harness, runID string) string {
	t.Helper()
	database, err := db.Open(paths.WithRoot(h.NMHome).DB())
	if err != nil {
		t.Fatalf("open e2e db: %v", err)
	}
	defer database.Close()
	payload, err := database.GetRunGates(runID)
	if err != nil {
		t.Fatalf("get run gates: %v", err)
	}
	return payload
}

func upstreamLog(t *testing.T, h *Harness, branch string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := h.runGit(ctx, h.UpstreamDir, "log", "--format=%s", "refs/heads/"+branch)
	if err != nil {
		t.Fatalf("git log upstream %s: %v\n%s", branch, err, out)
	}
	return string(out)
}

func upstreamFile(t *testing.T, h *Harness, branch, path string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := h.runGit(ctx, h.UpstreamDir, "show", "refs/heads/"+branch+":"+path)
	if err != nil {
		t.Fatalf("git show upstream %s:%s: %v\n%s", branch, path, err, out)
	}
	return string(out)
}
