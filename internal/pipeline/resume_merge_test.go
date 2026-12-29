package pipeline

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// mergeFixture is a branch whose validated head (prevHead) conflicts with a
// base that moved (baseTip); the coding agent merged the base, resolving the
// conflict, and added one more commit (head).
type mergeFixture struct {
	dir                            string
	prevHead, baseTip, merge, head string
}

func newMergeFixture(t *testing.T) mergeFixture {
	t.Helper()
	dir := t.TempDir()
	initGitRepo(t, dir)
	execGit(t, dir, "branch", "-M", "main")
	writeTestFile(t, dir, "shared.go", "a\nb\nc\n")
	writeTestFile(t, dir, "base_only.go", "x\n")
	writeTestFile(t, dir, "clean_both.go", "1\n2\n3\n4\n5\n6\n7\n")
	execGit(t, dir, "add", ".")
	execGit(t, dir, "commit", "-m", "base")
	execGit(t, dir, "checkout", "-b", "feature")
	writeTestFile(t, dir, "shared.go", "a\nB-branch\nc\n")
	writeTestFile(t, dir, "branch_only.go", "y\n")
	writeTestFile(t, dir, "clean_both.go", "1-branch\n2\n3\n4\n5\n6\n7\n")
	execGit(t, dir, "add", ".")
	execGit(t, dir, "commit", "-m", "feature")
	f := mergeFixture{dir: dir, prevHead: strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))}
	execGit(t, dir, "checkout", "main")
	writeTestFile(t, dir, "shared.go", "a\nB-main\nc\n")
	writeTestFile(t, dir, "base_only.go", "x2\n")
	writeTestFile(t, dir, "clean_both.go", "1\n2\n3\n4\n5\n6\n7-main\n")
	execGit(t, dir, "commit", "-qam", "main moves")
	f.baseTip = strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	execGit(t, dir, "checkout", "feature")
	cmd := gitCmdIn(dir, "merge", "main")
	_ = cmd.Run() // conflicts on shared.go
	writeTestFile(t, dir, "shared.go", "a\nB-resolved\nc\n")
	execGit(t, dir, "add", "shared.go")
	execGit(t, dir, "commit", "--no-edit")
	f.merge = strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	writeTestFile(t, dir, "after.go", "z\n")
	execGit(t, dir, "add", "after.go")
	execGit(t, dir, "commit", "-m", "after the merge")
	f.head = strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	return f
}

// NM-F3: the coding agent's merge of a moved base keeps the resume. Review
// covers the fix's commits and the merge's conflict resolution; tests and
// lint also cover the files both sides changed; what only the base changed is
// in neither.
func TestConfirmResumeScope_AMergeOfTheMovedBaseKeepsTheResume(t *testing.T) {
	t.Parallel()
	f := newMergeFixture(t)
	ctx := context.Background()
	merges, reason := fixMergeCommits(ctx, f.dir, f.prevHead, f.head)
	if reason != "" || !slices.Equal(merges, []string{f.merge}) {
		t.Fatalf("merges = %v, reason %q", merges, reason)
	}
	r := &ResumeContext{PrevHead: f.prevHead, BaseTip: "the tip the previous run saw", MergeCommits: merges}
	if reason := confirmResumeScope(ctx, f.dir, r, f.baseTip, f.head); reason != "" {
		t.Fatalf("a merge of the moved base was refused: %s", reason)
	}
	if want := []string{"after.go", "clean_both.go", "shared.go"}; !slices.Equal(r.ScopeFiles, want) {
		t.Fatalf("scope = %v, want %v", r.ScopeFiles, want)
	}
	if want := []string{"after.go", "shared.go"}; !slices.Equal(r.ReviewFiles, want) {
		t.Fatalf("review files = %v, want %v", r.ReviewFiles, want)
	}
}

