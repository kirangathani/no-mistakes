package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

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
	// MergeCommits are the merge commits on the fix's first-parent line, each
	// merging the base into the branch (NM-F3). Review covers only their
	// conflict resolution (git show --remerge-diff), never what they brought in.
	MergeCommits []string
	// ScopeFiles are the files the coding agent's commits changed as every
	// re-check sees them, set when the executor confirms the resume: the net
	// diff from PrevHead without a merge; with one, every file a non-merge
	// commit changed plus, per merge, the files its resolution changed and the
	// files changed on both sides.
	ScopeFiles []string
	// InterruptedStep is set when this run resumes a run a network drop or a
	// daemon restart cut short at that step, on the same head (NM-I3): the
	// executor carries every step that run finished before it, and the step
	// resumes from that run's progress.
	InterruptedStep types.StepName
	// PrevEvidenceDir is the resumed run's evidence directory, where its
	// progress journals live.
	PrevEvidenceDir string
	// ReviewFiles are what a fix-commit review covers: ScopeFiles without the
	// files a merge only touched on both sides cleanly. Review covers a
	// merge's resolution, tests cover what both sides changed (section 3).
	ReviewFiles []string
	// IntentAmended is set when the intent's amendments block differs from the
	// previous run's (amendments.go): a step that reads the intent is then
	// never carried over.
	IntentAmended bool
	// ChangedAmendments are the amendments no review has checked yet, and
	// ReplacedAmendments the text they replaced or that was withdrawn.
	ChangedAmendments, ReplacedAmendments string
	// amendmentsCheckedRunID is the run whose intent they were computed
	// against, or "" when no review checked any amendment.
	amendmentsCheckedRunID string
}

// OwesAmendmentsCheck reports whether the review must check the whole branch
// against amendments that changed.
func (r *ResumeContext) OwesAmendmentsCheck() bool {
	return r != nil && (r.ChangedAmendments != "" || r.ReplacedAmendments != "")
}

