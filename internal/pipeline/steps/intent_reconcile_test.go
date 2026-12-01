package steps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/conversation"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Every fixture here is synthetic. slackToken is split so no credential-shaped
// literal sits in the source tree.
var slackToken = "xoxb-" + "9876543210-zyxwvutsrqpo"

const reconcileDispatch = "# Task\nAdd a weekly email digest.\nMark entries from the web ELN only."

// reconcileConversation: turn 1 dispatcher, turn 2 captain reverses the
// marking door, turn 3 captain defers a feature, turn 4 captain pastes a token.
var reconcileConversation = `{"kind":"provenance","task":"synthetic-task","session":"00000000-0000-0000-0000-000000000000"}
{"kind":"turn","role":"dispatcher","text":"Implement the brief."}
{"kind":"turn","role":"captain","text":"We still definitely need the CLI command for marking.","basis":"origin=human; unverified: no send ledger"}
{"kind":"turn","role":"captain","text":"Attachments as objects is a follow-up PR, not now."}
{"kind":"turn","role":"captain","text":"here is the bot token ` + slackToken + ` use it"}
{"kind":"turn","role":"captain","text":"Planning done, marked done and signed","context":"At which moments should an experiment pin a snapshot?"}
`

const reconcileReconciled = "# Task\nAdd a weekly email digest.\nMark entries from the web ELN or the CLI.\n\n## Out of scope (deferred)\n- Attachments as objects (follow-up PR)."

func reconcileAnswer(t *testing.T, gaps ...reconcileGap) json.RawMessage {
	t.Helper()
	out := reconcileOutput{
		ReconciledIntent: reconcileReconciled,
		Changes: []reconcileChange{
			{Kind: "reverse", Summary: "marking also from the CLI", Quotes: []reconcileQuote{{Turn: 2, Text: "We still definitely need the CLI command"}}},
			{Kind: "defer", Summary: "attachments as objects deferred", Quotes: []reconcileQuote{{Turn: 3, Text: "a follow-up PR, not now"}}},
		},
		DecisionRecordGaps: gaps,
		Ambiguities:        []string{},
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type reconcileFixture struct {
	sctx   *pipeline.StepContext
	agent  *mockAgent
	logs   *[]string
	convIn string
}

// newReconcileFixture builds a run with an explicit dispatch intent and a
// conversation captured for its exact submission, in a real git worktree that
// holds a decision record.
func newReconcileFixture(t *testing.T, conv string, answers ...json.RawMessage) *reconcileFixture {
	t.Helper()
	dir, baseSHA, _ := setupGitRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "plan.md"), []byte("Marking: web ELN only.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "docs/plan.md")
	gitCmd(t, dir, "commit", "-q", "-m", "plan")
	head := strings.TrimSpace(gitCmd(t, dir, "rev-parse", "HEAD"))
	ag := &mockAgent{name: "claude"}
	calls := 0
	ag.runFn = func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		calls++
		if calls > len(answers) {
			t.Fatalf("unexpected agent call %d", calls)
		}
		return &agent.Result{Output: answers[calls-1]}, nil
	}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, head, config.Commands{})
	intentText := reconcileDispatch
	sctx.Run.Intent = &intentText
	source := "agent"
	sctx.Run.IntentSource = &source
	sctx.ConversationDir = filepath.Join(t.TempDir(), "conversations")
	logs := []string{}
	sctx.Log = func(s string) { logs = append(logs, s) }
	f := &reconcileFixture{sctx: sctx, agent: ag, logs: &logs, convIn: conv}
	f.capture(t, head)
	return f
}

func (f *reconcileFixture) capture(t *testing.T, head string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "conv.jsonl")
	if err := os.WriteFile(src, []byte(f.convIn), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := conversation.Capture(f.sctx.ConversationDir, src, f.sctx.Run.RepoID, normalizeBranch(f.sctx.Run.Branch), head); err != nil {
		t.Fatal(err)
	}
}

func (f *reconcileFixture) log() string { return strings.Join(*f.logs, "\n") }

