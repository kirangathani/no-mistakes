package steps

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// These prompt-contract tests pin the intended scope: pipeline agents may not
// initiate unrelated memory-file edits, but changes under review are reviewed
// normally. Document correction retains its narrower rule.
// Tests assert on rendered prompts delivered to agents, not source text.
const (
	memoryHandsOffProbe        = "Agent memory files (AGENTS.md and CLAUDE.md) - limits on your own changes"
	memoryHandsOffNoEdit       = "Do not independently create, modify, rename, or delete these files"
	memoryHandsOffNoFix        = "do not add or rewrite their content just because something seems missing, stale, or wrong"
	memoryReviewNormally       = "review their changes like any other file"
	memoryReviewNoTouchFinding = "Never flag them merely for being changed"
	memoryReviewAccuracy       = "you may report inaccurate content as you would in any other file"
	memoryDocCorrectOnly       = "Edit them only to correct or remove information that is factually wrong"
	memoryDocNoAdditions       = "never add content because something is missing"
	memoryDocNoCreate          = "never create them when absent"
	memoryDocIncidentScope     = "Do not add incident narratives or postmortems to AGENTS.md or CLAUDE.md"
)

func requirePromptContains(t *testing.T, prompt string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing memory-file rule fragment %q\nprompt:\n%s", want, prompt)
		}
	}
}

func requirePromptOmits(t *testing.T, prompt string, forbiddens ...string) {
	t.Helper()
	for _, forbidden := range forbiddens {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("prompt carries forbidden fragment %q\nprompt:\n%s", forbidden, prompt)
		}
	}
}

// The review analyzer is a read-and-report turn, but its agent holds write
// tools in the worktree, so its prompt limits independently initiated edits
// and explicitly says changes under review are not findings by themselves.
func TestReviewStep_PromptKeepsMemoryFilesHandsOff(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	findingsJSON, _ := json.Marshal(cleanReviewFindings())
	ag := &mockAgent{
		name: "test",
		runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
			return &agent.Result{Output: findingsJSON}, nil
		},
	}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})

	if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if len(ag.calls) == 0 {
		t.Fatal("expected the review analyzer to run")
	}
	requirePromptContains(t, ag.calls[0].Prompt, memoryHandsOffProbe, memoryHandsOffNoEdit, memoryHandsOffNoFix, memoryReviewNormally, memoryReviewNoTouchFinding, memoryReviewAccuracy)
}

// The test evidence turn can write to the worktree (building scratch surfaces
// to drive scenarios), so its prompt carries the rule.
func TestTestStep_PromptKeepsMemoryFilesHandsOff(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	ag := &mockAgent{
		name: "test",
		runFn: func(context.Context, agent.RunOpts) (*agent.Result, error) {
			return &agent.Result{Output: json.RawMessage(passingScenarioFindingsJSON)}, nil
		},
	}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})

	if _, err := (&TestStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if len(ag.calls) == 0 {
		t.Fatal("expected the test evidence turn to run")
	}
	requirePromptContains(t, ag.calls[0].Prompt, memoryHandsOffProbe, memoryHandsOffNoEdit, memoryHandsOffNoFix)
}

// PR drafting is output-oriented, but the same agent can still write to the
// worktree while drafting, and the push step would commit the leftovers.
func TestPRStep_DraftPromptKeepsMemoryFilesHandsOff(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	env, _ := fakeGH(t, "")

	ag := &mockAgent{
		name: "test",
		runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
			payload := json.RawMessage(`{"title":"feat: add bar","body":"## What Changed\n\n- add Bar()"}`)
			return &agent.Result{Output: payload}, nil
		},
	}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env

	if _, err := (&PRStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if len(ag.calls) == 0 {
		t.Fatal("expected the PR draft turn to run")
	}
	requirePromptContains(t, ag.calls[0].Prompt, memoryHandsOffProbe, memoryHandsOffNoEdit, memoryHandsOffNoFix)
}

// The configured-title draft on an existing PR runs its own prompt path.
func TestPRStep_ConfiguredTitlePromptKeepsMemoryFilesHandsOff(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	env, _ := fakeGH(t, "https://github.com/test/repo/pull/42")

	ag := &mockAgent{
		name: "test",
		runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
			data, _ := json.Marshal(map[string]string{"title": "add widget"})
			return &agent.Result{Output: data}, nil
		},
	}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = append(env, "FAKE_CLI_PR_BODY=existing author body", "FAKE_CLI_PR_TITLE=old title")
	sctx.Config.PR.TitleFormat = "{{.Branch}}: {{.Title}}"
	reviewStep, err := sctx.DB.InsertStepResult(sctx.Run.ID, types.StepReview)
	if err != nil {
		t.Fatal(err)
	}
	if err := sctx.DB.UpdateStepStatus(reviewStep.ID, types.StepStatusCompleted); err != nil {
		t.Fatal(err)
	}

	if _, err := (&PRStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if len(ag.calls) != 1 {
		t.Fatalf("expected one configured-title draft call, got %d", len(ag.calls))
	}
	requirePromptContains(t, ag.calls[0].Prompt, memoryHandsOffProbe, memoryHandsOffNoEdit, memoryHandsOffNoFix)
}

// The template narrative draft runs yet another prompt path.
func TestPRStep_TemplateNarrativePromptKeepsMemoryFilesHandsOff(t *testing.T) {
	t.Parallel()
	sctx, ag, _ := templateTestContext(t)
	env, _ := fakeGH(t, "")
	bodyFile := filepath.Join(t.TempDir(), "body.md")
	sctx.Env = append(env, "FAKE_CLI_PR_BODY_FILE="+bodyFile)

	if _, err := (&PRStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if len(ag.calls) != 1 {
		t.Fatalf("expected one template narrative call, got %d", len(ag.calls))
	}
	requirePromptContains(t, ag.calls[0].Prompt, memoryHandsOffProbe, memoryHandsOffNoEdit, memoryHandsOffNoFix)
}

// The document step has its own correction-only policy: it may edit memory
// files to correct factually wrong content, but never add because something is
// missing. Its prompt must not carry the generic independent-edit rule.
func TestDocumentStep_PromptScopesMemoryFilesToCorrections(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	ag := &mockAgent{
		name: "test",
		runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
			return &agent.Result{Output: json.RawMessage(`{"findings":[],"summary":"docs current"}`)}, nil
		},
	}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})

	if _, err := (&DocumentStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if len(ag.calls) == 0 {
		t.Fatal("expected the document turn to run")
	}
	prompt := ag.calls[0].Prompt
	requirePromptContains(t, prompt,
		memoryDocCorrectOnly,
		memoryDocNoAdditions,
		memoryDocNoCreate,
		memoryDocIncidentScope,
	)
	requirePromptOmits(t, prompt,
		// The generic rule is replaced by the document step's narrower policy.
		memoryHandsOffNoEdit,
		memoryHandsOffNoFix,
		// The pre-change framing invited proactive additions.
		"high-value project-intrinsic knowledge useful to almost every future session",
	)
}
