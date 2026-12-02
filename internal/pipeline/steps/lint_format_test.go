package steps

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// The formatter is a Lint check: a change it would make parks naming the
// files, and Lint restores every one of them, so formatter output never
// reaches a commit. A clean formatter passes.
func TestLintStep_FormatterIsACheckThatRestoresTheWorktree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	for _, tc := range []struct {
		name, format, want string
		park               bool
	}{
		{"clean", "true", "", false},
		{"rewrites and adds", "echo formatted >> feature.txt && echo new > generated.txt", "would change 2 file(s): feature.txt, generated.txt", true},
		{"deletes", "rm feature.txt", "never commits formatter output", true},
		{"fails its check", "echo needs formatting: feature.txt; exit 2", "failed with exit code 2: needs formatting: feature.txt", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, baseSHA, headSHA := setupGitRepo(t)
			sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{Format: tc.format})
			outcome, err := (&LintStep{}).Execute(sctx)
			if err != nil {
				t.Fatal(err)
			}
			if got := gitStatusPorcelain(t, dir); got != "" {
				t.Fatalf("worktree not restored after the formatter: %q", got)
			}
			if outcome.NeedsApproval != tc.park {
				t.Fatalf("park = %v, want %v: %+v", outcome.NeedsApproval, tc.park, outcome)
			}
			if !tc.park {
				return
			}
			findings, err := types.ParseFindingsJSON(outcome.Findings)
			if err != nil || len(findings.Items) != 1 {
				t.Fatalf("findings = %+v, %v", findings, err)
			}
			if d := findings.Items[0].Description; !strings.Contains(d, tc.want) {
				t.Fatalf("finding = %q, want %q", d, tc.want)
			}
		})
	}
}

// A path already dirty before the formatter gets its earlier bytes back, not
// HEAD's, and an ignored dependency directory is left alone.
func TestLintStep_FormatterRestoresAnAlreadyDirtyPathExactly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	ignoreTestDependencies(t, dir)
	writeRepoFile(t, dir, "feature.txt", "dirty before lint\n")
	writeRepoFile(t, dir, ".deps/count", "prepared\n")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		Format: "echo formatted >> feature.txt && echo again >> .deps/count",
	})
	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil || !outcome.NeedsApproval {
		t.Fatalf("lint = %+v, %v", outcome, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "feature.txt")); string(got) != "dirty before lint\n" {
		t.Fatalf("feature.txt = %q, want its pre-formatter bytes", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, ".deps", "count")); string(got) != "prepared\nagain\n" {
		t.Fatalf("ignored .deps/count = %q; Lint must not touch ignored files", got)
	}
}

// The formatter runs after preparation, against prepared dependencies.
func TestLintStep_PreparesTheFormatter(t *testing.T) {
	dir, baseSHA, headSHA := setupGitRepo(t)
	ignoreTestDependencies(t, dir)
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		Prepare: preparationCommand(),
		Format:  dependencyFormattingCommand(),
	})
	setupGateMirror(t, sctx) // preparation snapshots against the gate
	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval || !strings.Contains(outcome.Findings, "would change 1 file(s): feature.txt") {
		t.Fatalf("a prepared formatter's change was not reported: %+v", outcome)
	}
	if got := gitStatusPorcelain(t, dir); got != "" {
		t.Fatalf("worktree not restored: %q", got)
	}
}
