package steps

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Browser tests and their coverage record (NM-D3).
//
// commands.test_browser gets three variables:
//   - NO_MISTAKES_SCREENSHOT_DIR: where visual checks save <name>.png beside
//     a one-line <name>.txt expectation.
//   - NO_MISTAKES_COVERAGE_DIR: an empty directory. A harness that records
//     coverage writes plan.json (the tests it will run) and startup.json (the
//     sources loaded at server start-up) before its first test, then one
//     tests/<name>.json per finished test, as it finishes, with the test's
//     status and the repository files it executed.
//   - NO_MISTAKES_BROWSER_TESTS: set only on a selective re-run; the test ids
//     (or test files) to run, one per line.
//
// With NO_MISTAKES_BROWSER_LIST=1 the harness only writes plan.json for the
// whole suite. A harness that writes none of this still works: every re-run
// then runs every browser test.
//
// The finished records are also the browser tests' results ledger (NM-G3): a
// timed-out invocation keeps every finished test, and retry runs the rest.
const (
	coverageDirEnv      = "NO_MISTAKES_COVERAGE_DIR"
	browserTestsEnv     = "NO_MISTAKES_BROWSER_TESTS"
	browserListEnv      = "NO_MISTAKES_BROWSER_LIST"
	browserTestPassed   = "passed"
	maxCoverageFileSize = 16 << 20
	maxCoverageTests    = 5000
)

// browserCoverage is a run's coverage map: what each browser test executed at
// Head, so a resumed run can re-run only the tests a fix could affect.
type browserCoverage struct {
	Version int    `json:"version"`
	Head    string `json:"head"`
	// Startup are the sources loaded before the first test; a change to one
	// re-runs every browser test.
	Startup []string                      `json:"startup"`
	Tests   map[string]*browserTestRecord `json:"tests"`
	// Pending are tests this run planned and has no result for yet.
	Pending []string `json:"pending,omitempty"`
	// Hung counts this run's timed-out invocations per test that was the
	// first unfinished one, so the same test hanging twice stops the run.
	Hung map[string]int `json:"hung,omitempty"`
}

type browserTestRecord struct {
	File     string   `json:"file"`
	Status   string   `json:"status"`
	Complete bool     `json:"complete"`
	Sources  []string `json:"sources"`
	// Run is the run the record was taken in.
	Run string `json:"run"`
}

// plannedTest is one entry of a harness's plan.json.
type plannedTest struct {
	ID   string `json:"id"`
	File string `json:"file"`
}

func loadBrowserCoverage(sctx *pipeline.StepContext, runID, head string) *browserCoverage {
	if sctx.DB == nil || runID == "" {
		return nil
	}
	raw, err := sctx.DB.GetBrowserCoverage(runID)
	if err != nil || raw == "" {
		return nil
	}
	var c browserCoverage
	if json.Unmarshal([]byte(raw), &c) != nil || c.Head != head || c.Tests == nil {
		return nil
	}
	return &c
}

func (c *browserCoverage) save(sctx *pipeline.StepContext) {
	if sctx.DB == nil || c == nil {
		return
	}
	raw, err := json.Marshal(c)
	if err == nil {
		err = sctx.DB.PutBrowserCoverage(sctx.Run.ID, string(raw))
	}
	if err != nil {
		sctx.LogFile(fmt.Sprintf("warning: could not record the browser coverage map: %v", err))
	}
}

// carriedCoverage is the previous run's map, re-stamped for this run's head,
// when this run runs no browser test at all, so the next resume still has it.
func carriedCoverage(prev *browserCoverage, head string) *browserCoverage {
	if prev == nil {
		return nil
	}
	c := *prev
	c.Head = head
	c.Pending = nil
	c.Hung = nil
	return &c
}

// browserSelection is which browser tests one invocation runs.
type browserSelection struct {
	all    bool
	ids    []string // when !all; empty means none
	reason string
}

