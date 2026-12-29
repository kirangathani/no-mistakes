package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/basemerge"
	"github.com/kunchenguid/no-mistakes/internal/conversation"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// The conflict continuation: when the Merge step (the rebase step) stopped
// the previous run with basemerge.Flag, the coding agent ran that step itself
// (merged the base, resolved, committed). Its next run goes on from the Merge
// step: Intent is carried from the stopped run, whose inputs it had, and
// every later step runs under the ordinary resume rules, so Review covers the
// agent's merge by its resolution only. The Merge step itself always runs and
// checks the new head.
type mergeConflictRoute struct {
	fromRunID string
	intent    *db.StepResult
	// inferred is the stopped run's inferred intent, copied to this run; nil
	// when the intent was supplied (and is the same) or none was found.
	inferred *db.RunIntent
}

// prepareMergeConflictRoute evaluates the continuation before any step runs.
// A failed condition only leaves Intent to run as usual.
func (e *Executor) prepareMergeConflictRoute(ctx context.Context, run *db.Run, trusted, skips string) {
	e.conflictRoute = nil
	route, reason := evaluateMergeConflictRoute(ctx, e.db, run, trusted, skips, e.workDir, e.conversationDir())
	if route == nil {
		if reason != "" {
			slog.Info("intent not carried from a merge-conflict stop", "run_id", run.ID, "reason", reason)
		}
		return
	}
	e.conflictRoute = route
}

func evaluateMergeConflictRoute(ctx context.Context, database *db.DB, run *db.Run, trusted, skips, workDir, conversationDir string) (*mergeConflictRoute, string) {
	prev, err := database.GetPreviousRun(run.RepoID, run.Branch, run.ID)
	if err != nil || prev == nil {
		return nil, ""
	}
	steps, err := database.GetStepsByRun(prev.ID)
	if err != nil {
		return nil, ""
	}
	byName := map[types.StepName]*db.StepResult{}
	for _, s := range steps {
		byName[s.StepName] = s
	}
	merge := byName[types.StepRebase]
	if prev.Status != types.RunFailed || merge == nil || merge.Status != types.StepStatusFailed || merge.FindingsJSON == nil {
		return nil, ""
	}
	if _, _, ok := basemerge.Files(*merge.FindingsJSON); !ok {
		return nil, ""
	}
	switch {
	case prev.LastPushedSHA != nil && *prev.LastPushedSHA != "":
		return nil, fmt.Sprintf("previous run %s published", prev.ID)
	case run.HeadSHA == prev.HeadSHA || !isAncestorOf(ctx, workDir, prev.HeadSHA, run.HeadSHA):
		return nil, fmt.Sprintf("head does not descend from %s, the head run %s stopped on", shortHead(prev.HeadSHA), prev.ID)
	}
	facts, err := database.GetRunResumeFacts(prev.ID)
	if err != nil || facts == nil {
		return nil, fmt.Sprintf("previous run %s recorded no resume facts", prev.ID)
	}
	if reason := sameInputs(trusted, skips, facts, prev, run); reason != "" {
		return nil, reason
	}
	intent := byName[types.StepIntent]
	if intent == nil || (intent.Status != types.StepStatusCompleted && intent.Status != types.StepStatusSkipped) {
		return nil, fmt.Sprintf("previous run %s did not finish Intent", prev.ID)
	}
	if approved, err := stepWasApproved(database, intent); err != nil || approved {
		return nil, fmt.Sprintf("previous run %s's Intent was approved, not passed", prev.ID)
	}
	route := &mergeConflictRoute{fromRunID: prev.ID, intent: intent}
	supplied := strings.TrimSpace(stringValue(run.Intent)) != ""
	prevSupplied := strings.TrimSpace(stringValue(prev.Intent)) != "" && db.IsAuthoritativeRunIntentSource(stringValue(prev.IntentSource))
	switch {
	case supplied != prevSupplied || (supplied && stringValue(run.Intent) != stringValue(prev.Intent)):
		return nil, "the task text changed"
	case !supplied && strings.TrimSpace(stringValue(prev.Intent)) != "":
		route.inferred = &db.RunIntent{Summary: stringValue(prev.Intent), Source: stringValue(prev.IntentSource), SessionID: stringValue(prev.IntentSessionID)}
		if prev.IntentScore != nil {
			route.inferred.Score = *prev.IntentScore
		}
	}
	cur, err := loadRunDecisions(database, run.ID)
	if err != nil {
		return nil, fmt.Sprintf("decisions unreadable: %v", err)
	}
	prevRec, err := loadRunDecisions(database, prev.ID)
	if err != nil {
		return nil, fmt.Sprintf("decisions unreadable: %v", err)
	}
	if (cur == nil) != (prevRec == nil) || !decisions.Compare(prevRec, cur).Empty() {
		return nil, "the decisions changed"
	}
	// A conversation captured for this submission may hold a decision Intent
	// has not read: Intent runs, and its own skip rule makes it a no-op when
	// no captain turn is new.
	if supplied {
		if snap, err := conversation.Latest(conversationDir, run.RepoID, runBranch(run), run.HeadSHA); err != nil || snap != nil {
			return nil, "a conversation was captured for this head"
		}
	}
	return route, ""
}

// carryMergeConflictIntent completes Intent from the stopped run. It reports
// whether the step was carried.
func (e *Executor) carryMergeConflictIntent(run *db.Run, repo *db.Repo, step Step, sr *db.StepResult) (bool, error) {
	r := e.conflictRoute
	if r == nil || step.Name() != types.StepIntent {
		return false, nil
	}
	if r.inferred != nil {
		if err := e.db.UpdateRunIntent(run.ID, *r.inferred); err != nil {
			return false, nil
		}
		summary, source, session, score := r.inferred.Summary, r.inferred.Source, r.inferred.SessionID, r.inferred.Score
		run.Intent, run.IntentSource, run.IntentSessionID, run.IntentScore = &summary, &source, &session, &score
	}
	note := fmt.Sprintf("carried from run %s, which stopped at the Merge step on a conflict the coding agent then resolved", r.fromRunID)
	status := types.StepStatusCompleted
	var err error
	if r.intent.Status == types.StepStatusSkipped {
		status = types.StepStatusSkipped
		reason := note
		if r.intent.SkipReason != nil && *r.intent.SkipReason != "" {
			reason = *r.intent.SkipReason + "; " + note
		}
		err = e.db.CompleteSkippedStep(sr.ID, 0, 0, "", reason)
	} else {
		err = e.db.CompleteStepWithStatus(sr.ID, types.StepStatusCompleted, 0, 0, "")
	}
	if err != nil {
		return false, fmt.Errorf("carry step %s: %w", types.StepIntent, err)
	}
	findings := ""
	if r.intent.FindingsJSON != nil {
		findings = *r.intent.FindingsJSON
		if err := e.db.SetStepFindings(sr.ID, findings); err != nil {
			return false, fmt.Errorf("carry step %s findings: %w", types.StepIntent, err)
		}
	}
	slog.Info("intent carried from a merge-conflict stop", "run_id", run.ID, "from_run_id", r.fromRunID)
	e.emitStepEventWithFindingsAndError(ipc.EventStepCompleted, run, repo, types.StepIntent, string(status), findings, "", nil)
	return true, nil
}
