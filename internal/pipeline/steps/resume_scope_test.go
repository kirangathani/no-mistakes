package steps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// resumeScopeRepo builds base -> feature commit (a.go, the previously
// validated head) -> the coding agent's fix commit (b.go).
func resumeScopeRepo(t *testing.T) (dir, baseSHA, prevHead, headSHA string) {
	t.Helper()
	dir = t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("base.go")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base")
	baseSHA = gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "checkout", "-b", "feature")
	write("a.go")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature")
	prevHead = gitCmd(t, dir, "rev-parse", "HEAD")
	write("b.go")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "fix")
	headSHA = gitCmd(t, dir, "rev-parse", "HEAD")
	return dir, baseSHA, prevHead, headSHA
}

func resumeFrom(prevHead string, steps map[types.StepName]types.StepStatus) *pipeline.ResumeContext {
	byName := map[types.StepName]*db.StepResult{}
	for name, status := range steps {
		byName[name] = &db.StepResult{StepName: name, Status: status}
	}
	return &pipeline.ResumeContext{FromRunID: "prev-run", PrevHead: prevHead, BaseTip: "tip", Steps: byName}
}

// scoped sets the fix scope the executor computes when it confirms a resume
// (pipeline.confirmResumeScope): here, the net diff of a fix without merges.
func scoped(t *testing.T, dir, head string, r *pipeline.ResumeContext) *pipeline.ResumeContext {
	t.Helper()
	r.ScopeFiles = strings.Fields(gitCmd(t, dir, "diff", "--name-only", "--no-renames", r.PrevHead+".."+head))
	return r
}

func reviewPrompt(t *testing.T, resume *pipeline.ResumeContext) (string, *pipeline.StepOutcome) {
	t.Helper()
	dir, baseSHA, prevHead, headSHA := resumeScopeRepo(t)
	if resume != nil {
		resume.PrevHead = prevHead
	}
	var prompt string
	ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		prompt = opts.Prompt
		paths := []string{"a.go", "b.go"}
		if resume != nil {
			paths = []string{"b.go"}
		}
		out, _ := json.Marshal(map[string]any{"findings": []any{}, "reviewed_paths": paths, "risk_level": "low", "risk_rationale": "clean", "risk_scope": "source-or-external"})
		return &agent.Result{Output: out}, nil
	}}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Resume = resume
	outcome, err := (&ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	return prompt, outcome
}

// NM-C3: a resumed run whose previous review ran reviews only the fix commit
// under the fix-commit rule, and the rule appears on no other review.
func TestReviewStep_FixCommitReviewCoversOnlyTheFixCommit(t *testing.T) {
	t.Parallel()
	prompt, outcome := reviewPrompt(t, resumeFrom("", map[types.StepName]types.StepStatus{types.StepReview: types.StepStatusAwaitingApproval}))
	for _, want := range []string{"Fix-commit review:", "Report only problems these commits introduce or cause", "Never report pre-existing issues", "re-raise one only if these commits fail to fix it or reintroduce it", "fix commit(s) between"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("fix-commit review prompt lacks %q", want)
		}
	}
	if !slices.Equal(outcome.ReviewablePaths, []string{"b.go"}) {
		t.Fatalf("reviewable paths = %v, want only the fix commit's b.go", outcome.ReviewablePaths)
	}

	ordinary, outcome := reviewPrompt(t, nil)
	if strings.Contains(ordinary, "Fix-commit review:") {
		t.Fatal("the fix-commit rule appeared on an ordinary review")
	}
	if !slices.Equal(outcome.ReviewablePaths, []string{"a.go", "b.go"}) {
		t.Fatalf("ordinary review paths = %v", outcome.ReviewablePaths)
	}
}