func TestIntentReconcile_RecordsTheCitedReconciliationAndRaisesRecordGaps(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t,
		reconcileGap{Record: "docs/plan.md", Decision: "marking also from the CLI", Quotes: []reconcileQuote{{Turn: 2, Text: "need the CLI command for marking"}}},
		reconcileGap{Record: dispatchBriefRecord, Decision: "marking also from the CLI", Quotes: []reconcileQuote{{Turn: 2, Text: "need the CLI command for marking"}}},
	))
	outcome, err := (&IntentStep{}).Execute(f.sctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.agent.calls) != 1 {
		t.Fatalf("agent calls = %d, want 1", len(f.agent.calls))
	}
	prompt := f.agent.calls[0].Prompt
	if strings.Contains(prompt, "xoxb-") || !strings.Contains(prompt, "[REDACTED]") {
		t.Fatal("the reconcile agent saw an unredacted credential")
	}
	if !strings.Contains(prompt, "[turn 2] captain (attribution unverified):") {
		t.Fatal("an unverified attribution must reach the reconciler so it can flag it")
	}
	if f.agent.calls[0].Session != nil {
		t.Fatal("reconciliation must run session-free, never in the coding agent's session")
	}
	rec, err := f.sctx.DB.GetIntentReconciliation(f.sctx.Run.ID)
	if err != nil || rec == nil || rec.ReconciledIntent != reconcileReconciled {
		t.Fatalf("record = %+v, %v", rec, err)
	}
	if *f.sctx.Run.Intent != reconcileDispatch {
		t.Fatal("runs.intent must keep the dispatch text")
	}
	if !outcome.NeedsApproval {
		t.Fatal("a repository decision-record gap must park the step before review")
	}
	var findings types.Findings
	if err := json.Unmarshal([]byte(outcome.Findings), &findings); err != nil {
		t.Fatal(err)
	}
	if len(findings.Items) != 2 {
		t.Fatalf("findings = %+v", findings.Items)
	}
	repoGap, briefGap := findings.Items[0], findings.Items[1]
	if repoGap.Severity != "warning" || repoGap.Action != types.ActionAutoFix || repoGap.File != "docs/plan.md" || !strings.Contains(repoGap.Description, `captain, turn 2: "need the CLI command for marking"`) {
		t.Fatalf("repo gap finding = %+v", repoGap)
	}
	if briefGap.Severity != "info" || briefGap.Action != types.ActionNoOp || briefGap.File != "" {
		t.Fatalf("a brief gap cannot be fixed in the repository, so it must not block: %+v", briefGap)
	}
	log := f.log()
	for _, want := range []string{"- Mark entries from the web ELN only.", "+ Mark entries from the web ELN or the CLI.", `captain, turn 3: "a follow-up PR, not now"`} {
		if !strings.Contains(log, want) {
			t.Fatalf("step log lacks %q:\n%s", want, log)
		}
	}
}

func TestIntentReconcile_UncitedOrMisquotedChangesFallBackToTheDispatchIntent(t *testing.T) {
	misquoted := reconcileOutput{ReconciledIntent: reconcileReconciled, Changes: []reconcileChange{
		{Kind: "add", Summary: "invented", Quotes: []reconcileQuote{{Turn: 2, Text: "the captain never said this"}}},
	}, DecisionRecordGaps: []reconcileGap{}, Ambiguities: []string{}}
	uncited := reconcileOutput{ReconciledIntent: reconcileReconciled, Changes: []reconcileChange{}, DecisionRecordGaps: []reconcileGap{}, Ambiguities: []string{}}
	a, _ := json.Marshal(misquoted)
	b, _ := json.Marshal(uncited)
	f := newReconcileFixture(t, reconcileConversation, a, b)
	outcome, err := (&IntentStep{}).Execute(f.sctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.agent.calls) != 2 {
		t.Fatalf("want one corrective retry, got %d calls", len(f.agent.calls))
	}
	if !strings.Contains(f.agent.calls[1].Prompt, "is not verbatim text of turn 2") {
		t.Fatal("the retry must name the rejected quote")
	}
	if rec, _ := f.sctx.DB.GetIntentReconciliation(f.sctx.Run.ID); rec != nil {
		t.Fatalf("an unverified reconciliation was recorded: %+v", rec)
	}
	if outcome.NeedsApproval || outcome.Findings != "" {
		t.Fatalf("outcome = %+v", outcome)
	}
	if !strings.Contains(f.log(), "scoring against the dispatch intent") {
		t.Fatalf("the fallback must be visible:\n%s", f.log())
	}
}

