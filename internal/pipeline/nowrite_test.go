package pipeline

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

type funcAgent struct {
	run func() error
}

func (a *funcAgent) Name() string { return "func" }
func (a *funcAgent) Close() error { return nil }
func (a *funcAgent) Run(context.Context, agent.RunOpts) (*agent.Result, error) {
	return &agent.Result{}, a.run()
}

// The guard is the mechanical half of "no fixer anywhere": an agent turn in a
// read-only step that edits, adds, or commits anything fails, while a turn that
// only reads passes, including over dirt a configured command left before it.
func TestNoWriteAgent_FailsAnyTurnThatChangesTheWorktree(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, dir string)
		turn    func(t *testing.T, dir string)
		wantErr bool
	}{
		{name: "read only", turn: func(*testing.T, string) {}},
		{
			name:    "pre-existing untracked file is not the agent's",
			prepare: func(t *testing.T, dir string) { writeTestFile(t, dir, "coverage.out", "x\n") },
			turn:    func(*testing.T, string) {},
		},
		{name: "edits a tracked file", turn: func(t *testing.T, dir string) { writeTestFile(t, dir, "README.md", "# changed\n") }, wantErr: true},
		{name: "adds an untracked file", turn: func(t *testing.T, dir string) { writeTestFile(t, dir, "new.go", "package x\n") }, wantErr: true},
		{
			name: "edits a file that was already dirty",
			prepare: func(t *testing.T, dir string) {
				writeTestFile(t, dir, "README.md", "# dirty\n")
			},
			turn:    func(t *testing.T, dir string) { writeTestFile(t, dir, "README.md", "# dirtier\n") },
			wantErr: true,
		},
		{
			name: "commits",
			turn: func(t *testing.T, dir string) {
				writeTestFile(t, dir, "fix.go", "package x\n")
				execGit(t, dir, "add", "fix.go")
				execGit(t, dir, "commit", "-m", "fix")
			},
			wantErr: true,
		},
		{
			name: "writes only an ignored file",
			prepare: func(t *testing.T, dir string) {
				writeTestFile(t, dir, ".gitignore", "build/\n")
				execGit(t, dir, "add", ".gitignore")
				execGit(t, dir, "commit", "-m", "ignore")
			},
			turn: func(t *testing.T, dir string) {
				if err := mkdirAll(dir + "/build"); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, dir, "build/out.js", "x\n")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initGitRepo(t, dir)
			if tc.prepare != nil {
				tc.prepare(t, dir)
			}
			guard := &noWriteAgent{workDir: dir, step: types.StepReview, inner: &funcAgent{run: func() error {
				tc.turn(t, dir)
				return nil
			}}}
			_, err := guard.Run(context.Background(), agent.RunOpts{})
			if tc.wantErr != errors.Is(err, ErrAgentWroteWorktree) {
				t.Fatalf("err = %v, want ErrAgentWroteWorktree: %v", err, tc.wantErr)
			}
		})
	}
}

// A turn that failed is still checked: an expired or erroring turn must not
// leave edits behind for a later step to commit and publish.
func TestNoWriteAgent_ChecksAFailedTurnToo(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	turnErr := errors.New("agent timed out")
	guard := &noWriteAgent{workDir: dir, step: types.StepTest, inner: &funcAgent{run: func() error {
		writeTestFile(t, dir, "half.go", "package x\n")
		return turnErr
	}}}
	_, err := guard.Run(context.Background(), agent.RunOpts{})
	if !errors.Is(err, ErrAgentWroteWorktree) {
		t.Fatalf("err = %v, want ErrAgentWroteWorktree", err)
	}
}

// Outside a repository the guard cannot prove anything, so it refuses the turn
// rather than letting it run unchecked.
func TestNoWriteAgent_FailsClosedWithoutARepository(t *testing.T) {
	ran := false
	guard := &noWriteAgent{workDir: t.TempDir(), step: types.StepReview, inner: &funcAgent{run: func() error {
		ran = true
		return nil
	}}}
	if _, err := guard.Run(context.Background(), agent.RunOpts{}); err == nil {
		t.Fatal("guard ran a turn it could not verify")
	}
	if ran {
		t.Fatal("the agent ran before the guard could record the worktree")
	}
}

func mkdirAll(dir string) error { return os.MkdirAll(dir, 0o755) }
