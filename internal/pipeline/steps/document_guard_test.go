package steps

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
)

const documentGuardGo = "package x\n\n// Add adds.\nfunc Add(a, b int) int { return a + b }\n"

func documentGuardRepo(t *testing.T) (dir, baseSHA, headSHA string) {
	t.Helper()
	dir = t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base")
	baseSHA = gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(documentGuardGo), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "change")
	headSHA = gitCmd(t, dir, "rev-parse", "HEAD")
	return dir, baseSHA, headSHA
}

func documentAgent(dir string, edit func()) *mockAgent {
	return &mockAgent{name: "test", runFn: func(context.Context, agent.RunOpts) (*agent.Result, error) {
		edit()
		return &agent.Result{Output: []byte(`{"findings":[{"severity":"error","description":"a doc gap I could not close","action":"ask-user"}],"summary":"update docs"}`)}, nil
	}}
}

// R14: a comment or documentation edit is committed, and Docs never parks
// (R15): what it could not resolve is information, not work.
func TestDocumentStep_CommitsDocAndCommentEditsAndNeverParks(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	ag := documentAgent(dir, func() {
		_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("# x\n\nAdd adds two ints.\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "x.go"), []byte(strings.Replace(documentGuardGo, "// Add adds.", "// Add returns a + b.", 1)), 0o644)
	})
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	outcome, err := (&DocumentStep{}).Execute(sctx)
	if err != nil {
		t.Fatalf("doc and comment edits failed Docs: %v", err)
	}
	if outcome.NeedsApproval {
		t.Fatal("Docs parked")
	}
	if !strings.Contains(outcome.Findings, `"severity":"info"`) || strings.Contains(outcome.Findings, `"severity":"error"`) {
		t.Fatalf("an unresolved doc gap was not downgraded to information: %s", outcome.Findings)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got == headSHA {
		t.Fatal("the document edits were not committed")
	}
}

// R14, NM-E2: a code change by the Docs agent fails Docs and commits nothing.
func TestDocumentStep_RefusesACodeChangeAndCommitsNothing(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	ag := documentAgent(dir, func() {
		_ = os.WriteFile(filepath.Join(dir, "x.go"), []byte(strings.Replace(documentGuardGo, "a + b", "a - b", 1)), 0o644)
	})
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	_, err := (&DocumentStep{}).Execute(sctx)
	if err == nil || !strings.Contains(err.Error(), "docs edits may not change code") || !strings.Contains(err.Error(), "x.go") {
		t.Fatalf("err = %v, want a refusal naming x.go", err)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Fatal("a refused document edit was committed")
	}
}

// NM-E2: a rename re-runs the repository's checks inside Docs, and a failing
// check fails Docs.
func TestDocumentStep_RenameRunsTheChecksAndTheirFailureFailsDocs(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	ag := documentAgent(dir, func() {
		_ = os.WriteFile(filepath.Join(dir, "x.go"), []byte(strings.ReplaceAll(documentGuardGo, "Add", "Sum")), 0o644)
	})
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{Test: "exit 7"})
	_, err := (&DocumentStep{}).Execute(sctx)
	if err == nil || !strings.Contains(err.Error(), "broke the tests") {
		t.Fatalf("err = %v, want the failing test check", err)
	}
}

// After a rename, commands.test_related gets the renamed files the way the
// Test step gives them, and a {files} commands.test runs over its test list.
func TestDocumentStep_RenameChecksRunTheRealTests(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	for _, tc := range []struct {
		cmds config.Commands
		want string
	}{
		{config.Commands{TestRelated: `echo "related $NO_MISTAKES_CHANGED_FILES" > LOG`}, "related x.go"},
		{config.Commands{Test: `echo batch {files} > LOG`, TestFiles: `echo x_test.go`}, "batch x_test.go"},
	} {
		dir, baseSHA, headSHA := documentGuardRepo(t)
		ag := documentAgent(dir, func() {
			_ = os.WriteFile(filepath.Join(dir, "x.go"), []byte(strings.ReplaceAll(documentGuardGo, "Add", "Sum")), 0o644)
		})
		log := filepath.Join(t.TempDir(), "log")
		cmds := tc.cmds
		cmds.TestRelated = strings.ReplaceAll(cmds.TestRelated, "LOG", log)
		cmds.Test = strings.ReplaceAll(cmds.Test, "LOG", log)
		sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, cmds)
		if _, err := (&DocumentStep{}).Execute(sctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(log); strings.TrimSpace(string(got)) != tc.want {
			t.Fatalf("ran %q, want %q", got, tc.want)
		}
	}
}

// The Document agent may not commit: a commit would carry its edits past the
// check, so the step refuses a moved HEAD.
func TestDocumentStep_RefusesAnAgentCommit(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	ag := documentAgent(dir, func() {
		_ = os.WriteFile(filepath.Join(dir, "x.go"), []byte(strings.Replace(documentGuardGo, "a + b", "a - b", 1)), 0o644)
		gitCmd(t, dir, "commit", "-qam", "sneak")
	})
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	_, err := (&DocumentStep{}).Execute(sctx)
	if err == nil || !strings.Contains(err.Error(), "the Document agent committed") {
		t.Fatalf("err = %v, want the agent-commit refusal", err)
	}
}

// A file an earlier command left in the worktree is not the agent's edit: it
// is neither verified as one nor committed by Docs.
func TestDocumentStep_IgnoresFilesLeftBeforeTheTurn(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := documentGuardRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "lint-cache.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ag := documentAgent(dir, func() {
		_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("# x\n\nmore\n"), 0o644)
	})
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	if _, err := (&DocumentStep{}).Execute(sctx); err != nil {
		t.Fatalf("a pre-existing artifact failed Docs: %v", err)
	}
	if files := gitCmd(t, dir, "show", "--name-only", "--format=", "HEAD"); files != "README.md" {
		t.Fatalf("Docs committed %q, want only README.md", files)
	}
}
