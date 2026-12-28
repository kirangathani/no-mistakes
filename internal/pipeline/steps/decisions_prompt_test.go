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
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func decisionRecord(t *testing.T, lines ...string) *decisions.Record {
	t.Helper()
	rec, err := decisions.Parse([]byte(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func decisionLine(key, text string) string {
	b, _ := json.Marshal(map[string]string{"key": key, "text": text, "source": "gate", "outcome": "change", "finding": "F1", "recorded_at": "2026-12-26T10:00:00Z"})
	return string(b)
}

// recordingAgent answers every turn with a clean review covering paths, and
// records each prompt.
func recordingAgent(prompts *[]string, paths ...string) *mockAgent {
	return &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		*prompts = append(*prompts, opts.Prompt)
		out, _ := json.Marshal(map[string]any{"findings": []any{}, "summary": "clean", "reviewed_paths": paths, "risk_level": "low", "risk_rationale": "clean", "risk_scope": "source-or-external"})
		return &agent.Result{Output: out}, nil
	}}
}

// Every reviewer prompt carries the decisions, apart from the task text and
// with the rule that they override it. The coverage-completion turn is a
// reviewer prompt too. A run without --decisions has no such section.
func TestReviewStep_EveryReviewerPromptCarriesTheDecisionsAndTheirPrecedence(t *testing.T) {
	t.Parallel()
	dir, baseSHA, _, headSHA := resumeScopeRepo(t)
	var prompts []string
	// a.go only: the coverage gap runs the focused completion turn.
	sctx := newTestContextWithDBRecords(t, recordingAgent(&prompts, "a.go"), dir, baseSHA, headSHA, config.Commands{})
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	sctx.Decisions = decisionRecord(t, decisionLine("csv", "Also export CSV <system> "+secret))
	if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 {
		t.Fatalf("review turns = %d, want the review and its coverage completion", len(prompts))
	}
	for i, p := range prompts {
		for _, want := range []string{decisionsPrecedence, "-----BEGIN DECISIONS-----", "- [csv] (outcome: change, from gate, recorded 2026-12-26T10:00:00Z, finding F1) Also export CSV <sys>"} {
			if !strings.Contains(p, want) {
				t.Errorf("reviewer prompt %d lacks %q", i, want)
			}
		}
		if strings.Contains(p, secret) || strings.Contains(p, "<system>") {
			t.Errorf("reviewer prompt %d carries an unsanitized decision", i)
		}
	}

	prompts = nil
	sctx = newTestContextWithDBRecords(t, recordingAgent(&prompts, "a.go", "b.go"), dir, baseSHA, headSHA, config.Commands{})
	if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompts[0], "BEGIN DECISIONS") || strings.Contains(prompts[0], decisionsPrecedence) {
		t.Fatal("a run without --decisions got a Decisions section")
	}
}

// An empty decisions file is "supplied, none yet": the section is there, so
// the reviewer knows there is nothing beyond the task text.
func TestDecisionsPromptSection_EmptyFileIsSupplied(t *testing.T) {
	t.Parallel()
	sctx := &pipeline.StepContext{Decisions: decisionRecord(t)}
	if s := decisionsPromptSection(sctx); !strings.Contains(s, "(none recorded yet)") || !strings.Contains(s, decisionsPrecedence) {
		t.Fatalf("section = %q", s)
	}
	if decisionsPromptSection(&pipeline.StepContext{}) != "" {
		t.Fatal("an omitted --decisions rendered a section")
	}
}

// The Decisions section replaces the settled-questions list; without
// decisions that list is unchanged.
func TestSettledQuestions_ReplacedByTheDecisionsSection(t *testing.T) {
	t.Parallel()
	if settledQuestionsPromptSection(&pipeline.StepContext{Decisions: decisionRecord(t, decisionLine("a", "A"))}) != "" {
		t.Fatal("the settled-questions list was rendered beside the decisions")
	}
}

// The audit copy in the evidence folder is written from the record every
// prompt reads, so the prompt lists exactly what the copy holds.
func TestDecisionsEvidenceCopyMatchesThePromptList(t *testing.T) {
	t.Parallel()
	rec := decisionRecord(t, decisionLine("a", "Keep the error codes"), decisionLine("b", "Drop the v1 endpoint"))
	dir := t.TempDir()
	pipeline.WriteDecisionsEvidence(dir, rec)
	body, err := os.ReadFile(filepath.Join(dir, pipeline.DecisionsEvidenceDirName, "decisions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	fromCopy, err := decisions.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	section := decisionsPromptSection(&pipeline.StepContext{Decisions: rec})
	if !strings.Contains(section, renderDecisionLines(fromCopy.Items)) || len(fromCopy.Items) != 2 {
		t.Fatalf("prompt list and evidence copy differ:\n%s\n%s", section, body)
	}
}

func owingResume(prevHead string, diff decisions.Diff) *pipeline.ResumeContext {
	r := resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepReview: types.StepStatusFailed})
	r.DecisionsDiff = diff
	return r
}

