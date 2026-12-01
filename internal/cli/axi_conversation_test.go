package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/conversation"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/paths"
	"github.com/spf13/cobra"
)

func conversationCmd(t *testing.T, path string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.Flags().String("conversation", "", "")
	if err := cmd.Flags().Set("conversation", path); err != nil {
		t.Fatal(err)
	}
	return cmd, &out
}

// A conversation the intent step cannot read must stop the run before the
// push, not reach the pipeline as a silent no-conversation run.
func TestAxiRunConversationRefusesAnUnparseableFileBeforePushing(t *testing.T) {
	launched := olderDaemonFixture(t, nil)
	writeGlobalConfig(t, "intent:\n  publish_intent: true\n")
	bad := filepath.Join(t.TempDir(), "conv.jsonl")
	if err := os.WriteFile(bad, []byte(`{"kind":"turn","role":"assistant","text":"I propose"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, out := conversationCmd(t, bad)
	if err := runAxiRunWithLaunchProof(cmd, false, nil, "goal", "", false, "", "", defaultAxiWait); err == nil {
		t.Fatalf("an assistant-role conversation was accepted:\n%s", out)
	}
	if !strings.Contains(out.String(), "--conversation") || len(*launched) != 0 {
		t.Fatalf("output %q, launched %v", out.String(), *launched)
	}
}

func TestAxiRunConversationIsCapturedForTheSubmittedHead(t *testing.T) {
	olderDaemonFixture(t, nil)
	writeGlobalConfig(t, "intent:\n  publish_intent: true\n")
	good := filepath.Join(t.TempDir(), "conv.jsonl")
	if err := os.WriteFile(good, []byte(`{"kind":"turn","role":"captain","text":"Also the CLI door."}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, out := conversationCmd(t, good)
	_ = runAxiRunWithLaunchProof(cmd, false, nil, "goal", "", false, "", "", defaultAxiWait)
	p, err := paths.New()
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repos, err := database.GetRepos()
	if err != nil || len(repos) != 1 {
		t.Fatalf("repos = %v, %v", repos, err)
	}
	head := strings.TrimSpace(cliGit(t, ".", "rev-parse", "HEAD"))
	snap, err := conversation.Latest(p.ConversationsDir(), repos[0].ID, "feature/omit", head)
	if err != nil || snap == nil || snap.Turns != 1 {
		t.Fatalf("capture = %+v, %v\n%s", snap, err, out)
	}
}
