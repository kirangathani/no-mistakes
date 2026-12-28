package pipeline

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// certFixture is a repository with a main branch and a feature branch whose
// head a run's Review passed (the certified head), for the captain's rule
// that reviewed code is not reviewed again (2026-12-28).
type certFixture struct {
	database *db.DB
	dir      string
	repo     *db.Repo
	skips    string
}

func newCertFixture(t *testing.T) *certFixture {
	t.Helper()
	dir := t.TempDir()
	initGitRepo(t, dir)
	execGit(t, dir, "branch", "-M", "main")
	writeTestFile(t, dir, "shared.go", "a\nb\nc\n")
	execGit(t, dir, "add", ".")
	execGit(t, dir, "commit", "-m", "base")
	execGit(t, dir, "checkout", "-q", "-b", "feature")
	database, err := db.Open(filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	repo, err := database.InsertRepo(dir, "https://example.com/o/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	return &certFixture{database: database, dir: dir, repo: repo, skips: encodeSkips(nil)}
}

func (c *certFixture) commit(t *testing.T, name, content string) string {
	t.Helper()
	writeTestFile(t, c.dir, name, content)
	execGit(t, c.dir, "add", "-A")
	execGit(t, c.dir, "commit", "-q", "-m", "change "+name)
	return c.head(t)
}

func (c *certFixture) head(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(gitOutput(t, c.dir, "rev-parse", "HEAD"))
}

// passedRun records a run on branch whose Review passed cleanly at head, then
// ended with status, published or not.
func (c *certFixture) passedRun(t *testing.T, branch, head string, status types.RunStatus, published bool) *db.Run {
	t.Helper()
	run := c.stoppedRun(t, branch, head, status, "")
	if err := c.database.SetRunCertifiedHead(run.ID, head); err != nil {
		t.Fatal(err)
	}
	if published {
		if err := c.database.UpdateRunPublication(run.ID, db.PushBinding{HeadSHA: head, TargetKind: "origin", TargetFingerprint: "x", Ref: "refs/heads/" + branch}); err != nil {
			t.Fatal(err)
		}
	}
	return run
}

// stoppedRun records a run that passed every step up to stoppedAt and failed
// there; stoppedAt "" means it passed them all, Review included.
func (c *certFixture) stoppedRun(t *testing.T, branch, head string, status types.RunStatus, stoppedAt types.StepName) *db.Run {
	t.Helper()
	run, err := c.database.InsertRun(c.repo.ID, branch, head, "base")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.database.RecordRunResumeFacts(run.ID, "trusted", c.skips); err != nil {
		t.Fatal(err)
	}
	if err := c.database.SetRunBaseTip(run.ID, "tip"); err != nil {
		t.Fatal(err)
	}
	reached := true
	for _, name := range []types.StepName{types.StepIntent, types.StepRebase, types.StepLint, types.StepTest, types.StepReview} {
		sr, err := c.database.InsertStepResult(run.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case !reached:
		case name == stoppedAt:
			reached = false
			if err := c.database.FailStep(sr.ID, "stopped", 1); err != nil {
				t.Fatal(err)
			}
		default:
			if err := c.database.CompleteStepWithStatus(sr.ID, types.StepStatusCompleted, 0, 1, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := c.database.UpdateRunStatus(run.ID, status); err != nil {
		t.Fatal(err)
	}
	return run
}

func (c *certFixture) newRun(t *testing.T, branch, head string) *db.Run {
	t.Helper()
	run, err := c.database.InsertRun(c.repo.ID, branch, head, "base")
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (c *certFixture) evaluate(t *testing.T, run *db.Run) (*ResumeContext, string) {
	t.Helper()
	run, err := c.database.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return evaluateResume(context.Background(), c.database, true, "trusted", c.skips, run, c.dir)
}

func mustContinue(t *testing.T, resume *ResumeContext, reason string, from *db.Run, head string) {
	t.Helper()
	if resume == nil {
		t.Fatalf("full review: %s", reason)
	}
	if !resume.Certified || resume.FromRunID != from.ID || resume.PrevHead != head {
		t.Fatalf("resume from %s at %s certified=%v, want run %s at %s", resume.FromRunID, resume.PrevHead, resume.Certified, from.ID, head)
	}
}

// A commit after a green PR reviews only that commit, and the base having
// moved since (as it does while a PR is open) keeps it.
func TestCertifiedResume_CommitAfterAGreenPR(t *testing.T) {
	t.Parallel()
	c := newCertFixture(t)
	reviewed := c.commit(t, "feature.go", "f\n")
	green := c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
	head := c.commit(t, "more.go", "m\n")
	run := c.newRun(t, "feature", head)
	resume, reason := c.evaluate(t, run)
	mustContinue(t, resume, reason, green, reviewed)
	if reason := confirmResumeScope(context.Background(), c.dir, resume, "a base tip that moved", head); reason != "" {
		t.Fatalf("a moved base dropped the resume: %s", reason)
	}
	if !slices.Equal(resume.ReviewFiles, []string{"more.go"}) || !slices.Equal(resume.ScopeFiles, []string{"more.go"}) {
		t.Fatalf("review %v, scope %v; want only the new commit's file", resume.ReviewFiles, resume.ScopeFiles)
	}
	note := resume.Note(head)
	if !strings.Contains(note, green.ID) || !strings.Contains(note, shortHead(reviewed)) || !strings.Contains(note, "whose review passed") {
		t.Fatalf("note %q does not name the run and commit it continued from", note)
	}
}

// After a green PR, a merge of main is reviewed by its conflict resolution
// only; main's own code that arrived by a clean merge is not reviewed.
func TestCertifiedResume_MergeOfMainAfterAGreenPR(t *testing.T) {
	t.Parallel()
	for _, conflict := range []bool{false, true} {
		name := "clean merge"
		if conflict {
			name = "conflicting merge"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCertFixture(t)
			writeTestFile(t, c.dir, "shared.go", "a\nB-branch\nc\n")
			reviewed := c.commit(t, "feature.go", "f\n")
			green := c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
			execGit(t, c.dir, "checkout", "-q", "main")
			if conflict {
				writeTestFile(t, c.dir, "shared.go", "a\nB-main\nc\n")
			}
			baseTip := c.commit(t, "main_only.go", "x\n")
			execGit(t, c.dir, "checkout", "-q", "feature")
			_ = gitCmdIn(c.dir, "merge", "--no-edit", "main").Run()
			if conflict {
				writeTestFile(t, c.dir, "shared.go", "a\nB-resolved\nc\n")
				execGit(t, c.dir, "add", "shared.go")
				execGit(t, c.dir, "commit", "-q", "--no-edit")
			}
			head := c.head(t)
			resume, reason := c.evaluate(t, c.newRun(t, "feature", head))
			mustContinue(t, resume, reason, green, reviewed)
			if len(resume.MergeCommits) != 1 {
				t.Fatalf("merges = %v, want the one merge", resume.MergeCommits)
			}
			if reason := confirmResumeScope(context.Background(), c.dir, resume, baseTip, head); reason != "" {
				t.Fatalf("the merge of main dropped the resume: %s", reason)
			}
			var want []string
			if conflict {
				want = []string{"shared.go"}
			}
			if !slices.Equal(resume.ReviewFiles, want) {
				t.Fatalf("review files = %v, want %v (never main_only.go)", resume.ReviewFiles, want)
			}
		})
	}
}

// After the PR merged, more work on the branch is reviewed alone, though the
// base now holds the branch and moved.
func TestCertifiedResume_PRMergedThenMoreWorkOnTheBranch(t *testing.T) {
	t.Parallel()
	c := newCertFixture(t)
	reviewed := c.commit(t, "feature.go", "f\n")
	merged := c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
	execGit(t, c.dir, "checkout", "-q", "main")
	execGit(t, c.dir, "merge", "-q", "--no-ff", "--no-edit", "feature")
	baseTip := c.head(t)
	execGit(t, c.dir, "checkout", "-q", "feature")
	head := c.commit(t, "followup.go", "g\n")
	resume, reason := c.evaluate(t, c.newRun(t, "feature", head))
	mustContinue(t, resume, reason, merged, reviewed)
	if reason := confirmResumeScope(context.Background(), c.dir, resume, baseTip, head); reason != "" {
		t.Fatalf("the merged PR's moved base dropped the resume: %s", reason)
	}
	if !slices.Equal(resume.ReviewFiles, []string{"followup.go"}) {
		t.Fatalf("review files = %v", resume.ReviewFiles)
	}
}

// A closed PR's reviewed commits, reused on a new branch, are found by commit
// and not reviewed again; a run of whatever status and publication counts.
func TestCertifiedResume_ClosedPRNewBranchFromTheSameCommits(t *testing.T) {
	t.Parallel()
	for _, status := range []types.RunStatus{types.RunCompleted, types.RunFailed, types.RunCancelled} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			c := newCertFixture(t)
			reviewed := c.commit(t, "feature.go", "f\n")
			closed := c.passedRun(t, "feature", reviewed, status, status == types.RunCompleted)
			execGit(t, c.dir, "checkout", "-q", "-b", "feature-2")
			head := c.commit(t, "again.go", "a\n")
			resume, reason := c.evaluate(t, c.newRun(t, "feature-2", head))
			mustContinue(t, resume, reason, closed, reviewed)
		})
	}
}

// The nearest reviewed head wins, whichever run recorded it first.
func TestCertifiedResume_TakesTheNearestReviewedHead(t *testing.T) {
	t.Parallel()
	c := newCertFixture(t)
	first := c.commit(t, "one.go", "1\n")
	second := c.commit(t, "two.go", "2\n")
	near := c.passedRun(t, "feature", second, types.RunCompleted, true)
	c.passedRun(t, "other", first, types.RunCompleted, true) // newer run, farther head
	head := c.commit(t, "three.go", "3\n")
	resume, reason := c.evaluate(t, c.newRun(t, "feature", head))
	mustContinue(t, resume, reason, near, second)
}

// A rewritten history, or the code copied without its commits, is reviewed in
// full: nothing reviewed is an ancestor of the head.
func TestCertifiedResume_RewrittenHistoryGetsAFullReview(t *testing.T) {
	t.Parallel()
	for _, rewrite := range []string{"rebase", "copy without commits"} {
		t.Run(rewrite, func(t *testing.T) {
			t.Parallel()
			c := newCertFixture(t)
			reviewed := c.commit(t, "feature.go", "f\n")
			c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
			execGit(t, c.dir, "checkout", "-q", "main")
			c.commit(t, "main_only.go", "x\n")
			execGit(t, c.dir, "checkout", "-q", "feature")
			switch rewrite {
			case "rebase":
				execGit(t, c.dir, "rebase", "-q", "main")
			default:
				execGit(t, c.dir, "checkout", "-q", "--orphan", "copied")
				execGit(t, c.dir, "commit", "-q", "-m", "the same tree, new history")
			}
			head := c.commit(t, "more.go", "m\n")
			resume, reason := c.evaluate(t, c.newRun(t, "feature", head))
			if resume != nil {
				t.Fatalf("continued from %s at %s after a %s", resume.FromRunID, resume.PrevHead, rewrite)
			}
			if !strings.Contains(reason, "no head a review passed") {
				t.Fatalf("reason = %q", reason)
			}
		})
	}
}

// Trusted config, skips, PR base, first-parent history and two-parent merges
// still refuse, naming the run they refused.
func TestCertifiedResume_KeepsEveryOtherFenceCondition(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, c *certFixture, run *db.Run) (string, string){
		"trusted config": func(t *testing.T, c *certFixture, run *db.Run) (string, string) {
			_, reason := evaluateResume(context.Background(), c.database, true, "other", c.skips, run, c.dir)
			return reason, "trusted config changed"
		},
		"skips": func(t *testing.T, c *certFixture, run *db.Run) (string, string) {
			_, reason := evaluateResume(context.Background(), c.database, true, "trusted", encodeSkips(map[types.StepName]bool{types.StepTest: true}), run, c.dir)
			return reason, "skips changed"
		},
		"PR base": func(t *testing.T, c *certFixture, run *db.Run) (string, string) {
			base := "release"
			run.PRBaseBranch = &base
			_, reason := evaluateResume(context.Background(), c.database, true, "trusted", c.skips, run, c.dir)
			return reason, "PR base changed"
		},
	}
	for name, check := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCertFixture(t)
			reviewed := c.commit(t, "feature.go", "f\n")
			green := c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
			run, _ := c.database.GetRun(c.newRun(t, "feature", c.commit(t, "more.go", "m\n")).ID)
			reason, want := check(t, c, run)
			if !strings.Contains(reason, want) || !strings.Contains(reason, green.ID) {
				t.Fatalf("reason = %q, want %q naming run %s", reason, want, green.ID)
			}
		})
	}
	t.Run("first-parent history", func(t *testing.T) {
		t.Parallel()
		c := newCertFixture(t)
		reviewed := c.commit(t, "feature.go", "f\n")
		c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
		execGit(t, c.dir, "checkout", "-q", "main")
		c.commit(t, "main_only.go", "x\n")
		execGit(t, c.dir, "merge", "-q", "--no-edit", "feature") // main's line, feature merged in
		resume, reason := c.evaluate(t, c.newRun(t, "feature", c.head(t)))
		if resume != nil || !strings.Contains(reason, "first-parent") {
			t.Fatalf("resume = %v, reason %q", resume, reason)
		}
	})
	t.Run("octopus merge", func(t *testing.T) {
		t.Parallel()
		c := newCertFixture(t)
		reviewed := c.commit(t, "feature.go", "f\n")
		c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
		for _, b := range []string{"x", "y"} {
			execGit(t, c.dir, "checkout", "-q", "-b", b, reviewed)
			c.commit(t, b+".go", b+"\n")
		}
		execGit(t, c.dir, "checkout", "-q", "feature")
		execGit(t, c.dir, "merge", "-q", "--no-ff", "--no-edit", "x", "y")
		resume, reason := c.evaluate(t, c.newRun(t, "feature", c.head(t)))
		if resume != nil || !strings.Contains(reason, "octopus") {
			t.Fatalf("resume = %v, reason %q", resume, reason)
		}
	})
}

