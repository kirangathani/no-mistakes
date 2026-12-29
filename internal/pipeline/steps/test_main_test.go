package steps

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/decisions"
	"github.com/kunchenguid/no-mistakes/internal/maintests"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// oldTestRunner is commands.test_main for these tests: each line of the test
// file is "<name> <value>", and the test passes when code.txt has that line.
// It writes `go test -json` events to NO_MISTAKES_TEST_REPORT and counts its
// runs in runs.log (outside the worktree is not needed: it is untracked and
// the worktree check covers only the overlaid paths).
const oldTestRunner = `f={files}; echo "$f $(pwd)" >> "$RUNS_LOG"; : > "$NO_MISTAKES_TEST_REPORT"; rc=0; while read n v; do if grep -qx "$v" code.txt; then a=pass; else a=fail; rc=1; fi; printf '{"Action":"%s","Test":"%s"}\n' "$a" "$n" >> "$NO_MISTAKES_TEST_REPORT"; done < "$f"; exit $rc`

type mainTestsRepo struct {
	dir, mainSHA, headSHA, runsLog string
}

// newMainTestsRepo commits main's code and test file, then the branch's.
func newMainTestsRepo(t *testing.T, mainCode, mainTest, branchCode, branchTest string) mainTestsRepo {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q", "-b", "main")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	write := func(code, test string) {
		if err := os.MkdirAll(filepath.Join(dir, "tests"), 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, "code.txt"), []byte(code), 0o644)
		if test == "" {
			os.Remove(filepath.Join(dir, "tests", "x.test.sh"))
		} else {
			os.WriteFile(filepath.Join(dir, "tests", "x.test.sh"), []byte(test), 0o644)
		}
		gitCmd(t, dir, "add", "-A")
	}
	write(mainCode, mainTest)
	gitCmd(t, dir, "commit", "-q", "-m", "main")
	mainSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "checkout", "-q", "-b", "feature")
	write(branchCode, branchTest)
	gitCmd(t, dir, "commit", "-q", "-m", "branch")
	return mainTestsRepo{dir: dir, mainSHA: mainSHA, headSHA: gitCmd(t, dir, "rev-parse", "HEAD"), runsLog: filepath.Join(t.TempDir(), "runs.log")}
}

func (r mainTestsRepo) context(t *testing.T, cmds config.Commands) *pipeline.StepContext {
	t.Helper()
	sctx := newTestContextWithDBRecords(t, noAgent(t), r.dir, r.mainSHA, r.headSHA, cmds)
	sctx.Env = append(os.Environ(), "RUNS_LOG="+r.runsLog)
	if err := sctx.DB.RecordRunResumeFacts(sctx.Run.ID, "cfg", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := sctx.DB.SetRunBaseTip(sctx.Run.ID, r.mainSHA); err != nil {
		t.Fatal(err)
	}
	return sctx
}

func (r mainTestsRepo) mainBlob(t *testing.T) string {
	return gitCmd(t, r.dir, "rev-parse", r.mainSHA+":tests/x.test.sh")
}

func (r mainTestsRepo) runs(t *testing.T) []string {
	data, err := os.ReadFile(r.runsLog)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func storedRecord(t *testing.T, sctx *pipeline.StepContext) *maintests.Record {
	t.Helper()
	rec, err := loadMainTestRecord(sctx, sctx.Run.ID)
	if err != nil || rec == nil {
		t.Fatalf("record = %v, %v", rec, err)
	}
	return rec
}

func statusOf(rec *maintests.Record, name string) string {
	for _, tt := range rec.Tests {
		if tt.Name == name {
			return tt.Status
		}
	}
	return ""
}

func oldCmds() config.Commands {
	return config.Commands{Test: "true", TestMain: oldTestRunner}
}

// With no old test failing the step passes as today, with the record saying
// what ran, and the worktree is exactly the head again.
func TestMainTests_PassingOldTestsLeaveTheStepGreen(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\ntwo\nthree\n", "alpha one\nbeta two\ngamma three\n")
	sctx := r.context(t, oldCmds())
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Stop != "" || outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, want a pass", outcome)
	}
	rec := storedRecord(t, sctx)
	if rec.BaseTip != r.mainSHA || rec.Head != r.headSHA || statusOf(rec, "alpha") != maintests.StatusPass || statusOf(rec, "beta") != maintests.StatusPass {
		t.Fatalf("record = %+v", rec)
	}
	if got := len(r.runs(t)); got != 1 {
		t.Fatalf("runs = %v, want one branch-side run and no baseline", r.runs(t))
	}
	if s := gitStatusPorcelain(t, r.dir); s != "" {
		t.Fatalf("worktree not restored: %q", s)
	}
}

// A test the branch dropped that fails against its code stops the step with
// the flag, its own outcome, listing the test as missing with main's blob.
func TestMainTests_OnlyOldTestsFailingStopsWithTheFlag(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\nthree\n", "alpha one\ngamma three\n")
	sctx := r.context(t, oldCmds())
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(outcome.Stop, maintests.Flag+": the branch's own tests all passed") || outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, want the %s stop", outcome, maintests.Flag)
	}
	f := parseOutcomeFindings(t, outcome)
	if len(f.Items) != 1 || f.Items[0].Category != types.FindingCategoryOldMainTest || f.Items[0].File != "tests/x.test.sh" {
		t.Fatalf("items = %+v", f.Items)
	}
	var beta *types.MainTest
	for i := range f.MainTests {
		if f.MainTests[i].Name == "beta" {
			beta = &f.MainTests[i]
		}
	}
	if beta == nil || beta.Status != maintests.StatusMissing || beta.MainBlob != r.mainBlob(t) {
		t.Fatalf("main tests = %+v, want beta missing at main's blob", f.MainTests)
	}
	if s := gitStatusPorcelain(t, r.dir); s != "" {
		t.Fatalf("worktree not restored: %q", s)
	}
	// One branch-side run of main's file, one baseline in main's checkout,
	// one run of the branch's own file to name its tests.
	runs := r.runs(t)
	if len(runs) != 3 || !strings.Contains(runs[1], "no-mistakes-main-") {
		t.Fatalf("runs = %v", runs)
	}
}

