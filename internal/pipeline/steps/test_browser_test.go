package steps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

func passedRecord(file string, sources ...string) *browserTestRecord {
	return &browserTestRecord{File: file, Status: browserTestPassed, Complete: true, Sources: sources, Run: "prev"}
}

// NM-D3: the selection rules and every fail-safe that re-runs all tests.
func TestSelectBrowserTests(t *testing.T) {
	t.Parallel()
	prev := &browserCoverage{
		Startup: []string{"src/server.ts"},
		Tests: map[string]*browserTestRecord{
			"e2e/a.browser.mjs::t1": passedRecord("e2e/a.browser.mjs", "src/a.ts"),
			"e2e/b.browser.mjs::t2": passedRecord("e2e/b.browser.mjs", "src/b.ts"),
			"e2e/b.browser.mjs::t3": passedRecord("e2e/b.browser.mjs", "src/b.ts", "src/c.ts"),
		},
	}
	current := []plannedTest{
		{"e2e/a.browser.mjs::t1", "e2e/a.browser.mjs"},
		{"e2e/b.browser.mjs::t2", "e2e/b.browser.mjs"},
		{"e2e/b.browser.mjs::t3", "e2e/b.browser.mjs"},
	}
	for _, tc := range []struct {
		name    string
		prev    *browserCoverage
		current []plannedTest
		product []string
		all     bool
		ids     []string
	}{
		{"no map", nil, current, []string{"src/c.ts"}, true, nil},
		{"no listing", prev, nil, []string{"src/c.ts"}, true, nil},
		{"executed source", prev, current, []string{"src/c.ts"}, false, []string{"e2e/b.browser.mjs::t3"}},
		{"shared source", prev, current, []string{"src/a.ts", "src/c.ts"}, false, []string{"e2e/a.browser.mjs::t1", "e2e/b.browser.mjs::t3"}},
		{"changed test file", prev, current, []string{"e2e/b.browser.mjs"}, false, []string{"e2e/b.browser.mjs::t2", "e2e/b.browser.mjs::t3"}},
		{"stylesheet", prev, current, []string{"src/c.ts", "app.css"}, true, nil},
		{"migration", prev, current, []string{"supabase/migrations/1.sql"}, true, nil},
		{"lockfile", prev, current, []string{"pnpm-lock.yaml"}, true, nil},
		{"start-up source", prev, current, []string{"src/server.ts"}, true, nil},
		{"never executed", prev, current, []string{"src/unused.ts"}, true, nil},
		{"helper of the suite", prev, current, []string{"e2e/lib/helpers.mjs"}, true, nil},
		{"unit test file", prev, current, []string{"src/a.test.ts"}, false, nil},
		{"types only", prev, current, []string{"src/types.d.ts"}, false, nil},
		{"every test affected", prev, current, []string{"src/a.ts", "src/b.ts"}, true, nil},
		{"new test", prev, append(slices.Clone(current), plannedTest{"e2e/c.browser.mjs::t4", "e2e/c.browser.mjs"}), []string{"e2e/c.browser.mjs"}, false, []string{"e2e/c.browser.mjs::t4"}},
		{"removed test file", prev, current[:1], []string{"e2e/b.browser.mjs"}, false, nil},
	} {
		got := selectBrowserTests(tc.prev, tc.current, tc.product)
		if got.all != tc.all || !slices.Equal(got.ids, tc.ids) || got.reason == "" {
			t.Errorf("%s: selection = %+v, want all=%v ids=%v", tc.name, got, tc.all, tc.ids)
		}
	}

	// A test without a clean, complete pass always runs.
	for _, rec := range []*browserTestRecord{
		{File: "e2e/a.browser.mjs", Status: "failed", Complete: true, Sources: []string{"src/a.ts"}},
		{File: "e2e/a.browser.mjs", Status: browserTestPassed, Complete: false, Sources: []string{"src/a.ts"}},
	} {
		p := *prev
		p.Tests = map[string]*browserTestRecord{"e2e/a.browser.mjs::t1": rec, "e2e/b.browser.mjs::t2": prev.Tests["e2e/b.browser.mjs::t2"], "e2e/b.browser.mjs::t3": prev.Tests["e2e/b.browser.mjs::t3"]}
		if got := selectBrowserTests(&p, current, []string{"src/c.ts"}); got.all || !slices.Equal(got.ids, []string{"e2e/a.browser.mjs::t1", "e2e/b.browser.mjs::t3"}) {
			t.Errorf("record %+v: selection = %+v", rec, got)
		}
	}
}

