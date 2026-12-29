package daemon

import (
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// refuseWhileUnpublished refuses a gate push to a branch whose active run
// holds pipeline commits it has not published yet - after NM-A only the
// Document step's edits, between its commit and Push. A push there would
// supersede the run and drop those edits, and it is the one remaining way back
// from Docs to an earlier step (R15). Once Push publishes them, or the run is
// aborted, pushing is allowed again.
func refuseWhileUnpublished(database *db.DB, repoID string, updates []ipc.PushRefUpdate) error {
	for _, update := range updates {
		branch, ok := strings.CutPrefix(update.Ref, "refs/heads/")
		if !ok {
			continue
		}
		run, err := database.GetActiveRun(repoID, branch)
		if err != nil {
			return fmt.Errorf("check active run on %s before admitting the push: %w", branch, err)
		}
		if run == nil || !holdsUnpublishedPipelineCommits(run) {
			continue
		}
		// A head the Merge step moved only by its clean merge of the base
		// holds no work of the pipeline's own: a push without it loses
		// nothing, and the next run merges the base again.
		if facts, err := database.GetRunResumeFacts(run.ID); err == nil && facts != nil && facts.MergedHead != "" && facts.MergedHead == run.HeadSHA {
			continue
		}
		return fmt.Errorf("run %s on %s holds pipeline commits it has not published yet (the Document step's edits); wait for it to publish, or run `no-mistakes axi abort`, before pushing again", run.ID, branch)
	}
	return nil
}

// holdsUnpublishedPipelineCommits reports whether an active run's head moved
// past what was submitted (a pipeline commit) and that head is not the one it
// last published. An unknown submitted head proves nothing, so it admits.
func holdsUnpublishedPipelineCommits(run *db.Run) bool {
	if run.Status != types.RunRunning && run.Status != types.RunPending {
		return false
	}
	if run.SubmittedHeadSHA == nil || *run.SubmittedHeadSHA == "" || run.HeadSHA == *run.SubmittedHeadSHA {
		return false
	}
	return run.LastPushedSHA == nil || *run.LastPushedSHA != run.HeadSHA
}
