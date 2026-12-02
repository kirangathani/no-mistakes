package steps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
)

// The reviewer reports a violated invariant as one class: every site in the
// changed area where it must hold, in that same finding, anchored at the
// primary site. Reporting one instance per round produced the sibling-site
// thrash measured on SSHHIP PR #462 (11 of 17 rereviews reported a sibling the
// previous round had left behind).
var (
	reviewerClassOnceContract = []string{
		"When you report a defect, enumerate in that same finding every other place in the changed code where the same invariant is violated or must hold",
		"another axis, direction, or representation; a sibling call path, command, action, or state transition; another consumer of the same input, field, or record",
		"each as file:line with a few words",
		"Report the class once, anchored at the primary site, instead of one site now and its siblings after the next fix",
		"When the defect is incomplete validation of an input, response, or record, list every consumed field that is still unvalidated in that one finding",
	}
	rereviewFollowOnContract = []string{
		"When a defect you report is in code a prior fix round changed, or is a sibling site of an invariant a prior fix round addressed, say so in the description",
		"name the round, and whether that fix introduced the defect, left this sibling behind, or moved the defect",
		"List every remaining sibling site so one fix round can close the class",
	}
)

const revertExitRamp = `report a single "ask-user" finding recommending that the prior round be reverted to the minimal fix, instead of filing further repairs on that machinery`

// TestReviewStep_ReviewPromptReportsTheClassOnce pins the reviewer's
// class-once rule: a defect finding lists, in that same finding, every other
// site in the changed code where the same invariant is violated or must hold,
// and an incomplete-validation finding lists every consumed field still
// unvalidated. The anchor stays one file and line, so the carry-forward set
// and finding identity are unchanged.
func TestReviewStep_ReviewPromptReportsTheClassOnce(t *testing.T) {
	t.Parallel()
	dir, baseSHA, headSHA := setupGitRepo(t)

	findingsJSON, _ := json.Marshal(cleanReviewFindings())
	ag := &mockAgent{
		name: "test",
		runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
			return &agent.Result{Output: findingsJSON}, nil
		},
	}
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})

	if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	prompt := ag.calls[0].Prompt
	for _, want := range reviewerClassOnceContract {
		if !strings.Contains(prompt, want) {
			t.Errorf("review prompt missing class-once rule %q:\n%s", want, prompt)
		}
	}
	if !strings.Contains(prompt, "Anchor every finding to a specific file and one-indexed line number") {
		t.Errorf("review prompt lost the single-anchor rule the class-once rule extends:\n%s", prompt)
	}
}

// TestReviewStep_RereviewNamesFollowOnsOfPriorFixRounds pins the rereview's
// follow-on labelling: a defect in code a prior fix round changed, or a
// sibling site of an invariant a prior round addressed, is reported as such,
// naming the round and whether the fix introduced, left behind, or moved the
// defect, with every remaining sibling listed so one round can close the
// class. It rides the provenance framing of a previous run's uncertified fixer
// commits, and is absent from an ordinary initial review.
func TestReviewStep_RereviewNamesFollowOnsOfPriorFixRounds(t *testing.T) {
	t.Parallel()

	t.Run("initial_review_over_uncertified_prior_run_commits", func(t *testing.T) {
		t.Parallel()
		dir, baseSHA, headSHA := setupGitRepo(t)

		findingsJSON, _ := json.Marshal(cleanReviewFindings())
		ag := &mockAgent{
			name: "test",
			runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
				return &agent.Result{Output: findingsJSON}, nil
			},
		}
		sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
		sctx.UncertifiedFromSHA = "from-sha"
		sctx.UncertifiedToSHA = "to-sha"
		sctx.UncertifiedSourceRunID = "prior-run"

		if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
			t.Fatal(err)
		}
		for _, want := range rereviewFollowOnContract {
			if !strings.Contains(ag.calls[0].Prompt, want) {
				t.Errorf("uncertified-range review missing follow-on labelling %q:\n%s", want, ag.calls[0].Prompt)
			}
		}
		// The labelling extends the provenance framing; it does not replace
		// the revert exit ramp that follows it.
		if !strings.Contains(ag.calls[0].Prompt, "Fix-round provenance:") {
			t.Errorf("uncertified-range review lost the provenance framing the labelling extends:\n%s", ag.calls[0].Prompt)
		}
		// The revert exit ramp: defects in prior-round code that exceeds what
		// the original finding required become one ask-user revert
		// recommendation instead of further repairs on that machinery.
		for _, want := range []string{
			"located in code a prior fix round introduced",
			"that code exceeds what the original finding required",
			revertExitRamp,
		} {
			if !strings.Contains(ag.calls[0].Prompt, want) {
				t.Errorf("uncertified-range review lost the revert exit ramp %q:\n%s", want, ag.calls[0].Prompt)
			}
		}
	})

	t.Run("ordinary_initial_review_has_no_prior_round_to_name", func(t *testing.T) {
		t.Parallel()
		dir, baseSHA, headSHA := setupGitRepo(t)

		findingsJSON, _ := json.Marshal(cleanReviewFindings())
		ag := &mockAgent{
			name: "test",
			runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
				return &agent.Result{Output: findingsJSON}, nil
			},
		}
		sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})

		if _, err := (&ReviewStep{}).Execute(sctx); err != nil {
			t.Fatal(err)
		}
		for _, stale := range append([]string{"Fix-round provenance:", revertExitRamp}, rereviewFollowOnContract...) {
			if strings.Contains(ag.calls[0].Prompt, stale) {
				t.Errorf("a review with no prior-round code must not carry %q:\n%s", stale, ag.calls[0].Prompt)
			}
		}
	})
}

// The class-fix corpus is an executable unified-diff contract, so each fixture
// must remain consumable by the documented git-based evaluation flow.
func TestReviewStep_ClassFixFixturesApply(t *testing.T) {
	t.Parallel()

	type baseline struct{ path, content string }
	cases := []struct {
		name      string
		baselines []baseline
	}{
		{
			name: "proto map in two files",
			baselines: []baseline{
				{path: "src/registry.js", content: "\"use strict\";\n"},
				{path: "src/aliases.js", content: "\"use strict\";\n"},
			},
		},
		{
			name:      "partial response validation",
			baselines: []baseline{{path: "transport/hello.go", content: "package transport\n"}},
		},
		{
			name:      "two axis clamp",
			baselines: []baseline{{path: "pane/pane.go", content: "package pane\n"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, b := range tc.baselines {
				path := filepath.Join(dir, b.path)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(b.content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			gitCmd(t, dir, "init", "-q")
			gitCmd(t, dir, "config", "core.autocrlf", "false")
			fixture, err := os.ReadFile(filepath.Join("testdata", "class_fix_review", strings.ReplaceAll(tc.name, " ", "-")+".diff"))
			if err != nil {
				t.Fatal(err)
			}
			fixturePath := filepath.Join(dir, "fixture.diff")
			fixture = []byte(strings.ReplaceAll(string(fixture), "\r\n", "\n"))
			if err := os.WriteFile(fixturePath, fixture, 0o644); err != nil {
				t.Fatal(err)
			}
			gitCmd(t, dir, "apply", "--check", fixturePath)
		})
	}
}