// A test the branch kept by name that fails is failing, not missing.
func TestMainTests_AKeptNameIsFailing(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\nthree\n", "alpha one\nbeta three\n")
	sctx := r.context(t, oldCmds())
	if _, err := (&TestStep{}).Execute(sctx); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(storedRecord(t, sctx), "beta"); got != maintests.StatusFailing {
		t.Fatalf("beta = %q, want failing", got)
	}
}

// A test that fails on main itself is not blamed on the branch.
func TestMainTests_ABaselineFailureOnMainIsNotBlamed(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\ndelta nine\n", "one\ntwo\n", "alpha one\n")
	sctx := r.context(t, oldCmds())
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Stop != "" {
		t.Fatalf("stopped on a test that fails on main: %s", outcome.Stop)
	}
	if got := statusOf(storedRecord(t, sctx), "delta"); got != maintests.StatusFailsOnMain {
		t.Fatalf("delta = %q, want %s", got, maintests.StatusFailsOnMain)
	}
}

// Old tests run only once the branch's own tests pass.
func TestMainTests_NotRunWhenTheBranchTestsFail(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\nthree\n", "alpha one\n")
	cmds := oldCmds()
	cmds.Test = "exit 1"
	sctx := r.context(t, cmds)
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.NeedsApproval || outcome.Stop != "" || len(r.runs(t)) != 0 {
		t.Fatalf("outcome = %+v runs = %v, want the ordinary branch-test park and no old test run", outcome, r.runs(t))
	}
}

// Without commands.test_main a changed test file is recorded as not run,
// never as a pass, and does not stop the step.
func TestMainTests_UnconfiguredIsNotRun(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\nthree\n", "alpha one\n")
	sctx := r.context(t, config.Commands{Test: "true"})
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil || outcome.Stop != "" {
		t.Fatalf("outcome = %+v, %v", outcome, err)
	}
	rec := storedRecord(t, sctx)
	if len(rec.Tests) != 1 || rec.Tests[0].Status != maintests.StatusNotRun || !strings.Contains(rec.Tests[0].Detail, "commands.test_main") {
		t.Fatalf("record = %+v", rec.Tests)
	}
}

func withOverrides(t *testing.T, sctx *pipeline.StepContext, ovs ...types.MainTestOverride) {
	t.Helper()
	if err := sctx.DB.RecordRunMainTestOverrides(sctx.Run.ID, string(maintests.EncodeOverrides(ovs))); err != nil {
		t.Fatal(err)
	}
	sctx.Decisions = &decisions.Record{Supplied: true, Items: []decisions.Decision{{Key: "one-strain-many-constructs", Text: "a strain carries several constructs"}}}
}

