package steps

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/maintests"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Main's old tests (docs/src/content/docs/concepts/main-tests.md). Once the
// branch's own tests all pass, the Test step runs main's version of each test
// file the branch changed, moved or deleted against the branch's code. Main
// is the base tip this run's base check verified. A test that does not pass
// against the branch counts only when it passes on main itself, so that
// baseline runs only for files with a test that did not pass. What cannot be
// run is recorded as not run, never as a pass.
//
//   - Unit test files (maintests.IsTestFile) run one at a time through
//     commands.test_main, with {files} replaced by the one file and
//     NO_MISTAKES_TEST_REPORT naming where it writes its per-test report
//     (maintests.ReadReport). The branch side runs in the run's worktree with
//     main's file written over the branch's (and the branch's moved copy
//     removed), restored afterwards; the main side runs in a detached checkout
//     of the base tip, prepared with commands.prepare when one is set.
//   - Browser case files - files main's commands.test_browser lists in its
//     plan - run through commands.test_browser with NO_MISTAKES_BROWSER_TESTS
//     naming them, its per-test records being the report.
//
// The step's outcome when a counted test has no override is
// maintests.Flag; see oldMainTestsOutcome.

// testReportEnv names the file commands.test_main writes its report to.
const testReportEnv = "NO_MISTAKES_TEST_REPORT"

type oldFile struct {
	path, branchPath     string
	mainBlob, branchBlob string
	browser              bool
}

// mainTestRun is one Test step execution's old-test run.
type mainTestRun struct {
	sctx       *pipeline.StepContext
	baseTip    string
	unitCmd    string
	browserCmd string
	mainDir    string
}

// sideResult is one invocation's report, grouped by file.
type sideResult struct {
	results  map[string]map[string]maintests.Result
	readable bool
	code     int
}

// runMainTests runs the old tests and returns the run's record.
func runMainTests(sctx *pipeline.StepContext) (*maintests.Record, *pipeline.StepOutcome, error) {
	rec := &maintests.Record{Version: 1, RunID: sctx.Run.ID, Head: sctx.Run.HeadSHA, BranchTestsPassed: true, Tests: []types.MainTest{}}
	facts, err := sctx.DB.GetRunResumeFacts(sctx.Run.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("read the verified base tip: %w", err)
	}
	if facts == nil || facts.BaseTipSHA == "" {
		rec.Note = "not run: the base check verified no base tip in this run"
		sctx.Log("main's old tests " + rec.Note)
		return rec, nil, nil
	}
	rec.BaseTip = facts.BaseTipSHA
	m := &mainTestRun{sctx: sctx, baseTip: rec.BaseTip, unitCmd: strings.TrimSpace(sctx.Config.Commands.TestMain), browserCmd: strings.TrimSpace(sctx.Config.Commands.TestBrowser)}
	defer m.removeMainCheckout()
	files, err := m.oldFiles()
	if err != nil {
		return nil, nil, err
	}
	if len(files) == 0 {
		rec.Note = "none: the branch changed, moved or deleted no test file main has"
		sctx.Log("main's old tests: " + rec.Note)
		return rec, nil, nil
	}
	var browser []oldFile
	for _, f := range files {
		if f.browser {
			browser = append(browser, f)
			continue
		}
		tests, outcome, err := m.runUnitFile(f)
		if outcome != nil || err != nil {
			return nil, outcome, err
		}
		rec.Tests = append(rec.Tests, tests...)
	}
	if len(browser) > 0 {
		tests, outcome, err := m.runBrowserFiles(browser)
		if outcome != nil || err != nil {
			return nil, outcome, err
		}
		rec.Tests = append(rec.Tests, tests...)
	}
	maintests.SortTests(rec.Tests)
	return rec, nil, nil
}

