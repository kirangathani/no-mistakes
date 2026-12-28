package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The signer is firstmate's bin/fm-ci-waiver.sh; this recomputes its payload
// independently so a drift in scripts/ci-waiver-verify.sh fails here.
func ciWaiverSig(secret, id, sha string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("fm-ci-waiver.v1\n" + id + "\n" + sha))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestCIWaiverVerify(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the verifier runs only on ubuntu-latest")
	}
	for _, tool := range []string{"bash", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
	const (
		secret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		head   = "1111111111111111111111111111111111111111"
		other  = "2222222222222222222222222222222222222222"
	)
	line := func(id, sha, sig string) string { return "fm-ci-waiver: v1 " + id + " " + sha + " " + sig }
	valid := line("nm-task", head, ciWaiverSig(secret, "nm-task", head))
	marker := filepath.Join(t.TempDir(), "pwned")

	cases := []struct {
		name, claim, secret, head, want string
	}{
		{"valid", "Summary\n\n" + valid + "\n", secret, head, "true"},
		{"valid with CRLF and indent", "Summary\r\n  " + valid + "\r\n", secret, head, "true"},
		{"valid beside a stale line", line("nm-task", other, ciWaiverSig(secret, "nm-task", other)) + "\n" + valid, secret, head, "true"},
		{"no line", "Summary only", secret, head, "false"},
		{"wrong commit", line("nm-task", other, ciWaiverSig(secret, "nm-task", other)), secret, head, "false"},
		{"wrong signature", line("nm-task", head, ciWaiverSig("another-key", "nm-task", head)), secret, head, "false"},
		{"signature for another task id", line("nm-other", head, ciWaiverSig(secret, "nm-task", head)), secret, head, "false"},
		{"missing secret", valid, "", head, "false"},
		{"missing head sha", valid, secret, "", "false"},
		{"malformed line", "fm-ci-waiver: v1 nm-task " + head, secret, head, "false"},
		{"hostile text", "$(touch " + marker + ")\n`touch " + marker + "`\n\"; touch " + marker + "; \"\nfm-ci-waiver: v1 $(touch " + marker + ") " + head + " " + ciWaiverSig(secret, "nm-task", head), secret, head, "false"},
		{"hostile text around a valid line", "'$(touch " + marker + ")'\n" + valid + "\n; touch " + marker, secret, head, "true"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "output")
			cmd := exec.Command("bash", "scripts/ci-waiver-verify.sh")
			cmd.Env = append(os.Environ(),
				"FM_CI_WAIVER_SECRET="+tc.secret,
				"FM_CI_WAIVER_CLAIM="+tc.claim,
				"FM_CI_WAIVER_HEAD_SHA="+tc.head,
				"GITHUB_OUTPUT="+output,
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("verifier must exit 0 whatever the verdict: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "waived="+tc.want+"\n") {
				t.Errorf("want waived=%s, got:\n%s", tc.want, out)
			}
			got, err := os.ReadFile(output)
			if err != nil || string(got) != "waived="+tc.want+"\n" {
				t.Errorf("GITHUB_OUTPUT = %q (%v), want waived=%s", got, err, tc.want)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Fatal("claim text was executed")
			}
		})
	}
}

// The waiver gates exactly the expensive jobs, fails toward running them, and
// hands the untrusted PR body to the script only through env.
func TestCIWorkflow_WaiverGatesTheExpensiveJobs(t *testing.T) {
	wf := loadCIWorkflowDoc(t)
	const gate = "${{ !cancelled() && needs.ci-waiver.outputs.waived != 'true' }}"
	for _, name := range []string{"check", "test", "e2e"} {
		job := wf.Jobs[name]
		if job == nil {
			t.Fatalf("CI workflow has no %s job", name)
		}
		if job.Needs != "ci-waiver" || job.If != gate {
			t.Errorf("%s: needs=%v if=%q, want needs=ci-waiver if=%q", name, job.Needs, job.If, gate)
		}
	}
	waiver := wf.Jobs["ci-waiver"]
	if waiver == nil || len(waiver.Steps) != 2 {
		t.Fatal("CI workflow needs a two-step ci-waiver job")
	}
	if ref := waiver.Steps[0].With["ref"]; ref != "${{ github.event.pull_request.base.sha }}" {
		t.Errorf("ci-waiver must check out the base commit, got ref %q", ref)
	}
	verify := waiver.Steps[1]
	if verify.Env["FM_CI_WAIVER_CLAIM"] != "${{ github.event.pull_request.body }}" {
		t.Errorf("PR body must reach the verifier through env, got %q", verify.Env["FM_CI_WAIVER_CLAIM"])
	}
	if strings.Contains(verify.Run, "${{") {
		t.Errorf("verifier run block must interpolate nothing:\n%s", verify.Run)
	}
}
