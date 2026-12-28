package deepreview

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps"
)

// Decision changes in the review step, with review.conversation off (the
// captain's repositories set no review block), on the single and the deep
// path. pipeline/executor_decision_changes_test.go owns the executor's side.

// sessionAgent is scriptedAgent with resumable sessions: a fresh session gets
// the next id, a resumed one echoes its id and reports Resumed.
type sessionAgent struct {
	scriptedAgent
	idMu   sync.Mutex
	nextID int
}

func (a *sessionAgent) SupportsSessionResume() bool { return true }

func (a *sessionAgent) Run(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
	result, err := a.scriptedAgent.Run(ctx, opts)
	if err != nil || result == nil || opts.Session == nil {
		return result, err
	}
	if opts.Session.ID != "" {
		result.SessionID, result.Resumed = opts.Session.ID, true
		return result, nil
	}
	a.idMu.Lock()
	a.nextID++
	result.SessionID = fmt.Sprintf("sess-%d", a.nextID)
	a.idMu.Unlock()
	return result, nil
}

const verdictA1 = `,"decision_verdicts":[{"key":"a","version":1,"verdict":"unaffected","reason":"already B"}]`

func reviewWithVerdicts(verdicts string) string {
	r := review([]string{"a.go", "b.go", "c.go"})
	return r[:len(r)-1] + verdicts + "}"
}

func withSessions(t *testing.T, sctx *pipeline.StepContext, ag agent.Agent) {
	t.Helper()
	sctx.Config.SessionReuse = true
	sctx.Sessions = pipeline.NewRunSessions(sctx.DB, sctx.Run.ID, ag, true)
	sctx.EvidenceDir = t.TempDir()
}

func store(t *testing.T, sctx *pipeline.StepContext, text string) {
	t.Helper()
	rec := &decisions.Record{Supplied: true, Items: []decisions.Decision{{Key: "a", Text: text, Source: "captain-in-window", Outcome: "change", RecordedAt: "2026-12-28T00:00:00Z"}}}
	if _, _, err := pipeline.StoreDecisionChanges(sctx.DB, sctx.Run, rec, sctx.EvidenceDir); err != nil {
		t.Fatal(err)
	}
}

func pendingKeys(t *testing.T, sctx *pipeline.StepContext) []string {
	t.Helper()
	pending, err := sctx.DB.PendingDecisionChanges(sctx.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range pending {
		out = append(out, fmt.Sprintf("%s@%d", c.Key, c.Version))
	}
	return out
}

func deepResponder(lead string) func(agent.RunOpts, int) (*agent.Result, error) {
	return func(opts agent.RunOpts, _ int) (*agent.Result, error) {
		switch opts.Purpose {
		case "review-plan":
			return output(threeAssignmentPlan)
		case "review-assignment":
			return output(review([]string{"a.go", "b.go", "c.go"}))
		case "review-reconcile", "review":
			return output(lead)
		case "review-decisions":
			return output(`{"decision_verdicts":[{"key":"a","version":2,"verdict":"unaffected","reason":"still fine"}]}`)
		}
		return nil, fmt.Errorf("unexpected purpose %q", opts.Purpose)
	}
}

// With no change sent, no turn's prompt or schema mentions decision changes.
func TestDecisionChanges_NoChangeLeavesPromptsAndSchemasAsToday(t *testing.T) {
	for _, deep := range []bool{false, true} {
		ag := &sessionAgent{}
		ag.respond = deepResponder(review([]string{"a.go", "b.go", "c.go"}))
		sctx := largeChange(t, ag)
		sctx.Config.Review.Deep.Enabled = deep
		withSessions(t, sctx, ag)
		if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
			t.Fatal(err)
		}
		for _, call := range ag.calls {
			if strings.Contains(call.Prompt, "Decision change") || strings.Contains(string(call.JSONSchema), "decision_verdicts") {
				t.Fatalf("deep=%v: %s turn mentions decision changes with none sent", deep, call.Purpose)
			}
		}
	}
}

// Single path: a change stored before the turn is in its prompt with the
// checkpoint file, the schema asks for verdicts, and the verdict in its output
// handles the change - nothing is left pending.
func TestDecisionChanges_SingleReviewJudgesAChangeInItsOwnOutput(t *testing.T) {
	ag := &sessionAgent{}
	ag.respond = deepResponder(reviewWithVerdicts(verdictA1))
	sctx := largeChange(t, ag)
	sctx.Config.Review.Deep.Enabled = false
	withSessions(t, sctx, ag)
	store(t, sctx, "use B")
	if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	call := ag.byPurpose("review")[0]
	for _, want := range []string{"Decision changes awaiting your verdict", "- [a] version 1, added or changed", pipeline.DecisionChangesPath(sctx.EvidenceDir), "the newest version of a key replaces the older version"} {
		if !strings.Contains(call.Prompt, want) {
			t.Errorf("single review prompt lacks %q", want)
		}
	}
	if !strings.Contains(string(call.JSONSchema), "decision_verdicts") {
		t.Error("schema does not ask for verdicts")
	}
	if _, err := os.Stat(pipeline.DecisionChangesPath(sctx.EvidenceDir)); err != nil {
		t.Errorf("changes file not written: %v", err)
	}
	if got := pendingKeys(t, sctx); len(got) != 0 {
		t.Fatalf("pending after the verdict = %v", got)
	}
}

