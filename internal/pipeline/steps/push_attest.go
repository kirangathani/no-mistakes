package steps

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/scm"
)

// errAttestationWriteFailed marks a failure specifically inside
// attestHeadBeforePush (PR discovery or the attestation write itself), as
// opposed to any other publishRunHead failure (review-approved-head
// continuity, the force-push decision, the git push, remote verification,
// the gate mirror, or the durable publication write). The Push step
// propagates whatever publishRunHead returns.
var errAttestationWriteFailed = errors.New("pipeline attestation write failed")

// attestHeadBeforePush writes this run's pipeline attestation for headSHA
// into any existing PR body BEFORE that head is pushed, so no check racing
// the push can ever observe a legitimate head without a matching
// attestation. See publishRunHead for why this ordering - not a post-push
// write - is the fix for the push-then-attest race: every known consumer of
// the shared require-no-mistakes action pins an immutable revision whose
// verifier reads the PR body from the frozen `synchronize` event payload, so
// no post-push write, however fast, can ever land before that payload is
// read. Attesting first means the payload already carries the correct
// attestation for the head it describes.
//
// steps is nil for a CI repair published without revalidation (carry the
// existing attestation's own step statuses forward, since review/test/
// document are deliberately not re-run for that repair - see
// ciRepairContinuityGap) and the run's own current steps for the ordinary
// Push step (which always runs after this run's review/test/document have
// already completed).
//
// It is a no-op - not an error - when: the provider has no supported raw
// content contract;
// the branch is the configured PR base branch (the PR step never manages a
// PR there either, see effectivePRBaseBranch); the SCM host is unavailable
// (matches the PR step's own skip semantics); or no PR exists yet for this
// branch. It never mints an attestation for a PR that was not raised through
// no-mistakes - restampPRAttestationWithSteps already enforces that. Any
// other failure (PR discovery errors, or a discoverable PR whose write does
// not settle) is wrapped in errAttestationWriteFailed and returned.
func attestHeadBeforePush(sctx *pipeline.StepContext, headSHA string, steps []*db.StepResult) error {
	provider := resolvedProvider(sctx)
	if !supportsPRTemplates(provider) {
		return nil
	}
	branch := strings.TrimPrefix(sctx.Run.Branch, "refs/heads/")
	if branch == effectivePRBaseBranch(sctx) {
		return nil
	}
	host, reason := buildHost(sctx, provider)
	if host == nil {
		if sctx.Log != nil && strings.TrimSpace(reason) != "" {
			sctx.Log(fmt.Sprintf("skipping attestation write: %s", reason))
		}
		return nil
	}
	if err := host.Available(sctx.Ctx); err != nil {
		if sctx.Log != nil {
			sctx.Log(fmt.Sprintf("skipping attestation write: %v", err))
		}
		return nil
	}
	discovered, err := host.FindPR(sctx.Ctx, branch, "")
	if err != nil {
		return fmt.Errorf("%w: find pull request: %v", errAttestationWriteFailed, err)
	}
	pr, err := bindExistingPR(sctx, host, discovered)
	if err != nil {
		return fmt.Errorf("%w: resolve pull request: %v", errAttestationWriteFailed, err)
	}
	if pr == nil {
		return nil
	}
	if err := restampPRAttestationWithSteps(sctx.Ctx, host, pr, headSHA, steps, sctx.Log, attestationPolicyFrom(sctx)); err != nil {
		return fmt.Errorf("%w: %v", errAttestationWriteFailed, err)
	}
	return nil
}

func attestationPolicyFrom(sctx *pipeline.StepContext) pipelineAttestationPolicy {
	policy := pipelineAttestationPolicy{}
	if sctx != nil && sctx.Config != nil {
		policy.AllowTestCommandOverride = strings.TrimSpace(sctx.Config.Test.AllowApproveOverFailure)
	}
	return policy
}

// restampPRAttestationWithSteps is restampPRAttestation with an explicit step
// list and the current trusted attestation policy. A nil steps keeps whatever
// statuses the existing attestation already carried; a non-nil steps replaces
// them outright. allow_test_command_override always comes from policy, never
// from the previous attestation. See attestHeadBeforePush for why a caller
// picks one steps argument over the other.
func restampPRAttestationWithSteps(ctx context.Context, host scm.Host, pr *scm.PR, newHeadSHA string, steps []*db.StepResult, logfn func(string), policy pipelineAttestationPolicy) error {
	reader, ok := host.(scm.PRContentReader)
	if !ok || pr == nil {
		if logfn != nil && !ok {
			logfn("skipping attestation rebind: SCM host cannot read PR content")
		}
		return nil
	}
	const attempts = 3
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		content, err := reader.GetPRContent(ctx, pr)
		if err == nil {
			updated, rebound, rebindErr := rebindOwnedPRAttestation(content.Body, newHeadSHA, steps, policy)
			if rebindErr != nil {
				return fmt.Errorf("rebind PR appendix: %w", rebindErr)
			}
			// Azure's adapter clamps ordinary descriptions. Owned writes must
			// fail before that boundary can cut off author text or the digest.
			if rebound && hasPRAppendixMarkers(updated) {
				if err := validateOwnedPRBudget(updated, scm.MaxPRBodyChars(host.Provider())); err != nil {
					return err
				}
			}
			if !rebound || updated == content.Body {
				return nil
			}

			// UpdatePR replaces the complete body; this is not an atomic
			// marker-only edit. Confirm that the body is still the version we
			// prepared before writing it. If someone edited it meanwhile, retry
			// from their version instead of overwriting their changes.
			latest, readErr := reader.GetPRContent(ctx, pr)
			switch {
			case readErr != nil:
				err = readErr
			case latest.Body != content.Body:
				err = errors.New("pull request body changed while preparing attestation update")
			default:
				// Do not send title: a body-only write leaves a concurrent title
				// edit untouched.
				_, err = host.UpdatePR(ctx, pr, scm.PRContent{Body: updated})
			}
		}
		if err == nil {
			if logfn != nil {
				logfn(fmt.Sprintf("rebound pipeline attestation to %s", shortObjectID(newHeadSHA)))
			}
			return nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if logfn != nil && attempt < attempts {
			logfn(fmt.Sprintf("attestation rebind attempt %d/%d failed: %v; retrying", attempt, attempts, err))
		}
	}
	return fmt.Errorf("attestation rebind failed after %d attempts: %w", attempts, lastErr)
}
