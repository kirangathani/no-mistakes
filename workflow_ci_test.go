package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCIWorkflowRunsTestsOnLinuxAndWindows(t *testing.T) {
	job := ciTestJob(t)
	got := make(map[string]int)
	for _, row := range job.Strategy.Matrix.Include {
		got[row["os"]]++
	}

	// macOS runs only by hand (ci-macos.yml); see
	// TestMacOSWorkflowRunsOnlyByHand.
	want := map[string]int{
		"ubuntu-latest":  1,
		"windows-latest": 3,
	}
	if len(got) != len(want) {
		t.Fatalf("test matrix operating systems = %v, want %v", got, want)
	}
	for osName, count := range want {
		if got[osName] != count {
			t.Errorf("test matrix rows for %q = %d, want %d", osName, got[osName], count)
		}
	}
}

func TestCIWorkflowUsesRaceTestsOnUnixRunners(t *testing.T) {
	job := ciTestJob(t)
	commands := workflowCommandsMatching(job.Steps, func(step wfStep) bool {
		return exactRunnerOSCondition(step.If, "!=", "Windows")
	})

	var raceTests []workflowCommand
	for _, command := range commands {
		if command.name == "go" && slices.Equal(command.args, []string{"test", "-race", "./..."}) {
			raceTests = append(raceTests, command)
		}
	}
	if len(raceTests) != 1 {
		t.Fatalf("Unix-only go test -race ./... commands = %d, want 1; normalized commands: %#v", len(raceTests), commands)
	}
}

// The captain's rule of 2026-12-29: the Mac tests stay in the code and never
// run on GitHub CI unless started by hand. The macOS job lives in its own
// workflow whose only trigger is workflow_dispatch, nothing needs it, and it
// still runs the whole race suite.
func TestMacOSWorkflowRunsOnlyByHand(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(".github", "workflows", "ci-macos.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		On   map[string]any     `yaml:"on"`
		Jobs map[string]*wfJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	if _, ok := wf.On["workflow_dispatch"]; !ok || len(wf.On) != 1 {
		t.Fatalf("ci-macos.yml triggers = %v, want workflow_dispatch only", wf.On)
	}
	job := wf.Jobs["test-macos"]
	if len(wf.Jobs) != 1 || job == nil || job.RunsOn != "macos-latest" || job.Needs != nil {
		t.Fatalf("ci-macos.yml jobs = %v, want one macos-latest job that needs nothing", wf.Jobs)
	}
	var race bool
	for _, step := range job.Steps {
		race = race || strings.TrimSpace(step.Run) == "go test -race ./..."
	}
	if !race {
		t.Fatal("the macOS job no longer runs go test -race ./...")
	}
	// No other workflow waits on it or names its check.
	entries, err := os.ReadDir(filepath.Join(".github", "workflows"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "ci-macos.yml" {
			continue
		}
		body, err := os.ReadFile(filepath.Join(".github", "workflows", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "test-macos") || strings.Contains(string(body), "test (macos-latest)") || strings.Contains(string(body), "CI (macOS)") {
			t.Errorf("%s refers to the by-hand macOS job", e.Name())
		}
	}
}