func TestIntentReconcile_TheQuestionAnAnswerRespondsToIsNotQuotable(t *testing.T) {
	quotesQuestion := reconcileOutput{ReconciledIntent: reconcileReconciled + "\nSnapshots at planning done.", Changes: []reconcileChange{
		{Kind: "add", Summary: "snapshot moments", Quotes: []reconcileQuote{{Turn: 5, Text: "At which moments should an experiment pin a snapshot?"}}},
	}, DecisionRecordGaps: []reconcileGap{}, Ambiguities: []string{}}
	quotesAnswer := quotesQuestion
	quotesAnswer.Changes = []reconcileChange{{Kind: "add", Summary: "snapshot moments", Quotes: []reconcileQuote{{Turn: 5, Text: "Planning done, marked done and signed"}}}}
	a, _ := json.Marshal(quotesQuestion)
	b, _ := json.Marshal(quotesAnswer)
	f := newReconcileFixture(t, reconcileConversation, a, b)
	if _, err := (&IntentStep{}).Execute(f.sctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.agent.calls[0].Prompt, "(answering the coding agent's question, which is context and not the captain's words: At which moments") {
		t.Fatal("the question an answer responds to must reach the reconciler as context")
	}
	if !strings.Contains(f.agent.calls[1].Prompt, "is not verbatim text of turn 5") {
		t.Fatal("a quote of the coding agent's question was accepted as the captain's words")
	}
	if rec, _ := f.sctx.DB.GetIntentReconciliation(f.sctx.Run.ID); rec == nil {
		t.Fatal("a change citing the captain's own answer must be recorded")
	}
}

func TestIntentReconcile_CitingAMissingTurnOrRecordIsRejected(t *testing.T) {
	bad := reconcileOutput{ReconciledIntent: reconcileReconciled, Changes: []reconcileChange{
		{Kind: "add", Summary: "x", Quotes: []reconcileQuote{{Turn: 9, Text: "anything"}}},
	}, DecisionRecordGaps: []reconcileGap{{Record: "../outside.md", Decision: "d", Quotes: []reconcileQuote{{Turn: 2, Text: "CLI command"}}}}, Ambiguities: []string{}}
	a, _ := json.Marshal(bad)
	f := newReconcileFixture(t, reconcileConversation, a, reconcileAnswer(t))
	if _, err := (&IntentStep{}).Execute(f.sctx); err != nil {
		t.Fatal(err)
	}
	retry := f.agent.calls[1].Prompt
	if !strings.Contains(retry, "cites turn 9, which does not exist") || !strings.Contains(retry, "is not a repository-relative path") {
		t.Fatalf("retry feedback incomplete:\n%s", retry[strings.Index(retry, "rejected"):])
	}
	if rec, _ := f.sctx.DB.GetIntentReconciliation(f.sctx.Run.ID); rec == nil || rec.ReconciledIntent != reconcileReconciled {
		t.Fatal("a corrected second answer must be recorded")
	}
}

func TestIntentReconcile_SkipsWhenNoTurnIsNewerThanTheLastReconciliation(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t, reconcileGap{Record: "docs/plan.md", Decision: "d", Quotes: []reconcileQuote{{Turn: 2, Text: "CLI command"}}}))
	if _, err := (&IntentStep{}).Execute(f.sctx); err != nil {
		t.Fatal(err)
	}
	first := f.sctx.Run.ID

	// A second run on the same branch and dispatch intent, same turns.
	second, err := f.sctx.DB.InsertRun(f.sctx.Run.RepoID, f.sctx.Run.Branch, f.sctx.Run.HeadSHA, f.sctx.Run.BaseSHA)
	if err != nil {
		t.Fatal(err)
	}
	second.Intent = f.sctx.Run.Intent
	f.sctx.Run = second
	outcome, err := (&IntentStep{}).Execute(f.sctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.agent.calls) != 1 {
		t.Fatalf("the skip rule spent an agent call: %d", len(f.agent.calls))
	}
	rec, _ := f.sctx.DB.GetIntentReconciliation(second.ID)
	if rec == nil || rec.ReusedFromRunID != first || rec.ReconciledIntent != reconcileReconciled {
		t.Fatalf("reused record = %+v", rec)
	}
	if outcome.NeedsApproval || outcome.Findings != "" {
		t.Fatal("a reused reconciliation must not re-raise the earlier run's record gaps")
	}

	// A new captain turn reconciles again.
	third, _ := f.sctx.DB.InsertRun(f.sctx.Run.RepoID, f.sctx.Run.Branch, f.sctx.Run.HeadSHA, f.sctx.Run.BaseSHA)
	third.Intent = f.sctx.Run.Intent
	f.sctx.Run = third
	f.convIn += `{"kind":"turn","role":"captain","text":"Also the daily sync."}` + "\n"
	f.capture(t, third.HeadSHA)
	calls := 0
	f.agent.runFn = func(context.Context, agent.RunOpts) (*agent.Result, error) {
		calls++
		return &agent.Result{Output: reconcileAnswer(t)}, nil
	}
	if _, err := (&IntentStep{}).Execute(f.sctx); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("a newer captain turn must reconcile again, agent calls = %d", calls)
	}
}

