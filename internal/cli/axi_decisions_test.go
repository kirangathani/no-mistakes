package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/spf13/cobra"
)

func decisionsCmd(t *testing.T, path string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.Flags().String("decisions", "", "")
	if err := cmd.Flags().Set("decisions", path); err != nil {
		t.Fatal(err)
	}
	return cmd, &out
}

const goodDecision = `{"key":"csv","text":"Also export CSV","source":"gate","outcome":"change","finding":"F2","recorded_at":"2026-12-26T10:00:00Z"}`

// A decisions file the pipeline cannot read stops the run with exit code 2
// before anything is pushed.
func TestAxiRunDecisionsRefusesAnInvalidFileBeforePushing(t *testing.T) {
	for name, body := range map[string]string{
		"malformed":     "{not json",
		"bad enum":      strings.Replace(goodDecision, `"gate"`, `"slack"`, 1),
		"duplicate key": goodDecision + "\n" + goodDecision,
		"missing field": `{"key":"k","text":"t"}`,
		"non-UTC time":  strings.Replace(goodDecision, "2026-12-26T10:00:00Z", "2026-12-26T10:00:00+01:00", 1),
	} {
		t.Run(name, func(t *testing.T) {
			launched := olderDaemonFixture(t, nil)
			writeGlobalConfig(t, "intent:\n  publish_intent: true\n")
			bad := filepath.Join(t.TempDir(), "decisions.jsonl")
			if err := os.WriteFile(bad, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd, out := decisionsCmd(t, bad)
			err := runAxiRunWithLaunchProof(cmd, false, nil, "goal", "", false, "", "", defaultAxiWait)
			var exit *exitError
			if !errors.As(err, &exit) || exit.code != 2 {
				t.Fatalf("err = %v, want exit code 2:\n%s", err, out)
			}
			if !strings.Contains(out.String(), "--decisions") || len(*launched) != 0 {
				t.Fatalf("output %q, launched %v", out.String(), *launched)
			}
		})
	}
	t.Run("unreadable", func(t *testing.T) {
		launched := olderDaemonFixture(t, nil)
		writeGlobalConfig(t, "intent:\n  publish_intent: true\n")
		cmd, out := decisionsCmd(t, filepath.Join(t.TempDir(), "missing.jsonl"))
		if err := runAxiRunWithLaunchProof(cmd, false, nil, "goal", "", false, "", "", defaultAxiWait); err == nil || len(*launched) != 0 {
			t.Fatalf("a missing file was accepted (%v), launched %v:\n%s", err, *launched, out)
		}
	})
}

// A valid file, empty included, is captured before the push and only its
// capture ID rides the push.
func TestAxiRunDecisionsAreCapturedBeforeThePush(t *testing.T) {
	for name, body := range map[string]string{"one decision": goodDecision + "\n", "empty file": ""} {
		t.Run(name, func(t *testing.T) {
			olderDaemonFixture(t, nil)
			writeGlobalConfig(t, "intent:\n  publish_intent: true\n")
			src := filepath.Join(t.TempDir(), "decisions.jsonl")
			if err := os.WriteFile(src, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd, out := decisionsCmd(t, src)
			_ = runAxiRunWithLaunchProof(cmd, false, nil, "goal", "", false, "", "", defaultAxiWait)
			p, err := paths.New()
			if err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(p.DecisionsDir())
			if err != nil || len(entries) != 1 {
				t.Fatalf("captures = %v, %v\n%s", entries, err, out)
			}
			want := "captured decisions: 1"
			if body == "" {
				want = "captured decisions: 0"
			}
			if !strings.Contains(out.String(), want) {
				t.Fatalf("output lacks %q:\n%s", want, out)
			}
		})
	}
}

// Firstmate detects support by reading the help for the flag.
func TestAxiRunHelpNamesTheDecisionsFlag(t *testing.T) {
	cmd := newAxiRunCmd()
	if cmd.Flags().Lookup("decisions") == nil || !strings.Contains(cmd.Long, "--decisions") {
		t.Fatal("axi run --help does not offer --decisions")
	}
}

func TestDecisionsPushOptionCarriesOnlyAValidCaptureID(t *testing.T) {
	opts := formatDecisionsPushOptions("01ARZ3NDEKTSV4RRFFQ69G5FAV")
	if id, err := parseDecisionsPushOptions(opts); err != nil || id != "01ARZ3NDEKTSV4RRFFQ69G5FAV" {
		t.Fatalf("round trip = %q, %v", id, err)
	}
	if id, err := parseDecisionsPushOptions(nil); err != nil || id != "" {
		t.Fatal("no option must mean no decisions")
	}
	if _, err := parseDecisionsPushOptions([]string{decisionsPushOptionPrefix + "not-an-id"}); err == nil {
		t.Fatal("an invalid capture ID was accepted")
	}
	if _, err := parseDecisionsPushOptions(append(opts, opts...)); err == nil {
		t.Fatal("a repeated option was accepted")
	}
}
