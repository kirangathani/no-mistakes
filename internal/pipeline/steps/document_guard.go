package steps

import (
	"errors"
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
	type check struct{ label, cmd string }
	var checks []check
	if cmd := strings.TrimSpace(sctx.Config.Commands.LintProgram); cmd != "" {
		checks = append(checks, check{"whole-program lint", cmd})
	}
	if cmd := strings.TrimSpace(sctx.Config.Commands.Lint); cmd != "" {
		checks = append(checks, check{"per-file lint", strings.ReplaceAll(cmd, lintFilesPlaceholder, shellQuoteAll(edits.CodeFiles))})
	}
	for _, c := range checks {
		sctx.Log(fmt.Sprintf("checking document edits: %s: %s", c.label, c.cmd))
		output, exitCode, err := runStepShellCommand(sctx, c.cmd)
		projected := logConfiguredCommandOutput(sctx, output, types.StepDocument)
		if err != nil {
			return fmt.Errorf("run %s on document edits: %w", c.label, err)
		}
		if exitCode != 0 {
			return fmt.Errorf("the document edits broke the %s (exit code %d); docs edits must not change behavior\n%s", c.label, exitCode, projected)
		}
	}
	return runDocumentTests(sctx, edits.CodeFiles)
}

// runDocumentTests runs the related tests on the renamed files - with the
// same NO_MISTAKES_CHANGED_FILES the Test step gives them - or, when there is
// no related command, the whole unit suite, batched when it names {files}.
func runDocumentTests(sctx *pipeline.StepContext, codeFiles []string) error {
	if related := strings.TrimSpace(sctx.Config.Commands.TestRelated); related != "" {
		return runDocumentTestCommand(sctx, related, stepEnvironmentWith(sctx,
			"NO_MISTAKES_BASE_SHA="+sctx.Run.HeadSHA,
			"NO_MISTAKES_CHANGED_FILES="+strings.Join(codeFiles, "\n"),
		))
	}
	test := strings.TrimSpace(sctx.Config.Commands.Test)
	if test == "" {
		return nil
	}
	if !strings.Contains(test, lintFilesPlaceholder) {
		return runDocumentTestCommand(sctx, test, stepEnvironment(sctx))
	}
	sctx.Log(fmt.Sprintf("checking document edits: tests: %s", test))
	universe, outcome, err := listTestFiles(sctx)
	if err != nil {
		return fmt.Errorf("list test files for the document edits: %w", err)
	}
	ledger := newCommandLedger(sctx.Run.HeadSHA)
	if outcome == nil {
		batched := batchedCommand{step: types.StepDocument, key: ledgerKeyTest, label: "tests", template: test, env: stepEnvironment(sctx)}
		if outcome, err = runBatches(sctx, batched, ledger, universe); err != nil {
			return fmt.Errorf("run tests on document edits: %w", err)
		}
	}
	if outcome != nil {
		return errors.New("the tests on the document edits ran past command_timeout, so the edits are unverified")
	}
	if failed := ledger.failedFiles(); len(failed) > 0 {
		return fmt.Errorf("the document edits broke the tests in %s; docs edits must not change behavior\n%s", summarizePaths(failed), ledger.failureSummary(types.StepDocument))
	}
	return nil
}

func runDocumentTestCommand(sctx *pipeline.StepContext, cmd string, env []string) error {
	sctx.Log(fmt.Sprintf("checking document edits: tests: %s", cmd))
	output, exitCode, err := runBoundedShellCommand(sctx, env, cmd)
	projected := logConfiguredCommandOutput(sctx, output, types.StepDocument)
	if err != nil {
		return fmt.Errorf("run tests on document edits: %w", err)
	}
	if exitCode != 0 {
		return fmt.Errorf("the document edits broke the tests (exit code %d); docs edits must not change behavior\n%s", exitCode, projected)
	}
	return nil
}
