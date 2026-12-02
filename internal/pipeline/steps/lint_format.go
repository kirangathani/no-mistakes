package steps

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// checkFormatting runs commands.format as a check: it reports the files the
// formatter changed and restores every one of them, so formatter output never
// reaches a later step, a commit, or the pushed branch. The coding agent runs
// the formatter itself, commits, and re-attaches. outcome is a timeout park.
func checkFormatting(sctx *pipeline.StepContext, formatCmd string) (*pipeline.StepOutcome, *Finding, error) {
	before, err := snapshotWorktreeDirt(sctx)
	if err != nil {
		return nil, nil, fmt.Errorf("snapshot worktree before the formatter: %w", err)
	}
	sctx.Log(fmt.Sprintf("checking formatting: %s", formatCmd))
	output, exitCode, runErr := runStepShellCommand(sctx, formatCmd)
	changed, restoreErr := restoreWorktreeDirt(sctx, before)
	if restoreErr != nil {
		return nil, nil, fmt.Errorf("restore the worktree after the formatter: %w", restoreErr)
	}
	if runErr != nil {
		logConfiguredCommandOutput(sctx, output, types.StepLint)
		if outcome, stepErr, ok := commandTimeoutOutcome(sctx, runErr); ok {
			return outcome, nil, stepErr
		}
		return nil, nil, fmt.Errorf("run format command: %w", runErr)
	}
	projected := logConfiguredCommandOutput(sctx, output, types.StepLint)
	if exitCode != 0 {
		return nil, &Finding{
			Severity:    "warning",
			Description: fmt.Sprintf("formatter (%s) failed with exit code %d: %s", formatCmd, exitCode, truncateScenarioCell(sanitizePromptText(projected))),
		}, nil
	}
	if len(changed) == 0 {
		sctx.Log("formatting check passed")
		return nil, nil, nil
	}
	sctx.Log(fmt.Sprintf("formatter would change %d file(s); restored them", len(changed)))
	return nil, &Finding{
		Severity:    "warning",
		File:        changed[0],
		Description: fmt.Sprintf("formatter (%s) would change %d file(s): %s. Run it, commit, and re-attach; No Mistakes never commits formatter output.", formatCmd, len(changed), summarizePaths(changed)),
	}, nil
}

// worktreeDirt is the worktree's changes against HEAD before a command ran:
// every path git status reports, with the bytes and mode of each one that
// exists, so a path the command changed further can be put back exactly.
type worktreeDirt map[string]dirtyPath

type dirtyPath struct {
	data   []byte
	mode   os.FileMode
	exists bool
}

func snapshotWorktreeDirt(sctx *pipeline.StepContext) (worktreeDirt, error) {
	paths, err := worktreeStatusPaths(sctx)
	if err != nil {
		return nil, err
	}
	dirt := worktreeDirt{}
	for _, p := range paths {
		abs := filepath.Join(sctx.WorkDir, filepath.FromSlash(p))
		info, err := os.Lstat(abs)
		if os.IsNotExist(err) {
			dirt[p] = dirtyPath{} // deleted before the command ran
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return nil, err
		}
		dirt[p] = dirtyPath{data: data, mode: info.Mode().Perm(), exists: true}
	}
	return dirt, nil
}

// restoreWorktreeDirt puts every path the command changed back the way it was
// before and returns those paths, sorted. A path that was clean goes back to
// HEAD (a new untracked file is removed); a path that was already dirty gets
// its earlier bytes back.
func restoreWorktreeDirt(sctx *pipeline.StepContext, before worktreeDirt) ([]string, error) {
	after, err := worktreeStatusPaths(sctx)
	if err != nil {
		return nil, err
	}
	var changed, toHead []string
	for _, p := range after {
		abs := filepath.Join(sctx.WorkDir, filepath.FromSlash(p))
		earlier, wasDirty := before[p]
		if !wasDirty {
			changed = append(changed, p)
			if tracked, err := stepGitRun(sctx, "--literal-pathspecs", "ls-files", "--", p); err == nil && tracked != "" {
				toHead = append(toHead, p)
			} else if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			continue
		}
		now, err := os.ReadFile(abs)
		exists := err == nil
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if exists == earlier.exists && bytes.Equal(earlier.data, now) {
			continue
		}
		changed = append(changed, p)
		if !earlier.exists {
			if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
				return nil, err
			}
		} else if err := os.WriteFile(abs, earlier.data, earlier.mode); err != nil {
			return nil, err
		}
	}
	if len(toHead) > 0 {
		if _, err := stepGitRun(sctx, append([]string{"--literal-pathspecs", "checkout", "HEAD", "--"}, toHead...)...); err != nil {
			return nil, err
		}
	}
	slices.Sort(changed)
	return changed, nil
}

// worktreeStatusPaths lists every path git status reports against HEAD,
// untracked files included, in slash form.
func worktreeStatusPaths(sctx *pipeline.StepContext) ([]string, error) {
	out, err := stepGitRunRaw(sctx, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) > 3 {
			paths = append(paths, entry[3:])
		}
	}
	return paths, nil
}
