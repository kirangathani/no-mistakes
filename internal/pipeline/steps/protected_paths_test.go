package steps

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

// The Document step's staging (stagePaths) is the one pipeline commit path; a
// protected path refuses it with the index and worktree untouched.
func TestProtectedPaths_DocumentStagingRefusesWithoutMutation(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)
	sctx := newTestContextWithDBRecords(t, &mockAgent{}, dir, baseSHA, headSHA, config.Commands{})
	sctx.Config.ProtectedPaths = []string{"feature.txt"}
	if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("unrelated residue"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "feature.txt")
	before := gitCmd(t, dir, "diff", "--cached")
	err := stagePaths(sctx, []string{"feature.txt"})
	var refusal *pipeline.ProtectedPathError
	if !errors.As(err, &refusal) || !strings.Contains(err.Error(), "feature.txt") {
		t.Fatalf("expected protected-path refusal, got %v", err)
	}
	if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != headSHA {
		t.Errorf("HEAD advanced from %s to %s", headSHA, got)
	}
	if got := gitCmd(t, dir, "diff", "--cached"); got != before {
		t.Errorf("refusal altered the index: %q", got)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "feature.txt")); err != nil || string(got) != "unrelated residue" {
		t.Errorf("refusal altered the worktree: %q, %v", got, err)
	}
}

func TestProtectedPaths_Staging(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, pattern, edit, file string
		blocked                   bool
	}{
		{"unstaged", "feature.txt", "write", "feature.txt", true},
		{"deleted", "feature.txt", "delete", "feature.txt", true},
		{"rename_source", "feature.txt", "rename", "renamed.txt", true},
		{"rename_destination", "renamed.txt", "rename", "renamed.txt", true},
		{"new_directory", "*.lock", "write", "new/nested/package.lock", true},
		{"subtree", "new/**", "write", "new/nested/package.lock", true},
		{"literal_path", "new/nested/package.lock", "write", "new/nested/package.lock", true},
		{"spaces_and_unicode", "*.lock", "write", "new/ ledger ü.lock", true},
		{"glob_does_not_cross_slash", "new/*.lock", "write", "new/nested/package.lock", false},
		{"clean_protected_file", "feature.txt", "write", "fix.txt", false},
		{"default_opt_out", "", "write", "feature.txt", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, baseSHA, headSHA := setupGitRepo(t)
			sctx := newTestContext(t, &mockAgent{}, dir, baseSHA, headSHA, config.Commands{})
			if tc.pattern != "" {
				sctx.Config.ProtectedPaths = []string{tc.pattern}
			}
			file := filepath.Join(dir, filepath.FromSlash(tc.file))
			switch tc.edit {
			case "write":
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte("agent edit"), 0o644); err != nil {
					t.Fatal(err)
				}
			case "delete":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			case "rename":
				gitCmd(t, dir, "mv", "feature.txt", tc.file)
			}
			before := gitCmd(t, dir, "diff", "--cached")
			paths := []string{tc.file}
			switch tc.edit {
			case "delete":
				paths = []string{"feature.txt"}
			case "rename":
				paths = []string{"feature.txt", tc.file}
			}
			err := stagePaths(sctx, paths)
			if tc.blocked {
				if err == nil || !strings.Contains(err.Error(), "protected") {
					t.Fatalf("expected protected-path error, got %v", err)
				}
				if got := gitCmd(t, dir, "diff", "--cached"); got != before {
					t.Errorf("refusal changed index: %q", got)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if got := gitCmd(t, dir, "diff", "--cached", "--name-only"); !strings.Contains(got, tc.file) {
					t.Errorf("allowed edit not staged: %q", got)
				}
			}
		})
	}
}
