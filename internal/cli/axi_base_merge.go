package cli

import (
	"fmt"

	"github.com/kunchenguid/no-mistakes/internal/basemerge"
	"github.com/kunchenguid/no-mistakes/internal/branchsync"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps"
	"github.com/kunchenguid/no-mistakes/internal/types"
	"github.com/spf13/cobra"
	toon "github.com/toon-format/toon-go"
)

// baseMergeStop returns the files a run's Merge step (the rebase step)
// stopped on, and the base it was merging, when it stopped with
// basemerge.Flag.
func baseMergeStop(rv runView) (files []string, baseRef string, ok bool) {
	if rv.Status != string(types.RunFailed) {
		return nil, "", false
	}
	for _, s := range rv.Steps {
		if s.Name == string(types.StepRebase) && s.Status == string(types.StepStatusFailed) && s.FindingsJSON != "" {
			return basemerge.Files(s.FindingsJSON)
		}
	}
	return nil, "", false
}

// baseMergeFields are the fields and protocol printed with the
// basemerge.Flag outcome.
func baseMergeFields(files []string, baseRef string) []toon.Field {
	return []toon.Field{
		{Key: "base_merge_conflicts", Value: files},
		{Key: "help", Value: basemerge.Protocol(baseRef)},
	}
}

type mergeCommitRow struct {
	Status string `toon:"status"`
	Commit string `toon:"commit"`
	Reason string `toon:"reason,omitempty"`
	Next   string `toon:"next,omitempty"`
}

// takeMergeCommitField fast-forwards the caller's branch to the merge commit
// the run's Merge step made (branchsync.TakeMergeCommit) and reports it,
// saying plainly what to do when it could not be done. Nil when the run made
// none.
func takeMergeCommitField(cmd *cobra.Command, runID string) *toon.Field {
	service, closeFn, err := openSyncService()
	if err != nil {
		return nil
	}
	defer closeFn()
	return mergeCommitField(service.TakeMergeCommit(cmd.Context(), runID))
}

func mergeCommitField(res *branchsync.MergeCommitSync) *toon.Field {
	if res == nil {
		return nil
	}
	row := mergeCommitRow{Status: res.Status, Commit: res.Commit, Reason: res.Reason}
	if res.Status == branchsync.MergeCommitNotTaken {
		row.Next = fmt.Sprintf("Your branch does NOT have %s, the merge of the base the Merge step made, so a commit made now will not contain it. Make the worktree clean and run `no-mistakes axi sync` before your next commit.", res.Commit)
	}
	return &toon.Field{Key: "merge_commit", Value: row}
}

// prTextRequestFields are the fields and protocol printed while a run waits
// for the coding agent's PR text: the same handover shape as the
// basemerge.Flag outcome (a fixed flag, the files, the whole protocol in
// help), for a run that goes on without stopping.
func prTextRequestFields(rv runView) []toon.Field {
	return []toon.Field{
		{Key: "pr_text_request", Value: prTextRequestRow{Flag: steps.PRTextFlag, Files: rv.PRTextFiles}},
		{Key: "help", Value: steps.PRTextProtocol()},
	}
}

type prTextRequestRow struct {
	Flag  string   `toon:"flag"`
	Files []string `toon:"files"`
}

// prTextRequested reports a run still waiting for the coding agent's PR text.
func prTextRequested(rv runView) bool {
	return rv.PRText == "requested" && !terminalStatus(rv.Status)
}
