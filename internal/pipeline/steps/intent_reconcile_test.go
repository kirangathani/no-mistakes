package steps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/conversation"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

// Every fixture here is synthetic. slackToken is split so no credential-shaped
// literal sits in the source tree.
var slackToken = "xoxb-" + "9876543210-zyxwvutsrqpo"

const reconcileDispatch = "# Task\nAdd a weekly email digest.\nMark entries from the web ELN only."

// reconcileConversation: turn 1 dispatcher, turn 2 captain reverses the
// marking door, turn 3 captain defers a feature, turn 4 captain pastes a token,
// turn 5 captain answers the coding agent's question, turn 6 a process
// instruction, turn 7 a reversal of the recorded digest day.
var reconcileConversation = `{"kind":"provenance","task":"synthetic-task","session":"00000000-0000-0000-0000-000000000000"}
{"kind":"turn","role":"dispatcher","text":"Implement the brief."}
{"kind":"turn","role":"captain","text":"We still definitely need the CLI command for marking.","basis":"origin=human; unverified: no send ledger"}
{"kind":"turn","role":"captain","text":"Attachments as objects is a follow-up PR, not now."}
{"kind":"turn","role":"captain","text":"here is the bot token ` + slackToken + ` use it"}
{"kind":"turn","role":"captain","text":"Planning done, marked done and signed","context":"At which moments should an experiment pin a snapshot?"}
{"kind":"turn","role":"captain","text":"Push it when the tests pass."}
{"kind":"turn","role":"captain","at":"2026-12-27T09:30:00+01:00","text":"Actually send the digest on Fridays, not Mondays."}
`

func addition(text string, turn int, quote string) reconcileAddition {
	return reconcileAddition{Text: text, Outcome: "change", About: "this-change", Kind: "captain", Quote: reconcileQuote{Turn: turn, Text: quote}}
}

