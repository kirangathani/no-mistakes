package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/no-mistakes/internal/basemerge"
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
