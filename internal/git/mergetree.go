package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/safeurl"
	"github.com/kunchenguid/no-mistakes/internal/shellenv"
	"github.com/kunchenguid/no-mistakes/internal/winproc"
)

// MergeConflicts reports the paths that conflict when head is merged with
// base, without touching the worktree, the index, or any ref: it is a dry
// merge (`git merge-tree --write-tree`, Git 2.38+). An empty result means the
// merge is clean. merge-tree exits 1 for a conflicted merge, which is a result
// here rather than an error; any other failure is returned.
func MergeConflicts(ctx context.Context, dir, base, head string) ([]string, error) {
	_, conflicts, err := MergeTree(ctx, dir, base, head)
	return conflicts, err
}

// MergeTree is MergeConflicts that also returns the merged tree, which is
// written to the object store only (never the worktree, index, or a ref). The
// tree is set only when the merge is clean.
func MergeTree(ctx context.Context, dir, base, head string) (string, []string, error) {
	args := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", base, head}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = nonInteractiveEnvForContext(ctx, dir)
	winproc.Harden(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	shellenv.ConfigureShellCommand(cmd)
	out, err := shellenv.OutputShellCommand(cmd)
	if err == nil {
		tree := strings.TrimSpace(strings.Split(string(out), "\x00")[0])
		if tree == "" {
			return "", nil, fmt.Errorf("git merge-tree wrote no tree")
		}
		return tree, nil, nil
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		return "", nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, safeurl.RedactText(strings.TrimSpace(stderr.String())))
	}
	// Output: <tree>\0<path>\0<path>\0... A path conflicting in several
	// stages is listed once with --name-only.
	fields := strings.Split(string(out), "\x00")
	var paths []string
	for _, field := range fields[1:] {
		if field != "" {
			paths = append(paths, field)
		}
	}
	if len(paths) == 0 {
		return "", nil, fmt.Errorf("git merge-tree reported a conflict but named no path: %s", safeurl.RedactText(strings.TrimSpace(stderr.String())))
	}
	return "", paths, nil
}