func reconcileAnswer(t *testing.T, adds ...reconcileAddition) json.RawMessage {
	if adds == nil {
		adds = []reconcileAddition{}
	}
	b, err := json.Marshal(reconcileOutput{Additions: adds, Ambiguities: []string{"whether the CLI marks drafts"}})
	if err != nil && t != nil {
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
// conversation captured for its exact submission, in a real git worktree.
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

// record stores the run's --decisions record and loads the list the executor
// would hand the step.
func (f *reconcileFixture) record(t *testing.T, lines ...string) string {
	t.Helper()
	body := string(decisionRecord(t, lines...).Encode())
	if err := f.sctx.DB.RecordRunDecisions(f.sctx.Run.ID, body); err != nil {
		t.Fatal(err)
	}
	f.load(t)
	return body
}

func (f *reconcileFixture) load(t *testing.T) {
	t.Helper()
	list, err := pipeline.LoadRunDecisions(f.sctx.DB, f.sctx.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.sctx.Decisions = list
}

// nextRun starts another run on the branch, carrying the branch's additions as
// the executor does.
func (f *reconcileFixture) nextRun(t *testing.T) {
	t.Helper()
	next, err := f.sctx.DB.InsertRun(f.sctx.Run.RepoID, f.sctx.Run.Branch, f.sctx.Run.HeadSHA, f.sctx.Run.BaseSHA)
	if err != nil {
		t.Fatal(err)
	}
	next.Intent = f.sctx.Run.Intent
	f.sctx.Run = next
	if err := pipeline.CarryDecisionAdditions(f.sctx.DB, next); err != nil {
		t.Fatal(err)
	}
	f.load(t)
}

func (f *reconcileFixture) execute(t *testing.T) {
	t.Helper()
	outcome, err := (&IntentStep{}).Execute(f.sctx)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.NeedsApproval || outcome.Findings != "" || outcome.Skipped {
		t.Fatalf("the intent step must never park or report work: %+v", outcome)
	}
}

func listKeys(r *decisions.Record) []string {
	if r == nil {
		return nil
	}
	keys := make([]string, len(r.Items))
	for i, d := range r.Items {
		keys[i] = d.Key
	}
	return keys
}

// An unrecorded captain decision is appended to the list, quoted and marked as
// the captain's; the task text and every existing entry are untouched; the
// intent step does not park, and it reads no repository document.
func TestIntentReconcile_AddsAnUnrecordedCaptainDecisionAndChangesNothingElse(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t,
		addition("Entries can also be marked from the CLI.", 2, "need the CLI command for marking"),
	))
	before := f.record(t, decisionLine("digest", "Send the digest on Mondays"))
	f.execute(t)

	prompt := f.agent.calls[0].Prompt
	if strings.Contains(prompt, "xoxb-") || !strings.Contains(prompt, "[REDACTED]") {
		t.Fatal("the reconcile agent saw an unredacted credential")
	}
	if !strings.Contains(prompt, "[turn 2] captain (attribution unverified):") || !strings.Contains(prompt, "-----BEGIN DECISIONS LIST-----\n- [digest]") {
		t.Fatal("the reconcile prompt lacks the conversation or the decisions list")
	}
	if strings.Contains(prompt, "reconciled_intent") || strings.Contains(prompt, "decision_record_gaps") {
		t.Fatal("the reconcile prompt still asks for a rewritten intent or a document check")
	}
	if f.agent.calls[0].Session != nil {
		t.Fatal("reconciliation must run session-free, never in the coding agent's session")
	}
	if *f.sctx.Run.Intent != reconcileDispatch {
		t.Fatal("the task text changed")
	}
	if stored, _, _ := f.sctx.DB.GetRunDecisions(f.sctx.Run.ID); stored != before {
		t.Fatal("the run's decisions record changed")
	}
	f.load(t)
	list := f.sctx.Decisions
	if len(list.Items) != 2 || list.Items[0].Key != "digest" {
		t.Fatalf("list = %+v", list.Items)
	}
	if !strings.HasPrefix(string(list.Encode()), before) {
		t.Fatal("an existing entry is not byte-identical after the addition")
	}
	added := list.Items[1]
	if added.Source != decisions.SourceIntentConversation || added.Role != "captain" || added.Quote != "need the CLI command for marking" || !strings.HasPrefix(added.Key, additionKeyPrefix) {
		t.Fatalf("added = %+v", added)
	}
	if !strings.Contains(f.log(), "ambiguous, not added: whether the CLI marks drafts") {
		t.Fatalf("an ambiguity was not logged:\n%s", f.log())
	}
}

// Every proposal that fails a check is dropped and logged, and only the one
// that passes is added.
func TestIntentReconcile_DropsWhatFailsACheck(t *testing.T) {
	process := addition("Push when the tests pass.", 6, "Push it when the tests pass.")
	process.About = "process"
	badSupersede := addition("Marking from the CLI only.", 2, "need the CLI command")
	badSupersede.Supersedes = "no-such-key"
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t,
		addition("Attachments as objects are out of scope.", 3, ""),
		addition("Attachments as objects are out of scope.", 3, "the captain never said this"),
		addition("Snapshots are pinned at planning done.", 5, "At which moments should an experiment pin a snapshot?"),
		process,
		addition("send the digest on   MONDAYS", 7, "send the digest on Fridays"),
		badSupersede,
		addition("Attachments as objects are a follow-up PR.", 3, "a follow-up PR, not now"),
		addition("Attachments as objects are deferred.", 3, "a follow-up PR, not now"),
	))
	f.record(t, decisionLine("digest", "Send the digest on Mondays"))
	f.execute(t)
	f.load(t)
	if len(f.sctx.Decisions.Items) != 2 || f.sctx.Decisions.Items[1].Quote != "a follow-up PR, not now" {
		t.Fatalf("list = %+v", f.sctx.Decisions.Items)
	}
	log := f.log()
	for _, want := range []string{
		`addition 1 ("Attachments as objects are out of scope.") quotes 0 characters`,
		`addition 2 ("Attachments as objects are out of scope.") quote "the captain never said this" is not verbatim text of turn 3`,
		`addition 3 ("Snapshots are pinned at planning done.") quote "At which moments should an experiment pin a snapshot?" is not verbatim text of turn 5`,
		`addition 4 ("Push when the tests pass.") is about the process, not this change`,
		`addition 5 ("send the digest on MONDAYS") is already in the decisions list`,
		`addition 6 ("Marking from the CLI only.") supersedes "no-such-key", which is not in the decisions list`,
		`addition 8 ("Attachments as objects are deferred.") quotes the same words as a decision already in the list`,
	} {
		if !strings.Contains(log, "dropped: "+want) {
			t.Fatalf("log lacks the drop %q:\n%s", want, log)
		}
	}
}

