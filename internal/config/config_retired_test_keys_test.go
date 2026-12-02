package config

import "testing"

// test.prepare and test.non_product_paths retired with the Test step's
// evidence agent: a config that still sets them loads, in the strict global
// parser too, and they select nothing.
func TestRetiredTestKeysStillParse(t *testing.T) {
	const retired = "test:\n  prepare: true\n  non_product_paths: [\"docs/**\"]\n"
	repo, err := LoadRepoFromBytes([]byte("commands:\n  test: go test ./...\n" + retired))
	if err != nil {
		t.Fatalf("repo config with retired test keys: %v", err)
	}
	if _, err := LoadGlobalFromBytes([]byte(retired)); err != nil {
		t.Fatalf("global config with retired test keys: %v", err)
	}
	if got := Merge(&GlobalConfig{}, repo); got.Commands.Test != "go test ./..." || got.Commands.Prepare != "" {
		t.Fatalf("retired keys changed command selection: %+v", got.Commands)
	}
}
