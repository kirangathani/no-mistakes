package pipeline

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

type resumeFixture struct {
	database *db.DB
	dir      string
	repo     *db.Repo
	prev     *db.Run
	run      *db.Run
	skips    string
}

// newResumeFixture builds the shape the fence accepts: a previous run that
// passed its base check and parked at review without publishing, and a new run
// whose head is the coding agent's fix commit on top of it.
func newResumeFixture(t *testing.T) *resumeFixture {
	t.Helper()
	dir := t.TempDir()
	initGitRepo(t, dir)
	prevHead := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	writeTestFile(t, dir, "fix.go", "package x\n")
	execGit(t, dir, "add", "fix.go")
	execGit(t, dir, "commit", "-m", "fix")
	head := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))

	database, err := db.Open(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	repo, err := database.InsertRepo(dir, "https://example.com/o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	prev, err := database.InsertRun(repo.ID, "feature", prevHead, "base")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []types.StepName{types.StepRebase, types.StepLint, types.StepTest} {
		sr, err := database.InsertStepResult(prev.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.CompleteStepWithStatus(sr.ID, types.StepStatusCompleted, 0, 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	review, err := database.InsertStepResult(prev.ID, types.StepReview)
	if err != nil {
		t.Fatal(err)
	}
	findings := `{"findings":[{"id":"r1","severity":"error","description":"bug"}]}`
	if err := database.ParkStepForApproval(prev.ID, review.ID, types.StepStatusAwaitingApproval, 0, 1, &findings); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateRunStatus(prev.ID, types.RunCancelled); err != nil {
		t.Fatal(err)
	}
	skips := encodeSkips(nil)
	if err := database.RecordRunResumeFacts(prev.ID, "trusted", skips); err != nil {
		t.Fatal(err)
	}
	if err := database.SetRunBaseTip(prev.ID, "tip"); err != nil {
		t.Fatal(err)
	}
	run, err := database.InsertRun(repo.ID, "feature", head, "base")
	if err != nil {
		t.Fatal(err)
	}
	return &resumeFixture{database: database, dir: dir, repo: repo, prev: prev, run: run, skips: skips}
}

func (f *resumeFixture) evaluate(t *testing.T) (*ResumeContext, string) {
	t.Helper()
	run, err := f.database.GetRun(f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return evaluateResume(context.Background(), f.database, true, "trusted", f.skips, run, f.dir)
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

// NM-C1: the fence accepts exactly the coding agent's fix on top of an
// unpublished previous run with unchanged inputs.
func TestEvaluateResume_AcceptsTheCodingAgentsFixOnAnUnpublishedRun(t *testing.T) {
	f := newResumeFixture(t)
	resume, reason := f.evaluate(t)
	if resume == nil {
		t.Fatalf("fence refused: %s", reason)
	}
	if resume.FromRunID != f.prev.ID || resume.PrevHead != f.prev.HeadSHA || resume.BaseTip != "tip" {
		t.Fatalf("resume = %+v", resume)
	}
	if !resume.StepPassed(types.StepLint) || resume.StepPassed(types.StepReview) || !resume.StepRan(types.StepReview) {
		t.Fatalf("previous step states misread: %+v", resume.Steps)
	}
}

// NM-C1: any mismatch runs everything.
func TestEvaluateResume_AnyMismatchRunsEverything(t *testing.T) {
	cases := map[string]func(t *testing.T, f *resumeFixture) (string, bool){
		"config off": func(t *testing.T, f *resumeFixture) (string, bool) {
			run, _ := f.database.GetRun(f.run.ID)
			resume, reason := evaluateResume(context.Background(), f.database, false, "trusted", f.skips, run, f.dir)
			return reason, resume == nil
		},
		"previous run published": func(t *testing.T, f *resumeFixture) (string, bool) {
			if err := f.database.UpdateRunPublication(f.prev.ID, db.PushBinding{HeadSHA: f.prev.HeadSHA, TargetKind: "origin", TargetFingerprint: "x", Ref: "refs/heads/feature"}); err != nil {
				t.Fatal(err)
			}
			return "", false
		},
		"previous run completed": func(t *testing.T, f *resumeFixture) (string, bool) {
			if err := f.database.UpdateRunStatus(f.prev.ID, types.RunCompleted); err != nil {
				t.Fatal(err)
			}
			return "", false
		},
		"trusted config changed": func(t *testing.T, f *resumeFixture) (string, bool) {
			run, _ := f.database.GetRun(f.run.ID)
			resume, reason := evaluateResume(context.Background(), f.database, true, "other", f.skips, run, f.dir)
			return reason, resume == nil
		},
		"skips changed": func(t *testing.T, f *resumeFixture) (string, bool) {
			run, _ := f.database.GetRun(f.run.ID)
			resume, reason := evaluateResume(context.Background(), f.database, true, "trusted", encodeSkips(map[types.StepName]bool{types.StepTest: true}), run, f.dir)
			return reason, resume == nil
		},
		"previous base check never passed": func(t *testing.T, f *resumeFixture) (string, bool) {
			if err := f.database.SetRunBaseTip(f.prev.ID, ""); err != nil {
				t.Fatal(err)
			}
			return "", false
		},
		"head does not descend": func(t *testing.T, f *resumeFixture) (string, bool) {
			execGit(t, f.dir, "checkout", "-q", "--orphan", "other")
			writeTestFile(t, f.dir, "other.txt", "x\n")
			execGit(t, f.dir, "add", "other.txt")
			execGit(t, f.dir, "commit", "-m", "unrelated")
			unrelated := strings.TrimSpace(gitOutput(t, f.dir, "rev-parse", "HEAD"))
			run, err := f.database.InsertRun(f.repo.ID, "feature", unrelated, "base")
			if err != nil {
				t.Fatal(err)
			}
			f.run = run
			return "", false
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t)
			reason, refused := mutate(t, f)
			if reason == "" && !refused {
				var resume *ResumeContext
				resume, reason = f.evaluate(t)
				refused = resume == nil
			}
			if !refused {
				t.Fatal("fence accepted a mismatched run")
			}
			if reason == "" {
				t.Fatal("refusal carried no reason")
			}
		})
	}
}

// The resume holds only when this run's base check saw the previous run's
// base tip; a moved base validates everything.
func TestConfirmResume_DropsTheResumeWhenTheBaseMoved(t *testing.T) {
	for _, tc := range []struct {
		tip  string
		keep bool
	}{{"tip", true}, {"moved", false}, {"", false}} {
		f := newResumeFixture(t)
		resume, reason := f.evaluate(t)
		if resume == nil {
			t.Fatalf("fence refused: %s", reason)
		}
		if err := f.database.RecordRunResumeFacts(f.run.ID, "trusted", f.skips); err != nil {
			t.Fatal(err)
		}
		if err := f.database.SetRunBaseTip(f.run.ID, tc.tip); err != nil {
			t.Fatal(err)
		}
		e := &Executor{db: f.database, resume: resume}
		e.confirmResume(context.Background(), f.run, f.dir)
		if got := e.confirmedResume() != nil; got != tc.keep {
			t.Fatalf("base tip %q: resume kept = %v, want %v", tc.tip, got, tc.keep)
		}
	}
}

// The trusted-config fence follows the config's content: a default branch that
// moved without touching it keeps the resume, an actual change (or its
// removal, or an unreadable commit) refuses. The recorded run starts from a
// default branch with and without a config file.
func TestPrepareResume_TrustedConfigFollowsContentNotTheCommit(t *testing.T) {
	t.Parallel()
	const cfgFile = ".no-mistakes.yaml"
	for _, tc := range []struct {
		name   string
		before string // the config the previous run read; "" = no file
		move   func(t *testing.T, dir string)
		keep   bool
	}{
		{"unrelated merge", "commands:\n  lint: a\n", func(t *testing.T, dir string) {
			writeTestFile(t, dir, "unrelated.txt", "x\n")
		}, true},
		{"unrelated merge without a config file", "", func(t *testing.T, dir string) {
			writeTestFile(t, dir, "unrelated.txt", "x\n")
		}, true},
		{"config edited", "commands:\n  lint: a\n", func(t *testing.T, dir string) {
			writeTestFile(t, dir, cfgFile, "commands:\n  lint: b\n")
		}, false},
		{"config added", "", func(t *testing.T, dir string) {
			writeTestFile(t, dir, cfgFile, "commands:\n  lint: b\n")
		}, false},
		{"config removed", "commands:\n  lint: a\n", func(t *testing.T, dir string) {
			execGit(t, dir, "rm", "-q", cfgFile)
		}, false},
		{"unreadable commit", "", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResumeFixture(t)
			ctx := context.Background()
			trusted := t.TempDir() // an independent default branch, fetched into the worktree
			initGitRepo(t, trusted)
			commit := func(msg string) string {
				execGit(t, trusted, "add", "-A")
				execGit(t, trusted, "commit", "--allow-empty", "-m", msg)
				execGit(t, f.dir, "fetch", "-q", trusted, "HEAD")
				return strings.TrimSpace(gitOutput(t, trusted, "rev-parse", "HEAD"))
			}
			if tc.before != "" {
				writeTestFile(t, trusted, cfgFile, tc.before)
			}
			first := commit("config")
			second := strings.Repeat("0", 39) + "1"
			if tc.move != nil {
				tc.move(t, trusted)
				second = commit("main moves")
			}
			record := func(run *db.Run, sha string) *Executor {
				e := &Executor{db: f.database, config: &config.Config{ResumeAfterFix: true, TrustedConfigSHA: sha}}
				e.prepareResume(ctx, run, f.dir)
				return e
			}
			record(f.prev, first)
			e := record(f.run, second)
			if got := e.resume != nil; got != tc.keep {
				t.Fatalf("resumed = %v, want %v", got, tc.keep)
			}
			if e.config.TrustedConfigSHA != second {
				t.Fatalf("TrustedConfigSHA = %q, want the commit %q", e.config.TrustedConfigSHA, second)
			}
		})
	}
}