// A changed ruling reopens code that already passed: the whole-branch
// decisions check applies to a continued run too.
func TestCertifiedResume_AChangedDecisionReopensReviewedCode(t *testing.T) {
	t.Parallel()
	c := newCertFixture(t)
	reviewed := c.commit(t, "feature.go", "f\n")
	green := c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
	setDecisions(t, c.database, green.ID, decs(dec("a", "A"), dec("b", "B")))
	run := c.newRun(t, "feature", c.commit(t, "more.go", "m\n"))
	setDecisions(t, c.database, run.ID, decs(dec("a", "A reversed"), dec("b", "B")))
	resume, reason := c.evaluate(t, run)
	mustContinue(t, resume, reason, green, reviewed)
	if !resume.OwesDecisionsCheck() || keyString(resume.DecisionsDiff.Changed) != "a" {
		t.Fatalf("decisions diff = %+v, want a changed", resume.DecisionsDiff)
	}
	if !strings.Contains(resume.Note(run.HeadSHA), "changed decisions") {
		t.Fatalf("note %q does not say the decisions are checked", resume.Note(run.HeadSHA))
	}
}

// A changed task text does not fall back to a full review: the new commits
// get the normal review and the reviewed code is checked against the new
// goal - on the same branch and on a new branch reusing the commits.
func TestCertifiedResume_AChangedTaskTextOwesAGoalCheckNotAFullReview(t *testing.T) {
	t.Parallel()
	for _, branch := range []string{"feature", "feature-2"} {
		t.Run(branch, func(t *testing.T) {
			t.Parallel()
			c := newCertFixture(t)
			reviewed := c.commit(t, "feature.go", "f\n")
			green := c.passedRun(t, "feature", reviewed, types.RunCompleted, true)
			setIntent(t, c.database, green.ID, "the old goal")
			if branch != "feature" {
				execGit(t, c.dir, "checkout", "-q", "-b", branch)
			}
			run := c.newRun(t, branch, c.commit(t, "more.go", "m\n"))
			setIntent(t, c.database, run.ID, "the new goal")
			resume, reason := c.evaluate(t, run)
			mustContinue(t, resume, reason, green, reviewed)
			if !resume.OwesIntentCheck() || !resume.IntentChanged {
				t.Fatalf("intent owed/changed = %v/%v, want both", resume.OwesIntentCheck(), resume.IntentChanged)
			}

			// The same task text owes nothing.
			setIntent(t, c.database, run.ID, "the old goal")
			resume, reason = c.evaluate(t, run)
			mustContinue(t, resume, reason, green, reviewed)
			if resume.OwesIntentCheck() {
				t.Fatal("an unchanged task text was owed a check")
			}
		})
	}
}

