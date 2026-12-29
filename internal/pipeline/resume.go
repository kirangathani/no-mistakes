package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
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
	// DecisionsChanged is set when the run's decisions differ from the
	// previous run's: a step that reads the intent and decisions is then never
	// carried over.
	DecisionsChanged bool
	// DecisionsDiff is what no review has checked yet: the decisions added,
	// changed, or withdrawn since the run whose decisions a review last
	// checked (decisions_resume.go).
	DecisionsDiff decisions.Diff
	// decisionsCheckedRunID is that run, or "" when no review checked any.
	decisionsCheckedRunID string
	// approved are the previous run's steps a human approved over a failure
	// or an override: their results never carry (StepPassed).
	approved map[types.StepName]bool
	// Certified is set when FromRunID is the run whose Review passed cleanly
	// at PrevHead (evaluateCertifiedResume), on this branch or another, and
	// whatever that run did after: published, went green, failed later, or
	// was cancelled. Its base check's tip is then no identity fact: the base
	// moves while a PR is open or once it merges, and nothing carried from a
	// passed review depends on it (confirmResumeScope).
	Certified bool
	// IntentChanged is set when the run's task text (--intent) differs from
	// the previous run's: a step that reads it is then never carried over.
	IntentChanged bool
	// IntentOwed is set when the task text differs from the one a review last
	// checked: the review checks the whole branch against it, as it does
	// changed decisions.
	IntentOwed bool
}

// OwesIntentCheck reports whether the review must check the whole branch
// against a task text no review has checked it against.
func (r *ResumeContext) OwesIntentCheck() bool {
	return r != nil && r.IntentOwed
}