func TestConfirmResumeScope_RefusesWhatTheMergeRuleDoesNotCover(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	f := newMergeFixture(t)
	r := &ResumeContext{PrevHead: f.prevHead, BaseTip: "old"}
	if reason := confirmResumeScope(ctx, f.dir, r, f.baseTip, f.prevHead); !strings.Contains(reason, "did not merge it") {
		t.Fatalf("moved base without a merge: %q", reason)
	}

	// The base moved again after the merge: the head no longer contains it.
	execGit(t, f.dir, "checkout", "-q", "main")
	writeTestFile(t, f.dir, "later.go", "later\n")
	execGit(t, f.dir, "add", "later.go")
	execGit(t, f.dir, "commit", "-m", "later")
	later := strings.TrimSpace(gitOutput(t, f.dir, "rev-parse", "HEAD"))
	r = &ResumeContext{PrevHead: f.prevHead, BaseTip: "old", MergeCommits: []string{f.merge}}
	if reason := confirmResumeScope(ctx, f.dir, r, later, f.head); !strings.Contains(reason, "moved past") {
		t.Fatalf("base moved past the merge: %q", reason)
	}

	// A merge of something other than the base.
	execGit(t, f.dir, "checkout", "-q", "-b", "other", f.prevHead)
	writeTestFile(t, f.dir, "other.go", "other\n")
	execGit(t, f.dir, "add", "other.go")
	execGit(t, f.dir, "commit", "-m", "other work")
	execGit(t, f.dir, "checkout", "-q", "-b", "fix2", f.prevHead)
	execGit(t, f.dir, "merge", "--no-ff", "--no-edit", "other")
	foreign := strings.TrimSpace(gitOutput(t, f.dir, "rev-parse", "HEAD"))
	merges, _ := fixMergeCommits(ctx, f.dir, f.prevHead, foreign)
	r = &ResumeContext{PrevHead: f.prevHead, BaseTip: f.baseTip, MergeCommits: merges}
	if reason := confirmResumeScope(ctx, f.dir, r, f.baseTip, foreign); !strings.Contains(reason, "not on the base") {
		t.Fatalf("merge of a non-base branch: %q", reason)
	}

	// The fix's first-parent line must start at the validated head: here the
	// base was checked out and the branch merged into it.
	execGit(t, f.dir, "checkout", "-q", "-b", "inverted", f.baseTip)
	cmd := gitCmdIn(f.dir, "merge", "--no-edit", f.prevHead)
	_ = cmd.Run()
	writeTestFile(t, f.dir, "shared.go", "a\nB-resolved\nc\n")
	execGit(t, f.dir, "add", "shared.go")
	execGit(t, f.dir, "commit", "--no-edit")
	inverted := strings.TrimSpace(gitOutput(t, f.dir, "rev-parse", "HEAD"))
	if _, reason := fixMergeCommits(ctx, f.dir, f.prevHead, inverted); !strings.Contains(reason, "does not start at") {
		t.Fatalf("inverted merge: %q", reason)
	}
}

// gitCmdIn is a git command in dir that may fail (a conflicting merge).
func gitCmdIn(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	return cmd
}

// The Merge step merged the moved base after the fence was evaluated (so the
// resume holds no merge yet): confirmation takes that merge in, keeps the
// resume, and Review covers nothing of it - a clean merge has no resolution.
// Tests still cover the files both sides changed.
func TestConfirmResumeScope_TheMergeStepsOwnMergeKeepsTheResume(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	initGitRepo(t, dir)
	execGit(t, dir, "branch", "-M", "main")
	writeTestFile(t, dir, "both.go", "1\n2\n3\n4\n5\n6\n7\n")
	execGit(t, dir, "add", ".")
	execGit(t, dir, "commit", "-m", "base")
	execGit(t, dir, "checkout", "-b", "feature")
	writeTestFile(t, dir, "both.go", "1-branch\n2\n3\n4\n5\n6\n7\n")
	execGit(t, dir, "commit", "-qam", "feature")
	prevHead := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	writeTestFile(t, dir, "fix.go", "fix\n")
	execGit(t, dir, "add", ".")
	execGit(t, dir, "commit", "-m", "the coding agent's fix")
	fix := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	execGit(t, dir, "checkout", "-q", "main")
	writeTestFile(t, dir, "both.go", "1\n2\n3\n4\n5\n6\n7-main\n")
	writeTestFile(t, dir, "main_only.go", "m\n")
	execGit(t, dir, "add", ".")
	execGit(t, dir, "commit", "-m", "main moves")
	baseTip := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	execGit(t, dir, "checkout", "-q", "feature")
	execGit(t, dir, "merge", "--no-ff", "--no-edit", "main")
	head := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	if head == fix {
		t.Fatal("fixture: no merge commit")
	}

	r := &ResumeContext{PrevHead: prevHead, BaseTip: "the tip the previous run saw"}
	if reason := confirmResumeScope(ctx, dir, r, baseTip, head); reason != "" {
		t.Fatalf("the Merge step's own merge dropped the resume: %s", reason)
	}
	if !slices.Equal(r.MergeCommits, []string{head}) {
		t.Fatalf("merges = %v, want the Merge step's %s", r.MergeCommits, head)
	}
	if want := []string{"fix.go"}; !slices.Equal(r.ReviewFiles, want) {
		t.Fatalf("review files = %v, want only the fix %v", r.ReviewFiles, want)
	}
	if want := []string{"both.go", "fix.go"}; !slices.Equal(r.ScopeFiles, want) {
		t.Fatalf("scope = %v, want %v", r.ScopeFiles, want)
	}
}