// A reversal is a new decision naming the key it supersedes; both stay, and
// every reader is told which one stands.
func TestIntentReconcile_AReversalKeepsBothAndMarksWhichStands(t *testing.T) {
	reverse := addition("Send the digest on Fridays.", 7, "send the digest on Fridays, not Mondays")
	reverse.Supersedes = "digest"
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t, reverse))
	f.record(t, decisionLine("digest", "Send the digest on Mondays"))
	f.execute(t)
	f.load(t)
	items := f.sctx.Decisions.Items
	if len(items) != 2 || items[0].Text != "Send the digest on Mondays" || items[1].Supersedes != "digest" {
		t.Fatalf("list = %+v", items)
	}
	section := decisionsPromptSection(f.sctx)
	for _, want := range []string{
		supersededRule,
		"- [digest] (outcome: change, from gate, recorded 2026-12-26T10:00:00Z, finding F1, superseded by [" + items[1].Key + "]: does not stand) Send the digest on Mondays",
		"supersedes [digest]) Send the digest on Fridays.",
	} {
		if !strings.Contains(section, want) {
			t.Fatalf("decisions section lacks %q:\n%s", want, section)
		}
	}
}

// A skipped pass adds nothing and spends no agent call, and the additions
// earlier runs of the branch found still apply. A new captain turn reads again.
func TestIntentReconcile_AdditionsSurviveASkippedPass(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t,
		addition("Entries can also be marked from the CLI.", 2, "need the CLI command for marking"),
	))
	f.record(t)
	f.execute(t)
	f.load(t)
	first := listKeys(f.sctx.Decisions)

	f.nextRun(t)
	if err := f.sctx.DB.RecordRunDecisions(f.sctx.Run.ID, ""); err != nil {
		t.Fatal(err)
	}
	f.load(t)
	f.execute(t)
	if len(f.agent.calls) != 1 {
		t.Fatalf("the skip rule spent an agent call: %d", len(f.agent.calls))
	}
	f.load(t)
	if got := listKeys(f.sctx.Decisions); strings.Join(got, ",") != strings.Join(first, ",") {
		t.Fatalf("after a skipped pass the list is %v, want %v", got, first)
	}

	// A new captain turn reads again, with the earlier addition in the list.
	f.nextRun(t)
	f.convIn += `{"kind":"turn","role":"captain","text":"Also the daily sync."}` + "\n"
	f.capture(t, f.sctx.Run.HeadSHA)
	var prompt string
	f.agent.runFn = func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		prompt = opts.Prompt
		return &agent.Result{Output: reconcileAnswer(t)}, nil
	}
	f.execute(t)
	if !strings.Contains(prompt, "- ["+first[0]+"]") {
		t.Fatal("a newer captain turn must read again, with the earlier addition in the list")
	}
}

// A change to the recorded decisions is a change to what was read, so the next
// run reads again.
func TestIntentReconcile_AChangedRecordReadsAgain(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t), reconcileAnswer(t))
	f.record(t, decisionLine("digest", "Send the digest on Mondays"))
	f.execute(t)
	f.nextRun(t)
	f.record(t, decisionLine("digest", "Send the digest on Fridays"))
	f.execute(t)
	if len(f.agent.calls) != 2 {
		t.Fatalf("a changed record reused the last pass: %d agent calls", len(f.agent.calls))
	}
}

