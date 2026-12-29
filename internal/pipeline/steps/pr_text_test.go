package steps

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

const whatChanged = "## What Changed\n\n- the Merge step merges the base"

// Every rule refuses with its name, and nothing is rewritten: a text that
// passes is returned as sent.
func TestValidatePRText_RefusesNamingTheRule(t *testing.T) {
	t.Parallel()
	home, _ := os.UserHomeDir()
	for name, tc := range map[string]struct {
		title, body, want string
		cfg               *config.Config
	}{
		"ok":               {title: "feat(pipeline): merge the base", body: whatChanged},
		"not conventional": {title: "Merge the base", body: whatChanged, want: "conventional commit"},
		"two lines":        {title: "feat: a\nb", body: whatChanged, want: "one line"},
		"no heading":       {title: "feat: a", body: "- bullet", want: "## What Changed"},
		"generated":        {title: "feat: a", body: whatChanged + "\n\n## Risk Assessment\n\nlow", want: "Risk Assessment"},
		"home path":        {title: "feat: a", body: whatChanged + "\n- see " + filepath.Join(home, "x"), want: "home-directory"},
		"credential":       {title: "feat: a", body: whatChanged + "\n- https://user:secret@example.com/r.git", want: "credential"},
		"json":             {title: "feat: a", body: `{"body":"## What Changed"}`, want: "JSON"},
		"formatted bare":   {title: "merge the base", body: whatChanged, cfg: &config.Config{PR: config.PR{TitleFormat: "{title}"}}},
	} {
		err := ValidatePRText(tc.cfg, "refs/heads/feature", "", tc.title, tc.body)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: refused: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to name %q", name, err, tc.want)
		}
	}
}

func codingAgentPRContext(t *testing.T, ag *mockAgent) (*pipeline.StepContext, string) {
	t.Helper()
	dir, baseSHA, headSHA := setupGitRepo(t)
	env, logFile := fakeGH(t, "")
	sctx := newTestContextWithDBRecords(t, ag, dir, baseSHA, headSHA, config.Commands{})
	sctx.Env = env
	sctx.Config.PRTextAuthor = config.PRTextAuthorCodingAgent
	return sctx, logFile
}

// With no text yet the PR step waits for it - parked on the pr-text finding,
// approval refused - and starts no agent.
func TestPRStep_CodingAgentWaitsForTheText(t *testing.T) {
	t.Parallel()
	ag := &mockAgent{name: "test"}
	sctx, _ := codingAgentPRContext(t, ag)
	if err := sctx.DB.RequestPRText(sctx.Run.ID, sctx.Run.RepoID, "feature", sctx.Run.HeadSHA, "digest", "[]"); err != nil {
		t.Fatal(err)
	}
	outcome, err := (&PRStep{}).Execute(sctx)
	if err != nil || outcome == nil || !outcome.NeedsApproval || !pipeline.HasPRTextWait(outcome.Findings) {
		t.Fatalf("outcome = %+v, err = %v, want a PR-text wait", outcome, err)
	}
	if len(ag.calls) != 0 {
		t.Fatalf("an agent ran %d time(s)", len(ag.calls))
	}
	if action, resume, err := (&PRStep{}).ResumeApprovalGate(sctx, outcome.Findings); err != nil || resume {
		t.Fatalf("resumed without text: %v %v %v", action, resume, err)
	}
	if err := sctx.DB.AcceptPRText(sctx.Run.ID, "feat: merge the base", whatChanged, ""); err != nil {
		t.Fatal(err)
	}
	if action, resume, err := (&PRStep{}).ResumeApprovalGate(sctx, outcome.Findings); err != nil || !resume || action != types.ActionRetry {
		t.Fatalf("resume after the text = %v %v %v, want retry", action, resume, err)
	}
}

