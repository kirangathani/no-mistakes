package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/git"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// ErrAgentWroteWorktree is the failure of an agent turn that changed the run's
// worktree or HEAD in a step whose agent may only read. No Mistakes runs no
// fixer: the coding agent that wrote the change fixes every finding itself, and
// the Document step is the only step whose agent may edit anything. This guard
// is what makes that mechanical rather than a prompt request.
var ErrAgentWroteWorktree = errors.New("agent turn changed the run worktree")

// worktreeSnapshotTimeout bounds each snapshot. It runs on a context detached
// from the turn's, so a turn that timed out or was cancelled is still checked.
const worktreeSnapshotTimeout = 2 * time.Minute

// noWriteAgent brackets every agent turn of a read-only step with a snapshot of
// the run's worktree and fails the turn when the two differ. It compares the
// state before and after the turn rather than demanding a clean tree, so files
// a configured command created before the turn (coverage output, build
// artifacts) never blame the agent. Ignored files are outside the snapshot:
// they can never be committed or published.
type noWriteAgent struct {
	inner   agent.Agent
	workDir string
	step    types.StepName
}

func (a *noWriteAgent) Name() string { return a.inner.Name() }

func (a *noWriteAgent) Close() error { return a.inner.Close() }

func (a *noWriteAgent) SupportsSessionResume() bool {
	return agent.SupportsSessionResume(a.inner)
}

func (a *noWriteAgent) SupportsSessionProvider(provider string) bool {
	return agent.SupportsSessionProvider(a.inner, provider)
}

func (a *noWriteAgent) ReportsAgentAttempts() bool {
	return agent.ReportsAgentAttempts(a.inner)
}

func (a *noWriteAgent) NeutralizesGateInstructions() bool {
	return agent.NeutralizesGateInstructions(a.inner)
}

func (a *noWriteAgent) Run(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
	before, err := worktreeSnapshot(ctx, a.workDir)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot record the worktree before the agent turn, so it cannot be held read-only: %w", a.step, err)
	}
	result, runErr := a.inner.Run(ctx, opts)
	after, err := worktreeSnapshot(ctx, a.workDir)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot verify the agent turn left the worktree unchanged: %w", a.step, err)
	}
	if after != before {
		violation := fmt.Errorf("%w in step %s (HEAD and tree %s became %s): only the Document step's agent may edit; the coding agent fixes every finding itself", ErrAgentWroteWorktree, a.step, before, after)
		if runErr != nil {
			return nil, fmt.Errorf("%w (the turn also failed: %v)", violation, runErr)
		}
		return nil, violation
	}
	return result, runErr
}

// worktreeSnapshot names the worktree's full state: HEAD plus the tree of
// every tracked and untracked, non-ignored file as it sits on disk. The tree
// is written through a throwaway copy of the index, so the real index is
// never touched.
func worktreeSnapshot(parent context.Context, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), worktreeSnapshotTimeout)
	defer cancel()
	head, err := git.Run(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", fmt.Errorf("resolve HEAD: %w", err)
	}
	tree, err := WorktreeTree(ctx, dir)
	if err != nil {
		return "", err
	}
	return head + ":" + tree, nil
}

// WorktreeTree writes the tree of every tracked and untracked, non-ignored
// file as it sits on disk, through a throwaway copy of the index, and returns
// its object name. The real index is never touched.
func WorktreeTree(ctx context.Context, dir string) (string, error) {
	indexPath, err := git.Run(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", fmt.Errorf("locate index: %w", err)
	}
	tmp, err := os.CreateTemp("", "no-mistakes-nowrite-index-")
	if err != nil {
		return "", fmt.Errorf("create scratch index: %w", err)
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)
	// Seeding from the real index keeps `add -A` to a stat-cache refresh
	// instead of rehashing every file. A missing index is an empty one.
	if data, readErr := os.ReadFile(indexPath); readErr == nil {
		if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
			return "", fmt.Errorf("seed scratch index: %w", err)
		}
	} else if errors.Is(readErr, os.ErrNotExist) {
		os.Remove(tmpPath)
	} else {
		return "", fmt.Errorf("read index: %w", readErr)
	}
	env := []string{"GIT_INDEX_FILE=" + tmpPath}
	if _, err := git.RunWithEnv(ctx, dir, env, "add", "-A"); err != nil {
		return "", fmt.Errorf("stage worktree into scratch index: %w", err)
	}
	tree, err := git.RunWithEnv(ctx, dir, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("write worktree tree: %w", err)
	}
	return tree, nil
}