// oldFiles lists main's version of each test file the branch changed, moved
// or deleted since it left main.
func (m *mainTestRun) oldFiles() ([]oldFile, error) {
	sctx := m.sctx
	head := sctx.Run.HeadSHA
	mb, err := stepGitRun(sctx, "merge-base", m.baseTip, head)
	if err != nil {
		return nil, fmt.Errorf("merge-base of the base tip and the head: %w", err)
	}
	out, err := stepGitRunRaw(sctx, "diff", "--name-status", "-z", "-M", strings.TrimSpace(mb), head)
	if err != nil {
		return nil, fmt.Errorf("list the branch's changed files: %w", err)
	}
	fields := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	var candidates []oldFile
	for i := 0; i < len(fields); i++ {
		status := fields[i]
		if status == "" || i+1 >= len(fields) {
			continue
		}
		f := oldFile{path: fields[i+1], branchPath: fields[i+1]}
		i++
		switch status[0] {
		case 'R':
			if i+1 >= len(fields) {
				continue
			}
			f.branchPath = fields[i+1]
			i++
		case 'C':
			i++
			continue
		case 'D':
			f.branchPath = ""
		case 'M', 'T':
		default:
			continue
		}
		candidates = append(candidates, f)
	}
	// Browser case files are those the branch's own browser run recorded,
	// read from this run's coverage record: a harness that records nothing
	// names no result either, so its cases are not run. Main's plan is listed
	// (in main's checkout) only for a deleted file, which the branch's record
	// cannot name.
	branchCases := map[string]bool{}
	if m.browserCmd != "" {
		if c := loadBrowserCoverage(sctx, sctx.Run.ID, head); c != nil {
			for _, rec := range c.Tests {
				branchCases[rec.File] = true
			}
		}
	}
	var browserFiles map[string]bool
	var files []oldFile
	for _, f := range candidates {
		blob, err := stepGitRun(sctx, "rev-parse", "--verify", "--quiet", m.baseTip+":"+f.path)
		if err != nil || strings.TrimSpace(blob) == "" {
			continue // main no longer has the file
		}
		f.mainBlob = strings.TrimSpace(blob)
		if f.branchPath != "" {
			if b, err := stepGitRun(sctx, "rev-parse", "--verify", "--quiet", head+":"+f.branchPath); err == nil {
				f.branchBlob = strings.TrimSpace(b)
			}
		}
		if !maintests.IsTestFile(f.path) {
			switch {
			case len(branchCases) == 0:
				continue
			case f.branchPath != "":
				if !branchCases[f.branchPath] {
					continue
				}
			default:
				if browserFiles == nil {
					browserFiles, err = m.mainBrowserCaseFiles()
					if err != nil {
						return nil, err
					}
				}
				if !browserFiles[f.path] {
					continue
				}
			}
			f.browser = true
		}
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b oldFile) int { return strings.Compare(a.path, b.path) })
	return files, nil
}

