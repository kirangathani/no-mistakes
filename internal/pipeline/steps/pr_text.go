package steps

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/conventional"
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/git"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/safepath"
	"github.com/kunchenguid/no-mistakes/internal/safeurl"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// The coding agent's PR text (global pr_text_author: coding-agent). The run
// asks for it when Document starts (pipeline.requestPRText) and does not
// wait; the coding agent answers with `axi pr-text`; the PR step uses it in
// place of the PR drafting agent's title and narrative, and waits here only
// when it has not arrived. Code still builds every other part of the body.
// Text that breaks a rule is refused with the rule named, never rewritten.

// PRTextFlag is the fixed flag axi prints with the request.
const PRTextFlag = "PR_TEXT_REQUESTED"

func codingAgentWritesPRText(sctx *pipeline.StepContext) bool {
	return sctx != nil && sctx.Config != nil && sctx.Config.PRTextAuthor == config.PRTextAuthorCodingAgent
}

// ValidatePRText applies the PR title and narrative rules to the coding
// agent's text. template is the trusted pr.template content, or "" for an
// ordinary body, whose narrative is the "## What Changed" section.
func ValidatePRText(cfg *config.Config, branch, template, title, body string) error {
	title, body = strings.TrimSpace(title), strings.TrimSpace(body)
	switch {
	case title == "":
		return fmt.Errorf("the title is empty")
	case strings.ContainsAny(title, "\r\n"):
		return fmt.Errorf("the title must be one line")
	case body == "":
		return fmt.Errorf("the description is empty")
	case !utf8.ValidString(title) || !utf8.ValidString(body) || strings.ContainsRune(title+body, 0):
		return fmt.Errorf("the text must be valid UTF-8 without NUL bytes")
	case len(body) > maxPullRequestBodyBytes:
		return fmt.Errorf("the description is %d bytes; the limit is %d", len(body), maxPullRequestBodyBytes)
	}
	if cfg == nil || cfg.PR.TitleFormat == "" {
		if !conventional.IsTitle(title) {
			return fmt.Errorf("the title must use conventional commit format, \"type(scope): description\" or \"type: description\", with type one of feat, fix, docs, style, refactor, perf, test, build, ci, chore, revert")
		}
	} else if _, err := renderPRTitle(&pipeline.StepContext{Config: cfg, Run: &db.Run{Branch: branch}}, title); err != nil {
		return fmt.Errorf("the title does not fit pr.title_format: %v", err)
	}
	if safepath.RedactText(title) != title || safepath.RedactText(body) != body {
		return fmt.Errorf("the text names a local home-directory path; describe it relative to the repository")
	}
	if safeurl.RedactText(title) != title || safeurl.RedactText(body) != body {
		return fmt.Errorf("the text contains a credential or a credential-bearing URL")
	}
	if unwrapNestedPRBody(body) != body {
		return fmt.Errorf("the description must be plain Markdown, not JSON")
	}
	if hasPRAppendixMarkers(body) || neutralizeAttestationMarkers(body) != body {
		return fmt.Errorf("the description must not contain no-mistakes publication markers")
	}
	if template != "" {
		if err := validateTemplateStructure(template, body); err != nil {
			return fmt.Errorf("the description does not follow pr.template: %v", err)
		}
		return nil
	}
	if stripGeneratedSections(body) != body {
		return fmt.Errorf("the description must not contain Intent, Risk Assessment, Testing or Pipeline sections; code adds those")
	}
	if !strings.HasPrefix(body, "## What Changed") {
		return fmt.Errorf("the description must be the \"## What Changed\" section, starting with that heading")
	}
	return nil
}

// CheckPRText is ValidatePRText as the daemon applies it when the coding
// agent sends the text, loading the trusted pr.template from workDir.
func CheckPRText(ctx context.Context, cfg *config.Config, workDir, branch, title, body string) error {
	template := ""
	if cfg != nil && cfg.PR.Template != "" {
		var err error
		if template, err = loadPRTemplate(ctx, workDir, cfg.TrustedConfigSHA, cfg.PR.Template); err != nil {
			return fmt.Errorf("read pr.template to check the text: %w", err)
		}
	}
	return ValidatePRText(cfg, branch, template, title, body)
}

// PRTextProtocol is the short protocol printed with the request.
func PRTextProtocol() []string {
	return []string{
		PRTextFlag + ": Review passed and Document is running. Write the PR title and the description of the reviewed code (the files in pr_text_request.files): the \"## What Changed\" section, that heading then 1-3 short bullets on what the code and behaviour change - or, when the repository sets pr.template, that template's narrative with every top-level # heading in order. Code adds Intent, Risk, Testing, decisions, the attestation, and the docs Document changed.",
		"The title follows the repository's rule: conventional commit (`type(scope): description`), or the bare title when pr.title_format is set. No home-directory paths, credentials, JSON, or Intent/Risk/Testing/Pipeline sections.",
		"Then run `no-mistakes axi pr-text --title \"<title>\" --body-file <markdown file kept outside the repository>` and `no-mistakes axi run` to reattach. Text that breaks a rule is refused with the rule named; send it again fixed. The run waits for it only at the PR step.",
	}
}

