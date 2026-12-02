package steps

import (
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// commitAgentFixes stages the whole worktree and commits it through the
// Document step's commit path, so tests can exercise that path (hook
// suppression, head continuity) with arbitrary worktree changes.
func commitAgentFixes(sctx *pipeline.StepContext, stepName types.StepName, summary, fallbackSummary string) error {
	if _, err := stepGitRun(sctx, "add", "-A"); err != nil {
		return err
	}
	_, err := commitStagedEdits(sctx, stepName, summary, fallbackSummary)
	return err
}