// mainBrowserCaseFiles are the files main's browser suite lists in its plan.
func (m *mainTestRun) mainBrowserCaseFiles() (map[string]bool, error) {
	set := map[string]bool{}
	dir, err := m.mainCheckout()
	if err != nil {
		return nil, err
	}
	cov, err := os.MkdirTemp("", "no-mistakes-main-browser-list-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(cov)
	env := stepEnvironmentWith(m.sctx, coverageDirEnv+"="+cov, browserListEnv+"=1")
	output, code, err := runBoundedShellCommandIn(m.sctx, dir, env, m.browserCmd)
	if err != nil || code != 0 {
		logConfiguredCommandOutput(m.sctx, output, types.StepTest)
		m.sctx.Log("main's browser suite could not be listed, so main's old browser cases are not run")
		return set, nil
	}
	for _, t := range readCoverageDir(cov, m.sctx.Run.ID).plan {
		set[t.File] = true
	}
	return set, nil
}

// mainCheckout is a detached checkout of the base tip outside the worktree,
// created once per step execution.
func (m *mainTestRun) mainCheckout() (string, error) {
	if m.mainDir != "" {
		return m.mainDir, nil
	}
	parent, err := os.MkdirTemp("", "no-mistakes-main-")
	if err != nil {
		return "", fmt.Errorf("create main checkout directory: %w", err)
	}
	dir := filepath.Join(parent, "main")
	if _, err := stepGitRun(m.sctx, "worktree", "add", "--detach", dir, m.baseTip); err != nil {
		_ = os.RemoveAll(parent)
		return "", fmt.Errorf("check out main's base tip %s: %w", m.baseTip, err)
	}
	m.mainDir = dir
	if prepare := strings.TrimSpace(m.sctx.Config.Commands.Prepare); prepare != "" {
		m.sctx.Log("preparing main's checkout: " + prepare)
		output, code, err := runBoundedShellCommandIn(m.sctx, dir, stepEnvironment(m.sctx), prepare)
		if err != nil || code != 0 {
			logConfiguredCommandOutput(m.sctx, output, types.StepTest)
			return "", fmt.Errorf("prepare main's checkout: exit %d: %v", code, err)
		}
	}
	return dir, nil
}

func (m *mainTestRun) removeMainCheckout() {
	if m.mainDir == "" {
		return
	}
	if _, err := stepGitRun(m.sctx, "worktree", "remove", "--force", m.mainDir); err != nil {
		m.sctx.LogFile(fmt.Sprintf("warning: could not remove main's checkout %s: %v", m.mainDir, err))
	}
	_ = os.RemoveAll(filepath.Dir(m.mainDir))
	m.mainDir = ""
}

// overlay writes main's version of each file over the branch's in the
// worktree and removes the branch's moved copy, and returns what undoes it.
// The undo restores every path from HEAD and fails when one is still dirty,
// because a later step must see exactly the head.
func (m *mainTestRun) overlay(files []oldFile) (func() error, error) {
	sctx := m.sctx
	var touched []string
	undo := func() error {
		for _, p := range touched {
			if _, err := stepGitRun(sctx, "cat-file", "-e", sctx.Run.HeadSHA+":"+p); err == nil {
				if _, err := stepGitRun(sctx, "checkout", sctx.Run.HeadSHA, "--", p); err != nil {
					return fmt.Errorf("restore %s after main's old test: %w", p, err)
				}
			} else if err := os.Remove(filepath.Join(sctx.WorkDir, filepath.FromSlash(p))); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove main's %s after its old test: %w", p, err)
			}
		}
		if len(touched) == 0 {
			return nil
		}
		dirty, err := stepGitRun(sctx, append([]string{"status", "--porcelain", "--"}, touched...)...)
		if err != nil {
			return fmt.Errorf("check the worktree after main's old tests: %w", err)
		}
		if strings.TrimSpace(dirty) != "" {
			return fmt.Errorf("the worktree could not be restored after main's old tests: %s", strings.TrimSpace(dirty))
		}
		return nil
	}
	for _, f := range files {
		content, err := stepGitRunRaw(sctx, "cat-file", "blob", f.mainBlob)
		if err != nil {
			_ = undo()
			return nil, fmt.Errorf("read main's %s: %w", f.path, err)
		}
		if f.branchPath != "" && f.branchPath != f.path {
			touched = append(touched, f.branchPath)
			if err := os.Remove(filepath.Join(sctx.WorkDir, filepath.FromSlash(f.branchPath))); err != nil && !os.IsNotExist(err) {
				_ = undo()
				return nil, err
			}
		}
		touched = append(touched, f.path)
		target := filepath.Join(sctx.WorkDir, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			_ = undo()
			return nil, err
		}
		mode := os.FileMode(0o644)
		if entry, err := stepGitRun(sctx, "ls-tree", m.baseTip, "--", f.path); err == nil && strings.HasPrefix(entry, "100755 ") {
			mode = 0o755
		}
		if err := os.WriteFile(target, []byte(content), mode); err != nil {
			_ = undo()
			return nil, err
		}
		if err := os.Chmod(target, mode); err != nil {
			_ = undo()
			return nil, err
		}
	}
	return undo, nil
}