// A run whose Review did not pass cleanly is not a reviewed head: with no
// earlier one, the commit after it gets today's full review.
func TestCertifiedResume_AReviewThatDidNotPassCertifiesNothing(t *testing.T) {
	t.Parallel()
	c := newCertFixture(t)
	reviewed := c.commit(t, "feature.go", "f\n")
	c.stoppedRun(t, "feature", reviewed, types.RunCompleted, "") // approved, skipped or coverage-short: no certified head
	resume, reason := c.evaluate(t, c.newRun(t, "feature", c.commit(t, "more.go", "m\n")))
	if resume != nil || !strings.Contains(reason, "no head a review passed") {
		t.Fatalf("resume = %v, reason %q", resume, reason)
	}
}

// The protections #11's published and failed-or-cancelled conditions gave
// stay, aimed at exactly what they protect: a published run interrupted on
// this same head is never resumed (its Push and PR would be carried), and a
// run still pending or running is never resumed as the coding agent's fix.
func TestCertifiedResume_KeepsTheProtectionsOfTheFixFence(t *testing.T) {
	t.Parallel()
	t.Run("published run interrupted on the same head", func(t *testing.T) {
		t.Parallel()
		c := newCertFixture(t)
		head := c.commit(t, "feature.go", "f\n")
		prev := c.passedRun(t, "feature", head, types.RunFailed, true)
		if err := c.database.SetRunInterruptedStep(prev.ID, string(types.StepCI)); err != nil {
			t.Fatal(err)
		}
		if resume, reason := c.evaluate(t, c.newRun(t, "feature", head)); resume != nil {
			t.Fatalf("resumed a published run on its own head: %+v", resume)
		} else if reason == "" {
			t.Fatal("no reason")
		}
	})
	t.Run("running run", func(t *testing.T) {
		t.Parallel()
		c := newCertFixture(t)
		head := c.commit(t, "feature.go", "f\n")
		prev := c.stoppedRun(t, "feature", head, types.RunRunning, types.StepReview)
		if fixSourceApplies(c.database, prev, c.newRun(t, "feature", c.commit(t, "more.go", "m\n"))) {
			t.Fatal("a running run was taken as the coding agent's fix source")
		}
	})
}