// Accepted text is published as sent, code adds its sections and the docs
// Document changed, and no PR drafting agent runs.
func TestPRStep_CodingAgentTextIsPublished(t *testing.T) {
	t.Parallel()
	ag := &mockAgent{name: "test", runFn: func(context.Context, agent.RunOpts) (*agent.Result, error) {
		t.Error("the PR drafting agent ran")
		return &agent.Result{}, nil
	}}
	sctx, logFile := codingAgentPRContext(t, ag)
	described := sctx.Run.HeadSHA
	if err := os.WriteFile(filepath.Join(sctx.WorkDir, "README.md"), []byte("docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, sctx.WorkDir, "add", "-A")
	gitCmd(t, sctx.WorkDir, "commit", "-m", "docs")
	sctx.Run.HeadSHA = gitCmd(t, sctx.WorkDir, "rev-parse", "HEAD")
	if err := sctx.DB.RequestPRText(sctx.Run.ID, sctx.Run.RepoID, "feature", described, "digest", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := sctx.DB.AcceptPRText(sctx.Run.ID, "feat: merge the base", whatChanged, ""); err != nil {
		t.Fatal(err)
	}
	if outcome, err := (&PRStep{}).Execute(sctx); err != nil || outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, err = %v", outcome, err)
	}
	log, _ := os.ReadFile(logFile)
	for _, want := range []string{"--title feat: merge the base", "- the Merge step merges the base", "Documentation updated by the Document step: `README.md`"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("gh call lacks %q:\n%s", want, log)
		}
	}
}

// Stored text the PR step's own check refuses reopens the request, and the
// step waits with the rule named.
func TestPRStep_CodingAgentTextBreakingARuleIsRefused(t *testing.T) {
	t.Parallel()
	sctx, _ := codingAgentPRContext(t, &mockAgent{name: "test"})
	if err := sctx.DB.RequestPRText(sctx.Run.ID, sctx.Run.RepoID, "feature", sctx.Run.HeadSHA, "digest", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := sctx.DB.AcceptPRText(sctx.Run.ID, "Not conventional", whatChanged, ""); err != nil {
		t.Fatal(err)
	}
	outcome, err := (&PRStep{}).Execute(sctx)
	if err != nil || outcome == nil || !pipeline.HasPRTextWait(outcome.Findings) || !strings.Contains(outcome.Findings, "conventional commit") {
		t.Fatalf("outcome = %+v, err = %v", outcome, err)
	}
	if text, _ := sctx.DB.GetRunPRText(sctx.Run.ID); text.Accepted() {
		t.Fatal("a refused text stayed accepted")
	}
}

// A run that reaches the PR step with no request recorded (the first write
// failed, or recovery started past Document) records it there and waits, so
// the text `axi pr-text` sends is accepted and releases the step.
func TestPRStep_CodingAgentRecordsAMissingRequest(t *testing.T) {
	t.Parallel()
	sctx, _ := codingAgentPRContext(t, &mockAgent{name: "test"})
	outcome, err := (&PRStep{}).Execute(sctx)
	if err != nil || outcome == nil || !pipeline.HasPRTextWait(outcome.Findings) {
		t.Fatalf("outcome = %+v, err = %v, want a PR-text wait", outcome, err)
	}
	text, err := sctx.DB.GetRunPRText(sctx.Run.ID)
	if err != nil || text == nil || text.Accepted() || text.DescribedHead != sctx.Run.HeadSHA {
		t.Fatalf("request = %+v, %v, want one recorded for the head", text, err)
	}
	if err := CheckPRText(sctx.Ctx, sctx.Config, sctx.WorkDir, sctx.Run.Branch, "feat: merge the base", whatChanged); err != nil {
		t.Fatal(err)
	}
	if err := sctx.DB.AcceptPRText(sctx.Run.ID, "feat: merge the base", whatChanged, ""); err != nil {
		t.Fatalf("the recorded request does not take the text: %v", err)
	}
	if _, resume, err := (&PRStep{}).ResumeApprovalGate(sctx, outcome.Findings); err != nil || !resume {
		t.Fatalf("the wait did not resume: %v %v", resume, err)
	}
}