// runUnit runs commands.test_main on one file in dir.
func (m *mainTestRun) runUnit(dir, file, label string) (sideResult, *pipeline.StepOutcome, error) {
	tmp, err := os.MkdirTemp("", "no-mistakes-test-report-")
	if err != nil {
		return sideResult{}, nil, err
	}
	defer os.RemoveAll(tmp)
	report := filepath.Join(tmp, "report")
	cmd := strings.ReplaceAll(m.unitCmd, lintFilesPlaceholder, shellQuoteAll([]string{file}))
	m.sctx.Log(fmt.Sprintf("main's old tests: %s: %s", label, cmd))
	output, code, err := runBoundedShellCommandIn(m.sctx, dir, stepEnvironmentWith(m.sctx, testReportEnv+"="+report), cmd)
	if err != nil {
		logConfiguredCommandOutput(m.sctx, output, types.StepTest)
		if outcome, stepErr, ok := commandTimeoutOutcome(m.sctx, err); ok {
			return sideResult{}, outcome, stepErr
		}
		return sideResult{}, nil, fmt.Errorf("run commands.test_main: %w", err)
	}
	if code != 0 {
		logConfiguredCommandOutput(m.sctx, output, types.StepTest)
	}
	results, readable := maintests.ReadReport(report)
	return sideResult{results: map[string]map[string]maintests.Result{file: results}, readable: readable, code: code}, nil, nil
}

func (m *mainTestRun) runUnitFile(f oldFile) ([]types.MainTest, *pipeline.StepOutcome, error) {
	notRun := func(why string) []types.MainTest {
		return []types.MainTest{{File: f.path, Status: maintests.StatusNotRun, MainBlob: f.mainBlob, BranchFile: f.branchPath, BranchBlob: f.branchBlob, Detail: why}}
	}
	if m.unitCmd == "" {
		return notRun("commands.test_main is not configured"), nil, nil
	}
	undo, err := m.overlay([]oldFile{f})
	if err != nil {
		return nil, nil, err
	}
	branch, outcome, err := m.runUnit(m.sctx.WorkDir, f.path, "main's "+f.path+" against the branch")
	if uerr := undo(); uerr != nil {
		return nil, nil, uerr
	}
	if outcome != nil || err != nil {
		return nil, outcome, err
	}
	var main sideResult
	if needsBaseline(branch, f.path) {
		dir, err := m.mainCheckout()
		if err != nil {
			return nil, nil, err
		}
		if main, outcome, err = m.runUnit(dir, f.path, "baseline on main"); outcome != nil || err != nil {
			return nil, outcome, err
		}
	}
	tests := classifyOldTests(f, branch, main)
	if len(tests) == 0 {
		return notRun("the command reported no test for it (no readable report at " + testReportEnv + ")"), nil, nil
	}
	if err := m.markMissing(f, tests, func(file string) (sideResult, *pipeline.StepOutcome, error) {
		return m.runUnit(m.sctx.WorkDir, file, "the branch's "+file+", to name its tests")
	}); err != nil {
		return nil, nil, err
	}
	return tests, nil, nil
}

// markMissing turns each counted test the branch's version of the file no
// longer names into missing; the branch's version is run to name its tests.
// A run that names nothing leaves them failing.
func (m *mainTestRun) markMissing(f oldFile, tests []types.MainTest, run func(string) (sideResult, *pipeline.StepOutcome, error)) error {
	if !slices.ContainsFunc(tests, maintests.Counted) {
		return nil
	}
	names := map[string]maintests.Result{}
	if f.branchPath != "" {
		side, outcome, err := run(f.branchPath)
		if err != nil {
			return err
		}
		if outcome != nil || !side.readable {
			return nil
		}
		names = side.results[f.branchPath]
	}
	for i := range tests {
		if _, kept := names[tests[i].Name]; maintests.Counted(tests[i]) && !kept {
			tests[i].Status = maintests.StatusMissing
		}
	}
	return nil
}

// needsBaseline reports whether a branch-side run left a test of file that did
// not pass, which only main's own result can count or excuse.
func needsBaseline(b sideResult, file string) bool {
	if b.code != 0 {
		return true
	}
	for _, r := range b.results[file] {
		if r == maintests.ResultFail {
			return true
		}
	}
	return false
}

