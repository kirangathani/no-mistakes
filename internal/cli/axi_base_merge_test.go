package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/no-mistakes/internal/basemerge"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func renderMergeStop(t *testing.T, category string) string {
	t.Helper()
	raw, _ := json.Marshal(types.Findings{
		Items:   []types.Finding{{Severity: "error", Action: "auto-fix", Category: category, File: "shared.txt", Description: "conflicts"}},
		Summary: basemerge.Summary("origin/develop", "merging origin/develop conflicts"),
	})
	findings := string(raw)
	run := &ipc.RunInfo{ID: "run-1", Branch: "feature/x", Status: types.RunFailed, HeadSHA: "abcdef1234567890", Error: strptr("step rebase failed: " + basemerge.Flag + ": ..."),
		Steps: []ipc.StepResultInfo{{StepName: types.StepRebase, Status: types.StepStatusFailed, FindingsJSON: &findings}}}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	var exit *exitError
	if err := renderDriveResult(cmd, run, false); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return out.String()
}

// The flag, the conflicting files and the whole protocol are printed exactly
// when the Merge step stopped on a conflict with the base.
func TestAxiRun_BaseMergeConflictCarriesTheFlagFilesAndProtocol(t *testing.T) {
	out := renderMergeStop(t, types.FindingCategoryBaseMergeConflict)
	for _, want := range []string{"outcome: " + basemerge.Flag, "shared.txt", "git fetch origin develop", "git merge origin/develop", "never rebase", "additively", "without repeating Intent"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	other := renderMergeStop(t, "something-else")
	if strings.Contains(other, "outcome: "+basemerge.Flag) || strings.Contains(other, "base_merge_conflicts") {
		t.Fatalf("another Merge step failure got the flag:\n%s", other)
	}
}

// A run that asked for the PR text is handed back to the coding agent while
// it goes on: the request's flag, the files and the protocol, exit 0. At the
// PR step's wait the gate says it is waiting for the text and approval is
// not offered as the way through.
func TestAxiRun_PRTextRequestCarriesTheFlagFilesAndProtocol(t *testing.T) {
	run := &ipc.RunInfo{ID: "run-1", Branch: "feature/x", Status: types.RunRunning, HeadSHA: "abcdef1234567890", PRText: "requested", PRTextFiles: []string{"internal/x.go"},
		Steps: []ipc.StepResultInfo{{StepName: types.StepDocument, Status: types.StepStatusRunning}}}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := renderDriveResult(cmd, run, false); err != nil {
		t.Fatalf("a request is not a failure: %v", err)
	}
	for _, want := range []string{"PR_TEXT_REQUESTED", "internal/x.go", "no-mistakes axi pr-text", "## What Changed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if !prTextRequested(runViewFromIPC(run)) {
		t.Fatal("the drive loop would not hand the request back")
	}
	run.PRText = "accepted"
	if prTextRequested(runViewFromIPC(run)) {
		t.Fatal("an accepted text is still handed back")
	}

	wait := `{"findings":[{"id":"pr-text","severity":"warning","action":"ask-user","description":"waiting for the PR text"}],"summary":"waiting for PR text"}`
	run.PRText = "requested"
	run.Steps = []ipc.StepResultInfo{{StepName: types.StepPR, Status: types.StepStatusAwaitingApproval, FindingsJSON: &wait}}
	out.Reset()
	if err := renderDriveResult(cmd, run, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"waiting for the PR text, not stalled or failed", "Approve is rejected", "PR_TEXT_REQUESTED"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("gate output lacks %q:\n%s", want, out.String())
		}
	}
}

// --pr-text-author rides the push as one validated option, and an attach
// asking for a different author than the active run's (its own choice, else
// the global one) is refused; omitting the flag always reattaches.
func TestPRTextAuthorPushOptionAndAttachConflict(t *testing.T) {
	c := runCaptures{prTextAuthor: config.PRTextAuthorCodingAgent}
	if got, err := parsePRTextAuthorPushOptions(c.pushOptions()); err != nil || got != config.PRTextAuthorCodingAgent {
		t.Fatalf("round trip = %q, %v", got, err)
	}
	if _, err := parsePRTextAuthorPushOptions([]string{prTextAuthorPushOptionPrefix + "someone"}); err == nil {
		t.Fatal("accepted an invalid author")
	}
	global := &config.GlobalConfig{PRTextAuthor: config.PRTextAuthorAgent}
	run := &ipc.RunInfo{ID: "r1", PRTextAuthor: config.PRTextAuthorCodingAgent}
	if err := conflictingActiveRunPRTextAuthor(run, "", global); err != nil {
		t.Fatalf("a plain reattach was refused: %v", err)
	}
	if err := conflictingActiveRunPRTextAuthor(run, config.PRTextAuthorCodingAgent, global); err != nil {
		t.Fatalf("the same author was refused: %v", err)
	}
	if err := conflictingActiveRunPRTextAuthor(run, config.PRTextAuthorAgent, global); err == nil || !strings.Contains(err.Error(), "already has --pr-text-author coding-agent") {
		t.Fatalf("the other author: err = %v", err)
	}
	if err := conflictingActiveRunPRTextAuthor(&ipc.RunInfo{ID: "r2"}, config.PRTextAuthorCodingAgent, global); err == nil {
		t.Fatal("a run following the global agent accepted coding-agent on attach")
	}
}