// selectBrowserTests decides a resumed run's browser tests from the previous
// run's map, the suite as it is now (current, from list mode), and the fix's
// product files. It runs every test on any doubt: no usable map or listing; a
// changed file coverage cannot see (stylesheets, migrations, config, the
// lockfile); a source loaded at server start-up; or a changed product file no
// test executed. Otherwise it runs the tests that executed a changed file,
// every test in a changed test file, and every test without a clean, complete
// pass in the map (new, failed, unfinished, or not fully attributed).
func selectBrowserTests(prev *browserCoverage, current []plannedTest, product []string) browserSelection {
	if prev == nil {
		return browserSelection{all: true, reason: "no coverage map from the run being resumed"}
	}
	if len(current) == 0 {
		return browserSelection{all: true, reason: "the browser suite could not be listed"}
	}
	byFile := map[string][]string{}
	currentIDs := make(map[string]bool, len(current))
	for _, t := range current {
		byFile[t.File] = append(byFile[t.File], t.ID)
		currentIDs[t.ID] = true
	}
	prevTestFiles := map[string]bool{}
	for _, rec := range prev.Tests {
		prevTestFiles[rec.File] = true
	}
	startup := make(map[string]bool, len(prev.Startup))
	for _, s := range prev.Startup {
		startup[s] = true
	}
	selected := map[string]bool{}
	for _, f := range product {
		if ids, ok := byFile[f]; ok {
			for _, id := range ids {
				selected[id] = true
			}
			continue
		}
		switch {
		case prevTestFiles[f], strings.HasSuffix(f, ".d.ts"):
			// a removed test file, or types with no runtime effect
			continue
		case !coverageVisible(f):
			return browserSelection{all: true, reason: fmt.Sprintf("%s is not code the coverage record can see", f)}
		case startup[f]:
			return browserSelection{all: true, reason: fmt.Sprintf("%s is loaded at server start-up", f)}
		case isUnitTestFile(f):
			continue
		}
		hit := false
		for id, rec := range prev.Tests {
			if currentIDs[id] && slices.Contains(rec.Sources, f) {
				selected[id] = true
				hit = true
			}
		}
		if !hit {
			return browserSelection{all: true, reason: fmt.Sprintf("no browser test executed %s", f)}
		}
	}
	for _, t := range current {
		rec := prev.Tests[t.ID]
		if rec == nil || rec.Status != browserTestPassed || !rec.Complete || rec.File != t.File {
			selected[t.ID] = true
		}
	}
	for _, id := range prev.Pending {
		if currentIDs[id] {
			selected[id] = true
		}
	}
	if len(selected) == len(current) {
		return browserSelection{all: true, reason: "every browser test is affected"}
	}
	ids := make([]string, 0, len(selected))
	for _, t := range current {
		if selected[t.ID] {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) == 0 {
		return browserSelection{reason: "no browser test executed a file the fix changed"}
	}
	return browserSelection{ids: ids, reason: fmt.Sprintf("%d of %d browser test(s) executed a file the fix changed or have no clean pass", len(ids), len(current))}
}

// coverageVisible reports whether a file is code whose execution the
// coverage record attributes to tests.
func coverageVisible(file string) bool {
	switch strings.ToLower(path.Ext(file)) {
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
		return true
	}
	return false
}

// isUnitTestFile is a test file no browser test can execute: unit tests run
// in their own runner.
func isUnitTestFile(file string) bool {
	base := path.Base(file)
	return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") || strings.Contains("/"+file, "/__tests__/")
}

// coverageOutput is what one invocation wrote to NO_MISTAKES_COVERAGE_DIR.
type coverageOutput struct {
	plan       []plannedTest
	planned    bool
	startup    []string
	hasStartup bool
	records    map[string]*browserTestRecord
}

// readCoverageDir reads one invocation's coverage directory. Malformed
// entries are dropped, which only ever makes a later run re-run more.
func readCoverageDir(dir, runID string) coverageOutput {
	out := coverageOutput{records: map[string]*browserTestRecord{}}
	var plan struct {
		Tests []plannedTest `json:"tests"`
	}
	if readCoverageJSON(filepath.Join(dir, "plan.json"), &plan) == nil {
		seen := map[string]bool{}
		for _, t := range plan.Tests {
			file, ok := cleanRepoPath(t.File)
			if t.ID == "" || !ok || seen[t.ID] {
				continue
			}
			seen[t.ID] = true
			out.plan = append(out.plan, plannedTest{ID: t.ID, File: file})
		}
		out.planned = len(out.plan) <= maxCoverageTests
		if !out.planned {
			out.plan = nil
		}
	}
	var startup struct {
		Sources []string `json:"sources"`
	}
	if readCoverageJSON(filepath.Join(dir, "startup.json"), &startup) == nil {
		out.startup = cleanRepoPaths(startup.Sources)
		out.hasStartup = true
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "tests"))
	for _, entry := range entries {
		if len(out.records) >= maxCoverageTests {
			break
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		var rec struct {
			ID       string   `json:"id"`
			File     string   `json:"file"`
			Status   string   `json:"status"`
			Complete bool     `json:"complete"`
			Sources  []string `json:"sources"`
		}
		if readCoverageJSON(filepath.Join(dir, "tests", entry.Name()), &rec) != nil || rec.ID == "" {
			continue
		}
		file, ok := cleanRepoPath(rec.File)
		if !ok {
			continue
		}
		out.records[rec.ID] = &browserTestRecord{File: file, Status: rec.Status, Complete: rec.Complete, Sources: cleanRepoPaths(rec.Sources), Run: runID}
	}
	return out
}

func readCoverageJSON(file string, v any) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxCoverageFileSize {
		return errors.New("not a bounded regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCoverageFileSize))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// cleanRepoPath accepts a repository-relative slash path and nothing else.
func cleanRepoPath(p string) (string, bool) {
	p = path.Clean(filepath.ToSlash(strings.TrimSpace(p)))
	if p == "" || p == "." || path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") || filepath.IsAbs(p) {
		return "", false
	}
	return p, true
}

func cleanRepoPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if clean, ok := cleanRepoPath(p); ok {
			out = append(out, clean)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// mergeCoverage folds one invocation's output into the run's map. base holds
// the records this invocation did not re-run (nil on a full run). selected is
// what was asked for (nil: everything). current, when known, is the whole
// suite now, so tests that no longer exist are dropped. A test that was
// planned and has no record is pending. It returns nil when the harness wrote
// no plan, so no map is kept and a later resume runs every test.
func mergeCoverage(base *browserCoverage, out coverageOutput, head string, current []plannedTest) *browserCoverage {
	if !out.planned {
		return nil
	}
	m := &browserCoverage{Version: 1, Head: head, Tests: map[string]*browserTestRecord{}}
	if base != nil {
		m.Startup = base.Startup
		m.Hung = base.Hung
		for id, rec := range base.Tests {
			m.Tests[id] = rec
		}
	}
	if out.hasStartup {
		m.Startup = out.startup
	}
	if current != nil {
		exists := make(map[string]bool, len(current))
		for _, t := range current {
			exists[t.ID] = true
		}
		for id := range m.Tests {
			if !exists[id] {
				delete(m.Tests, id)
			}
		}
	}
	for _, t := range out.plan {
		if rec := out.records[t.ID]; rec != nil {
			m.Tests[t.ID] = rec
			continue
		}
		delete(m.Tests, t.ID)
		m.Pending = append(m.Pending, t.ID)
	}
	return m
}

// failedBrowserTests lists the ids this invocation recorded as not passed.
func (o coverageOutput) failedBrowserTests() []string {
	var ids []string
	for id, rec := range o.records {
		if rec.Status != browserTestPassed {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// listBrowserSuite runs the harness in list mode. It returns nil when the
// harness does not support it, which makes the resume run every test.
func listBrowserSuite(sctx *pipeline.StepContext, browserCmd string) []plannedTest {
	dir, err := os.MkdirTemp("", "no-mistakes-browser-list-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	env := stepEnvironmentWith(sctx, coverageDirEnv+"="+dir, browserListEnv+"=1")
	sctx.Log("listing the browser tests")
	output, exitCode, err := runBoundedShellCommand(sctx, env, browserCmd)
	if err != nil || exitCode != 0 {
		logConfiguredCommandOutput(sctx, output, types.StepTest)
		sctx.Log("the browser suite could not be listed; running every browser test")
		return nil
	}
	out := readCoverageDir(dir, sctx.Run.ID)
	if !out.planned {
		return nil
	}
	return out.plan
}
