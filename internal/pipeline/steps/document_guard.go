package steps

import (
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/docsguard"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// verifyDocumentEdits checks the Document agent's own edits - the difference
// between the worktree before its turn (treeBefore) and after - and refuses
// them unless every one is a documentation edit, a comment edit, a consistent
// function rename, or a test-file move (internal/docsguard). Contents before an
// edit are read from startHead. The agent may not commit: HEAD must still be
// startHead, or the check could be bypassed. On success it stages exactly the
// verified paths, so what it verified is what the step commits.
func verifyDocumentEdits(sctx *pipeline.StepContext, startHead, treeBefore string) (docsguard.Result, error) {
	head, err := stepGitRun(sctx, "rev-parse", "HEAD")
	if err != nil {
		return docsguard.Result{}, fmt.Errorf("resolve head after document: %w", err)
	}
	if strings.TrimSpace(head) != startHead {
		return docsguard.Result{}, fmt.Errorf("docs edits may not change code: the Document agent committed (HEAD moved from %s to %s); only the step commits", shortSHA(startHead), shortSHA(strings.TrimSpace(head)))
	}
	treeAfter, err := pipeline.WorktreeTree(sctx.Ctx, sctx.WorkDir)
	if err != nil {
		return docsguard.Result{}, fmt.Errorf("record worktree after document: %w", err)
	}
	out, err := stepGitRunRaw(sctx, "diff-tree", "-r", "--name-status", "-z", "-M", treeBefore, treeAfter)
	if err != nil {
		return docsguard.Result{}, fmt.Errorf("list document edits: %w", err)
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	var changes []docsguard.Change
	var paths []string
	for i := 0; i < len(fields); i++ {
		status := fields[i]
		if status == "" {
			continue
		}
		var change docsguard.Change
		switch status[0] {
		case 'R':
			if i+2 >= len(fields) {
				return docsguard.Result{}, fmt.Errorf("list document edits: truncated rename entry")
			}
			change.OldPath, change.Path = fields[i+1], fields[i+2]
			i += 2
		case 'A':
			change.Path = fields[i+1]
			i++
		case 'D':
			change.OldPath = fields[i+1]
			i++
		case 'M':
			change.OldPath, change.Path = fields[i+1], fields[i+1]
			i++
		default:
			// A type change, copy, or anything else is outside the remit.
			if i+1 < len(fields) {
				i++
			}
			return docsguard.Result{}, fmt.Errorf("docs edits may not change code: %s: unsupported change %q", fields[i], status)
		}
		if change.OldPath != "" {
			before, err := stepGitRunRaw(sctx, "show", treeBefore+":"+change.OldPath)
			if err != nil {
				return docsguard.Result{}, fmt.Errorf("read %s before the document edit: %w", change.OldPath, err)
			}
			change.Before = []byte(before)
			paths = append(paths, change.OldPath)
		}
		if change.Path != "" {
			after, err := stepGitRunRaw(sctx, "show", treeAfter+":"+change.Path)
			if err != nil {
				return docsguard.Result{}, fmt.Errorf("read %s after the document edit: %w", change.Path, err)
			}
			change.After = []byte(after)
			if change.Path != change.OldPath {
				paths = append(paths, change.Path)
			}
		}
		changes = append(changes, change)
	}
	result := docsguard.Check(changes)
	if !result.OK() {
		sctx.Log(result.Error())
		return result, fmt.Errorf("%s", result.Error())
	}
	if len(paths) > 0 {
		if err := stagePaths(sctx, paths); err != nil {
			return result, err
		}
	}
	return result, nil
}

// stagePaths stages exactly the verified paths (additions, edits, and
// deletions), checking protected_paths first like every pipeline commit.
func stagePaths(sctx *pipeline.StepContext, paths []string) error {
	for _, file := range paths {
		for _, pattern := range sctx.Config.ProtectedPaths {
			if matchIgnorePattern(file, pattern) {
				return &pipeline.ProtectedPathError{Path: file, Rule: pattern}
			}
		}
	}
	args := append([]string{"add", "-A", "--"}, paths...)
	if _, err := stepGitRun(sctx, args...); err != nil {
		return fmt.Errorf("stage document edits: %w", err)
	}
	return nil
}

// runDocumentChecks re-runs the repository's own checks after a function
// rename by the Document agent: the whole-program lint, the per-file lint on
// the edited code files, and the related (or full) tests. Any failure fails
// Docs; nothing is published, and no earlier step re-runs. Comment-only edits
// run no checks.
func runDocumentChecks(sctx *pipeline.StepContext, edits docsguard.Result) error {
	// Comment-only edits run nothing: the comment-stripped token stream is
	// unchanged. Only a function rename re-runs the repository's checks.
	if len(edits.Renames) == 0 {
		return nil
	}
	if err := ensurePrepared(sctx, types.StepDocument); err != nil {
		return fmt.Errorf("prepare document checks: %w", err)
	}
	var checks [][2]string
	if cmd := strings.TrimSpace(sctx.Config.Commands.LintProgram); cmd != "" {
		checks = append(checks, [2]string{"whole-program lint", cmd})
	}
	if cmd := strings.TrimSpace(sctx.Config.Commands.Lint); cmd != "" {
		checks = append(checks, [2]string{"per-file lint", strings.ReplaceAll(cmd, lintFilesPlaceholder, shellQuoteAll(edits.CodeFiles))})
	}
	{
		cmd := strings.TrimSpace(sctx.Config.Commands.TestRelated)
		if cmd == "" {
			cmd = strings.TrimSpace(sctx.Config.Commands.Test)
		}
		if cmd != "" {
			checks = append(checks, [2]string{"tests", cmd})
		}
	}
	for _, check := range checks {
		sctx.Log(fmt.Sprintf("checking document edits: %s: %s", check[0], check[1]))
		output, exitCode, err := runStepShellCommand(sctx, check[1])
		projected := logConfiguredCommandOutput(sctx, output, types.StepDocument)
		if err != nil {
			return fmt.Errorf("run %s on document edits: %w", check[0], err)
		}
		if exitCode != 0 {
			return fmt.Errorf("the document edits broke the %s (exit code %d); docs edits must not change behavior\n%s", check[0], exitCode, projected)
		}
	}
	return nil
}