// classifyOldTests decides each test of one old file from its branch-side run
// and, when one ran, its baseline on main. A test counts (failing) only when
// it passed on main and did not pass against the branch; anything neither run
// can vouch for is not run.
func classifyOldTests(f oldFile, b, m sideResult) []types.MainTest {
	br, mr := b.results[f.path], m.results[f.path]
	names := map[string]bool{}
	for n := range br {
		names[n] = true
	}
	for n := range mr {
		names[n] = true
	}
	var out []types.MainTest
	for _, n := range slices.Sorted(func(yield func(string) bool) {
		for n := range names {
			if !yield(n) {
				return
			}
		}
	}) {
		t := types.MainTest{File: f.path, Name: n, MainBlob: f.mainBlob, BranchFile: f.branchPath, BranchBlob: f.branchBlob, Browser: f.browser}
		bs, inB := br[n]
		ms, inM := mr[n]
		switch {
		case inB && bs == maintests.ResultPass:
			t.Status = maintests.StatusPass
		case inB && bs == maintests.ResultSkip:
			t.Status = maintests.StatusSkipped
		case !m.readable:
			t.Status, t.Detail = maintests.StatusNotRun, "it did not pass against the branch and main's baseline run reported nothing"
		case inM && ms == maintests.ResultPass && (bs == maintests.ResultFail || (!inB && b.code != 0)):
			t.Status = maintests.StatusFailing
		case inM && ms == maintests.ResultPass:
			t.Status, t.Detail = maintests.StatusNotRun, "the branch run reported no result for it"
		case inM && ms == maintests.ResultFail:
			t.Status = maintests.StatusFailsOnMain
		case inM:
			t.Status, t.Detail = maintests.StatusSkipped, "skipped on main"
		default:
			t.Status, t.Detail = maintests.StatusNotRun, "it did not pass against the branch and main's baseline reported no result for it"
		}
		out = append(out, t)
	}
	return out
}

// runBrowser runs commands.test_browser once over case files in dir.
func (m *mainTestRun) runBrowser(dir string, files []string, label string) (sideResult, *pipeline.StepOutcome, error) {
	cov, err := os.MkdirTemp("", "no-mistakes-main-browser-")
	if err != nil {
		return sideResult{}, nil, err
	}
	defer os.RemoveAll(cov)
	shots, err := os.MkdirTemp("", "no-mistakes-main-browser-shots-")
	if err != nil {
		return sideResult{}, nil, err
	}
	defer os.RemoveAll(shots)
	env := stepEnvironmentWith(m.sctx, coverageDirEnv+"="+cov, screenshotDirEnv+"="+shots, browserTestsEnv+"="+strings.Join(files, "\n"))
	m.sctx.Log(fmt.Sprintf("main's old browser cases: %s: %s", label, m.browserCmd))
	output, code, err := runBoundedShellCommandIn(m.sctx, dir, env, m.browserCmd)
	if err != nil {
		logConfiguredCommandOutput(m.sctx, output, types.StepTest)
		if outcome, stepErr, ok := commandTimeoutOutcome(m.sctx, err); ok {
			return sideResult{}, outcome, stepErr
		}
		return sideResult{}, nil, fmt.Errorf("run commands.test_browser on main's old cases: %w", err)
	}
	if code != 0 {
		logConfiguredCommandOutput(m.sctx, output, types.StepTest)
	}
	res := sideResult{results: map[string]map[string]maintests.Result{}, code: code}
	for id, rec := range readCoverageDir(cov, m.sctx.Run.ID).records {
		if res.results[rec.File] == nil {
			res.results[rec.File] = map[string]maintests.Result{}
		}
		r := maintests.ResultFail
		if rec.Status == browserTestPassed {
			r = maintests.ResultPass
		}
		res.results[rec.File][id] = r
		res.readable = true
	}
	return res, nil, nil
}

