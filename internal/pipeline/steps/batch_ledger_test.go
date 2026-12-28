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
	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// filesRepo builds main (base.txt) -> feature adding files, one commit.
func filesRepo(t *testing.T, files ...string) (dir, baseSHA, headSHA string) {
	t.Helper()
	dir = t.TempDir()
	gitCmd(t, dir, "init")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	gitCmd(t, dir, "checkout", "-b", "main")
	writeRepoFile(t, dir, "base.txt", "base\n")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "base")
	baseSHA = gitCmd(t, dir, "rev-parse", "HEAD")
	gitCmd(t, dir, "checkout", "-b", "feature")
	for _, f := range files {
		writeRepoFile(t, dir, f, "content of "+f+"\n")
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "feature")
	return dir, baseSHA, gitCmd(t, dir, "rev-parse", "HEAD")
}

func writeRepoFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// logLines reads a command log: one line per invocation, as written.
func logLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func readLedger(t *testing.T, sctx *pipeline.StepContext, step types.StepName, key string) *commandLedger {
	t.Helper()
	raw, err := sctx.DB.GetCommandLedger(sctx.Run.ID, string(step), key)
	if err != nil || raw == "" {
		t.Fatalf("no %s ledger recorded: %v", key, err)
	}
	var l commandLedger
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		t.Fatal(err)
	}
	return &l
}

// NM-G3: a {files} command runs once per batch of commands.batch_size files,
// and every file's result is in the ledger.
func TestLintStep_RunsFilesInBatchesWithALedger(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := filesRepo(t, "a.go", "b.go", "c.go", "d.go", "e.go")
	log := filepath.Join(t.TempDir(), "log")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		Lint:      `echo {files} >> ` + log,
		BatchSize: 2,
	})
	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil || outcome.NeedsApproval {
		t.Fatalf("lint = %+v, %v", outcome, err)
	}
	if got, want := logLines(t, log), []string{"a.go b.go", "c.go d.go", "e.go"}; !slices.Equal(got, want) {
		t.Fatalf("invocations = %q, want %q", got, want)
	}
	l := readLedger(t, sctx, types.StepLint, ledgerKeyLint)
	for _, f := range []string{"a.go", "b.go", "c.go", "d.go", "e.go"} {
		if e := l.Files[f]; e == nil || e.Result != ledgerPass {
			t.Fatalf("ledger[%s] = %+v, want pass", f, e)
		}
	}
}

// A failing batch fails its own files and never stops the other batches.
func TestLintStep_AFailingBatchDoesNotHideTheOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := filesRepo(t, "a.go", "bad.go", "c.go", "d.go")
	log := filepath.Join(t.TempDir(), "log")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		Lint:      `echo {files} >> ` + log + `; case " {files} " in *bad.go*) echo "bad.go:1 lint error"; exit 3;; esac`,
		BatchSize: 2,
	})
	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil || !outcome.NeedsApproval || outcome.ExitCode != 3 {
		t.Fatalf("lint = %+v, %v", outcome, err)
	}
	if got := logLines(t, log); len(got) != 2 {
		t.Fatalf("invocations = %q, want both batches", got)
	}
	findings, err := types.ParseFindingsJSON(outcome.Findings)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings.Items) != 1 || !strings.Contains(findings.Items[0].Description, "2 file(s): a.go, bad.go") || !strings.Contains(findings.Summary, "bad.go:1 lint error") {
		t.Fatalf("findings = %+v", findings)
	}
}