// A resumed run whose previous run never reached review reviews everything.
func TestReviewStep_ResumeBeforeReviewRanReviewsTheWholeChange(t *testing.T) {
	t.Parallel()
	dir, baseSHA, prevHead, headSHA := resumeScopeRepo(t)
	var prompt string
	ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		prompt = opts.Prompt
		return &agent.Result{Output: json.RawMessage(`{"findings":[],"reviewed_paths":["a.go","b.go"],"risk_level":"low","risk_rationale":"clean","risk_scope":"source-or-external"}`)}, nil
	}}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Resume = resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepLint: types.StepStatusAwaitingApproval})
	if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "Fix-commit review:") {
		t.Fatal("a run whose previous review never ran got a fix-commit review")
	}
}

// Section 3: after a lint pass in the previous run, the per-file prong checks
// only the fix commit's files; after a lint failure it checks every file.
func TestLintStep_ResumeScopesThePerFileProngToTheFixCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	for _, tc := range []struct {
		prevLint types.StepStatus
		want     string
	}{
		{types.StepStatusCompleted, "b.go\n"},
		{types.StepStatusAwaitingApproval, "a.go\nb.go\n"},
	} {
		dir, baseSHA, prevHead, headSHA := resumeScopeRepo(t)
		got := filepath.Join(t.TempDir(), "files")
		sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
			Lint: `for f in {files}; do echo "$f" >> ` + got + `; done`,
		})
		sctx.Resume = scoped(t, dir, headSHA, resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepLint: tc.prevLint}))
		if _, err := (&LintStep{}).Execute(sctx); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(got)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != tc.want {
			t.Fatalf("previous lint %s: per-file prong saw %q, want %q", tc.prevLint, data, tc.want)
		}
	}
}

// fixRepo builds base -> feature (a.go, the validated head) -> a fix commit
// that writes the given files.
func fixRepo(t *testing.T, fix map[string]string) (dir, baseSHA, prevHead, headSHA string) {
	t.Helper()
	dir, baseSHA, prevHead, _ = resumeScopeRepo(t)
	gitCmd(t, dir, "reset", "--hard", prevHead)
	for name, content := range fix {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "fix")
	return dir, baseSHA, prevHead, gitCmd(t, dir, "rev-parse", "HEAD")
}

// Section 3 / NM-C4: after a Test pass in the previous run, a fix that
// touched no product file (documentation, or whitespace outside a
// whitespace-significant file) carries the result; a product change re-runs
// only the related tests, with the fix commit's files.
func TestTestStep_ResumeCarriesOrScopesTheRerun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	for _, tc := range []struct {
		name    string
		fix     map[string]string
		carried bool
	}{
		{"documentation only", map[string]string{"README.md": "# docs\n"}, true},
		{"whitespace in Go", map[string]string{"a.go": "package   x\n"}, true},
		{"whitespace in Python", map[string]string{"s.py": "x = 1\n"}, false},
		{"product change", map[string]string{"b.go": "package x\n\nvar B = 1\n"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, baseSHA, prevHead, headSHA := fixRepo(t, tc.fix)
			if tc.name == "whitespace in Python" {
				// Seed the Python file in the validated head so the fix is a
				// whitespace-only edit to it.
				gitCmd(t, dir, "reset", "--hard", prevHead)
				_ = os.WriteFile(filepath.Join(dir, "s.py"), []byte("x  =  1\n"), 0o644)
				gitCmd(t, dir, "add", "-A")
				gitCmd(t, dir, "commit", "-m", "seed")
				prevHead = gitCmd(t, dir, "rev-parse", "HEAD")
				_ = os.WriteFile(filepath.Join(dir, "s.py"), []byte("x = 1\n"), 0o644)
				gitCmd(t, dir, "commit", "-qam", "fix")
				headSHA = gitCmd(t, dir, "rev-parse", "HEAD")
			}
			got := filepath.Join(t.TempDir(), "ran")
			sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
				Test:        "echo full >> " + got,
				TestRelated: `echo "related:$NO_MISTAKES_CHANGED_FILES" >> ` + got,
			})
			sctx.Resume = scoped(t, dir, headSHA, resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepTest: types.StepStatusCompleted}))
			outcome, err := (&TestStep{}).Execute(sctx)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(got)
			if tc.carried {
				if !outcome.Skipped || !strings.Contains(outcome.SkipReason, "carried from run prev-run") || len(data) != 0 {
					t.Fatalf("not carried: %+v, ran %q", outcome, data)
				}
				return
			}
			if outcome.Skipped || !strings.HasPrefix(string(data), "related:") || strings.Contains(string(data), "full") {
				t.Fatalf("a product change did not run only the related tests: %+v, ran %q", outcome, data)
			}
		})
	}
}