func (m *mainTestRun) runBrowserFiles(files []oldFile) ([]types.MainTest, *pipeline.StepOutcome, error) {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.path
	}
	undo, err := m.overlay(files)
	if err != nil {
		return nil, nil, err
	}
	branch, outcome, err := m.runBrowser(m.sctx.WorkDir, paths, "main's cases against the branch")
	if uerr := undo(); uerr != nil {
		return nil, nil, uerr
	}
	if outcome != nil || err != nil {
		return nil, outcome, err
	}
	var baselineFiles []string
	for _, f := range files {
		if needsBaseline(sideResult{results: branch.results, code: 0}, f.path) || len(branch.results[f.path]) == 0 && branch.code != 0 {
			baselineFiles = append(baselineFiles, f.path)
		}
	}
	main := sideResult{results: map[string]map[string]maintests.Result{}}
	if len(baselineFiles) > 0 {
		dir, err := m.mainCheckout()
		if err != nil {
			return nil, nil, err
		}
		if main, outcome, err = m.runBrowser(dir, baselineFiles, "baseline on main"); outcome != nil || err != nil {
			return nil, outcome, err
		}
	}
	var out []types.MainTest
	for _, f := range files {
		// One invocation ran every case file, so its exit code speaks only
		// for a file that reported nothing.
		fb := sideResult{results: branch.results, readable: branch.readable}
		if len(branch.results[f.path]) == 0 {
			fb.code = branch.code
		}
		tests := classifyOldTests(f, fb, main)
		if len(tests) == 0 {
			tests = []types.MainTest{{File: f.path, Status: maintests.StatusNotRun, MainBlob: f.mainBlob, BranchFile: f.branchPath, BranchBlob: f.branchBlob, Browser: true, Detail: "the browser harness recorded no test for it"}}
		}
		if err := m.markMissing(f, tests, func(file string) (sideResult, *pipeline.StepOutcome, error) {
			return m.runBrowser(m.sctx.WorkDir, []string{file}, "the branch's "+file+", to name its cases")
		}); err != nil {
			return nil, nil, err
		}
		out = append(out, tests...)
	}
	return out, nil, nil
}

// applyMainTestOverrides attaches this run's overrides to the record. A
// refused override fails the step: the coding agent proposed something code
// will not accept.
func applyMainTestOverrides(sctx *pipeline.StepContext, rec *maintests.Record) error {
	ovs, err := runMainTestOverrides(sctx)
	if err != nil {
		return err
	}
	keys := map[string]bool{}
	if sctx.Decisions != nil {
		for _, d := range sctx.Decisions.Items {
			keys[d.Key] = true
		}
	}
	intent := sctx.UserIntent
	if sctx.Run.Intent != nil {
		intent += "\n" + *sctx.Run.Intent
	}
	refused, void := maintests.Apply(rec, ovs, keys, intent)
	for _, o := range void {
		sctx.Log(fmt.Sprintf("main-test override for %s :: %s is void: main's version of the file is no longer blob %s", o.File, o.Name, o.MainBlob))
	}
	if len(refused) > 0 {
		lines := make([]string, len(refused))
		for i, r := range refused {
			lines[i] = r.String()
		}
		return fmt.Errorf("main-test overrides refused: %s. Fix the overrides file (one entry per test this run reported failing or missing) and run again", strings.Join(lines, "; "))
	}
	return nil
}

// runMainTestOverrides are the overrides the run was started with.
func runMainTestOverrides(sctx *pipeline.StepContext) ([]types.MainTestOverride, error) {
	body, supplied, err := sctx.DB.GetRunMainTestOverrides(sctx.Run.ID)
	if err != nil || !supplied {
		return nil, err
	}
	return maintests.ParseOverrides([]byte(body))
}

func saveMainTestRecord(sctx *pipeline.StepContext, rec *maintests.Record) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return sctx.DB.PutMainTestRecord(sctx.Run.ID, string(raw))
}

// loadMainTestRecord reads a run's record, or nil when it has none.
func loadMainTestRecord(sctx *pipeline.StepContext, runID string) (*maintests.Record, error) {
	raw, err := sctx.DB.GetMainTestRecord(runID)
	if err != nil || raw == "" {
		return nil, err
	}
	var rec maintests.Record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, fmt.Errorf("read run %s main-test record: %w", runID, err)
	}
	return &rec, nil
}

