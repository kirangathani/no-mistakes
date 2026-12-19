package pipeline

import (
	"log/slog"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// An --intent may mark one block of itself as amendments: decisions recorded
// after the goal was set. A run whose intent differs from the previous run's
// only inside that block still resumes, and its review checks the whole branch
// against what changed in it. The markers are a public contract, documented in
// docs/src/content/docs/reference/cli.md (Intent amendments).
const (
	amendmentsStartMarker = "<!-- intent-amendments:start -->"
	amendmentsEndMarker   = "<!-- intent-amendments:end -->"
)

// splitIntentAmendments returns the intent's goal (everything outside the
// block) and its amendments, both with whitespace collapsed. The block counts
// only when the intent holds exactly one start marker followed by exactly one
// end marker. Any other use of a marker makes the raw intent the goal, so
// every difference in it shows.
func splitIntentAmendments(intent string) (goal, amendments string) {
	starts, ends := strings.Count(intent, amendmentsStartMarker), strings.Count(intent, amendmentsEndMarker)
	if starts == 0 && ends == 0 {
		return collapseSpace(intent), ""
	}
	before, rest, _ := strings.Cut(intent, amendmentsStartMarker)
	block, after, closed := strings.Cut(rest, amendmentsEndMarker)
	if starts != 1 || ends != 1 || !closed {
		return intent, ""
	}
	return collapseSpace(before + " " + after), collapseSpace(block)
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// diffAmendments returns the span of the new block that differs from the old
// one, and the old text that span replaced, both as whole " - " list items,
// one per line. Both are empty when the blocks match; only replaced is set
// when items were withdrawn and nothing took their place.
func diffAmendments(oldBlock, newBlock string) (changed, replaced string) {
	was, is := amendmentItems(oldBlock), amendmentItems(newBlock)
	for len(was) > 0 && len(is) > 0 && was[0] == is[0] {
		was, is = was[1:], is[1:]
	}
	for len(was) > 0 && len(is) > 0 && was[len(was)-1] == is[len(is)-1] {
		was, is = was[:len(was)-1], is[:len(is)-1]
	}
	return strings.Join(is, "\n"), strings.Join(was, "\n")
}

// amendmentItems splits a whitespace-collapsed block at its " - " list items.
// Text before the first item, such as a heading, is an item of its own.
func amendmentItems(block string) []string {
	var items []string
	for i, item := range strings.Split(" "+block, " - ") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if i > 0 {
			item = "- " + item
		}
		items = append(items, item)
	}
	return items
}

// amendmentsCheckedRun returns the run whose amendments a review last checked,
// as of prev: prev itself when its review returned a verdict, otherwise the
// run prev's own resume compared against. Nil means no review checked any, so
// every amendment is still owed. A review that failed part-way therefore
// carries what it owed forward.
func amendmentsCheckedRun(database *db.DB, prev *db.Run, facts *db.RunResumeFacts, review *db.StepResult) *db.Run {
	if reviewReturnedVerdict(database, review) {
		return prev
	}
	if facts.AmendmentsCheckedRunID == "" {
		return nil
	}
	checked, err := database.GetRun(facts.AmendmentsCheckedRunID)
	if err != nil {
		slog.Warn("failed to read the run whose amendments were last checked; every amendment is checked again", "run_id", facts.AmendmentsCheckedRunID, "error", err)
		return nil
	}
	return checked
}

// reviewReturnedVerdict reports whether a run's review completed or parked. A
// parked review is marked failed when the next run supersedes it, so the
// status alone cannot tell it from one that failed part-way; only a review
// that returned findings recorded a round.
func reviewReturnedVerdict(database *db.DB, review *db.StepResult) bool {
	if review == nil {
		return false
	}
	switch review.Status {
	case types.StepStatusCompleted, types.StepStatusAwaitingApproval, types.StepStatusFixReview:
		return true
	}
	rounds, err := database.GetRoundsByStep(review.ID)
	return err == nil && len(rounds) > 0
}