// No decision outcome parks the intent step: a failed agent, an unreadable
// answer, and an answer whose every addition is dropped all go on.
func TestIntentReconcile_NoOutcomeParks(t *testing.T) {
	for name, answer := range map[string]func(context.Context, agent.RunOpts) (*agent.Result, error){
		"agent fails": func(context.Context, agent.RunOpts) (*agent.Result, error) { return nil, os.ErrDeadlineExceeded },
		"unreadable answer": func(context.Context, agent.RunOpts) (*agent.Result, error) {
			return &agent.Result{Output: []byte("nope")}, nil
		},
		"all dropped": func(context.Context, agent.RunOpts) (*agent.Result, error) {
			return &agent.Result{Output: reconcileAnswer(nil, addition("x", 9, "anything"))}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReconcileFixture(t, reconcileConversation)
			f.agent.runFn = answer
			f.execute(t)
			if list, _ := pipeline.LoadRunDecisions(f.sctx.DB, f.sctx.Run.ID); list != nil {
				t.Fatalf("a run without --decisions gained a list: %+v", list)
			}
		})
	}
}

// No --decisions and no conversation: no agent call and no list, as before.
func TestIntentReconcile_NoConversationForThisSubmissionChangesNothing(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation)
	f.sctx.Run.HeadSHA = "0000000000000000000000000000000000000001"
	f.execute(t)
	if len(f.agent.calls) != 0 {
		t.Fatalf("agent calls = %d", len(f.agent.calls))
	}
	if list, _ := pipeline.LoadRunDecisions(f.sctx.DB, f.sctx.Run.ID); list != nil || decisionsPromptSection(f.sctx) != "" {
		t.Fatal("a run with neither decisions nor a conversation has a decisions list")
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

// The added decision reaches Review, Document and the PR body through the one
// list, and the task text reaches them as given.
func TestIntentReconcile_AnAddedDecisionReachesReviewDocumentAndThePR(t *testing.T) {
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t,
		addition("Entries can also be marked from the CLI.", 2, "need the CLI command for marking"),
	))
	f.record(t, decisionLine("digest", "Send the digest on Mondays"))
	f.execute(t)
	f.load(t)
	f.sctx.UserIntent = reconcileDispatch
	line := `found in the conversation: captain said "need the CLI command for marking") Entries can also be marked from the CLI.`

	prompts := []string{}
	f.sctx.Agent = recordingAgent(&prompts, "docs/plan.md")
	if _, err := (&ReviewStep{}).Execute(f.sctx); err != nil {
		t.Fatal(err)
	}
	if len(prompts) == 0 || !strings.Contains(prompts[0], line) || !strings.Contains(prompts[0], "Add a weekly email digest.\nMark entries from the web ELN only.") {
		t.Fatal("the review prompt lacks the added decision or the task text as given")
	}
	if doc := (&DocumentStep{}).buildPrompt(f.sctx, "base", "none"); !strings.Contains(doc, line) || !strings.Contains(doc, "4. Record settled decisions") {
		t.Fatal("the document prompt lacks the added decision")
	}
	f.sctx.Config = &config.Config{}
	pr := publicPRIntent(f.sctx)
	for _, want := range []string{reconcileDispatch, "### Decisions", "- `digest` (outcome: change, from gate, recorded 2026-12-26T10:00:00Z, finding F1) Send the digest on Mondays", line} {
		if !strings.Contains(pr, want) {
			t.Fatalf("PR intent lacks %q:\n%s", want, pr)
		}
	}
	f.sctx.Run.OmitIntent = true
	if publicPRIntent(f.sctx) != "" {
		t.Fatal("the decisions must never publish when the intent does not")
	}
}

