package steps

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
)

func lintProngRepo(t *testing.T) (dir, baseSHA, headSHA string) {
	t.Helper()
	dir = t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("untouched.go")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base")
	baseSHA = gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "checkout", "-b", "feature")
	write("changed.go")
	write("it's spaced.go")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "change")
	headSHA = gitCmd(t, dir, "rev-parse", "HEAD")
	return dir, baseSHA, headSHA
}

// R6: the whole-program prong runs first, and when it fails the run stops
// without the per-file prong ever running.
func TestLintStep_WholeProgramFailureStopsBeforeThePerFileProng(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := lintProngRepo(t)
	marker := filepath.Join(t.TempDir(), "per-file-ran")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		LintProgram: "echo type error; exit 3",
		Lint:        "touch " + marker,
	})
	_, err := (&LintStep{}).Execute(sctx)
	if err == nil || !strings.Contains(err.Error(), "whole-program lint") || !strings.Contains(err.Error(), "exit code 3") {
		t.Fatalf("err = %v, want the whole-program failure", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the per-file prong ran after the whole-program prong failed")
	}
}

// The per-file prong sees exactly the branch's changed files, each one shell
// word, and a failure there parks for the coding agent.
func TestLintStep_PerFileProngGetsTheChangedFilesAndParksOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := lintProngRepo(t)
	got := filepath.Join(t.TempDir(), "args")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		LintProgram: "true",
		Lint:        `for f in {files}; do echo "$f" >> ` + got + `; done; exit 1`,
	})
	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval {
		t.Fatal("a per-file lint failure did not park")
	}
	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 2 || lines[0] != "changed.go" || lines[1] != "it's spaced.go" {
		t.Fatalf("per-file prong saw %q, want exactly the two changed files", lines)
	}
}

// No configured lint command means Lint is skipped: no agent lints anything.
func TestLintStep_NoCommandSkipsWithoutAnAgent(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := lintProngRepo(t)
	ag := &mockAgent{name: "test"}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Skipped {
		t.Fatal("lint with no command was not skipped")
	}
	if len(ag.calls) != 0 {
		t.Fatalf("lint invoked the agent %d times", len(ag.calls))
	}
}