// NM-F3: a fix that merged the base is reviewed by its own commits and each
// merge's conflict resolution only; the review covers exactly ReviewFiles,
// never what the merge brought in. A fix without a merge has no such clause.
func TestReviewStep_MergeFixReviewsOnlyTheResolution(t *testing.T) {
	t.Parallel()
	dir, baseSHA, prevHead, headSHA := resumeScopeRepo(t)
	var prompt string
	ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		prompt = opts.Prompt
		return &agent.Result{Output: json.RawMessage(`{"findings":[],"reviewed_paths":["b.go"],"risk_level":"low","risk_rationale":"clean","risk_scope":"source-or-external"}`)}, nil
	}}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	resume := resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepReview: types.StepStatusAwaitingApproval})
	resume.MergeCommits = []string{"0123abcd"}
	resume.ReviewFiles = []string{"b.go"}
	resume.ScopeFiles = []string{"b.go", "both_sides.go"}
	sctx.Resume = resume
	outcome, err := (&ReviewStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"git show --remerge-diff <merge>", "merge commit(s) 0123abcd", "Never review the changes a merge brought in", "--first-parent --no-merges " + prevHead} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("merge fix review prompt lacks %q", want)
		}
	}
	if !slices.Equal(outcome.ReviewablePaths, []string{"b.go"}) {
		t.Fatalf("reviewable paths = %v, want the resolution's b.go only", outcome.ReviewablePaths)
	}

	plain, _ := reviewPrompt(t, resumeFrom("", map[types.StepName]types.StepStatus{types.StepReview: types.StepStatusAwaitingApproval}))
	if strings.Contains(plain, "remerge-diff") {
		t.Fatal("a fix without a merge got the merge clause")
	}
}

// A run continuing from a head whose review passed reviews only the commits
// after it; a changed task text adds a whole-branch check against the new
// goal instead of a full review (captain, 2026-12-28).
func TestReviewStep_ContinuedRunReviewsNewCommitsAndChecksTheNewGoal(t *testing.T) {
	t.Parallel()
	certified := func(owed bool) *pipeline.ResumeContext {
		r := resumeFrom("", map[types.StepName]types.StepStatus{types.StepReview: types.StepStatusCompleted})
		r.Certified, r.IntentOwed = true, owed
		return r
	}
	prompt, outcome := reviewPrompt(t, certified(true))
	for _, want := range []string{"This run continues from run prev-run, whose review passed at", "the code up to it already passed review", "commit(s) added since the reviewed head", "Task text check", "against the User intent above and nothing else"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("continued review prompt lacks %q", want)
		}
	}
	if strings.Contains(prompt, "after the coding agent's fix") {
		t.Fatal("a continued run's review was framed as the coding agent's fix")
	}
	if !slices.Equal(outcome.ReviewablePaths, []string{"b.go"}) || outcome.NeedsApproval {
		t.Fatalf("reviewable %v, parked %v; want only the new commit's b.go, and a pass", outcome.ReviewablePaths, outcome.NeedsApproval)
	}

	prompt, _ = reviewPrompt(t, certified(false))
	if strings.Contains(prompt, "Task text check") {
		t.Fatal("the task-text check appeared with an unchanged task text")
	}
}
