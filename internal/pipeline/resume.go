package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/git"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// ResumeContext is set on a run started by the coding agent's fix commit when
// it may resume the previous run (NM-C): steps then re-check only what the fix
// affects. Nil means validate everything.
type ResumeContext struct {
	// FromRunID is the run being resumed.
	FromRunID string
	// PrevHead is the head the previous run validated. Every commit between it
	// and this run's head is the coding agent's fix.
	PrevHead string
	// BaseTip is the base the previous run's base check verified against. The
	// executor drops the resume when this run's base check sees another.
	BaseTip string
	// Steps are the previous run's step results by name.
	Steps map[types.StepName]*db.StepResult
}

// StepPassed reports whether the previous run completed a step.
func (r *ResumeContext) StepPassed(name types.StepName) bool {
	if r == nil {
		return false
	}
	step := r.Steps[name]
	return step != nil && step.Status == types.StepStatusCompleted
}

// StepRan reports whether the previous run executed a step at all (completed,
// parked, or failed in it), as opposed to never reaching it.
func (r *ResumeContext) StepRan(name types.StepName) bool {
	if r == nil {
		return false
	}
	step := r.Steps[name]
	if step == nil {
		return false
	}
	switch step.Status {
	case types.StepStatusCompleted, types.StepStatusAwaitingApproval, types.StepStatusFixReview, types.StepStatusFailed:
		return true
	}
	return false
}

// encodeSkips is the canonical form a run's skips are compared in.
func encodeSkips(skips map[types.StepName]bool) string {
	names := make([]string, 0, len(skips))
	for name, on := range skips {
		if on {
			names = append(names, string(name))
		}
	}
	slices.Sort(names)
	encoded, _ := json.Marshal(names)
	return string(encoded)
}

// evaluateResume applies the fence. It returns a ResumeContext only when every
// condition holds; otherwise the reason names the first that failed, and the
// run validates everything:
//   - resume_after_fix is on;
//   - the previous run on the branch ended without publishing anything;
//   - this run's head strictly descends from the head the previous run
//     validated, so every added commit is the coding agent's;
//   - the trusted config, intent, PR base, and skips are unchanged;
//   - the previous run passed its base check (its base tip is recorded) and
//     got past it; the executor separately requires this run's base check to
//     see the same base tip.
func evaluateResume(ctx context.Context, database *db.DB, cfgResume bool, trustedConfigSHA, skipsJSON string, run *db.Run, workDir string) (*ResumeContext, string) {
	if !cfgResume {
		return nil, "resume_after_fix is off"
	}
	prev, err := database.GetPreviousRun(run.RepoID, run.Branch, run.ID)
	if err != nil {
		return nil, fmt.Sprintf("previous run unreadable: %v", err)
	}
	if prev == nil {
		return nil, "no previous run on this branch"
	}
	if prev.Status != types.RunFailed && prev.Status != types.RunCancelled {
		return nil, fmt.Sprintf("previous run %s is %s", prev.ID, prev.Status)
	}
	if prev.LastPushedSHA != nil && *prev.LastPushedSHA != "" {
		return nil, fmt.Sprintf("previous run %s published", prev.ID)
	}
	if prev.HeadSHA == "" || prev.HeadSHA == run.HeadSHA {
		return nil, "no new commit since the previous run"
	}
	if _, err := git.Run(ctx, workDir, "merge-base", "--is-ancestor", prev.HeadSHA, run.HeadSHA); err != nil {
		return nil, fmt.Sprintf("head does not descend from %s, the head run %s validated", prev.HeadSHA, prev.ID)
	}
	facts, err := database.GetRunResumeFacts(prev.ID)
	if err != nil || facts == nil {
		return nil, fmt.Sprintf("previous run %s recorded no resume facts", prev.ID)
	}
	if trustedConfigSHA == "" || facts.TrustedConfigSHA != trustedConfigSHA {
		return nil, "trusted config changed"
	}
	if facts.SkipsJSON != skipsJSON {
		return nil, "skips changed"
	}
	if stringValue(prev.Intent) != stringValue(run.Intent) {
		return nil, "intent changed"
	}
	if stringValue(prev.PRBaseBranch) != stringValue(run.PRBaseBranch) {
		return nil, "PR base changed"
	}
	if facts.BaseTipSHA == "" {
		return nil, fmt.Sprintf("previous run %s never passed its base check", prev.ID)
	}
	steps, err := database.GetStepsByRun(prev.ID)
	if err != nil {
		return nil, fmt.Sprintf("previous run steps unreadable: %v", err)
	}
	byName := make(map[types.StepName]*db.StepResult, len(steps))
	for _, step := range steps {
		byName[step.StepName] = step
	}
	resume := &ResumeContext{FromRunID: prev.ID, PrevHead: prev.HeadSHA, BaseTip: facts.BaseTipSHA, Steps: byName}
	if !resume.StepPassed(types.StepRebase) {
		return nil, fmt.Sprintf("previous run %s did not pass its base check", prev.ID)
	}
	return resume, ""
}

func stringValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
