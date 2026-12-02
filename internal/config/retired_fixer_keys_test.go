package config

import (
	"bytes"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// auto_fix, ci.revalidate_repairs and the review_agents fixer roles configured
// the fixer agent No Mistakes no longer runs. They are parse-only tombstones: a
// config that still sets one loads, warns that the setting has no effect, and
// resolves exactly like a config without it.

// captureWarnings routes slog to a buffer for the rest of the test. Tests that
// use it must not call t.Parallel: slog.Default is process-wide.
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// mergeYAML loads one global and one repository document through the real
// loaders and merges them, dropping the raw replay bytes so two configs that
// differ only in a tombstone key compare equal.
func mergeYAML(t *testing.T, globalYAML, repoYAML string) *Config {
	t.Helper()
	global, err := LoadGlobalFromBytes([]byte(globalYAML))
	if err != nil {
		t.Fatalf("LoadGlobalFromBytes(%q): %v", globalYAML, err)
	}
	repo, err := LoadRepoFromBytes([]byte(repoYAML))
	if err != nil {
		t.Fatalf("LoadRepoFromBytes(%q): %v", repoYAML, err)
	}
	cfg := Merge(global, repo)
	cfg.ReplayGlobalYAML, cfg.ReplayRepoYAML = nil, nil
	return cfg
}

func TestRetiredAutoFixParsesWithoutEffect(t *testing.T) {
	logged := captureWarnings(t)
	with := mergeYAML(t,
		"log_level: info\nauto_fix:\n  lint: 5\n  test: 0\n  review: 2\n  document: 1\n  ci: 4\n  babysit: 1\n  rebase: 9\n",
		"auto_fix:\n  review: 7\n")
	if got := strings.Count(logged.String(), "auto_fix is retired"); got != 2 {
		t.Fatalf("auto_fix warnings = %d, want one per config that sets it: %s", got, logged)
	}
	if !strings.Contains(logged.String(), "no effect") {
		t.Fatalf("warning does not say the setting has no effect: %s", logged)
	}
	logged.Reset()
	without := mergeYAML(t, "log_level: info\n", "{}\n")
	if logged.Len() != 0 {
		t.Fatalf("a config without auto_fix warned: %s", logged)
	}
	if !reflect.DeepEqual(with, without) {
		t.Fatalf("retired auto_fix changed the merged config:\nwith    = %+v\nwithout = %+v", with, without)
	}
}

func TestRetiredCIRevalidateRepairsParsesWithoutEffect(t *testing.T) {
	logged := captureWarnings(t)
	with := mergeYAML(t,
		"ci:\n  rerun_transient: 2\n  revalidate_repairs: true\n",
		"ci:\n  revalidate_repairs: false\n")
	if got := strings.Count(logged.String(), "ci.revalidate_repairs is retired"); got != 2 {
		t.Fatalf("ci.revalidate_repairs warnings = %d, want one per config that sets it: %s", got, logged)
	}
	without := mergeYAML(t, "ci:\n  rerun_transient: 2\n", "{}\n")
	if !reflect.DeepEqual(with, without) {
		t.Fatalf("retired ci.revalidate_repairs changed the merged config:\nwith    = %+v\nwithout = %+v", with, without)
	}
	// The tombstone must not swallow the live key beside it in the ci block.
	if with.CI.RerunTransient != 2 {
		t.Fatalf("ci.rerun_transient = %d, want 2", with.CI.RerunTransient)
	}
}

func TestRetiredFixerReviewRolesParseWithoutEffect(t *testing.T) {
	logged := captureWarnings(t)
	// The retired entries are not validated: a stale fixer config, even one
	// a live role would reject, must keep the config loading.
	with := writeGlobalConfig(t, `agent: pi
review_agents:
  reviewer: {agent: pi, model: review-model}
  fixer: {agent: claude, model: fix-model}
  fixer_after_round: {agent: unknown, after_round: 0}
`)
	for _, role := range []string{"review_agents.fixer is retired", "review_agents.fixer_after_round is retired"} {
		if !strings.Contains(logged.String(), role) {
			t.Fatalf("missing warning %q: %s", role, logged)
		}
	}
	without := writeGlobalConfig(t, "agent: pi\nreview_agents:\n  reviewer: {agent: pi, model: review-model}\n")
	merged, plain := Merge(with, &RepoConfig{}), Merge(without, &RepoConfig{})
	for _, role := range ReviewAgentRoles {
		if !reflect.DeepEqual(merged.ReviewAgents[role], plain.ReviewAgents[role]) {
			t.Fatalf("retired fixer roles changed review_agents.%s: %+v vs %+v", role, merged.ReviewAgents[role], plain.ReviewAgents[role])
		}
		if merged.ReviewAgentTakeoverRound(role) != plain.ReviewAgentTakeoverRound(role) {
			t.Fatalf("retired fixer roles changed the %s takeover round", role)
		}
	}
	for _, retired := range []string{"fixer", "fixer_after_round"} {
		if slices.Contains(ReviewAgentRoles, retired) {
			t.Fatalf("retired role %q is still a live review_agents role", retired)
		}
	}
}

// A Pi run pin checks every review_agents entry for a non-Pi harness. A
// retired fixer entry is dropped at parse time, so it never refuses the pin.
func TestRetiredFixerReviewRoleDoesNotRefuseAPiRunPin(t *testing.T) {
	captureWarnings(t)
	cfg := Merge(writeGlobalConfig(t, "agent: pi\nreview_agents:\n  fixer: {agent: claude}\n"), &RepoConfig{})
	if err := cfg.ValidatePiProfileAgents(); err != nil {
		t.Fatalf("retired fixer role refused a Pi run pin: %v", err)
	}
}