// An override covering every counted test lets the step pass, with the
// override attached for Review to judge.
func TestMainTests_AnOverrideCoversTheTest(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\nthree\n", "alpha one\n")
	sctx := r.context(t, oldCmds())
	withOverrides(t, sctx, types.MainTestOverride{File: "tests/x.test.sh", Name: "beta", Status: "missing", MainBlob: r.mainBlob(t), Reason: "two is gone by decision", Decision: "one-strain-many-constructs"})
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil || outcome.Stop != "" || outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, %v, want a pass", outcome, err)
	}
	if over := storedRecord(t, sctx).Overridden(); len(over) != 1 || over[0].Name != "beta" {
		t.Fatalf("overridden = %+v", over)
	}
}

// An override for a test this run did not report failing is refused.
func TestMainTests_AnOverrideForATestThatDidNotFailIsRefused(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\nthree\n", "alpha one\n")
	sctx := r.context(t, oldCmds())
	withOverrides(t, sctx,
		types.MainTestOverride{File: "tests/x.test.sh", Name: "beta", Status: "missing", MainBlob: r.mainBlob(t), Reason: "r", Decision: "one-strain-many-constructs"},
		types.MainTestOverride{File: "tests/x.test.sh", Name: "alpha", Status: "failing", MainBlob: r.mainBlob(t), Reason: "r", Decision: "one-strain-many-constructs"})
	_, err := (&TestStep{}).Execute(sctx)
	if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), "alpha") {
		t.Fatalf("err = %v, want the alpha override refused", err)
	}
}

// An override citing a decision the run does not hold is refused.
func TestMainTests_AnOverrideCitingAnUnknownDecisionIsRefused(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\nthree\n", "alpha one\n")
	sctx := r.context(t, oldCmds())
	withOverrides(t, sctx, types.MainTestOverride{File: "tests/x.test.sh", Name: "beta", Status: "missing", MainBlob: r.mainBlob(t), Reason: "r", Decision: "nobody-decided-this"})
	if _, err := (&TestStep{}).Execute(sctx); err == nil || !strings.Contains(err.Error(), "nobody-decided-this") {
		t.Fatalf("err = %v", err)
	}
}

// Main's test changing voids the override: it covers nothing and the step
// stops again on the test.
func TestMainTests_MainChangingVoidsTheOverride(t *testing.T) {
	t.Parallel()
	r := newMainTestsRepo(t, "one\ntwo\n", "alpha one\nbeta two\n", "one\nthree\n", "alpha one\n")
	sctx := r.context(t, oldCmds())
	withOverrides(t, sctx, types.MainTestOverride{File: "tests/x.test.sh", Name: "beta", Status: "missing", MainBlob: strings.Repeat("a", 40), Reason: "r", Decision: "one-strain-many-constructs"})
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil || !strings.HasPrefix(outcome.Stop, maintests.Flag) {
		t.Fatalf("outcome = %+v, %v, want the stop again", outcome, err)
	}
}