// An addition is dated by the turn it quotes when that turn has a time, in UTC,
// and otherwise by the pass. Every rendered decision shows its time, and every
// reader is told the later of two conflicting standing decisions stands.
func TestIntentReconcile_AnAdditionTakesItsTurnsTime(t *testing.T) {
	reverse := addition("Send the digest on Fridays.", 7, "send the digest on Fridays, not Mondays")
	reverse.Supersedes = "digest"
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t,
		reverse,
		addition("Entries can also be marked from the CLI.", 2, "need the CLI command for marking"),
	))
	f.record(t, decisionLine("digest", "Send the digest on Mondays"))
	start := time.Now().UTC().Add(-time.Second)
	f.execute(t)
	f.load(t)
	items := f.sctx.Decisions.Items
	if len(items) != 3 || items[1].RecordedAt != "2026-12-27T08:30:00Z" {
		t.Fatalf("list = %+v; the reversal must carry its turn's time in UTC", items)
	}
	if at, err := time.Parse(time.RFC3339, items[2].RecordedAt); err != nil || at.Before(start.Truncate(time.Second)) {
		t.Fatalf("an undated turn's addition has recorded_at %q, want the pass's time", items[2].RecordedAt)
	}
	section := decisionsPromptSection(f.sctx)
	for _, want := range []string{
		"Where two standing decisions conflict and neither supersedes the other, the one recorded later stands.",
		"- [digest] (outcome: change, from gate, recorded 2026-12-26T10:00:00Z, finding F1,",
		"from intent-conversation, recorded 2026-12-27T08:30:00Z,",
	} {
		if !strings.Contains(section, want) {
			t.Fatalf("decisions section lacks %q:\n%s", want, section)
		}
	}
	f.sctx.Config, f.sctx.UserIntent = &config.Config{}, reconcileDispatch
	if pr := publicPRIntent(f.sctx); !strings.Contains(pr, "recorded 2026-12-27T08:30:00Z") || !strings.Contains(pr, "the one recorded later stands") {
		t.Fatalf("the PR decisions list lacks the times or the rule:\n%s", pr)
	}
}

// A decision the caller withdrew from its record is not added again, whether
// the agent proposes it with the same quote or the same words.
func TestIntentReconcile_AWithdrawnDecisionIsNotAddedAgain(t *testing.T) {
	cli := addition("Entries can also be marked from the CLI.", 2, "need the CLI command for marking")
	f := newReconcileFixture(t, reconcileConversation, reconcileAnswer(t, cli))
	f.record(t)
	f.execute(t)
	f.load(t)
	handedBack := string(f.sctx.Decisions.Encode())

	f.nextRun(t)
	f.record(t, strings.Split(strings.TrimSpace(handedBack), "\n")...) // the caller takes it
	f.nextRun(t)
	f.record(t) // and withdraws it
	f.convIn += `{"kind":"turn","role":"captain","text":"Also the daily sync."}` + "\n"
	f.capture(t, f.sctx.Run.HeadSHA)
	reworded := addition("Marking also works from the CLI.", 2, "the CLI command for marking")
	reworded.Text = "Entries can also be marked from the CLI."
	f.agent.runFn = func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		if !strings.Contains(opts.Prompt, "-----BEGIN WITHDRAWN DECISIONS-----") {
			t.Error("the reconciler was not told what the caller withdrew")
		}
		return &agent.Result{Output: reconcileAnswer(t, cli, reworded)}, nil
	}
	f.execute(t)
	f.load(t)
	if len(f.sctx.Decisions.Items) != 0 {
		t.Fatalf("a withdrawn decision came back: %+v", f.sctx.Decisions.Items)
	}
	for _, want := range []string{`addition 1 ("Entries can also be marked from the CLI.") was withdrawn from the decisions record`, `addition 2 ("Entries can also be marked from the CLI.") was withdrawn from the decisions record`} {
		if !strings.Contains(f.log(), "dropped: "+want) {
			t.Fatalf("log lacks %q:\n%s", want, f.log())
		}
	}
}

// dispatcherConversation is a dispatcher-heavy window in the shape of a real
// one: turn 1 relays a captain's answer and then gives instructions, turn 2
// tells the agent to fix a reported finding, turn 3 says where to write a rule
// and to re-run a flaky test, turn 4 repeats a recorded ruling, turn 5 says a
// ruling is recorded elsewhere when the list lacks it, turn 6 is the captain.
var dispatcherConversation = `{"kind":"turn","role":"dispatcher","text":"Captain's answer on export-format: (b), exports are written as CSV with a header row. Record it, commit, then start a fresh run."}
{"kind":"turn","role":"dispatcher","text":"Your run came back with one finding, stale-cache-key, yours to fix: the cache key must include the locale. Fix it with a test, then start one new run."}
{"kind":"turn","role":"dispatcher","text":"Write the export rule into NOTES.md in the same commit. If EXP-004 passes when re-run, treat its timeout as load and change nothing for it."}
{"kind":"turn","role":"dispatcher","text":"digest-day is Mondays, as the captain ruled; it is in the list already."}
{"kind":"turn","role":"dispatcher","text":"Captain's answer on retry-limit: keep three retries. Already recorded in decisions.md; do not record it again."}
{"kind":"turn","role":"captain","text":"Put the export button in the toolbar."}
`