// StepPassed reports whether the previous run completed a step, or skipped
// it. A skip stands for a pass here because every skip reason holds again
// under the fence: --skip is fenced, a missing command is trusted config, and
// a carried step was itself carried from a pass.
func (r *ResumeContext) StepPassed(name types.StepName) bool {
	if r == nil {
		return false
	}
	step := r.Steps[name]
	return step != nil && (step.Status == types.StepStatusCompleted || step.Status == types.StepStatusSkipped)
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

// trustedConfigIdentity names the trusted config the fence compares: the tree
// entry of .no-mistakes.yaml at the default-branch commit the run read it
// from. The commit itself would refuse every resume after an unrelated merge
// to the default branch. A commit without the file has its own identity; an
// unreadable one has none, which the fence always refuses.
func trustedConfigIdentity(ctx context.Context, workDir, trustedSHA string) string {
	if trustedSHA == "" {
		return ""
	}
	entry, err := git.Run(ctx, workDir, "ls-tree", trustedSHA, "--", ".no-mistakes.yaml")
	if err != nil {
		return ""
	}
	if entry = strings.TrimSpace(entry); entry == "" {
		return "no .no-mistakes.yaml"
	}
	return entry
}

// evaluateResume applies the fence. It returns a ResumeContext only when every
// condition holds; otherwise the reason names the first that failed, and the
// run validates everything:
//   - resume_after_fix is on;
//   - the previous run on the branch ended without publishing anything;
//   - this run's head strictly descends from the head the previous run
//     validated, so every added commit is the coding agent's - or equals it,
//     when a network drop or daemon restart interrupted that run (NM-I3);
//   - the trusted config (its content, trustedConfigIdentity), PR base,
//     and skips are unchanged, and so is the intent outside its amendments
//     block (amendments.go);
//   - the fix's first-parent history starts at that head, and every merge on
//     it has exactly two parents;
//   - the previous run passed its base check (its base tip is recorded) and
//     got past it; the executor separately requires this run's base check to
//     see the same base tip, or one the fix merged (confirmResumeScope).
func evaluateResume(ctx context.Context, database *db.DB, cfgResume bool, trustedConfig, skipsJSON string, run *db.Run, workDir string) (*ResumeContext, string) {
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
	if prev.HeadSHA == "" {
		return nil, "no new commit since the previous run"
	}
	facts, err := database.GetRunResumeFacts(prev.ID)
	if err != nil || facts == nil {
		return nil, fmt.Sprintf("previous run %s recorded no resume facts", prev.ID)
	}
	// The same head is resumable only when a network drop or a daemon
	// restart cut the previous run short (NM-I3); otherwise there is no fix.
	var merges []string
	interrupted := types.StepName("")
	if prev.HeadSHA == run.HeadSHA {
		if facts.InterruptedStep == "" {
			return nil, "no new commit since the previous run"
		}
		interrupted = types.StepName(facts.InterruptedStep)
	} else {
		if _, err := git.Run(ctx, workDir, "merge-base", "--is-ancestor", prev.HeadSHA, run.HeadSHA); err != nil {
			return nil, fmt.Sprintf("head does not descend from %s, the head run %s validated", prev.HeadSHA, prev.ID)
		}
		var reason string
		if merges, reason = fixMergeCommits(ctx, workDir, prev.HeadSHA, run.HeadSHA); reason != "" {
			return nil, reason
		}
	}
	if trustedConfig == "" || facts.TrustedConfig != trustedConfig {
		return nil, "trusted config changed"
	}
	if facts.SkipsJSON != skipsJSON {
		return nil, "skips changed"
	}
	prevGoal, prevAmendments := splitIntentAmendments(stringValue(prev.Intent))
	goal, amendments := splitIntentAmendments(stringValue(run.Intent))
	if prevGoal != goal {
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
	resume := &ResumeContext{FromRunID: prev.ID, PrevHead: prev.HeadSHA, BaseTip: facts.BaseTipSHA, Steps: byName, MergeCommits: merges, InterruptedStep: interrupted}
	if !resume.StepPassed(types.StepRebase) {
		return nil, fmt.Sprintf("previous run %s did not pass its base check", prev.ID)
	}
	resume.IntentAmended = prevAmendments != amendments
	checkedAmendments := ""
	if checked := amendmentsCheckedRun(database, prev, facts, byName[types.StepReview]); checked != nil {
		resume.amendmentsCheckedRunID = checked.ID
		_, checkedAmendments = splitIntentAmendments(stringValue(checked.Intent))
	}
	resume.ChangedAmendments, resume.ReplacedAmendments = diffAmendments(checkedAmendments, amendments)
	return resume, ""
}

func stringValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// fixMergeCommits walks the fix's first-parent line from head back to
// prevHead and returns its merge commits. reason is non-empty when the line
// does not start at prevHead (the coding agent's commits would then include
// someone else's first-parent history) or holds an octopus merge.
func fixMergeCommits(ctx context.Context, workDir, prevHead, head string) (merges []string, reason string) {
	out, err := git.Run(ctx, workDir, "rev-list", "--first-parent", "--parents", prevHead+".."+head)
	if err != nil {
		return nil, fmt.Sprintf("fix history unreadable: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return nil, "fix history unreadable: a commit has no parent"
		}
		if len(fields) > 3 {
			return nil, fmt.Sprintf("fix commit %s is an octopus merge", fields[0])
		}
		if len(fields) == 3 {
			merges = append(merges, fields[0])
		}
		if i == len(lines)-1 && fields[1] != prevHead {
			return nil, fmt.Sprintf("the fix's first-parent history does not start at %s", prevHead)
		}
	}
	return merges, ""
}

// confirmResumeScope is the second half of the fence, run once this run's
// base check has fetched the base and recorded its tip. A base tip other than
// the one the previous run verified is accepted only when the fix merged it:
// the head contains it and the fix has a merge (NM-F3). Every merge's second
// parent must be in the base, so a merge can bring in nothing but the base.
// On success it sets ScopeFiles; reason names the first failure otherwise.
func confirmResumeScope(ctx context.Context, workDir string, r *ResumeContext, baseTip, head string) string {
	if baseTip == "" {
		return "this run's base check recorded no base tip"
	}
	if baseTip != r.BaseTip {
		if len(r.MergeCommits) == 0 {
			return "base moved and the fix did not merge it"
		}
		if !isAncestorOf(ctx, workDir, baseTip, head) {
			return "base moved past what the fix merged"
		}
	}
	for _, merge := range r.MergeCommits {
		if !isAncestorOf(ctx, workDir, merge+"^2", baseTip) {
			return fmt.Sprintf("merge %s brings in commits that are not on the base", merge)
		}
	}
	scope, review, err := resumeScopeFiles(ctx, workDir, r.PrevHead, head, r.MergeCommits)
	if err != nil {
		return fmt.Sprintf("fix scope unreadable: %v", err)
	}
	r.ScopeFiles, r.ReviewFiles = scope, review
	return ""
}

func isAncestorOf(ctx context.Context, workDir, ancestor, descendant string) bool {
	_, err := git.Run(ctx, workDir, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

// resumeScopeFiles computes ResumeContext.ScopeFiles and ReviewFiles.
func resumeScopeFiles(ctx context.Context, workDir, prevHead, head string, merges []string) (scope, review []string, err error) {
	if len(merges) == 0 {
		files, err := gitPathList(ctx, workDir, "diff", "--name-only", "-z", "--no-renames", prevHead+".."+head)
		return files, files, err
	}
	isMerge := make(map[string]bool, len(merges))
	for _, m := range merges {
		isMerge[m] = true
	}
	commits, err := git.Run(ctx, workDir, "rev-list", "--first-parent", prevHead+".."+head)
	if err != nil {
		return nil, nil, err
	}
	reviewSet, bothSides := map[string]bool{}, map[string]bool{}
	for _, c := range strings.Fields(commits) {
		var paths []string
		if !isMerge[c] {
			paths, err = gitPathList(ctx, workDir, "diff-tree", "--no-commit-id", "--name-only", "-r", "-z", "--no-renames", c)
		} else {
			paths, err = gitPathList(ctx, workDir, "show", "--remerge-diff", "--format=", "--name-only", "-z", "--no-renames", c)
			if err == nil {
				err = addBothSides(ctx, workDir, c, bothSides)
			}
		}
		if err != nil {
			return nil, nil, err
		}
		for _, p := range paths {
			reviewSet[p] = true
		}
	}
	for p := range reviewSet {
		bothSides[p] = true
	}
	return sortedKeys(bothSides), sortedKeys(reviewSet), nil
}

// addBothSides adds the files a merge's two sides both changed since their
// merge base.
func addBothSides(ctx context.Context, workDir, merge string, set map[string]bool) error {
	mb, err := git.Run(ctx, workDir, "merge-base", merge+"^1", merge+"^2")
	if err != nil {
		return err
	}
	mb = strings.TrimSpace(mb)
	ours, err := gitPathList(ctx, workDir, "diff", "--name-only", "-z", "--no-renames", mb, merge+"^1")
	if err != nil {
		return err
	}
	theirs, err := gitPathList(ctx, workDir, "diff", "--name-only", "-z", "--no-renames", mb, merge+"^2")
	if err != nil {
		return err
	}
	changedByBase := make(map[string]bool, len(theirs))
	for _, p := range theirs {
		changedByBase[p] = true
	}
	for _, p := range ours {
		if changedByBase[p] {
			set[p] = true
		}
	}
	return nil
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func gitPathList(ctx context.Context, workDir string, args ...string) ([]string, error) {
	out, err := git.Run(ctx, workDir, args...)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}
