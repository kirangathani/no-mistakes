package config

import (
	"os"
	"path/filepath"
	"testing"
)

// pr_text_author defaults to the pipeline agent (upstream behaviour),
// accepts coding-agent, refuses anything else, and reaches the merged config.
func TestLoadGlobal_PRTextAuthor(t *testing.T) {
	load := func(data string) (*GlobalConfig, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		return LoadGlobal(path)
	}
	if g, err := load("log_level: info\n"); err != nil || g.PRTextAuthor != PRTextAuthorAgent {
		t.Fatalf("default = %+v, %v", g, err)
	}
	g, err := load("pr_text_author: coding-agent\n")
	if err != nil || g.PRTextAuthor != PRTextAuthorCodingAgent {
		t.Fatalf("coding-agent = %+v, %v", g, err)
	}
	if cfg := Merge(g, &RepoConfig{}); cfg.PRTextAuthor != PRTextAuthorCodingAgent {
		t.Fatalf("merged = %q", cfg.PRTextAuthor)
	}
	if _, err := load("pr_text_author: someone\n"); err == nil {
		t.Fatal("an unknown author was accepted")
	}
}
