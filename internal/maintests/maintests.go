// Package maintests owns main's old tests: main's version of each test file a
// branch changed, moved or deleted, run against the branch's code by the Test
// step once the branch's own tests pass, and the overrides the coding agent
// proposes for the ones the task or a decision made outdated
// (`axi run --main-test-overrides`). The design, the statuses and the direct
// route are owned by docs/src/content/docs/concepts/main-tests.md.
//
// Code decides everything here. The coding agent only proposes an override;
// Apply refuses one that names a test the run did not report failing, cites a
// decision the run does not hold, or quotes words the task text does not
// contain, and voids one whose main blob is not main's current version. The
// reviewer judges each applied override (steps/review_main_tests.go).
package maintests

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// Flag is the outcome a run carries, emitted by code in exactly one case: the
// branch's own tests all passed and at least one of main's old tests fails or
// is missing against the branch with no current override.
const Flag = "OLD_MAIN_TESTS_ONLY"

// Statuses of one old test. Failing and Missing are the counted ones: the test
// passes on main and does not pass against the branch, and the branch's
// version of the file still names it (failing) or no longer does (missing).
const (
	StatusPass        = "pass"
	StatusFailing     = "failing"
	StatusMissing     = "missing"
	StatusFailsOnMain = "fails-on-main"
	StatusSkipped     = "skipped"
	StatusNotRun      = "not-run"
)

// Counted reports whether a test stops the step unless an override covers it.
func Counted(t types.MainTest) bool {
	return t.Status == StatusFailing || t.Status == StatusMissing
}

// Record is one run's old-test result, stored per run (db fork table
// run_main_tests) and read by the direct route, the Review step, the PR body
// and `axi main-tests`.
type Record struct {
	Version int `json:"version"`
	// RunID is the run whose Test step ran these tests; a run on the direct
	// route keeps the record of the run that ran them.
	RunID   string `json:"run_id"`
	Head    string `json:"head"`
	BaseTip string `json:"base_tip"`
	// BranchTestsPassed is set when the branch's own tests all passed, which
	// is the only case old tests run at all.
	BranchTestsPassed bool `json:"branch_tests_passed"`
	// Note says why no old test ran, when none did.
	Note  string           `json:"note,omitempty"`
	Tests []types.MainTest `json:"tests"`
}

// Uncovered are the counted tests no override covers.
func (r *Record) Uncovered() []types.MainTest {
	var out []types.MainTest
	for _, t := range r.Tests {
		if Counted(t) && t.Override == nil {
			out = append(out, t)
		}
	}
	return out
}

// Overridden are the counted tests an override covers.
func (r *Record) Overridden() []types.MainTest {
	var out []types.MainTest
	for _, t := range r.Tests {
		if Counted(t) && t.Override != nil {
			out = append(out, t)
		}
	}
	return out
}

// IsTestFile reports whether a path is a unit test file whose old version the
// Test step runs. The patterns are firstmate's fm-assert-tests-kept.sh set
// plus Go's: tests/*.test.sh at any depth, test_*.py and *_test.py,
// *.test.* and *.spec.* for JS/TS, and *_test.go.
func IsTestFile(p string) bool {
	if strings.HasSuffix(p, ".test.sh") && (strings.HasPrefix(p, "tests/") || strings.Contains(p, "/tests/")) {
		return true
	}
	base := path.Base(p)
	if strings.HasSuffix(base, "_test.go") {
		return true
	}
	if strings.HasSuffix(base, ".py") && (strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")) {
		return true
	}
	for _, kind := range []string{".test.", ".spec."} {
		if i := strings.LastIndex(base, kind); i > 0 {
			switch base[i+len(kind):] {
			case "js", "jsx", "ts", "tsx", "mjs", "cjs", "mts", "cts":
				return true
			}
		}
	}
	return false
}

// MaxOverridesBytes bounds an overrides file.
const MaxOverridesBytes = 1 << 20

// ParseOverrides validates an overrides file: JSON Lines, one override per
// line, every field a string, file, name, status, main_blob and reason
// required, status failing or missing, main_blob a full hex object id, and
// exactly one of decision and task. A repeated (file, name) refuses the whole
// file. Matching is by equality, so no value is a pattern.
func ParseOverrides(data []byte) ([]types.MainTestOverride, error) {
	if len(data) > MaxOverridesBytes {
		return nil, fmt.Errorf("main-test overrides file exceeds %d bytes", MaxOverridesBytes)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("main-test overrides file must be UTF-8 text")
	}
	out := []types.MainTestOverride{}
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), MaxOverridesBytes)
	n := 0
	for sc.Scan() {
		n++
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		var o types.MainTestOverride
		if err := dec.Decode(&o); err != nil {
			return nil, fmt.Errorf("main-test overrides line %d: %w", n, err)
		}
		if err := checkOverride(o); err != nil {
			return nil, fmt.Errorf("main-test overrides line %d: %w", n, err)
		}
		k := key(o.File, o.Name)
		if seen[k] {
			return nil, fmt.Errorf("main-test overrides line %d: %s :: %s is listed twice", n, o.File, o.Name)
		}
		seen[k] = true
		out = append(out, o)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read main-test overrides: %w", err)
	}
	return out, nil
}