// A run that stopped before Review does not lose the review's place: the
// next run resumes the latest run whose Review ran, past any number of them.
func TestFixResume_RunsThatStoppedBeforeReviewKeepItsPlace(t *testing.T) {
	t.Parallel()
	for _, stops := range [][]types.StepName{
		{types.StepIntent}, {types.StepRebase}, {types.StepLint}, {types.StepTest},
		{types.StepLint, types.StepTest},
	} {
		t.Run(string(stops[0])+"x"+string(rune('0'+len(stops))), func(t *testing.T) {
			t.Parallel()
			c := newCertFixture(t)
			parked := c.commit(t, "feature.go", "f\n")
			reviewed := c.stoppedRun(t, "feature", parked, types.RunCancelled, types.StepReview) // parked on a finding
			for i, stop := range stops {
				c.stoppedRun(t, "feature", c.commit(t, "fix"+string(rune('a'+i))+".go", "x\n"), types.RunFailed, stop)
			}
			resume, reason := c.evaluate(t, c.newRun(t, "feature", c.commit(t, "last.go", "l\n")))
			if resume == nil {
				t.Fatalf("full review: %s", reason)
			}
			if resume.FromRunID != reviewed.ID || resume.PrevHead != parked || resume.Certified || !resume.StepRan(types.StepReview) {
				t.Fatalf("resumed %s at %s (certified %v), want the run whose review ran, %s at %s", resume.FromRunID, resume.PrevHead, resume.Certified, reviewed.ID, parked)
			}
		})
	}
}

// Lint and Test results carry only from a run that passed them, never from
// one a human approved over a failure.
func TestFixResume_AnApprovedLintOrTestIsNotAPass(t *testing.T) {
	t.Parallel()
	f := newResumeFixture(t)
	steps, err := f.database.GetStepsByRun(f.prev.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.StepName != types.StepLint {
			continue
		}
		findings := `{"findings":[{"id":"l1","severity":"error","description":"lint"}]}`
		round, err := f.database.InsertStepRound(s.ID, 1, "initial", &findings, nil, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.database.SetStepRoundDeclined(round.ID); err != nil {
			t.Fatal(err)
		}
	}
	resume, reason := f.evaluate(t)
	if resume == nil {
		t.Fatalf("refused: %s", reason)
	}
	if resume.StepPassed(types.StepLint) || !resume.StepPassed(types.StepTest) {
		t.Fatalf("lint passed %v, test passed %v; want an approved lint not to count", resume.StepPassed(types.StepLint), resume.StepPassed(types.StepTest))
	}
}
