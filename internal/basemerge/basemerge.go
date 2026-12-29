// Package basemerge owns the outcome of a merge of the base into the branch
// that code cannot make: the Merge step (stored as the rebase step) merges the
// base itself whenever the merge is clean, and stops with Flag when it
// conflicts, handing the step to the coding agent. The step's behaviour is
// owned by docs/src/content/docs/reference/pipeline-steps.md (Merge).
package basemerge

import (
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Flag is the outcome a run carries, emitted by code in exactly one case: the
// Merge step could not merge the base into the branch because the merge
// conflicts, or because the coding agent's own merge left a conflict marker.
const Flag = "BASE_MERGE_CONFLICT"

// Ref is where the Merge step anchors a run's merge commit in the gate, so
// the worker's copy can fetch it before the run publishes
// (branchsync.TakeMergeCommit).
func Ref(runID string) string { return "refs/no-mistakes/merge/" + runID }

// Summary is the findings summary of a Flag stop. It leads with the base ref
// so Files can name it back to whoever renders the protocol.
func Summary(baseRef, what string) string { return baseRef + ": " + what }

// Files returns the files and the base ref of a Merge step's findings, and
// whether the payload is a Flag stop: every item carries the
// base-merge-conflict category.
func Files(findingsJSON string) (files []string, baseRef string, ok bool) {
	f, err := types.ParseFindingsJSON(findingsJSON)
	if err != nil || len(f.Items) == 0 {
		return nil, "", false
	}
	for _, it := range f.Items {
		if it.Category != types.FindingCategoryBaseMergeConflict {
			return nil, "", false
		}
		files = append(files, it.File)
	}
	baseRef, _, _ = strings.Cut(f.Summary, ": ")
	return files, baseRef, true
}

// Protocol is the whole short protocol printed with the Flag outcome, and
// nowhere else: what happened, what to run, how to resolve, how to go on.
func Protocol(baseRef string) []string {
	remote, branch, found := strings.Cut(baseRef, "/")
	if !found {
		remote, branch = "origin", baseRef
	}
	return []string{
		fmt.Sprintf("%s: merging %s into your branch conflicts in the files in base_merge_conflicts (or your own merge left a conflict marker there). No Mistakes merges the base itself when it can; this time it stopped at its Merge step and hands that step to you.", Flag, baseRef),
		fmt.Sprintf("Run `git fetch %s %s` and `git merge %s` in your branch. Merge, never rebase, and do not rewrite your branch's history.", remote, branch, baseRef),
		"Resolve every conflict additively: keep what both sides introduced, and where both changed the same lines combine them so neither side's change is lost. Remove every conflict marker, `git add` each file, and `git commit` to conclude the merge.",
		`Then run no-mistakes axi run --intent "<the same intent>" --decisions <your decisions file, if any> again as usual. The run goes on from the Merge step on your new head without repeating Intent: the step checks that your head contains the base and holds no conflict marker, and Review checks your resolution only.`,
	}
}
