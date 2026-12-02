package config

import (
	"reflect"
	"testing"
)

// rebase.strategy is a parse-only tombstone: the base check integrates nothing,
// so any value still loads from global and repo config and changes nothing.
func TestRebaseStrategyIsARetiredTombstone(t *testing.T) {
	const unset = "{}\n"
	for _, value := range []string{"merge", "rebase", "anything"} {
		yaml := "rebase:\n  strategy: " + value + "\n"
		global, err := LoadGlobalFromBytes([]byte(yaml))
		if err != nil {
			t.Fatalf("global rebase.strategy %q no longer parses: %v", value, err)
		}
		repo, err := LoadRepoFromBytes([]byte(yaml))
		if err != nil {
			t.Fatalf("repo rebase.strategy %q no longer parses: %v", value, err)
		}
		cleanGlobal, _ := LoadGlobalFromBytes([]byte(unset))
		cleanRepo, _ := LoadRepoFromBytes([]byte(unset))
		got := Merge(global, EffectiveRepoConfig(repo, repo, false))
		want := Merge(cleanGlobal, EffectiveRepoConfig(cleanRepo, cleanRepo, false))
		got.ReplayGlobalYAML, got.ReplayRepoYAML, want.ReplayGlobalYAML, want.ReplayRepoYAML = nil, nil, nil, nil
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("rebase.strategy %q changed the merged config", value)
		}
	}
}
