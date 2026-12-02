package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func mergeTreeRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "user.email", "t@t")
	run("config", "user.name", "t")
	write("f.txt", "a\n")
	write("g.txt", "x\n")
	run("add", ".")
	run("commit", "-qm", "init")
	run("checkout", "-qb", "conflict")
	write("f.txt", "feature\n")
	write("g.txt", "feature\n")
	run("commit", "-qam", "feature")
	run("checkout", "-qb", "clean", "main")
	write("h.txt", "new\n")
	run("add", "h.txt")
	run("commit", "-qm", "clean")
	run("checkout", "-q", "main")
	write("f.txt", "main\n")
	write("g.txt", "main\n")
	run("commit", "-qam", "main moved")
	return dir
}

func TestMergeConflictsNamesEveryConflictedPathAndLeavesTheWorktreeAlone(t *testing.T) {
	dir := mergeTreeRepo(t)
	before, _ := Run(context.Background(), dir, "status", "--porcelain")
	paths, err := MergeConflicts(context.Background(), dir, "main", "conflict")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths, []string{"f.txt", "g.txt"}) {
		t.Fatalf("paths = %v", paths)
	}
	after, _ := Run(context.Background(), dir, "status", "--porcelain")
	head, _ := Run(context.Background(), dir, "rev-parse", "--abbrev-ref", "HEAD")
	if before != after || head != "main" {
		t.Fatalf("dry merge touched the worktree: status %q -> %q, HEAD %s", before, after, head)
	}
}

func TestMergeConflictsIsEmptyForACleanMerge(t *testing.T) {
	dir := mergeTreeRepo(t)
	paths, err := MergeConflicts(context.Background(), dir, "main", "clean")
	if err != nil || len(paths) != 0 {
		t.Fatalf("paths = %v, err = %v", paths, err)
	}
}

func TestMergeConflictsFailsOnAnUnknownRef(t *testing.T) {
	dir := mergeTreeRepo(t)
	if _, err := MergeConflicts(context.Background(), dir, "main", "no-such-ref"); err == nil {
		t.Fatal("an unresolvable ref read as a clean merge")
	}
}