// OwesDecisionsCheck reports whether the review must check the whole branch
// against decisions that changed.
func (r *ResumeContext) OwesDecisionsCheck() bool {
	return r != nil && !r.DecisionsDiff.Empty()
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
	return step != nil && !r.approved[name] && (step.Status == types.StepStatusCompleted || step.Status == types.StepStatusSkipped)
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
// condition holds for one of two sources; otherwise the reason names the first
// that failed for each, and the run validates everything.
//
// The previous run on the branch is resumed as the coding agent's fix
// (evaluateFixResume) when it failed or was cancelled without publishing and
// its Review did not pass cleanly, or when it was cut short on this same head
// (NM-I3). Otherwise the run continues from the nearest head a Review passed in
// this repository (evaluateCertifiedResume).
func evaluateResume(ctx context.Context, database *db.DB, cfgResume bool, trustedConfig, skipsJSON string, run *db.Run, workDir string) (*ResumeContext, string) {
	if !cfgResume {
		return nil, "resume_after_fix is off"
	}
	prev, err := database.GetPreviousRun(run.RepoID, run.Branch, run.ID)
	if err != nil {
		return nil, fmt.Sprintf("previous run unreadable: %v", err)
	}
	fixReason := ""
	// A run that stopped before Review (at intent, the base check, lint, or
	// test) does not lose the review's place: the latest run whose Review
	// ran is resumed first, past any number of such runs. The immediate
	// previous run stays the fallback, for a same-head interruption.
	sources := []*db.Run{}
	if reviewed, err := latestRunThatReachedReview(database, prev, run); err != nil {
		return nil, fmt.Sprintf("previous runs unreadable: %v", err)
	} else if reviewed != nil && reviewed != prev {
		sources = append(sources, reviewed)
	}
	if prev != nil {
		sources = append(sources, prev)
	}
	for _, src := range sources {
		if !fixSourceApplies(database, src, run) {
			continue
		}
		resume, reason := evaluateFixResume(ctx, database, trustedConfig, skipsJSON, src, run, workDir)
		if resume != nil {
			return resume, ""
		}
		if fixReason == "" {
			fixReason = reason
		}
	}
	resume, reason := evaluateCertifiedResume(ctx, database, trustedConfig, skipsJSON, run, workDir)
	if resume != nil {
		return resume, ""
	}
	if fixReason != "" {
		return nil, fixReason + "; " + reason
	}
	return nil, reason
}

// latestRunThatReachedReview walks the branch back from prev past every run
// whose Review never started and returns the first whose Review did, or nil.
// Only a failed or cancelled, unpublished run is walked past.
func latestRunThatReachedReview(database *db.DB, prev, run *db.Run) (*db.Run, error) {
	for r := prev; r != nil; {
		steps, err := database.GetStepsByRun(r.ID)
		if err != nil {
			return nil, err
		}
		for _, step := range steps {
			if step.StepName == types.StepReview && step.Status != types.StepStatusPending {
				return r, nil
			}
		}
		if (r.Status != types.RunFailed && r.Status != types.RunCancelled) || (r.LastPushedSHA != nil && *r.LastPushedSHA != "") {
			return nil, nil
		}
		if r, err = database.GetPreviousRun(run.RepoID, run.Branch, r.ID); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// fixSourceApplies reports whether the previous run is resumed as the coding
// agent's fix. Both conditions #11 put on it stay here, where they protect
// something:
//   - unpublished: a run cut short on the same head carries every step it
//     finished, so a published run's Push and PR would be carried without
//     this run publishing anything (carryInterruptedRunStep);
//   - failed or cancelled: a pending or running run's steps are still moving.
//
// A previous run whose Review passed cleanly is left to the certified source
// unless it was interrupted on this same head.
func fixSourceApplies(database *db.DB, prev, run *db.Run) bool {
	if prev.Status != types.RunFailed && prev.Status != types.RunCancelled {
		return false
	}
	if prev.LastPushedSHA != nil && *prev.LastPushedSHA != "" {
		return false
	}
	if prev.HeadSHA == run.HeadSHA {
		return true
	}
	facts, err := database.GetRunResumeFacts(prev.ID)
	return err != nil || facts == nil || facts.CertifiedHead == ""
}

// evaluateFixResume is the fence for the coding agent's fix of the previous
// run:
//   - this run's head strictly descends from the head the previous run
//     validated, so every added commit is the coding agent's - or equals it,
//     when a network drop or daemon restart interrupted that run (NM-I3);
//   - the trusted config (its content, trustedConfigIdentity), PR base, and
//     skips are unchanged - the task text and decisions may differ, and the
//     review then checks the whole branch against what changed;
//   - the fix's first-parent history starts at that head, and every merge on
//     it has exactly two parents;
//   - the previous run passed its base check (its base tip is recorded) and
//     got past it; the executor separately requires this run's base check to
//     see the same base tip, or one the fix merged (confirmResumeScope).
func evaluateFixResume(ctx context.Context, database *db.DB, trustedConfig, skipsJSON string, prev, run *db.Run, workDir string) (*ResumeContext, string) {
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
	if reason := sameInputs(trustedConfig, skipsJSON, facts, prev, run); reason != "" {
		return nil, reason
	}
	if facts.BaseTipSHA == "" {
		return nil, fmt.Sprintf("previous run %s never passed its base check", prev.ID)
	}
	resume, err := newResume(database, prev, prev.HeadSHA, facts, merges)
	if err != nil {
		return nil, err.Error()
	}
	resume.InterruptedStep = interrupted
	if !resume.StepPassed(types.StepRebase) {
		return nil, fmt.Sprintf("previous run %s did not pass its base check", prev.ID)
	}
	if err := resumeDecisions(database, resume, prev, run, facts); err != nil {
		return nil, fmt.Sprintf("decisions unreadable: %v", err)
	}
	return resume, ""
}

// maxCertifiedCandidates bounds the certified heads one run considers.
// ponytail: newest 500 by run ID; an older reviewed head is reviewed again.
const maxCertifiedCandidates = 500

// evaluateCertifiedResume continues from the nearest head a Review passed
// cleanly in this repository, on any branch, whatever its run did after. The
// head is found by commit (an ancestor of this run's head that the daemon
// recorded as certified), never by a branch name or a claim. Its fence:
//   - this run's head strictly descends from it, its first-parent history
//     starts there, and every merge on it has exactly two parents, so a
//     rewritten history or code copied without its commits is reviewed in
//     full;
//   - the trusted config's content, PR base, and skips are unchanged; the
//     task text and decisions may differ, and the review then checks the
//     whole branch against what changed;
//   - that run passed its base check; the executor separately requires every
//     merge to bring in nothing but the base (confirmResumeScope).
func evaluateCertifiedResume(ctx context.Context, database *db.DB, trustedConfig, skipsJSON string, run *db.Run, workDir string) (*ResumeContext, string) {
	candidates, err := database.CertifiedRuns(run.RepoID, run.ID, maxCertifiedCandidates)
	if err != nil {
		return nil, fmt.Sprintf("reviewed heads unreadable: %v", err)
	}
	var best *db.CertifiedRun
	bestDistance := -1
	seen := map[string]bool{}
	for i := range candidates {
		c := &candidates[i]
		if seen[c.Head] || c.Head == run.HeadSHA {
			continue
		}
		seen[c.Head] = true
		if !isAncestorOf(ctx, workDir, c.Head, run.HeadSHA) {
			continue
		}
		out, err := git.Run(ctx, workDir, "rev-list", "--count", c.Head+".."+run.HeadSHA)
		if err != nil {
			continue
		}
		var distance int
		if _, err := fmt.Sscanf(strings.TrimSpace(out), "%d", &distance); err != nil {
			continue
		}
		// Candidates are newest first, so a tie keeps the newest run.
		if bestDistance < 0 || distance < bestDistance {
			best, bestDistance = c, distance
		}
	}
	if best == nil {
		return nil, "no head a review passed in this repository is an ancestor of this head"
	}
	prev, err := database.GetRun(best.RunID)
	if err != nil || prev == nil {
		return nil, fmt.Sprintf("run %s unreadable: %v", best.RunID, err)
	}
	facts, err := database.GetRunResumeFacts(prev.ID)
	if err != nil || facts == nil {
		return nil, fmt.Sprintf("run %s recorded no resume facts", prev.ID)
	}
	merges, reason := fixMergeCommits(ctx, workDir, best.Head, run.HeadSHA)
	if reason != "" {
		return nil, fmt.Sprintf("continuing from run %s at %s: %s", prev.ID, shortHead(best.Head), reason)
	}
	if reason := sameInputs(trustedConfig, skipsJSON, facts, prev, run); reason != "" {
		return nil, fmt.Sprintf("continuing from run %s at %s: %s", prev.ID, shortHead(best.Head), reason)
	}
	if facts.BaseTipSHA == "" {
		return nil, fmt.Sprintf("run %s never passed its base check", prev.ID)
	}
	resume, err := newResume(database, prev, best.Head, facts, merges)
	if err != nil {
		return nil, err.Error()
	}
	resume.Certified = true
	if err := resumeDecisions(database, resume, prev, run, facts); err != nil {
		return nil, fmt.Sprintf("decisions unreadable: %v", err)
	}
	return resume, ""
}

// sameInputs checks the inputs both sources require unchanged.
func sameInputs(trustedConfig, skipsJSON string, facts *db.RunResumeFacts, prev, run *db.Run) string {
	if trustedConfig == "" || facts.TrustedConfig != trustedConfig {
		return "trusted config changed"
	}
	if facts.SkipsJSON != skipsJSON {
		return "skips changed"
	}
	if stringValue(prev.PRBaseBranch) != stringValue(run.PRBaseBranch) {
		return "PR base changed"
	}
	return ""
}

func newResume(database *db.DB, prev *db.Run, head string, facts *db.RunResumeFacts, merges []string) (*ResumeContext, error) {
	steps, err := database.GetStepsByRun(prev.ID)
	if err != nil {
		return nil, fmt.Errorf("previous run steps unreadable: %v", err)
	}
	byName := make(map[types.StepName]*db.StepResult, len(steps))
	approved := map[types.StepName]bool{}
	for _, step := range steps {
		byName[step.StepName] = step
		if step.Status != types.StepStatusCompleted {
			continue
		}
		wasApproved, err := stepWasApproved(database, step)
		if err != nil {
			return nil, fmt.Errorf("previous run steps unreadable: %v", err)
		}
		approved[step.StepName] = wasApproved
	}
	return &ResumeContext{FromRunID: prev.ID, PrevHead: head, BaseTip: facts.BaseTipSHA, Steps: byName, MergeCommits: merges, approved: approved}, nil
}

// stepWasApproved reports whether a completed step got there by a human
// approving it over findings, or with an override or approval reason, rather
// than by passing: a result only a pass may carry.
func stepWasApproved(database *db.DB, step *db.StepResult) (bool, error) {
	if step.OverrideReason != nil || step.ApprovalReason != nil {
		return true, nil
	}
	rounds, err := database.GetRoundsByStep(step.ID)
	if err != nil {
		return false, err
	}
	for _, round := range rounds {
		if round.SelectionSource != nil && *round.SelectionSource == db.RoundSelectionSourceUserDeclined {
			return true, nil
		}
	}
	return false, nil
}

func shortHead(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// Note says what a confirmed resume continues from and what its review
// covers, for the run log and axi status.
func (r *ResumeContext) Note(head string) string {
	var b strings.Builder
	switch {
	case r.InterruptedStep != "":
		fmt.Fprintf(&b, "continued from run %s, interrupted at %s on this same head %s", r.FromRunID, r.InterruptedStep, shortHead(head))
	case r.Certified:
		fmt.Fprintf(&b, "continued from run %s, whose review passed at %s; reviewing the commits %s..%s", r.FromRunID, shortHead(r.PrevHead), shortHead(r.PrevHead), shortHead(head))
	default:
		fmt.Fprintf(&b, "continued from run %s at %s (the coding agent's fix); reviewing the commits %s..%s", r.FromRunID, shortHead(r.PrevHead), shortHead(r.PrevHead), shortHead(head))
	}
	if len(r.MergeCommits) > 0 {
		fmt.Fprintf(&b, "; %d merge(s) of the base reviewed by their conflict resolution only", len(r.MergeCommits))
	}
	if r.OwesDecisionsCheck() {
		b.WriteString("; the whole branch is checked against the changed decisions")
	}
	if r.OwesIntentCheck() {
		b.WriteString("; the whole branch is checked against the new task text")
	}
	return b.String()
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
// base check has fetched the base and recorded its tip. For the coding agent's
// fix, a base tip other than the one the previous run verified is accepted
// only when the fix merged it: the head contains it and the fix has a merge
// (NM-F3). A certified source takes any base tip: its review passed, and the
// base moving under an open or merged PR changes nothing it covered. Every merge's second
// parent must be in the base, so a merge can bring in nothing but the base.
// On success it sets ScopeFiles; reason names the first failure otherwise.
func confirmResumeScope(ctx context.Context, workDir string, r *ResumeContext, baseTip, head string) string {
	if baseTip == "" {
		return "this run's base check recorded no base tip"
	}
	// The Merge step may have merged the base since the fence was evaluated:
	// that merge is on the first-parent line now and is reviewed by its
	// resolution only, like any other merge of the base.
	if head != r.PrevHead {
		merges, reason := fixMergeCommits(ctx, workDir, r.PrevHead, head)
		if reason != "" {
			return reason
		}
		r.MergeCommits = merges
	}
	if baseTip != r.BaseTip && !r.Certified {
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
