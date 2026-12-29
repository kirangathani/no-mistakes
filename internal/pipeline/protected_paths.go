package pipeline

import (
	"errors"
	"fmt"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

const protectedPathFindingID = "protected-path-refusal"

// ReviewQuestionsUnreadableFindingID is the single synthetic finding the review
// step emits when the reviewer's question history could not be read in full.
// It is one fixed finding rather than a class of them, so it is keyed by ID
// exactly as the protected-path refusal above is, and deliberately carries no
// review-question category: that category summons the answer-first gate help,
// and an answer is precisely what the daemon refuses while the history is
// unreadable.
const ReviewQuestionsUnreadableFindingID = "review-questions-unreadable"

// HasProtectedPathRefusal identifies gates that require an explicit response.
func HasProtectedPathRefusal(findingsJSON string) bool {
	return hasFindingID(findingsJSON, protectedPathFindingID)
}

func hasFindingID(findingsJSON, id string) bool {
	findings, _ := types.ParseFindingsJSON(findingsJSON)
	for _, finding := range findings.Items {
		if finding.ID == id {
			return true
		}
	}
	return false
}

// HasUnansweredReviewQuestion identifies gates an automatic resolver must leave
// alone because only an answer can settle them.
//
// It is the JSON-string sibling of types.HasReviewQuestion, and it exists so
// that EVERY auto-resolve path reads one predicate instead of repeating the
// parse-then-check pair. There are two such paths - `axi`'s --yes and the TUI's
// yolo mode - and the carve-out first landed on only one of them, which left the
// stated property ("--yes leaves an open question awaiting an explicit answer")
// true of `axi` and false of the TUI. A shared predicate is what makes a third
// path inherit the rule rather than reintroduce the bug.
//
// It deliberately does NOT constrain a human's explicit approve or fix: the
// design permits resolving a gate over an open question knowingly. Only the
// automatic paths stand aside.
func HasUnansweredReviewQuestion(findingsJSON string) bool {
	findings, err := types.ParseFindingsJSON(findingsJSON)
	if err != nil {
		return false
	}
	return types.HasReviewQuestion(findings)
}

// HasUnreadableReviewQuestionHistory identifies gates an automatic resolver
// must leave alone because the reviewer's question history could not be read in
// full, so the decision this gate asks for cannot be made from the findings.
//
// Without it the marker is an ordinary actionable ask-user finding: gateResolution
// selects its id and returns ActionFix, the fixer is handed "decide this gate
// yourself" as work it cannot do, the rereview re-emits the identical marker,
// and the resulting fix_review gate is approved as already-fixed - so a
// possibly-dropped major question reaches nobody and the park costs a fix round
// instead of buying a human decision. Same carve-out shape, and the same one
// predicate for every automatic path, as HasUnansweredReviewQuestion above; a
// human's own approve, fix or skip stays allowed.
func HasUnreadableReviewQuestionHistory(findingsJSON string) bool {
	findings, err := types.ParseFindingsJSON(findingsJSON)
	if err != nil {
		return false
	}
	for _, finding := range findings.Items {
		if finding.ID == ReviewQuestionsUnreadableFindingID {
			return true
		}
	}
	return false
}

// approvalRefusal reports why Approve is rejected at a gate, or "" when it is
// accepted.
func approvalRefusal(step types.StepName, findingsJSON string) string {
	switch {
	case HasProtectedPathRefusal(findingsJSON):
		return fmt.Sprintf("cannot approve a protected-path refusal: resolve the reported edit, then use retry to re-run %s; approval would skip unfinished work", step)
	case HasCommandTimeout(findingsJSON):
		return fmt.Sprintf("cannot approve %s: a command timed out, so its result is incomplete - neither a pass nor a fail; use retry to run it again, or abort", step)
	case HasPRTextWait(findingsJSON):
		return fmt.Sprintf("cannot approve %s: it is waiting for the PR text; send it with `no-mistakes axi pr-text` and the step goes on by itself", step)
	}
	return ""
}

// RetryAllowed reports whether a gate accepts types.ActionRetry. Retry exists
// only where "try again" is the answer rather than a code change: a
// protected-path refusal and a timed-out command.
// Everywhere else the coding agent fixes, commits, and re-attaches.
func RetryAllowed(findingsJSON string) bool {
	return HasProtectedPathRefusal(findingsJSON) || HasCommandTimeout(findingsJSON)
}

// PRTextFindingID marks a PR step waiting for the PR text the coding agent
// writes (pr_text_author: coding-agent; steps/pr_text.go). Only the text
// releases it, so approval is refused and every automatic resolver stands
// aside.
const PRTextFindingID = "pr-text"

// HasPRTextWait identifies a PR step parked waiting for the PR text.
func HasPRTextWait(findingsJSON string) bool {
	return hasFindingID(findingsJSON, PRTextFindingID)
}

// CommandTimeoutFindingID marks a configured command that ran past
// command_timeout. Its result is incomplete: approval is refused (it would be
// a pass) and retry runs it again.
const CommandTimeoutFindingID = "command-timeout"

// HasCommandTimeout identifies a gate parked on a timed-out command.
func HasCommandTimeout(findingsJSON string) bool {
	return hasFindingID(findingsJSON, CommandTimeoutFindingID)
}

// CommandTimeoutError is a configured command cut off by command_timeout.
type CommandTimeoutError struct {
	Command string
	Timeout time.Duration
}

func (e *CommandTimeoutError) Error() string {
	return fmt.Sprintf("command timed out after %s: %s", e.Timeout, e.Command)
}

type ProtectedPathError struct {
	Path string
	Rule string
}

func (e *ProtectedPathError) Error() string {
	return fmt.Sprintf("refusing automatic commit: dirty protected path %q matches protected_paths rule %q; index and worktree preserved, inspect and resolve the edit before retrying", e.Path, e.Rule)
}

func ProtectedPathOutcome(err error) *StepOutcome {
	var refusal *ProtectedPathError
	if !errors.As(err, &refusal) {
		return nil
	}
	findings, _ := types.MarshalFindingsJSON(types.Findings{
		Summary: "Automatic commit refused for a protected path",
		Items: []types.Finding{{
			ID:          protectedPathFindingID,
			Severity:    "error",
			File:        refusal.Path,
			Description: err.Error(),
			Action:      types.ActionAskUser,
		}},
	})
	return &StepOutcome{NeedsApproval: true, Findings: findings}
}
