package conversation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// slackBot is split so no credential-shaped literal sits in the source tree.
var slackBot = "xoxb-" + "1234567890-abcdefghijkl"

func writeFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "conv.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCaptureRedactsAndBindsToTheSubmission(t *testing.T) {
	root := t.TempDir()
	src := writeFile(t, `{"kind":"provenance","task":"t1","session":"s1"}
{"kind":"turn","role":"dispatcher","text":"Build the thing."}
{"kind":"turn","role":"captain","at":"2026-12-01T10:00:00Z","text":"Use token `+slackBot+` for the bot.","basis":"origin=human"}
`)
	s, err := Capture(root, src, "repo", "fm/x", "head1")
	if err != nil {
		t.Fatal(err)
	}
	if s.Turns != 2 || s.Redactions != 1 || s.Provenance["task"] != "t1" {
		t.Fatalf("snapshot = %+v", s)
	}
	stored, err := os.ReadFile(filepath.Join(root, s.ID, bodyName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "xoxb-") {
		t.Fatalf("stored capture still holds the token: %s", stored)
	}
	for _, miss := range [][3]string{{"other", "fm/x", "head1"}, {"repo", "fm/y", "head1"}, {"repo", "fm/x", "head2"}} {
		if got, _ := Latest(root, miss[0], miss[1], miss[2]); got != nil {
			t.Fatalf("Latest(%v) matched a capture for another submission", miss)
		}
	}
	got, err := Latest(root, "repo", "fm/x", "head1")
	if err != nil || got == nil || got.ID != s.ID {
		t.Fatalf("Latest = %+v, %v", got, err)
	}
	conv, err := got.Read()
	if err != nil {
		t.Fatal(err)
	}
	if conv.Turns[1].Role != RoleCaptain || !strings.Contains(conv.Turns[1].Text, "[REDACTED]") {
		t.Fatalf("turns = %+v", conv.Turns)
	}
	if conv.Turns[0].Digest() == conv.Turns[1].Digest() {
		t.Fatal("distinct turns share a digest")
	}
}

func TestLatestPrefersTheNewestCaptureForTheHead(t *testing.T) {
	root := t.TempDir()
	first, err := Capture(root, writeFile(t, `{"kind":"turn","role":"captain","text":"one"}`), "r", "b", "h")
	if err != nil {
		t.Fatal(err)
	}
	second, err := Capture(root, writeFile(t, `{"kind":"turn","role":"captain","text":"two"}`), "r", "b", "h")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := Latest(root, "r", "b", "h")
	if got == nil || got.ID != second.ID || got.ID == first.ID {
		t.Fatalf("Latest = %+v, want %s", got, second.ID)
	}
}

func TestReadRefusesATamperedCapture(t *testing.T) {
	root := t.TempDir()
	s, err := Capture(root, writeFile(t, `{"kind":"turn","role":"captain","text":"one"}`), "r", "b", "h")
	if err != nil {
		t.Fatal(err)
	}
	body := filepath.Join(root, s.ID, bodyName)
	_ = os.Chmod(body, 0o600)
	if err := os.WriteFile(body, []byte(`{"kind":"turn","role":"captain","text":"two"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Read(); err == nil {
		t.Fatal("tampered capture was read")
	}
}

func TestParseRefusesWhatTheProducerShouldHaveDropped(t *testing.T) {
	for name, body := range map[string]string{
		"assistant role":   `{"kind":"turn","role":"assistant","text":"I propose X"}`,
		"tool kind":        `{"kind":"tool_result","text":"output"}`,
		"unknown field":    `{"kind":"turn","role":"captain","text":"x","speaker":"y"}`,
		"empty text":       `{"kind":"turn","role":"captain","text":"  "}`,
		"bad timestamp":    `{"kind":"turn","role":"captain","text":"x","at":"yesterday"}`,
		"late provenance":  "{\"kind\":\"turn\",\"role\":\"captain\",\"text\":\"x\"}\n{\"kind\":\"provenance\"}",
		"not json":         `role=captain text=x`,
		"invalid encoding": "{\"kind\":\"turn\",\"role\":\"captain\",\"text\":\"\xff\"}",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(body)); err == nil {
				t.Fatalf("Parse accepted %q", body)
			}
		})
	}
}

func TestCaptureRefusesARelativeOrOversizedSource(t *testing.T) {
	if _, err := Capture(t.TempDir(), "conv.jsonl", "r", "b", "h"); err == nil {
		t.Fatal("relative path accepted")
	}
	big := writeFile(t, `{"kind":"turn","role":"captain","text":"`+strings.Repeat("a", MaxFileBytes)+`"}`)
	if _, err := Capture(t.TempDir(), big, "r", "b", "h"); err == nil {
		t.Fatal("oversized conversation accepted")
	}
}