// NM-G3/G4: a timed-out batch parks with every finished batch's result kept;
// retry runs only the files with no result; the same files timing out again
// stop the run as an infrastructure problem.
func TestLintStep_TimeoutKeepsFinishedBatchesAndRetryRunsTheRest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	for _, recovers := range []bool{true, false} {
		dir, baseSHA, headSHA := filesRepo(t, "a.go", "b.go", "c-slow.go", "d.go", "e.go")
		tmp := t.TempDir()
		log, flag := filepath.Join(tmp, "log"), filepath.Join(tmp, "flag")
		sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
			Lint:      `echo {files} >> ` + log + `; case " {files} " in *slow*) [ -f ` + flag + ` ] || sleep 30;; esac`,
			BatchSize: 2,
		})
		sctx.Config.CommandTimeout = 500 * time.Millisecond

		outcome, err := (&LintStep{}).Execute(sctx)
		if err != nil {
			t.Fatalf("a timeout failed the step instead of parking: %v", err)
		}
		if !outcome.NeedsApproval || !pipeline.HasCommandTimeout(outcome.Findings) || !pipeline.RetryAllowed(outcome.Findings) {
			t.Fatalf("timeout park = %+v", outcome)
		}
		if !strings.Contains(outcome.Findings, "3 file(s) have no result") {
			t.Fatalf("park does not count the unfinished files: %s", outcome.Findings)
		}
		if got, want := logLines(t, log), []string{"a.go b.go", "c-slow.go d.go"}; !slices.Equal(got, want) {
			t.Fatalf("first round invocations = %q, want %q", got, want)
		}
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}

		if recovers {
			if err := os.WriteFile(flag, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			// Only the hang needs the short limit; a slow runner must not
			// time out the recovery run.
			sctx.Config.CommandTimeout = 5 * time.Minute
			outcome, err = (&LintStep{}).Execute(sctx)
			if err != nil || outcome.NeedsApproval {
				t.Fatalf("retry = %+v, %v", outcome, err)
			}
			if got, want := logLines(t, log), []string{"c-slow.go d.go", "e.go"}; !slices.Equal(got, want) {
				t.Fatalf("retry invocations = %q, want only the unfinished files %q", got, want)
			}
			continue
		}
		_, err = (&LintStep{}).Execute(sctx)
		if err == nil || !strings.Contains(err.Error(), "infrastructure problem") || !strings.Contains(err.Error(), "c-slow.go") {
			t.Fatalf("second timeout of the same files = %v, want an infrastructure failure naming them", err)
		}
	}
}

// insertPrevRun records a previous run on the branch so its ledger and
// coverage rows have a run to belong to.
func insertPrevRun(t *testing.T, sctx *pipeline.StepContext, prevHead string) string {
	t.Helper()
	prev, err := sctx.DB.InsertRun(sctx.Repo.ID, "refs/heads/feature", prevHead, sctx.Run.BaseSHA)
	if err != nil {
		t.Fatal(err)
	}
	return prev.ID
}

func putLedger(t *testing.T, database *db.DB, runID string, step types.StepName, key, head string, results map[string]string) {
	t.Helper()
	l := newCommandLedger(head)
	for f, r := range results {
		l.Files[f] = &ledgerEntry{Result: r}
	}
	raw, _ := json.Marshal(l)
	if err := database.PutCommandLedger(runID, string(step), key, string(raw)); err != nil {
		t.Fatal(err)
	}
}

// Section 3: a resumed run's per-file lint re-checks the fix's files and the
// files without a pass in the previous run's ledger, and nothing else.
func TestLintStep_ResumeRechecksTheFixAndThePreviousFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, prevHead := filesRepo(t, "a.go", "b.go", "c.go")
	writeRepoFile(t, dir, "c.go", "fixed\n")
	writeRepoFile(t, dir, "d.go", "new\n")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", "fix")
	headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
	log := filepath.Join(t.TempDir(), "log")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		Lint:      `for f in {files}; do echo "$f" >> ` + log + `; done`,
		BatchSize: 10,
	})
	prevID := insertPrevRun(t, sctx, prevHead)
	putLedger(t, sctx.DB, prevID, types.StepLint, ledgerKeyLint, prevHead, map[string]string{"a.go": ledgerPass, "b.go": ledgerFail, "c.go": ledgerPass})
	resume := resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepLint: types.StepStatusAwaitingApproval})
	resume.FromRunID = prevID
	sctx.Resume = scoped(t, dir, headSHA, resume)

	if outcome, err := (&LintStep{}).Execute(sctx); err != nil || outcome.NeedsApproval {
		t.Fatalf("lint = %+v, %v", outcome, err)
	}
	if got, want := logLines(t, log), []string{"b.go", "c.go", "d.go"}; !slices.Equal(got, want) {
		t.Fatalf("re-checked %q, want the previous failure and the fix's files %q", got, want)
	}
	if e := readLedger(t, sctx, types.StepLint, ledgerKeyLint).Files["a.go"]; e == nil || e.Result != ledgerPass || e.From != prevID {
		t.Fatalf("a.go's carried pass = %+v, want one from %s", e, prevID)
	}
}

// commands.test naming {files} runs over commands.test_files in batches;
// listed paths may be relative, ./-prefixed, or absolute inside the worktree.
func TestTestStep_BatchesTheListedUnitTestFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := filesRepo(t, "x_test.go", "y_test.go", "z_test.go")
	log := filepath.Join(t.TempDir(), "log")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		Test:      `echo {files} >> ` + log,
		TestFiles: `printf 'x_test.go\n./y_test.go\n%s/z_test.go\n' "$PWD"`,
		BatchSize: 2,
	})
	outcome, err := (&TestStep{}).Execute(sctx)
	if err != nil || outcome.NeedsApproval {
		t.Fatalf("test = %+v, %v", outcome, err)
	}
	if got, want := logLines(t, log), []string{"x_test.go y_test.go", "z_test.go"}; !slices.Equal(got, want) {
		t.Fatalf("invocations = %q, want %q", got, want)
	}
}

