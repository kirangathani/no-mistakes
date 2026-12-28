package steps

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
)

// The Document prompt carries the run's one decisions list: the record and the
// decisions the intent step found in the conversation, which say so, with a
// superseded decision marked as not standing.
func TestDocumentPrompt_CarriesTheOneDecisionsList(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	sctx := newTestContextWithDBRecords(t, recordingAgent(new([]string)), dir, baseSHA, headSHA, config.Commands{})
	recorded := decisionRecord(t, decisionLine("codes", "Keep the error codes"))
	sctx.Decisions = decisions.Merge(recorded, []decisions.Decision{{
		Key: "conv-1", Text: "Error codes become strings", Source: decisions.SourceIntentConversation, Outcome: "change",
		RecordedAt: "2026-12-28T10:00:00Z", Supersedes: "codes", Quote: "make the codes strings", Role: "captain",
	}})
	p := (&DocumentStep{}).buildPrompt(sctx, baseSHA, "none")
	for _, want := range []string{
		"- [codes] (outcome: change, from gate, recorded 2026-12-26T10:00:00Z, finding F1, superseded by [conv-1]: does not stand) Keep the error codes",
		`- [conv-1] (outcome: change, from intent-conversation, recorded 2026-12-28T10:00:00Z, found in the conversation: captain said "make the codes strings", supersedes [codes]) Error codes become strings`,
		"4. Record settled decisions",
		"A decision marked superseded does not stand and is not recorded",
		"When the owner is AGENTS.md or CLAUDE.md, do not edit it: report the missing or contradicted decision as a finding instead.",
		"5. Report only what remains",
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("the document prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "CONVERSATION RULINGS") {
		t.Fatal("the separate conversation-rulings section is back")
	}
}

// A run with no decisions gets the prompt it always had.
func TestDocumentPrompt_NoDecisionsLeavesThePromptUnchanged(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	sctx := newTestContextWithDBRecords(t, recordingAgent(new([]string)), dir, baseSHA, headSHA, config.Commands{})
	p := (&DocumentStep{}).buildPrompt(sctx, baseSHA, "none")
	for _, gone := range []string{"Record settled decisions", "5. Report only what remains"} {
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