// prTextWaitOutcome parks the PR step until the text arrives; reason names
// a refusal, or is "" while nothing was sent.
func prTextWaitOutcome(reason string) *pipeline.StepOutcome {
	desc := "waiting for the PR text: the coding agent sends it with `no-mistakes axi pr-text --title ... --body-file ...`; the step goes on by itself once it arrives"
	if reason != "" {
		desc = "the PR text was refused: " + reason + "; send it again fixed with `no-mistakes axi pr-text`"
	}
	findingsJSON, _ := json.Marshal(Findings{
		Items:   []Finding{{ID: pipeline.PRTextFindingID, Severity: "warning", Action: types.ActionAskUser, Description: desc}},
		Summary: "waiting for PR text",
	})
	return &pipeline.StepOutcome{NeedsApproval: true, Findings: string(findingsJSON)}
}

// codingAgentPRText returns the run's accepted text, re-checked against the
// rules the PR step can see (pr.template, the provider's body cap), or the
// outcome that parks the step until it arrives.
func codingAgentPRText(sctx *pipeline.StepContext, template string, bodyLimit int) (*db.RunPRText, *pipeline.StepOutcome, error) {
	// The request is normally recorded as the run entered Document; record it
	// now when it is missing, so `axi pr-text` accepts the text this step
	// waits for. It describes the reviewed head, before Document's commit.
	described := sctx.Run.HeadSHA
	if stored, err := sctx.DB.GetRun(sctx.Run.ID); err == nil && stored != nil && stored.ReviewApprovedHeadSHA != nil && *stored.ReviewApprovedHeadSHA != "" {
		described = *stored.ReviewApprovedHeadSHA
	}
	text, err := pipeline.RecordPRTextRequest(sctx.Ctx, sctx.DB, sctx.Run, sctx.WorkDir, described)
	if err != nil {
		return nil, nil, fmt.Errorf("record the PR text request: %w", err)
	}
	if !text.Accepted() {
		sctx.Log("waiting for the coding agent's PR text")
		return nil, prTextWaitOutcome(""), nil
	}
	reason := ""
	if err := ValidatePRText(sctx.Config, sctx.Run.Branch, template, text.Title, text.Body); err != nil {
		reason = err.Error()
	} else if bodyLimit > 0 && len([]rune(text.Body)) > bodyLimit {
		reason = fmt.Sprintf("the description is %d characters; this host caps the whole PR description at %d", len([]rune(text.Body)), bodyLimit)
	}
	if reason != "" {
		if err := sctx.DB.RefusePRText(sctx.Run.ID); err != nil {
			return nil, nil, err
		}
		sctx.Log("refused the PR text: " + reason)
		return nil, prTextWaitOutcome(reason), nil
	}
	return text, nil, nil
}

// codingAgentPRContent is the accepted text as PR content, with the docs
// Document changed after the text was written listed by code.
func codingAgentPRContent(sctx *pipeline.StepContext) (prContent, error) {
	text, err := sctx.DB.GetRunPRText(sctx.Run.ID)
	if err != nil {
		return prContent{}, err
	}
	if !text.Accepted() {
		return prContent{}, fmt.Errorf("the coding agent's PR text is not accepted")
	}
	title, err := renderPRTitle(sctx, strings.TrimSpace(text.Title))
	if err != nil {
		return prContent{}, err
	}
	body := strings.TrimSpace(text.Body)
	if docs := documentChangedFiles(sctx.Ctx, sctx.WorkDir, text.DescribedHead, sctx.Run.HeadSHA); len(docs) > 0 {
		body += "\n\nDocumentation updated by the Document step: `" + strings.Join(docs, "`, `") + "`"
	}
	return prContent{Title: title, Body: body}, nil
}

func documentChangedFiles(ctx context.Context, dir, from, to string) []string {
	if from == "" || to == "" || from == to {
		return nil
	}
	out, err := git.Run(ctx, dir, "diff", "--name-only", from+".."+to)
	if err != nil {
		return nil
	}
	var files []string
	for _, f := range strings.Split(out, "\n") {
		if f = strings.TrimSpace(f); f != "" {
			files = append(files, f)
		}
	}
	return files
}

// ResumeApprovalGate releases a PR step waiting for the text once it has
// been accepted: the step runs again and uses it.
func (s *PRStep) ResumeApprovalGate(sctx *pipeline.StepContext, findingsJSON string) (types.ApprovalAction, bool, error) {
	if !pipeline.HasPRTextWait(findingsJSON) || sctx == nil || sctx.DB == nil || sctx.Run == nil {
		return "", false, nil
	}
	text, err := sctx.DB.GetRunPRText(sctx.Run.ID)
	if err != nil {
		return "", false, err
	}
	if !text.Accepted() {
		return "", false, nil
	}
	return types.ActionRetry, true, nil
}
