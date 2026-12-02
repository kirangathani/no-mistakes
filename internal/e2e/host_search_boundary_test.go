//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// hostSearchBoundaryClauses are the behaviors the workspace-boundary preamble
// must deliver to every pipeline agent after a Test run froze before its suite
// started. The agent's first tool call was `find / -maxdepth 4` looking for an
// installed helper (`tg-axi`); it blocked at 0% CPU in a macOS directory-service
// automount under /home until the 30-minute budget killed it, so no scenario
// ever ran.
//
// These are asserted against the prompt the real daemon hands a real agent
// process (captured from the fake agent's log), which is the generated
// interface a user experiences - not against the source that builds it. The
// clauses cover the whole rule: whole-root searches are disallowed by name
// (including the exact observed shape and the `-maxdepth` misconception),
// bounded worktree/evidence/repo-local reads must survive, and the missing-tool
// fallback must tell the agent to report and stop instead of searching.
var hostSearchBoundaryClauses = []string{
	"Do not search the host filesystem",
	"Never run a filesystem-wide search such as `find /` or `mdfind /`",
	"never hunt the machine for an installed tool",
	"does not make a whole-root search bounded",
	"Bounded searches inside the worktree",
	"external evidence path a prompt explicitly names",
	"repository-local path you were given remain fine",
	"not on PATH and no repository-local path is supplied",
	"report the missing tool and the work it blocked in your normal result",
}

// testOnlyUntestedFallback is the scenario-shaped missing-tool wording the
// retired Test evidence turn carried. The Test step no longer runs an agent, so
// no role may carry it.
const testOnlyUntestedFallback = `report the affected scenario as "untested"`

// TestHostSearchBoundaryReachesEveryPipelinePrompt drives a real gate push
// through the real daemon and inspects the prompts the daemon delivered to the
// agent process. It proves the incident's fix at the user-facing boundary:
// every steering-wrapped step carries the bounded-search rule and the
// report-instead-of-hunt fallback, and bounded repository/evidence reads remain
// allowed rather than the rule becoming a blanket ban on reading outside the
// worktree. The Test step the agent originally froze in is deterministic now
// and launches no agent at all.
func TestHostSearchBoundaryReachesEveryPipelinePrompt(t *testing.T) {
	h := NewHarness(t, SetupOpts{Agent: "claude", Scenario: cleanReviewScenario(t)})
	if out, err := h.Run("init"); err != nil {
		t.Fatalf("nm init: %v\n%s", err, out)
	}

	const branch = "feature/host-search-boundary"
	h.CommitChange(branch, "hello.txt", "hello boundary\n", "add a file to validate")
	h.PushToGate(branch)

	run := h.WaitForRun(branch, 90*time.Second)
	if run.Status != types.RunCompleted {
		t.Fatalf("run status = %s, want completed (error=%v)", run.Status, run.Error)
	}

	invocations := h.AgentInvocations()
	if len(invocations) == 0 {
		t.Fatal("no agent invocations recorded; the pipeline never launched an agent")
	}

	if testPrompt := findInvocationContaining(invocations, "You are validating a code change by driving the product itself"); testPrompt != "" {
		t.Fatalf("the deterministic Test step launched an evidence agent:\n%s", truncate(testPrompt, 4000))
	}
	reviewPrompt := findInvocationContaining(invocations, "Review the code changes")
	if reviewPrompt == "" {
		t.Fatalf("no review prompt observed; invocations:\n%s", dumpPrompts(invocations))
	}

	// Every prompting surface the daemon steers must carry the shared rule.
	steered := 0
	for _, inv := range invocations {
		if !strings.HasPrefix(inv.Prompt, "Workspace boundary (important)") {
			continue
		}
		steered++
		for _, want := range hostSearchBoundaryClauses {
			if !strings.Contains(inv.Prompt, want) {
				t.Errorf("a steered pipeline prompt is missing host-search clause %q:\n%s", want, truncate(inv.Prompt, 4000))
			}
		}
	}
	if steered == 0 {
		t.Fatal("no steered prompt observed; the daemon is not wrapping agents with the workspace-boundary preamble")
	}

	// Role neutrality: disposable tool setup and a scenario-shaped untested
	// result belonged to the retired Test evidence turn; neither belongs in
	// Review.
	if strings.Contains(reviewPrompt, "obtain, install, or build the tool inside the disposable workspace") {
		t.Errorf("review prompt leaked Test-only tool setup permission:\n%s", truncate(reviewPrompt, 4000))
	}
	if strings.Contains(reviewPrompt, testOnlyUntestedFallback) {
		t.Errorf("review prompt leaked the Test-only scenario untested fallback:\n%s", truncate(reviewPrompt, 4000))
	}

	// The boundary narrows an unbounded host search; it must not ban reading
	// outside the worktree, which every step relies on for tooling and git.
	if !strings.Contains(reviewPrompt, "You may read files outside the worktree and run read-only commands") {
		t.Errorf("review prompt dropped the out-of-worktree read allowance:\n%s", truncate(reviewPrompt, 4000))
	}

	// Reviewer-visible evidence: the exact boundary lines the daemon delivered
	// to the agent process in this run, not a summary of them.
	t.Logf("review prompt host-search boundary, as delivered:\n%s", hostSearchBoundaryLines(reviewPrompt))
}

// hostSearchBoundaryLines returns the delivered boundary bullet lines verbatim
// so the test log shows the real prompt text for this run.
func hostSearchBoundaryLines(prompt string) string {
	var sb strings.Builder
	for _, line := range strings.Split(prompt, "\n") {
		switch {
		case strings.Contains(line, "Do not search the host filesystem"),
			strings.Contains(line, "not on PATH and no repository-local path is supplied"),
			strings.Contains(line, "not on PATH and has no repository-local path"):
			sb.WriteString(line)
			sb.WriteString("\n")
		}
	}
	return sb.String()
}
