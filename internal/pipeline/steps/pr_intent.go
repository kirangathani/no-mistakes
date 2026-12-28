package steps

import (
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

// publicPRIntent returns the intent text published on the PR body, or "" when
// publication is suppressed. It is the single publication gate: every PR-body
// render path (ordinary drafting, fallback content, and template appendix)
// goes through it, so caller-side omission and the repository's trusted
// policy compose here and nowhere else.
//
// The control is tighten-only in both directions:
//
//   - The repository's trusted pr.publish_intent (default true) is the
//     ceiling. A caller can never publish intent on a repository whose
//     trusted config disabled it.
//   - The caller-side decision recorded on the run (runs.omit_intent: the
//     axi run --no-publish-intent flag, or the operator's global
//     intent.publish_intent: false default, folded together at run start)
//     can only remove the section, never restore it.
//
// The repository policy never touches the intent that reaches step prompts.
// The caller-side omission is different: it also WITHHOLDS the intent from the
// PR-drafting turns (prDraftIntentPromptSection), because a PR title or body
// drafted with the intent in context can paraphrase it into the public text,
// and there is deliberately no output filter or prose scanner to catch that.
// Review, test, document, lint, and CI-fix prompts keep the full intent
// under either signal.
func publicPRIntent(sctx *pipeline.StepContext) string {
	if sctx != nil && sctx.Config != nil && !sctx.Config.PR.PublishesIntent() {
		return ""
	}
	if runOmitsIntent(sctx) {
		return ""
	}
	cleaned := cleanedUserIntent(sctx)
	list := prDecisionsSection(sctx)
	if cleaned == "" {
		return list
	}
	if list == "" {
		return cleaned
	}
	return cleaned + "\n\n" + list
}

// maxPRDecisionsBytes bounds the PR body's decisions list; the run keeps the
// whole list (`axi decisions` prints the additions).
const maxPRDecisionsBytes = 16000

// prDecisionsSection renders the run's whole decisions list under the task
// text, each decision word for word (sanitized like the intent), each one the
// intent step found in the conversation marked with the turn's words. It rides
// publicPRIntent, so it is published exactly when the intent would be.
func prDecisionsSection(sctx *pipeline.StepContext) string {
	if sctx == nil || sctx.Decisions == nil || len(sctx.Decisions.Items) == 0 {
		return ""
	}
	supersededBy := sctx.Decisions.SupersededBy()
	var b strings.Builder
	b.WriteString("### Decisions\n\n" + strings.TrimSpace(laterStandsRule) + "\n\n")
	for _, d := range sctx.Decisions.Items {
		fmt.Fprintf(&b, "- `%s` (%s) %s\n", strings.ReplaceAll(oneLine(cleanIntentText(d.Key)), "`", "'"), decisionMeta(d, supersededBy), oneLine(cleanIntentText(d.Text)))
	}
	body := strings.TrimRight(b.String(), "\n")
	if len(body) > maxPRDecisionsBytes {
		body = truncateTextAtLineBoundary(body, maxPRDecisionsBytes-200, "\n(truncated; `no-mistakes axi decisions` prints the decisions the intent step added)")
	}
	return body
}

// runOmitsIntent reports whether this run was started with the caller-side,
// tighten-only request to keep the generated Intent section out of the PR
// body. The decision is stamped on the run row at start, so it survives
// daemon restarts and reruns.
func runOmitsIntent(sctx *pipeline.StepContext) bool {
	return sctx != nil && sctx.Run != nil && sctx.Run.OmitIntent
}

// prDraftIntentPromptSection is the intent section for the PR-drafting turns
// (ordinary narrative, title-only fallback, and repository-template
// narrative). Under the caller-side omission it is empty, so those turns
// draft from the diff and commit messages only and no intent text can reach
// the public PR through a paraphrase. Every other step prompt keeps
// userIntentPromptSection unchanged.
func prDraftIntentPromptSection(sctx *pipeline.StepContext) string {
	if runOmitsIntent(sctx) {
		return ""
	}
	return userIntentPromptSection(sctx)
}