func TestParseOverrides_RefusesBadShapes(t *testing.T) {
	t.Parallel()
	blob := strings.Repeat("b", 40)
	ok := `{"file":"a.test.ts","name":"n","status":"failing","main_blob":"` + blob + `","reason":"r","decision":"k"}`
	if _, err := maintests.ParseOverrides([]byte(ok)); err != nil {
		t.Fatal(err)
	}
	for name, line := range map[string]string{
		"both cites":   `{"file":"a","name":"n","status":"failing","main_blob":"` + blob + `","reason":"r","decision":"k","task":"t"}`,
		"no cite":      `{"file":"a","name":"n","status":"failing","main_blob":"` + blob + `","reason":"r"}`,
		"bad status":   `{"file":"a","name":"n","status":"flaky","main_blob":"` + blob + `","reason":"r","decision":"k"}`,
		"short blob":   `{"file":"a","name":"n","status":"failing","main_blob":"abc","reason":"r","decision":"k"}`,
		"no reason":    `{"file":"a","name":"n","status":"failing","main_blob":"` + blob + `","decision":"k"}`,
		"extra field":  `{"file":"a","name":"n","status":"failing","main_blob":"` + blob + `","reason":"r","decision":"k","ids":"*"}`,
		"listed twice": ok + "\n" + ok,
	} {
		if _, err := maintests.ParseOverrides([]byte(line)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReadReport_JUnitAndGoJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	junit := filepath.Join(dir, "j.xml")
	os.WriteFile(junit, []byte(`<testsuites><testsuite><testcase name="a"/><testcase name="b"><failure/></testcase><testsuite><testcase name="c"><skipped/></testcase></testsuite></testsuite></testsuites>`), 0o644)
	got, ok := maintests.ReadReport(junit)
	if !ok || got["a"] != maintests.ResultPass || got["b"] != maintests.ResultFail || got["c"] != maintests.ResultSkip {
		t.Fatalf("junit = %v %v", got, ok)
	}
	gj := filepath.Join(dir, "g.json")
	os.WriteFile(gj, []byte("{\"Action\":\"run\",\"Test\":\"TestA\"}\n{\"Action\":\"pass\",\"Test\":\"TestA\"}\n{\"Action\":\"fail\",\"Package\":\"p\"}\n"), 0o644)
	got, ok = maintests.ReadReport(gj)
	if !ok || len(got) != 1 || got["TestA"] != maintests.ResultPass {
		t.Fatalf("go json = %v %v", got, ok)
	}
	if _, ok := maintests.ReadReport(filepath.Join(dir, "missing")); ok {
		t.Fatal("a missing report read as a report")
	}
}

// browserCaseRepo commits main with a browser case file and a config file,
// then a branch that modifies both.
func browserCaseRepo(t *testing.T) mainTestsRepo {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q", "-b", "main")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	write := func(v string) {
		os.MkdirAll(filepath.Join(dir, "e2e"), 0o755)
		os.WriteFile(filepath.Join(dir, "e2e", "b.browser.mjs"), []byte("case "+v+"\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte("v: "+v+"\n"), 0o644)
		gitCmd(t, dir, "add", "-A")
	}
	write("1")
	gitCmd(t, dir, "commit", "-q", "-m", "main")
	mainSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "checkout", "-q", "-b", "feature")
	write("2")
	gitCmd(t, dir, "commit", "-q", "-m", "branch")
	return mainTestsRepo{dir: dir, mainSHA: mainSHA, headSHA: gitCmd(t, dir, "rev-parse", "HEAD"), runsLog: filepath.Join(t.TempDir(), "runs.log")}
}

// A browser case file the branch changed and its own browser run recorded is
// run in main's version through the browser command, with only that file
// selected and a screenshot directory of its own.
func TestMainTests_ABrowserCaseFileTheBranchChangedRuns(t *testing.T) {
	t.Parallel()
	r := browserCaseRepo(t)
	log := filepath.Join(t.TempDir(), "log")
	sctx := r.context(t, config.Commands{TestBrowser: fakeBrowserHarness(t, log, "")})
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil || outcome.Stop != "" || outcome.NeedsApproval {
		t.Fatalf("outcome = %+v, %v", outcome, err)
	}
	rec := storedRecord(t, sctx)
	if len(rec.Tests) != 2 || !rec.Tests[0].Browser || statusOf(rec, "e2e/b.browser.mjs::t2") != maintests.StatusPass {
		t.Fatalf("record = %+v, want main's two cases of e2e/b.browser.mjs run and passing", rec.Tests)
	}
	if got := logLines(t, log); len(got) != 5 {
		t.Fatalf("browser ran %q, want the branch's three tests then main's two cases", got)
	}
}

// A browser harness that records no coverage names no case file, so no old
// browser case runs and the browser command is never called again (in list
// mode or otherwise) for a changed file that is not a test.
func TestMainTests_NoCoverageRecordRunsNoOldBrowserCase(t *testing.T) {
	t.Parallel()
	r := browserCaseRepo(t)
	seen := filepath.Join(t.TempDir(), "seen")
	sctx := r.context(t, config.Commands{TestBrowser: `printf '%s|%s\n' "$NO_MISTAKES_BROWSER_LIST" "$NO_MISTAKES_SCREENSHOT_DIR" >> ` + seen})
	if outcome, err := (&TestStep{}).Execute(sctx); err != nil || outcome.Stop != "" {
		t.Fatalf("outcome = %+v, %v", outcome, err)
	}
	got := logLines(t, seen)
	if len(got) != 1 || strings.HasPrefix(got[0], "1|") || strings.HasSuffix(got[0], "|") {
		t.Fatalf("browser invocations = %q, want only the branch run with its screenshot directory", got)
	}
	if rec := storedRecord(t, sctx); len(rec.Tests) != 0 {
		t.Fatalf("record = %+v, want no old browser case", rec.Tests)
	}
}