// Paths a harness writes are accepted only repository-relative.
func TestReadCoverageDirDropsUnsafePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRepoFile(t, dir, "plan.json", `{"version":1,"tests":[{"id":"x","file":"e2e/x.mjs"},{"id":"y","file":"/etc/passwd"},{"id":"x","file":"e2e/dup.mjs"}]}`)
	writeRepoFile(t, dir, "tests/x.json", `{"id":"x","file":"e2e/x.mjs","status":"passed","complete":true,"sources":["src/a.ts","../outside.ts","/abs.ts","./src/b.ts","src/a.ts"]}`)
	out := readCoverageDir(dir, "run")
	if !out.planned || len(out.plan) != 1 || out.plan[0].ID != "x" {
		t.Fatalf("plan = %+v", out.plan)
	}
	if got := out.records["x"].Sources; !slices.Equal(got, []string{"src/a.ts", "src/b.ts"}) {
		t.Fatalf("sources = %v", got)
	}
}

// fakeBrowserHarness writes a POSIX harness that implements the contract over
// three tests and returns the command running it.
func fakeBrowserHarness(t *testing.T, log string, extra string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "harness.sh")
	body := `cov="$NO_MISTAKES_COVERAGE_DIR"
all="e2e/a.browser.mjs::t1 e2e/b.browser.mjs::t2 e2e/b.browser.mjs::t3"
file_of() { echo "${1%%::*}"; }
sources_of() { case "$1" in *t1) echo '"src/a.ts"';; *t2) echo '"src/b.ts"';; *t3) echo '"src/b.ts","src/c.ts"';; esac; }
plan() {
  first=1; printf '{"version":1,"tests":[' > "$cov/plan.json"
  for id in $1; do [ $first = 1 ] || printf ',' >> "$cov/plan.json"; first=0; printf '{"id":"%s","file":"%s"}' "$id" "$(file_of $id)" >> "$cov/plan.json"; done
  printf ']}' >> "$cov/plan.json"
}
if [ "$NO_MISTAKES_BROWSER_LIST" = 1 ]; then plan "$all"; exit 0; fi
run="$all"
if [ -n "$NO_MISTAKES_BROWSER_TESTS" ]; then
  want=$(printf '%s' "$NO_MISTAKES_BROWSER_TESTS" | tr '\n' ' '); run=""
  for w in $want; do case "$w" in *::*) run="$run $w";; *) for id in $all; do [ "$(file_of $id)" = "$w" ] && run="$run $id"; done;; esac; done
fi
plan "$run"
printf '{"version":1,"sources":["src/server.ts"]}' > "$cov/startup.json"
mkdir -p "$cov/tests"
n=0
for id in $run; do
  echo "$id" >> "` + log + `"
  if [ "$id" = "$HANG_ID" ] && [ ! -f "$FLAG" ]; then sleep 30; fi
  n=$((n+1)); status=passed
  if [ "$id" = "$FAIL_ID" ]; then status=failed; fi
  printf '{"version":1,"id":"%s","file":"%s","status":"%s","complete":true,"sources":[%s]}' "$id" "$(file_of $id)" "$status" "$(sources_of $id)" > "$cov/tests/.$n.tmp"
  mv "$cov/tests/.$n.tmp" "$cov/tests/$n.json"
done
if [ -n "$FAIL_ID" ]; then exit 1; fi
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return extra + " sh " + script
}

func browserRepo(t *testing.T) (dir, baseSHA, headSHA string) {
	return filesRepo(t, "src/a.ts", "src/b.ts", "src/c.ts", "src/server.ts", "src/unused.ts", "e2e/a.browser.mjs", "e2e/b.browser.mjs", "app.css")
}

func storedCoverage(t *testing.T, sctx *pipeline.StepContext, runID string) *browserCoverage {
	t.Helper()
	raw, err := sctx.DB.GetBrowserCoverage(runID)
	if err != nil || raw == "" {
		t.Fatalf("no coverage map for %s: %v", runID, err)
	}
	var c browserCoverage
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

// A full browser run records the coverage map, and a resumed run re-runs only
// the browser tests that executed what the fix changed, carrying the rest.
func TestTestStep_BrowserCoverageSelectsTheReRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, prevHead := browserRepo(t)
	log := filepath.Join(t.TempDir(), "log")
	full := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, prevHead, config.Commands{TestBrowser: fakeBrowserHarness(t, log, "")})
	if outcome, err := (&TestStep{}).Execute(full); err != nil || outcome.NeedsApproval {
		t.Fatalf("full run = %+v, %v", outcome, err)
	}
	if got := logLines(t, log); len(got) != 3 {
		t.Fatalf("full run ran %q, want every test", got)
	}
	prevMap := storedCoverage(t, full, full.Run.ID)
	if len(prevMap.Tests) != 3 || !slices.Equal(prevMap.Startup, []string{"src/server.ts"}) || prevMap.Head != prevHead {
		t.Fatalf("recorded map = %+v", prevMap)
	}

	for _, tc := range []struct {
		fix  string
		want []string
	}{
		{"src/c.ts", []string{"e2e/b.browser.mjs::t3"}},
		{"e2e/a.browser.mjs", []string{"e2e/a.browser.mjs::t1"}},
		{"src/server.ts", []string{"e2e/a.browser.mjs::t1", "e2e/b.browser.mjs::t2", "e2e/b.browser.mjs::t3"}},
		{"app.css", []string{"e2e/a.browser.mjs::t1", "e2e/b.browser.mjs::t2", "e2e/b.browser.mjs::t3"}},
		{"src/unused.ts", []string{"e2e/a.browser.mjs::t1", "e2e/b.browser.mjs::t2", "e2e/b.browser.mjs::t3"}},
		{"src/a.test.ts", nil},
	} {
		gitCmd(t, dir, "reset", "-q", "--hard", prevHead)
		writeRepoFile(t, dir, tc.fix, "changed by the fix\n")
		gitCmd(t, dir, "add", "-A")
		gitCmd(t, dir, "commit", "-qm", "fix")
		head := gitCmd(t, dir, "rev-parse", "HEAD")
		_ = os.Remove(log)
		sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, head, config.Commands{TestBrowser: fakeBrowserHarness(t, log, "")})
		prevID := insertPrevRun(t, sctx, prevHead)
		raw, _ := json.Marshal(prevMap)
		if err := sctx.DB.PutBrowserCoverage(prevID, string(raw)); err != nil {
			t.Fatal(err)
		}
		resume := resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepTest: types.StepStatusAwaitingApproval})
		resume.FromRunID = prevID
		sctx.Resume = scoped(t, dir, head, resume)
		outcome, err := (&TestStep{}).Execute(sctx)
		if err != nil || outcome.NeedsApproval {
			t.Fatalf("fix %s: test = %+v, %v", tc.fix, outcome, err)
		}
		if got := logLines(t, log); !slices.Equal(got, tc.want) {
			t.Fatalf("fix %s: ran %q, want %q", tc.fix, got, tc.want)
		}
		m := storedCoverage(t, sctx, sctx.Run.ID)
		if len(m.Tests) != 3 || m.Head != head {
			t.Fatalf("fix %s: this run's map = %+v, want all three tests at the new head", tc.fix, m)
		}
		if tc.fix == "src/c.ts" && (m.Tests["e2e/a.browser.mjs::t1"].Run != full.Run.ID || m.Tests["e2e/b.browser.mjs::t3"].Run != sctx.Run.ID) {
			t.Fatalf("carried t1 from %s, re-ran t3 in %s; want %s and %s", m.Tests["e2e/a.browser.mjs::t1"].Run, m.Tests["e2e/b.browser.mjs::t3"].Run, full.Run.ID, sctx.Run.ID)
		}
	}
}

// NM-G3/G4 for browser tests: a timeout keeps every finished test, retry runs
// only the unfinished ones, and the same test hanging twice stops the run.
func TestTestStep_BrowserTimeoutKeepsFinishedTests(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	for _, recovers := range []bool{true, false} {
		dir, baseSHA, headSHA := browserRepo(t)
		tmp := t.TempDir()
		log, flag := filepath.Join(tmp, "log"), filepath.Join(tmp, "flag")
		sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
			TestBrowser: fakeBrowserHarness(t, log, "HANG_ID=e2e/b.browser.mjs::t2 FLAG="+flag),
		})
		sctx.Config.CommandTimeout = 500 * time.Millisecond
		outcome, err := (&TestStep{}).Execute(sctx)
		if err != nil || !pipeline.HasCommandTimeout(outcome.Findings) || !pipeline.RetryAllowed(outcome.Findings) {
			t.Fatalf("timeout = %+v, %v", outcome, err)
		}
		if m := storedCoverage(t, sctx, sctx.Run.ID); !slices.Equal(m.Pending, []string{"e2e/b.browser.mjs::t2", "e2e/b.browser.mjs::t3"}) || m.Tests["e2e/a.browser.mjs::t1"] == nil {
			t.Fatalf("map after the timeout = %+v", m)
		}
		_ = os.Remove(log)
		if recovers {
			_ = os.WriteFile(flag, nil, 0o644)
			// Only the hang needs the short limit; a slow runner must not
			// time out the recovery run.
			sctx.Config.CommandTimeout = 5 * time.Minute
			outcome, err = (&TestStep{}).Execute(sctx)
			if err != nil || outcome.NeedsApproval {
				t.Fatalf("retry = %+v, %v", outcome, err)
			}
			if got, want := logLines(t, log), []string{"e2e/b.browser.mjs::t2", "e2e/b.browser.mjs::t3"}; !slices.Equal(got, want) {
				t.Fatalf("retry ran %q, want only the unfinished %q", got, want)
			}
			continue
		}
		if _, err := (&TestStep{}).Execute(sctx); err == nil || !strings.Contains(err.Error(), "infrastructure problem") || !strings.Contains(err.Error(), "t2") {
			t.Fatalf("second hang = %v, want an infrastructure failure naming the test", err)
		}
	}
}

// A failing browser test is named in the finding.
func TestTestStep_BrowserFailureNamesTheTest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := browserRepo(t)
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		TestBrowser: fakeBrowserHarness(t, filepath.Join(t.TempDir(), "log"), "FAIL_ID=e2e/b.browser.mjs::t3"),
	})
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil || !outcome.NeedsApproval {
		t.Fatalf("test = %+v, %v", outcome, err)
	}
	if !strings.Contains(outcome.Findings, "failed: e2e/b.browser.mjs::t3") {
		t.Fatalf("finding does not name the failed test: %s", outcome.Findings)
	}
}

// After a network-drop interruption, browser tests that failed in the
// interrupted attempt run again; the ones that passed do not.
func TestTestStep_AnInterruptedReRunRepeatsTheFailedBrowserTests(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := browserRepo(t)
	log := filepath.Join(t.TempDir(), "log")
	cmds := config.Commands{TestBrowser: fakeBrowserHarness(t, log, "FAIL_ID=e2e/b.browser.mjs::t3")}
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, cmds)
	if outcome, err := (&TestStep{}).Execute(sctx); err != nil || !outcome.NeedsApproval {
		t.Fatalf("first attempt = %+v, %v", outcome, err)
	}
	_ = os.Remove(log)
	sctx.Config.Commands.TestBrowser = fakeBrowserHarness(t, log, "")
	sctx.Interruptions = 1
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil || outcome.NeedsApproval {
		t.Fatalf("re-run = %+v, %v", outcome, err)
	}
	if got := logLines(t, log); !slices.Equal(got, []string{"e2e/b.browser.mjs::t3"}) {
		t.Fatalf("re-run ran %q, want only the failed t3", got)
	}
}