// An empty or out-of-tree test list fails closed: it would run no test.
func TestTestStep_TestFilesListFailsClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	for _, tc := range []struct{ list, want string }{
		{"true", "listed no test files"},
		{"echo ../outside_test.go", "not a path inside the worktree"},
		{"exit 4", "failed with exit code 4"},
	} {
		dir, baseSHA, headSHA := filesRepo(t, "x_test.go")
		sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
			Test:      `echo {files}`,
			TestFiles: tc.list,
		})
		if _, err := (&TestStep{}).Execute(sctx); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("test_files %q: err = %v, want %q", tc.list, err, tc.want)
		}
	}
}

// Section 3: after a Test failure, a resumed run runs the previously failed
// test files plus the related tests; a passing, untouched test file keeps its
// pass only when commands.test_related exists to catch what the fix affects.
func TestTestStep_ResumeRunsFailedTestFilesAndTheRelatedTests(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	for _, withRelated := range []bool{true, false} {
		dir, baseSHA, prevHead := filesRepo(t, "p.go", "t1_test.go", "t2_test.go")
		writeRepoFile(t, dir, "p.go", "package p\n\nvar Fixed = true\n")
		gitCmd(t, dir, "commit", "-qam", "fix")
		headSHA := gitCmd(t, dir, "rev-parse", "HEAD")
		log := filepath.Join(t.TempDir(), "log")
		cmds := config.Commands{
			Test:      `echo batch {files} >> ` + log,
			TestFiles: `printf 't1_test.go\nt2_test.go\n'`,
		}
		if withRelated {
			cmds.TestRelated = `echo "related $NO_MISTAKES_CHANGED_FILES" >> ` + log
		}
		sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, cmds)
		prevID := insertPrevRun(t, sctx, prevHead)
		putLedger(t, sctx.DB, prevID, types.StepTest, ledgerKeyTest, prevHead, map[string]string{"t1_test.go": ledgerPass, "t2_test.go": ledgerFail})
		resume := resumeFrom(prevHead, map[types.StepName]types.StepStatus{types.StepTest: types.StepStatusAwaitingApproval})
		resume.FromRunID = prevID
		sctx.Resume = scoped(t, dir, headSHA, resume)

		if outcome, err := (&TestStep{}).Execute(sctx); err != nil || outcome.NeedsApproval {
			t.Fatalf("related=%v: test = %+v, %v", withRelated, outcome, err)
		}
		want := []string{"batch t1_test.go t2_test.go"}
		if withRelated {
			want = []string{"batch t2_test.go", "related p.go"}
		}
		if got := logLines(t, log); !slices.Equal(got, want) {
			t.Fatalf("related=%v: ran %q, want %q", withRelated, got, want)
		}
	}
}

// After a network-drop interruption, the attempt's failures may be the drop's
// doing, so the re-run repeats them; its passes are kept.
func TestLintStep_AnInterruptedReRunRepeatsTheFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell commands")
	}
	t.Parallel()
	dir, baseSHA, headSHA := filesRepo(t, "a.go", "bad.go")
	tmp := t.TempDir()
	log, healthy := filepath.Join(tmp, "log"), filepath.Join(tmp, "healthy")
	sctx := newTestContextWithDBRecords(t, &mockAgent{name: "test"}, dir, baseSHA, headSHA, config.Commands{
		Lint:      `for f in {files}; do echo "$f" >> ` + log + `; done; case " {files} " in *bad.go*) [ -f ` + healthy + ` ] || exit 1;; esac`,
		BatchSize: 1,
	})
	if outcome, err := (&LintStep{}).Execute(sctx); err != nil || !outcome.NeedsApproval {
		t.Fatalf("first attempt = %+v, %v", outcome, err)
	}
	_ = os.Remove(log)
	_ = os.WriteFile(healthy, nil, 0o644)
	sctx.Interruptions = 1
	outcome, err := (&LintStep{}).Execute(sctx)
	if err != nil || outcome.NeedsApproval {
		t.Fatalf("re-run = %+v, %v", outcome, err)
	}
	if got := logLines(t, log); !slices.Equal(got, []string{"bad.go"}) {
		t.Fatalf("re-run checked %q, want only the failed bad.go", got)
	}
}
