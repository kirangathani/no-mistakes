package steps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func writeJournal(t *testing.T, evidenceDir string, step types.StepName, lines ...string) {
	t.Helper()
	writeRepoFile(t, filepath.Dir(journalPath(evidenceDir, step)), filepath.Base(journalPath(evidenceDir, step)), strings.Join(lines, "\n")+"\n")
}

// R23 / NM-I2: a review resuming an attempt a dropped connection interrupted
// keeps the files its journal judged - findings and coverage - and asks the
// agent only for the rest. A line that is cut off or carries an invalid
// finding is ignored, so that file is reviewed again.
func TestReviewStep_ResumesAnInterruptedReviewFromItsJournal(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := filesRepo(t, "a.go", "b.go", "c.go")
	var prompt string
	ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		prompt = opts.Prompt
		return &agent.Result{Output: json.RawMessage(`{"findings":[{"severity":"warning","file":"b.go","line":1,"description":"b is wrong","action":"auto-fix"}],"reviewed_paths":["b.go","c.go"],"risk_level":"low","risk_rationale":"small","risk_scope":"source-or-external"}`)}, nil
	}}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Interruptions = 1
	writeJournal(t, sctx.EvidenceDir, types.StepReview,
		`{"path":"a.go","findings":[{"severity":"warning","file":"a.go","line":1,"description":"a is wrong","action":"auto-fix"}]}`,
		`{"path":"c.go","findings":[{"severity":"warning","description":""}]}`,
		`{"path":"b.go","findi`)
	outcome, err := (&ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"resumes an attempt a dropped connection interrupted", "- a.go\nReview only the remaining files", "- b.go\n- c.go\n"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("resumed prompt lacks %q:\n%s", want, prompt)
		}
	}
	findings, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	var descriptions []string
	for _, f := range findings.Items {
		descriptions = append(descriptions, f.Description)
	}
	if !slices.Equal(descriptions, []string{"a is wrong", "b is wrong"}) {
		t.Fatalf("findings = %v, want the journal's and the turn's", descriptions)
	}
	if !reviewedPathsCoverReviewable(findings.ReviewedPaths, []string{"a.go", "b.go", "c.go"}) {
		t.Fatalf("coverage %v does not union the journal and the turn", findings.ReviewedPaths)
	}
}

// A fresh attempt starts with an empty journal, so an earlier review's lines
// never carry into a review that was not interrupted.
func TestReviewStep_AFreshAttemptIgnoresAnOldJournal(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := filesRepo(t, "a.go")
	var prompt string
	ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		prompt = opts.Prompt
		return &agent.Result{Output: json.RawMessage(`{"findings":[],"reviewed_paths":["a.go"],"risk_level":"low","risk_rationale":"small","risk_scope":"source-or-external"}`)}, nil
	}}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	writeJournal(t, sctx.EvidenceDir, types.StepReview, `{"path":"a.go","findings":[]}`)
	if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "resumes an attempt") || !strings.Contains(prompt, "Progress journal") {
		t.Fatalf("a fresh attempt resumed, or lost the journal protocol:\n%s", prompt)
	}
	if lines := readJournal(journalPath(sctx.EvidenceDir, types.StepReview)); len(lines) != 0 {
		t.Fatalf("a fresh attempt kept the old journal: %s", lines)
	}
	// A finished review needs no journal, and leaves no directory behind
	// for run cleanup to trip over.
	if _, err := os.Stat(filepath.Dir(journalPath(sctx.EvidenceDir, types.StepReview))); !os.IsNotExist(err) {
		t.Fatalf("a finished review left its progress directory: %v", err)
	}
}

// A run resuming an interrupted run at Review reviews the whole change (no
// fix-commit scope on the same head) and keeps that run's journal.
func TestReviewStep_SameHeadResumeReviewsTheWholeChangeFromThePreviousJournal(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := filesRepo(t, "a.go", "b.go")
	var prompt string
	ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		prompt = opts.Prompt
		return &agent.Result{Output: json.RawMessage(`{"findings":[],"reviewed_paths":["b.go"],"risk_level":"low","risk_rationale":"small","risk_scope":"source-or-external"}`)}, nil
	}}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	prevEvidence := t.TempDir()
	writeJournal(t, prevEvidence, types.StepReview, `{"path":"a.go","findings":[]}`)
	resume := resumeFrom(headSHA, map[types.StepName]types.StepStatus{types.StepReview: types.StepStatusFailed})
	resume.InterruptedStep, resume.PrevEvidenceDir = types.StepReview, prevEvidence
	sctx.Resume = resume
	outcome, err := (&ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "Fix-commit review:") || !strings.Contains(prompt, "- a.go\nReview only the remaining files") {
		t.Fatalf("same-head resume prompt:\n%s", prompt)
	}
	if outcome.NeedsApproval || outcome.ReviewApprovedHeadSHA != headSHA {
		t.Fatalf("a full review from the journal should certify the head: %+v", outcome)
	}
}

// NM-I2: a screenshot check resuming an interrupted one keeps the journal's
// verdicts and asks the agent only about the other images.
func TestScreenshotsStep_ResumesAnInterruptedCheckFromItsJournal(t *testing.T) {
	t.Parallel()
	var prompt string
	ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		prompt = opts.Prompt
		return &agent.Result{Output: json.RawMessage(`{"screenshots":[{"file":"two.png","pass":true,"reason":"shows two"}]}`)}, nil
	}}
	sctx := screenshotContext(t, ag, map[string]string{"one.png": "shows one", "two.png": "shows two"})
	sctx.Interruptions = 1
	writeJournal(t, sctx.EvidenceDir, types.StepScreenshots, `{"file":"one.png","pass":false,"reason":"one is blank"}`)
	outcome, err := (&ScreenshotsStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "one.png") || !strings.Contains(prompt, "two.png") {
		t.Fatalf("resumed check re-asked about a judged image:\n%s", prompt)
	}
	if !outcome.NeedsApproval || !strings.Contains(outcome.Findings, "one is blank") {
		t.Fatalf("the journal's failing verdict was lost: %+v", outcome)
	}
}

// NM-I2: the Document agent's edits from an interrupted attempt are its own:
// the resumed attempt checks and commits them with its own.
func TestDocumentStep_ResumedAttemptKeepsTheInterruptedAttemptsEdits(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	sctx := newTestContextWithDBRecords(t, documentAgent(dir, func() {}), dir, baseSHA, headSHA, config.Commands{})
	tree, err := pipeline.WorktreeTree(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	sctx.Memo = map[string]string{documentStartHeadMemo: headSHA, documentStartTreeMemo: tree}
	sctx.Interruptions = 1
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# x\n\nedited before the drop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (&DocumentStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if files := gitCmd(t, dir, "show", "--name-only", "--format=", "HEAD"); files != "README.md" {
		t.Fatalf("Docs committed %q, want the interrupted attempt's README.md edit", files)
	}
}