// A needs-change verdict comes with a finding that stops the review.
func TestDecisionChanges_NeedsChangeBecomesABlockingFinding(t *testing.T) {
	ag := &sessionAgent{}
	ag.respond = deepResponder(reviewWithVerdicts(`,"decision_verdicts":[{"key":"a","version":1,"verdict":"needs-change","reason":"still uses A","file":"a.go","line":1}]`))
	sctx := largeChange(t, ag)
	sctx.Config.Review.Deep.Enabled = false
	withSessions(t, sctx, ag)
	store(t, sctx, "use B")
	outcome, err := (&steps.ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval || !strings.Contains(outcome.Findings, "Decision change [a] version 1 needs a code change: still uses A") {
		t.Fatalf("outcome = %+v", outcome)
	}
}

// Deep path: the lead owns the verdicts. A change stored before the lead
// starts is in the lead's prompt only - the behavior reviewers are not
// interrupted - and the lead's verdict handles it.
func TestDecisionChanges_DeepReviewLeadOwnsTheVerdicts(t *testing.T) {
	ag := &sessionAgent{}
	ag.respond = deepResponder(reviewWithVerdicts(verdictA1))
	sctx := largeChange(t, ag)
	withSessions(t, sctx, ag)
	store(t, sctx, "use B")
	if _, err := (&steps.ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	for _, purpose := range []string{"review-plan", "review-assignment"} {
		for _, call := range ag.byPurpose(purpose) {
			if strings.Contains(call.Prompt, "Decision changes awaiting") || strings.Contains(string(call.JSONSchema), "decision_verdicts") {
				t.Fatalf("%s turn was asked for verdicts", purpose)
			}
		}
	}
	leads := ag.byPurpose("review-reconcile")
	if len(leads) != 1 || !strings.Contains(leads[0].Prompt, "- [a] version 1") || !strings.Contains(string(leads[0].JSONSchema), "decision_verdicts") {
		t.Fatal("the lead was not given the change")
	}
	if got := pendingKeys(t, sctx); len(got) != 0 {
		t.Fatalf("pending = %v", got)
	}
}

// A change stored after the turn that wrote the result resumes that turn's
// session - the lead's in the deep path, the single reviewer's otherwise -
// with exactly the pending change, and nothing it already judged.
func TestDecisionChanges_ALaterChangeResumesTheSessionThatWroteTheResult(t *testing.T) {
	for _, deep := range []bool{false, true} {
		ag := &sessionAgent{}
		ag.respond = deepResponder(reviewWithVerdicts(verdictA1))
		sctx := largeChange(t, ag)
		sctx.Config.Review.Deep.Enabled = deep
		withSessions(t, sctx, ag)
		store(t, sctx, "use B")
		step := &steps.ReviewStep{}
		if _, err := step.Execute(sctx); err != nil {
			t.Fatal(err)
		}
		writer := "review"
		if deep {
			writer = "review-reconcile"
		}
		final := ag.byPurpose(writer)
		if len(final) != 1 || final[0].Session == nil {
			t.Fatalf("deep=%v: the %s turn kept no session", deep, writer)
		}

		store(t, sctx, "use D")
		pending, _ := sctx.DB.PendingDecisionChanges(sctx.Run.ID)
		if _, err := step.JudgeDecisionChanges(sctx, pending, false); err != nil {
			t.Fatal(err)
		}
		turns := ag.byPurpose("review-decisions")
		if len(turns) != 1 {
			t.Fatalf("deep=%v: %d verdict turns", deep, len(turns))
		}
		turn := turns[0]
		if turn.Session == nil || turn.Session.ID == "" {
			t.Fatalf("deep=%v: the verdict turn did not resume a session", deep)
		}
		if !strings.Contains(turn.Prompt, "- [a] version 2") || strings.Contains(turn.Prompt, "version 1") || strings.Contains(turn.Prompt, "Review the code changes") {
			t.Fatalf("deep=%v: resume prompt is not exactly the pending change:\n%s", deep, turn.Prompt)
		}
		if got := pendingKeys(t, sctx); len(got) != 0 {
			t.Fatalf("deep=%v: pending = %v", deep, got)
		}
	}
}

// With no session to resume, the verdict turn runs cold on the full review
// prompt with the current decisions and the pending changes.
func TestDecisionChanges_ColdFallbackCarriesTheFullPrompt(t *testing.T) {
	ag := &sessionAgent{}
	ag.respond = deepResponder(review([]string{"a.go", "b.go", "c.go"}))
	sctx := largeChange(t, ag)
	withSessions(t, sctx, ag)
	store(t, sctx, "use B")
	store(t, sctx, "use D")
	pending, _ := sctx.DB.PendingDecisionChanges(sctx.Run.ID)
	rec, _ := pipeline.LoadRunDecisions(sctx.DB, sctx.Run.ID)
	sctx.Decisions = rec
	if _, err := (&steps.ReviewStep{}).JudgeDecisionChanges(sctx, pending, false); err != nil {
		t.Fatal(err)
	}
	turn := ag.byPurpose("review-decisions")[0]
	for _, want := range []string{"Review the code changes", "-----BEGIN DECISIONS-----", "- [a] (outcome: change, from captain-in-window, recorded 2026-12-28T00:00:00Z) use D", "- [a] version 2"} {
		if !strings.Contains(turn.Prompt, want) {
			t.Errorf("cold verdict prompt lacks %q", want)
		}
	}
	if turn.Session == nil || turn.Session.ID != "" {
		t.Fatal("the cold turn did not start a fresh reviewer session")
	}
}