// addMainTestFindings puts the record's summary and its bounded list of
// tests that did not plainly pass on the Test step's findings.
func addMainTestFindings(r *testRun, rec *maintests.Record) {
	counts := map[string]int{}
	for _, t := range rec.Tests {
		counts[t.Status]++
	}
	r.findings.MainTests = maintests.Notable(rec)
	summary := "Main's old tests: " + rec.Note
	if rec.Note == "" {
		var parts []string
		for _, s := range []string{maintests.StatusPass, maintests.StatusFailing, maintests.StatusMissing, maintests.StatusFailsOnMain, maintests.StatusSkipped, maintests.StatusNotRun} {
			if counts[s] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", counts[s], s))
			}
		}
		summary = fmt.Sprintf("Main's old tests (main's version of each test file the branch changed, moved or deleted, run against the branch at base %s): %s", shortSHA(rec.BaseTip), strings.Join(parts, ", "))
		if n := len(rec.Overridden()); n > 0 {
			summary += fmt.Sprintf("; %d covered by an override the review judges", n)
		}
	}
	r.summaries = append(r.summaries, summary)
}

// oldMainTestsOutcome stops the step with maintests.Flag: the branch's tests
// all passed and the listed old tests fail or are missing with no current
// override. The protocol for the coding agent rides with it (axi renders
// the same text, OldMainTestsProtocol).
func oldMainTestsOutcome(r *testRun, rec *maintests.Record) *pipeline.StepOutcome {
	uncovered := rec.Uncovered()
	for _, t := range uncovered {
		r.findings.Items = append(r.findings.Items, Finding{
			Severity:    types.FindingSeverityError,
			Action:      types.ActionAutoFix,
			Category:    types.FindingCategoryOldMainTest,
			File:        t.File,
			Description: fmt.Sprintf("main's old test %q %s against the branch (main blob %s)", t.Name, t.Status, t.MainBlob),
		})
	}
	r.findings.Verdict = types.TestVerdictNoGo
	r.findings.TestingSummary = strings.Join(r.summaries, ". ") + "."
	findingsJSON, _ := json.Marshal(r.findings)
	return &pipeline.StepOutcome{
		Findings: string(findingsJSON),
		ExitCode: 1,
		Stop:     fmt.Sprintf("%s: the branch's own tests all passed; %d of main's old tests fail or are missing against the branch with no current override (run `no-mistakes axi main-tests` for the record)", maintests.Flag, len(uncovered)),
	}
}

// carryMainTestRecord re-stamps the resumed run's old-test record for this
// run when the whole Test step would be carried, and reports whether it may
// be: not when that record was taken against another base tip, or when a
// counted test in it has no override in this run.
func carryMainTestRecord(sctx *pipeline.StepContext) bool {
	if sctx.DB == nil {
		return true
	}
	prev, err := loadMainTestRecord(sctx, sctx.Resume.FromRunID)
	if err != nil {
		sctx.Log(fmt.Sprintf("not carrying Test: %v", err))
		return false
	}
	if prev == nil {
		return true
	}
	facts, err := sctx.DB.GetRunResumeFacts(sctx.Run.ID)
	if err != nil || facts == nil || facts.BaseTipSHA != prev.BaseTip {
		sctx.Log("not carrying Test: main's old tests were run against another base tip")
		return false
	}
	rec := *prev
	rec.Tests = slices.Clone(prev.Tests)
	if err := applyMainTestOverrides(sctx, &rec); err != nil || len(rec.Uncovered()) > 0 {
		sctx.Log("not carrying Test: main's old tests have a failure with no current override")
		return false
	}
	rec.Head = sctx.Run.HeadSHA
	if err := saveMainTestRecord(sctx, &rec); err != nil {
		sctx.Log(fmt.Sprintf("not carrying Test: %v", err))
		return false
	}
	return true
}
