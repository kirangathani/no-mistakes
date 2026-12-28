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
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

// recordRulings stores a reconciliation for the run whose changes cite the
// given turns, turn 1 being the captain's and turn 2 the dispatcher's.
func recordRulings(t *testing.T, sctx *pipeline.StepContext, changes ...reconcileChange) {
	t.Helper()
	rec, err := json.Marshal(reconciliationRecord{Changes: changes, TurnRoles: map[int]string{1: "captain", 2: "dispatcher"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := sctx.DB.RecordIntentReconciliation(db.IntentReconciliation{
		RunID: sctx.Run.ID, RepoID: sctx.Run.RepoID, Branch: sctx.Run.Branch, DispatchDigest: "d", ConversationID: "c",
		ConversationSHA256: "s", TurnDigestsJSON: "[]", ReconciledIntent: "reconciled goal", RecordJSON: string(rec),
	}); err != nil {
		t.Fatal(err)
	}
}

// The Document prompt carries both sources of settled decisions: the
// --decisions record and the captain's conversation rulings, with the record
// winning a conflict. A ruling only the dispatcher made is not the captain's.
func TestDocumentPrompt_CarriesTheDecisionsAndTheConversationRulings(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	sctx := newTestContextWithDBRecords(t, recordingAgent(new([]string)), dir, baseSHA, headSHA, config.Commands{})
	sctx.Decisions = decisionRecord(t, decisionLine("codes", "Keep the error codes"))
	recordRulings(t, sctx,
		reconcileChange{Kind: "reverse", Summary: "marking also from the CLI", Quotes: []reconcileQuote{{Turn: 1, Text: "We still need the CLI command"}}},
		reconcileChange{Kind: "add", Summary: "dispatcher-only scope", Quotes: []reconcileQuote{{Turn: 2, Text: "Also do the sync"}}},
	)
	p := (&DocumentStep{}).buildPrompt(sctx, baseSHA, "none")
	for _, want := range []string{
		"- [codes]",
		"-----BEGIN CONVERSATION RULINGS-----\n- (reverse) marking also from the CLI. Source: captain, turn 1: \"We still need the CLI command\"",
		"4. Record settled decisions",
		"Where a Decision and a conversation ruling conflict, the Decision wins",
		"When the owner is AGENTS.md or CLAUDE.md, do not edit it: report the missing or contradicted decision as a finding instead.",
		"5. Report only what remains",
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("the document prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "dispatcher-only scope") {
		t.Fatal("a ruling no captain turn made reached the document prompt")
	}
}

// A run with no decisions and no reconciliation gets the prompt it always had.
func TestDocumentPrompt_NoDecisionsLeavesThePromptUnchanged(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	sctx := newTestContextWithDBRecords(t, recordingAgent(new([]string)), dir, baseSHA, headSHA, config.Commands{})
	p := (&DocumentStep{}).buildPrompt(sctx, baseSHA, "none")
	for _, gone := range []string{"Record settled decisions", "CONVERSATION RULINGS", "5. Report only what remains"} {
		if strings.Contains(p, gone) {
			t.Fatalf("a run with no decisions has %q in its document prompt", gone)
		}
	}
	if !strings.Contains(p, "   - Re-read what you changed to verify it now reflects the code.\n\n4. Report only what remains") {
		t.Fatalf("the document task list changed for a run with no decisions:\n%s", p)
	}
	// A supplied but empty decisions record is still no decision.
	sctx.Decisions = decisionRecord(t)
	if q := (&DocumentStep{}).buildPrompt(sctx, baseSHA, "none"); strings.Contains(q, "Record settled decisions") {
		t.Fatal("an empty decisions record asked Document to record decisions")
	}
}

// Document writes a settled decision its owning document lacks and commits it,
// without parking; one the document already states leaves nothing to commit.
func TestDocumentStep_WritesAMissingDecisionAndLeavesARecordedOneAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		recorded bool
	}{{"missing", false}, {"already recorded", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, baseSHA, headSHA := documentGuardRepo(t)
			arch := filepath.Join(dir, "ARCHITECTURE.md")
			var prompt string
			ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
				prompt = opts.Prompt
				body, _ := os.ReadFile(arch)
				if !strings.Contains(string(body), "Error codes are kept") {
					_ = os.WriteFile(arch, append(body, []byte("Error codes are kept.\n")...), 0o644)
				}
				return &agent.Result{Output: []byte(`{"findings":[],"summary":"record the error-code decision"}`)}, nil
			}}
			body := "# Architecture\n"
			if tc.recorded {
				body += "\nError codes are kept.\n"
			}
			if err := os.WriteFile(arch, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			gitCmd(t, dir, "add", "ARCHITECTURE.md")
			gitCmd(t, dir, "commit", "-m", "architecture")
			headSHA = gitCmd(t, dir, "rev-parse", "HEAD")
			sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
			sctx.Decisions = decisionRecord(t, decisionLine("codes", "Keep the error codes"))
			outcome, err := (&DocumentStep{}).Execute(sctx)
			if err != nil {
				t.Fatal(err)
			}
			if outcome.NeedsApproval {
				t.Fatal("Docs parked on a decision")
			}
			if !strings.Contains(prompt, "4. Record settled decisions") {
				t.Fatal("the document agent was not asked to record the decisions")
			}
			head := gitCmd(t, dir, "rev-parse", "HEAD")
			if tc.recorded {
				if head != headSHA {
					t.Fatal("a decision already recorded produced a documentation commit")
				}
				return
			}
			if head == headSHA {
				t.Fatal("the missing decision was not committed")
			}
			if show := gitCmd(t, dir, "show", "HEAD:ARCHITECTURE.md"); !strings.Contains(show, "Error codes are kept.") {
				t.Fatalf("committed ARCHITECTURE.md lacks the decision:\n%s", show)
			}
		})
	}
}
