package steps

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/scm"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// pollInterval returns the polling interval based on elapsed time since CI monitoring started.
// 30s for first 5min, 60s for 5-15min, 120s after.
func pollInterval(elapsed time.Duration) time.Duration {
	switch {
	case elapsed < 5*time.Minute:
		return 30 * time.Second
	case elapsed < 15*time.Minute:
		return 60 * time.Second
	default:
		return 120 * time.Second
	}
}

// hasFailingChecks returns true if any CI check is in the fail bucket.
func hasFailingChecks(checks []scm.Check) bool {
	for _, c := range checks {
		if c.Failing() {
			return true
		}
	}
	return false
}

// hasPendingChecks returns true if any CI check is still running or queued.
func hasPendingChecks(checks []scm.Check) bool {
	for _, c := range checks {
		if c.Pending() {
			return true
		}
	}
	return false
}

// hasExecutingPendingChecks returns true if any CI check is still running or
// queued on its own. A check the provider holds for maintainer approval is
// pending but will not finish without a human, so it never defers escalation
// of the other checks' failures.
func hasExecutingPendingChecks(checks []scm.Check) bool {
	for _, c := range checks {
		if c.Pending() && !c.AwaitingApproval {
			return true
		}
	}
	return false
}

func hasAwaitingApprovalChecks(checks []scm.Check) bool {
	for _, c := range checks {
		if c.AwaitingApproval && c.Pending() {
			return true
		}
	}
	return false
}

func hasUnresolvedChecks(checks []scm.Check) bool {
	for _, c := range checks {
		switch c.Bucket {
		case scm.CheckBucketPass, scm.CheckBucketFail, scm.CheckBucketSkip:
		default:
			return true
		}
	}
	return false
}

func allChecksPassed(checks []scm.Check) bool {
	if len(checks) == 0 {
		return false
	}
	for _, c := range checks {
		if c.Bucket != scm.CheckBucketPass && c.Bucket != scm.CheckBucketSkip {
			return false
		}
	}
	return true
}

// failingCheckNames returns the names of failing checks.
func failingCheckNames(checks []scm.Check) []string {
	var names []string
	for _, c := range checks {
		if c.Failing() {
			names = append(names, c.Name)
		}
	}
	return names
}

// unresolvedCheckNames returns "name (bucket)" for every check that does not
// count toward allChecksPassed - i.e. everything but CheckBucketPass and
// CheckBucketSkip. Unlike failingCheckNames, this also surfaces pending,
// cancelled, and any other non-terminal-pass bucket, so a caller reporting an
// approval override can name pending/unknown checks, not just failing ones.
func unresolvedCheckNames(checks []scm.Check) []string {
	var names []string
	for _, c := range checks {
		if c.Bucket == scm.CheckBucketPass || c.Bucket == scm.CheckBucketSkip {
			continue
		}
		names = append(names, fmt.Sprintf("%s (%s)", c.Name, c.Bucket))
	}
	return names
}

// ciFailureOutcome parks the step over issues that are still present when
// the idle timeout ends monitoring. Nothing here is a fresh observation the
// executor could act on, so every item is ask-user.
func ciFailureOutcome(failing []scm.CheckTarget, mergeConflict bool, summary string) *pipeline.StepOutcome {
	findings := Findings{Summary: summary}
	for _, target := range failing {
		findings.Items = append(findings.Items, Finding{
			Severity:    "warning",
			Description: fmt.Sprintf("CI check failing: %s", target.Name),
			Action:      types.ActionAskUser,
			Category:    types.FindingCategoryCICheck,
			Check:       target.Name,
			CheckID:     target.ProviderID,
		})
	}
	if mergeConflict {
		findings.Items = append(findings.Items, Finding{
			Severity:    "warning",
			Description: "PR has merge conflicts with the base branch",
			Action:      types.ActionAskUser,
			Category:    types.FindingCategoryCIMergeConflict,
		})
	}
	findingsJSON, _ := json.Marshal(findings)
	return &pipeline.StepOutcome{
		NeedsApproval: true,
		Findings:      string(findingsJSON),
	}
}

// consecutiveCheckErrorLimit bounds consecutive GetChecks failures before the
// CI step parks at an ask-user gate. At the default 30s poll this is ~3 minutes
// of a provider read that keeps failing, making a broken gh (e.g. < v2.50, which
// rejects `gh pr checks --json`) an actionable stop instead of an invisible
// spin to ci_timeout.
const consecutiveCheckErrorLimit = 6

// ConsecutiveCheckErrorLimit is the parked-after-N-failures bound. Tests in
// other packages share this so they cannot drift from the monitor's gate.
func ConsecutiveCheckErrorLimit() int { return consecutiveCheckErrorLimit }

func terminalCheckTargetsForNames(checks []scm.Check, names []string) []scm.CheckTarget {
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	var targets []scm.CheckTarget
	for _, check := range checks {
		if wanted[check.Name] && checkFailedTerminally(check) {
			targets = append(targets, scm.CheckTarget{Name: check.Name, ProviderID: check.ProviderID})
		}
	}
	return targets
}

func ciCheckReadFailureOutcome(err error) *pipeline.StepOutcome {
	findings := Findings{
		Summary: "CI checks could not be read from the provider",
		Items: []Finding{{
			Severity:    "warning",
			Description: fmt.Sprintf("CI checks could not be read from the provider: %v. Verify that the provider CLI or credentials are installed, authenticated, and support the required check-reading command. For GitHub errors involving 'pr checks --json', gh >= 2.50 is required.", err),
			Action:      types.ActionAskUser,
		}},
	}
	findingsJSON, _ := json.Marshal(findings)
	return &pipeline.StepOutcome{
		NeedsApproval: true,
		Findings:      string(findingsJSON),
	}
}

func ciMergeabilityOutcome(summary, description string) *pipeline.StepOutcome {
	findings := Findings{
		Summary: summary,
		Items: []Finding{{
			Severity:    "warning",
			Description: description,
			Action:      types.ActionAskUser,
		}},
	}
	findingsJSON, _ := json.Marshal(findings)
	return &pipeline.StepOutcome{
		NeedsApproval: true,
		Findings:      string(findingsJSON),
	}
}

func ciMonitoringTimeoutOutcome() *pipeline.StepOutcome {
	findings := Findings{
		Summary: "CI monitoring timed out before PR was merged or closed",
		Items: []Finding{{
			Severity:    "warning",
			Description: "PR was still open when CI monitoring timed out",
			Action:      types.ActionAskUser,
		}},
	}
	findingsJSON, _ := json.Marshal(findings)
	return &pipeline.StepOutcome{
		NeedsApproval: true,
		Findings:      string(findingsJSON),
	}
}
