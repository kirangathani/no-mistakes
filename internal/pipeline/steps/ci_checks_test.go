package steps

import (
	"encoding/json"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/scm"
)

func TestAllChecksPassedFailsClosed(t *testing.T) {
	tests := []struct {
		name  string
		check scm.Check
		ready bool
	}{
		{name: "pass", check: scm.Check{Bucket: scm.CheckBucketPass}, ready: true},
		{name: "skip", check: scm.Check{Bucket: scm.CheckBucketSkip}, ready: true},
		{name: "pending", check: scm.Check{Bucket: scm.CheckBucketPending}},
		{name: "failure", check: scm.Check{Bucket: scm.CheckBucketFail}},
		{name: "cancel", check: scm.Check{Bucket: scm.CheckBucketCancel}},
		{name: "unknown", check: scm.Check{}, ready: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checks := []scm.Check{tt.check}
			if got := allChecksPassed(checks); got != tt.ready {
				t.Fatalf("allChecksPassed() = %v, want %v", got, tt.ready)
			}
			if !tt.ready && !hasUnresolvedChecks(checks) && tt.check.Bucket != scm.CheckBucketFail {
				t.Fatal("non-ready check must be unresolved or failing")
			}
		})
	}
	if allChecksPassed(nil) {
		t.Fatal("empty checks must not pass")
	}
}

func TestCITimeoutFindingsPreserveSameNamedCheckIdentity(t *testing.T) {
	t.Parallel()

	checks := []scm.Check{
		{Name: "build", ProviderID: "github-check-run:41", Bucket: scm.CheckBucketFail},
		{Name: "build", ProviderID: "github-check-run:42", Bucket: scm.CheckBucketFail},
		{Name: "deploy", ProviderID: "github-check-run:43", Bucket: scm.CheckBucketPending},
	}
	targets := terminalCheckTargetsForNames(checks, []string{"build"})
	outcome := ciFailureOutcome(targets, false, "timed out")
	var findings Findings
	if err := json.Unmarshal([]byte(outcome.Findings), &findings); err != nil {
		t.Fatal(err)
	}
	if len(findings.Items) != 2 || findings.Items[0].CheckID != "github-check-run:41" || findings.Items[1].CheckID != "github-check-run:42" {
		t.Fatalf("timeout findings = %+v, want exact identities for both same-named failures", findings.Items)
	}
}