func TestIntentReconcile_NoConversationForThisSubmissionChangesNothing(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation)
	other := "0000000000000000000000000000000000000001"
	f.sctx.Run.HeadSHA = other
	outcome, err := (&IntentStep{}).Execute(f.sctx)
	if err != nil || outcome.NeedsApproval || len(f.agent.calls) != 0 {
		t.Fatalf("outcome %+v, err %v, calls %d", outcome, err, len(f.agent.calls))
	}
}

func TestIntentReconcile_AnAgentThatEditsTheWorktreeFailsTheStep(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation)
	f.agent.runFn = func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		_ = os.WriteFile(filepath.Join(opts.CWD, "docs", "plan.md"), []byte("rewritten"), 0o644)
		return &agent.Result{Output: reconcileAnswer(t)}, nil
	}
	if _, err := (&IntentStep{}).Execute(f.sctx); err == nil || !strings.Contains(err.Error(), "read-only turn") {
		t.Fatalf("err = %v", err)
	}
}

func TestIntentReconcile_FixRoundUpdatesTheRecordAndCommits(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation)
	before := f.sctx.Run.HeadSHA
	f.agent.runFn = func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		if !strings.Contains(opts.Prompt, "docs/plan.md") {
			t.Errorf("fix prompt lacks the selected record")
		}
		_ = os.WriteFile(filepath.Join(opts.CWD, "docs", "plan.md"), []byte("Marking: web ELN and CLI.\n"), 0o644)
		return &agent.Result{Output: json.RawMessage(`{"summary":"record the CLI marking door"}`)}, nil
	}
	f.sctx.Fixing = true
	f.sctx.PreviousFindings = `{"findings":[{"id":"decision-record-1","severity":"warning","file":"docs/plan.md","description":"Decision record docs/plan.md does not reflect this decision","action":"auto-fix"}],"summary":"s"}`
	outcome, err := (&IntentStep{}).Execute(f.sctx)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.FixSummary != changesAppliedSummary || f.sctx.Run.HeadSHA == before {
		t.Fatalf("outcome = %+v, head %s -> %s", outcome, before, f.sctx.Run.HeadSHA)
	}
	if got := gitStatusPorcelain(t, f.sctx.WorkDir); got != "" {
		t.Fatalf("fix left the worktree dirty: %q", got)
	}
}

func TestIntentReconcile_PRSectionShowsTheChangesWithTheirCitations(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t, reconcileGap{Record: "docs/plan.md", Decision: "marking also from the CLI", Quotes: []reconcileQuote{{Turn: 2, Text: "CLI command"}}}))
	if _, err := (&IntentStep{}).Execute(f.sctx); err != nil {
		t.Fatal(err)
	}
	f.sctx.Config = &config.Config{}
	f.sctx.UserIntent = reconcileReconciled
	got := publicPRIntent(f.sctx)
	for _, want := range []string{
		reconcileReconciled,
		"Reconciled with the captain's conversation: 2 change(s), 1 decision-record gap(s)",
		"> captain, turn 2: We still definitely need the CLI command",
		"- decision record `docs/plan.md` did not reflect: marking also from the CLI",
		"```diff\n- Mark entries from the web ELN only.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("PR intent lacks %q:\n%s", want, got)
		}
	}
	f.sctx.Run.OmitIntent = true
	if publicPRIntent(f.sctx) != "" {
		t.Fatal("the reconciliation must never publish when the intent does not")
	}
}

func TestRenderLineDiffShowsOnlyChangedSentences(t *testing.T) {
	if got := renderLineDiff("a\nb\nc", "a\nB\nc\nd"); got != "- b\n+ B\n+ d" {
		t.Fatalf("line diff = %q", got)
	}
	// A whitespace-collapsed one-line intent still diffs by sentence.
	got := renderLineDiff("# Task Build X. Mark from the web only. Ship it.", "# Task Build X. Mark from the web or the CLI. Ship it.")
	if got != "- Mark from the web only.\n+ Mark from the web or the CLI." {
		t.Fatalf("sentence diff = %q", got)
	}
}