// A dispatcher quote is added only when the agent classes it as a ruling, and
// a repeat is dropped only when the list holds the key it names; captain
// quotes are not classed at all.
func TestIntentReconcile_DispatcherWorkingInstructionsAreNotDecisions(t *testing.T) {
	kinded := func(text string, turn int, quote, kind, repeats string) reconcileAddition {
		a := addition(text, turn, quote)
		a.Kind, a.Repeats = kind, repeats
		return a
	}
	f := newReconcileFixture(t, dispatcherConversation, reconcileAnswer(t,
		kinded("Exports are CSV with a header row.", 1, "exports are written as CSV with a header row", "ruling", ""),
		kinded("The cache key includes the locale.", 2, "the cache key must include the locale", "finding", ""),
		kinded("The export rule is written into NOTES.md in the same commit.", 3, "Write the export rule into NOTES.md in the same commit", "work", ""),
		kinded("EXP-004's timeout is load and nothing changes for it.", 3, "treat its timeout as load and change nothing for it", "ruling-ish", ""),
		kinded("The digest goes out on Mondays.", 4, "digest-day is Mondays", "recorded", "digest-day"),
		kinded("Three retries are kept.", 5, "keep three retries", "recorded", "retry-limit"),
		kinded("The export button sits in the toolbar.", 6, "Put the export button in the toolbar", "work", ""),
	))
	f.record(t, decisionLine("digest-day", "Send the digest on Mondays"))
	f.execute(t)
	f.load(t)
	var got []string
	for _, d := range f.sctx.Decisions.Items[1:] {
		got = append(got, d.Role+": "+d.Text)
	}
	want := []string{
		"dispatcher: Exports are CSV with a header row.",
		"dispatcher: Three retries are kept.",
		"captain: The export button sits in the toolbar.",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("added:\n%s\nwant:\n%s\nlog:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"), f.log())
	}
	for _, drop := range []string{
		`addition 2 ("The cache key includes the locale.") quotes a dispatcher telling the agent to fix a reported finding, not a ruling`,
		`addition 3 ("The export rule is written into NOTES.md in the same commit.") quotes a dispatcher instruction on how to do the work, not a ruling`,
		`addition 4 ("EXP-004's timeout is load and nothing changes for it.") quotes a dispatcher turn with kind "ruling-ish"; only a ruling is added from one`,
		`addition 5 ("The digest goes out on Mondays.") quotes a dispatcher repeating [digest-day], which the list holds`,
	} {
		if !strings.Contains(f.log(), "dropped: "+drop) {
			t.Fatalf("log lacks the drop %q:\n%s", drop, f.log())
		}
	}
}

// The prompt tells the agent what a dispatcher turn may contribute and asks
// for the class and the repeated key the code checks.
func TestReconcilePrompt_ClassesDispatcherQuotes(t *testing.T) {
	conv, err := conversation.Parse([]byte(dispatcherConversation))
	if err != nil {
		t.Fatal(err)
	}
	p := reconcilePrompt("Ship the export.", nil, nil, conv)
	for _, want := range []string{
		"A DISPATCHER turn is mostly instructions to the coding agent about how to do the work.",
		`telling the agent to fix a finding the pipeline already reported`,
		`"in the same commit"`,
		"which tests to add, run or re-run",
		"Judge this against the list only",
		`- kind: "captain" when the quote is from a captain turn.`,
		`- repeats: for kind "recorded"`,
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt lacks %q", want)
		}
	}
	var schema struct {
		Properties struct {
			Additions struct {
				Items struct {
					Required []string `json:"required"`
				} `json:"items"`
			} `json:"additions"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(reconcileSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if req := strings.Join(schema.Properties.Additions.Items.Required, ","); !strings.Contains(req, "kind") || !strings.Contains(req, "repeats") {
		t.Fatalf("schema requires %s", req)
	}
}
