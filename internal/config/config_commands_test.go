package config

import (
	"strings"
	"testing"
)

// commands.batch_size and commands.test_files parse, and a {files} test
// command without its list, or a negative batch size, fails the config.
func TestParseRepoConfig_BatchedCommands(t *testing.T) {
	cfg, err := LoadRepoFromBytes([]byte("commands:\n  test: vitest run {files}\n  test_files: vitest list --filesOnly\n  batch_size: 40\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Commands.TestFiles != "vitest list --filesOnly" || cfg.Commands.BatchSize != 40 {
		t.Fatalf("commands = %+v", cfg.Commands)
	}
	for _, tc := range []struct{ yaml, want string }{
		{"commands:\n  test: vitest run {files}\n", "commands.test_files must list the test files"},
		{"commands:\n  lint: eslint {files}\n  batch_size: -1\n", "must not be negative"},
	} {
		if _, err := LoadRepoFromBytes([]byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q: err = %v, want %q", tc.yaml, err, tc.want)
		}
	}
}

// network_wait and network_probe_hosts parse; unset keeps the 12h default and
// netprobe's own hosts (nil), and an explicit empty list turns the probe off.
func TestLoadGlobal_NetworkKeys(t *testing.T) {
	cfg, err := LoadGlobalFromBytes([]byte("agent: claude\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NetworkWait != DefaultNetworkWait || cfg.NetworkProbeHosts != nil {
		t.Fatalf("defaults = %v, %v", cfg.NetworkWait, cfg.NetworkProbeHosts)
	}
	cfg, err = LoadGlobalFromBytes([]byte("agent: claude\nnetwork_wait: 90m\nnetwork_probe_hosts: []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NetworkWait.Minutes() != 90 || cfg.NetworkProbeHosts == nil || len(cfg.NetworkProbeHosts) != 0 {
		t.Fatalf("parsed = %v, %#v", cfg.NetworkWait, cfg.NetworkProbeHosts)
	}
	if merged := Merge(cfg, &RepoConfig{}); merged.NetworkProbeHosts == nil || merged.NetworkWait.Minutes() != 90 {
		t.Fatalf("merged = %v, %#v", merged.NetworkWait, merged.NetworkProbeHosts)
	}
	if _, err := LoadGlobalFromBytes([]byte("agent: claude\nnetwork_wait: -1m\n")); err == nil {
		t.Fatal("a negative network_wait parsed")
	}
}