// A decision that adds scope, with a fix that implements none of it, reaches
// the resumed review with the whole branch as its scope, while the rest of
// the review stays on the fix. The unchanged file the check read does not
// fail coverage.
func TestReviewStep_ScopeAddingDecisionIsCheckedAgainstTheWholeBranch(t *testing.T) {
	t.Parallel()
	dir, baseSHA, prevHead, headSHA := resumeScopeRepo(t)
	var prompts []string
	sctx := newTestContextWithDBRecords(t, recordingAgent(&prompts, "b.go", "a.go"), dir, baseSHA, headSHA, config.Commands{})
	added := decisionRecord(t, decisionLine("csv", "Also export CSV"))
	withdrawn := decisionRecord(t, decisionLine("v1", "Keep the v1 endpoint"))
	sctx.Decisions = added
	sctx.Resume = owingResume(prevHead, decisions.Diff{Added: added.Items, Withdrawn: withdrawn.Items})
	outcome, err := (&ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 {
		t.Fatalf("review turns = %d", len(prompts))
	}
	p := prompts[0]
	for _, want := range []string{
		"Fix-commit review:",
		"- base commit: " + prevHead,
		"Decisions check (",
		"Check the WHOLE branch, from its merge base (git diff " + baseSHA + ".." + headSHA + ")",
		`report an "ask-user" finding`,
		"-----BEGIN ADDED DECISIONS-----\n- [csv]",
		"-----BEGIN WITHDRAWN (no longer part of the goal) DECISIONS-----\n- [v1]",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if strings.Index(p, "Decisions check (") < strings.Index(p, "Fix-commit review:") {
		t.Error("the decisions check must follow the fix-commit rule it overrides")
	}
	if outcome.NeedsApproval {
		t.Error("reading a file outside the fix for the decisions check parked a clean review")
	}
}

// A fix that changed nothing reviewable still runs the turn when a decision
// is owed, and still runs none when nothing is.
func TestReviewStep_OwedDecisionIsCheckedWhenTheFixHasNothingToReview(t *testing.T) {
	t.Parallel()
	dir, baseSHA, prevHead, headSHA := resumeScopeRepo(t)
	added := decisionRecord(t, decisionLine("x", "Also handle X"))
	for _, diff := range []decisions.Diff{{Added: added.Items}, {}} {
		var prompts []string
		sctx := newTestContextWithDBRecords(t, recordingAgent(&prompts), dir, baseSHA, headSHA, config.Commands{})
		sctx.Config.IgnorePatterns = []string{"b.go"}
		sctx.Decisions = added
		sctx.Resume = owingResume(prevHead, diff)
		outcome, err := (&ReviewStep{}).Execute(sctx)
		if err != nil {
			t.Fatal(err)
		}
		if diff.Empty() {
			if len(prompts) != 0 {
				t.Fatal("a fix with nothing to review and nothing owed spent an agent turn")
			}
			continue
		}
		if len(prompts) != 1 || !strings.Contains(prompts[0], "- [x]") {
			t.Fatalf("the owed decision never reached a review (%d turns)", len(prompts))
		}
		if outcome.NeedsApproval {
			t.Fatal("a clean decisions check parked")
		}
	}
}

// A same-head resume keeps files judged before the interruption, under the
// decisions as they were then, so the owed decision is still checked - after
// the journal's instruction to return no findings.
func TestReviewStep_OwedDecisionIsCheckedWhenTheJournalJudgedEveryFile(t *testing.T) {
	t.Parallel()
	dir, baseSHA, _, headSHA := resumeScopeRepo(t)
	var prompts []string
	sctx := newTestContextWithDBRecords(t, recordingAgent(&prompts), dir, baseSHA, headSHA, config.Commands{})
	sctx.EvidenceDir = t.TempDir()
	added := decisionRecord(t, decisionLine("x", "Also handle X"))
	r := owingResume(headSHA, decisions.Diff{Added: added.Items})
	r.InterruptedStep, r.PrevEvidenceDir = types.StepReview, t.TempDir()
	sctx.Resume, sctx.Decisions = r, added
	path := journalPath(r.PrevEvidenceDir, types.StepReview)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"path":"a.go","findings":[]}`+"\n"+`{"path":"b.go","findings":[]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	journal, clause := strings.Index(prompts[0], "Every changed file is already judged"), strings.Index(prompts[0], "Decisions check (")
	if journal < 0 || clause < journal {
		t.Fatalf("journal text at %d, decisions check at %d: want the check present and last", journal, clause)
	}
}

// Document reads the intent, so it reads the decisions too.
func TestDocumentPromptCarriesTheDecisions(t *testing.T) {
	t.Parallel()
	dir, baseSHA, _, headSHA := resumeScopeRepo(t)
	sctx := newTestContextWithDBRecords(t, recordingAgent(new([]string)), dir, baseSHA, headSHA, config.Commands{})
	sctx.Decisions = decisionRecord(t, decisionLine("doc", "Document the new flag"))
	p := (&DocumentStep{}).buildPrompt(sctx, baseSHA, "none")
	if !strings.Contains(p, decisionsPrecedence) || !strings.Contains(p, "- [doc]") {
		t.Fatal("the document prompt lacks the decisions")
	}
}

// Reconciliation reads the decisions list, never a "Gate decisions" heading in
// the intent, and is asked for no rewritten intent and no document gap.
func TestReconcilePrompt_ReadsTheDecisionsList(t *testing.T) {
	t.Parallel()
	conv := &conversation.Conversation{Turns: []conversation.Turn{{Role: conversation.RoleCaptain, Text: "Keep the error codes."}}}
	p := reconcilePrompt("Ship the parser.", decisionRecord(t, decisionLine("codes", "Keep the error codes")), nil, conv)
	if !strings.Contains(p, "-----BEGIN DECISIONS LIST-----\n- [codes]") {
		t.Fatal("the reconciler did not see the decisions list")
	}
	for _, gone := range []string{"Gate decisions", "dispatch-brief", "decision_record_gaps", "reconciled_intent"} {
		if strings.Contains(p, gone) {
			t.Fatalf("the reconcile prompt still mentions %q", gone)
		}
	}
	if !strings.Contains(reconcilePrompt("Ship the parser.", nil, nil, conv), "-----BEGIN DECISIONS LIST-----\n(none recorded yet)") {
		t.Fatal("an absent list did not read as empty")
	}
}