func checkOverride(o types.MainTestOverride) error {
	for name, v := range map[string]string{"file": o.File, "name": o.Name, "status": o.Status, "main_blob": o.MainBlob, "reason": o.Reason} {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%q is required", name)
		}
	}
	if o.Status != StatusFailing && o.Status != StatusMissing {
		return fmt.Errorf("status must be %q or %q, got %q", StatusFailing, StatusMissing, o.Status)
	}
	if !isObjectID(o.MainBlob) {
		return fmt.Errorf("main_blob must be the full git blob id of main's version of the file")
	}
	if (strings.TrimSpace(o.Decision) == "") == (strings.TrimSpace(o.Task) == "") {
		return fmt.Errorf("exactly one of \"decision\" (a decision key) and \"task\" (words quoted from the task text) is required")
	}
	return nil
}

func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// EncodeOverrides is the canonical form an overrides file is stored in.
func EncodeOverrides(ovs []types.MainTestOverride) []byte {
	var b bytes.Buffer
	for _, o := range ovs {
		line, _ := json.Marshal(o)
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func key(file, name string) string { return file + "\x00" + name }

// Refusal is an override Apply refused, with why.
type Refusal struct {
	Override types.MainTestOverride
	Reason   string
}

func (r Refusal) String() string {
	return fmt.Sprintf("%s :: %s (%s): %s", r.Override.File, r.Override.Name, r.Override.Status, r.Reason)
}

// Apply attaches each override to the counted test it names, in place. An
// override is refused when no counted test of rec has its file, name and
// status, when it cites a decision key the run does not hold, or when its task
// words are not in the task text; it is void, and covers nothing, when its
// main blob is not the blob the test was run from.
func Apply(rec *Record, ovs []types.MainTestOverride, decisionKeys map[string]bool, intent string) (refused []Refusal, void []types.MainTestOverride) {
	byKey := map[string]int{}
	for i, t := range rec.Tests {
		rec.Tests[i].Override = nil
		if Counted(t) {
			byKey[key(t.File, t.Name)] = i
		}
	}
	task := normalizeWords(intent)
	for _, o := range ovs {
		i, ok := byKey[key(o.File, o.Name)]
		switch {
		case !ok:
			refused = append(refused, Refusal{o, "this run reported no such test failing or missing"})
		case rec.Tests[i].Status != o.Status:
			refused = append(refused, Refusal{o, fmt.Sprintf("this run reported it %s", rec.Tests[i].Status)})
		case o.Decision != "" && !decisionKeys[strings.TrimSpace(o.Decision)]:
			refused = append(refused, Refusal{o, fmt.Sprintf("the run holds no decision with key %q", o.Decision)})
		case o.Task != "" && !strings.Contains(task, normalizeWords(o.Task)):
			refused = append(refused, Refusal{o, "the task text (--intent) does not contain the quoted words"})
		case rec.Tests[i].MainBlob != o.MainBlob:
			void = append(void, o)
		default:
			cp := o
			rec.Tests[i].Override = &cp
		}
	}
	return refused, void
}

func normalizeWords(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// SortTests orders a record's tests by file then name.
func SortTests(tests []types.MainTest) {
	slices.SortStableFunc(tests, func(a, b types.MainTest) int {
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// MaxNotable bounds the old tests a findings payload carries; the whole
// record is in the run's main-test record.
const MaxNotable = 200

// Notable are the record's tests that did not plainly pass, bounded, for the
// Test step's findings.
func Notable(rec *Record) []types.MainTest {
	var out []types.MainTest
	for _, t := range rec.Tests {
		if t.Status != StatusPass && len(out) < MaxNotable {
			out = append(out, t)
		}
	}
	return out
}

// Protocol is the whole procedure for the coding agent, printed with the
// Flag outcome and nowhere else, so it needs no second lookup.
func Protocol() []string {
	return []string{
		Flag + ": your branch's own tests all passed. Each test in old_main_tests is main's version of a test file your branch changed, moved or deleted, run against your branch's code: it passes on main and fails against your branch (failing), or your branch's version of the file no longer has it (missing).",
		"Decide each one. If your code broke behaviour that should survive, fix the code (and its tests), commit, and run `no-mistakes axi run` again as usual. If the task text or a recorded decision made the test outdated, propose an override for it. Never both for one test.",
		`An override is one JSON line per test in a file kept outside the repository, no wildcards, file, name, status and main_blob copied exactly from old_main_tests: {"file":"<file>","name":"<name>","status":"failing|missing","main_blob":"<main_blob>","reason":"<why the task or decision makes it outdated>","decision":"<decision key>"} - or "task":"<words quoted verbatim from --intent>" in place of "decision".`,
		`Then run: no-mistakes axi run --intent "<the same intent>" --decisions <your decisions file, if any> --main-test-overrides <overrides file>`,
		"With no code change and an override for every listed test, that run goes straight to Review: no test runs again, and the reviewer approves, rejects or sends to the captain each override. A code change runs Test again under the usual rules: pass the overrides file again then too. An override for a test this run did not list is refused.",
	}
}
