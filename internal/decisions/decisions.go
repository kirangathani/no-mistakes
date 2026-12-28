// Package decisions owns the human decisions a run is validated against,
// supplied with `axi run --decisions <file>` apart from the task text in
// --intent. The file is JSON Lines, one decision per line:
//
//	{"key":"...","text":"...","source":"gate|reviewer-question|firstmate-conversation|captain-in-window|intent-conversation","outcome":"change|no-change","finding":"...","recorded_at":"RFC 3339, UTC"}
//
// Three fields are optional: "supersedes" names the key of an earlier decision
// this one reverses (both stay; the later one stands), and "quote" with "role"
// (captain or dispatcher) carry the conversation turn an intent-conversation
// decision was found in. A line without them encodes exactly as before.
//
// An empty file means "decisions supplied, none yet"; no flag means the caller
// does not use this channel. The CLI snapshots the file before the push, so a
// later edit cannot change what a run saw, and binds the snapshot to the run
// by its ID (a push option carries only the ID, never the content).
package decisions

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kunchenguid/no-mistakes/internal/intent"
	"github.com/oklog/ulid/v2"
)

const (
	// MaxFileBytes bounds the file; a task's decisions are kilobytes.
	MaxFileBytes = 1 << 20
	maxDecisions = 2000
	// retention is how long an unused snapshot is kept. ponytail: age-only
	// pruning, as for conversation captures.
	retention = 14 * 24 * time.Hour
)

var (
	sources  = map[string]bool{"gate": true, "reviewer-question": true, "firstmate-conversation": true, "captain-in-window": true, SourceIntentConversation: true}
	outcomes = map[string]bool{"change": true, "no-change": true}
	roles    = map[string]bool{"captain": true, "dispatcher": true}
)

// SourceIntentConversation marks a decision the intent step found in the
// captured conversation and added to the run's list (pipeline additions).
const SourceIntentConversation = "intent-conversation"

// Decision is one recorded decision. Text and Finding are credential-redacted
// when the file is read.
type Decision struct {
	Key        string `json:"key"`
	Text       string `json:"text"`
	Source     string `json:"source"`
	Outcome    string `json:"outcome"`
	Finding    string `json:"finding"`
	RecordedAt string `json:"recorded_at"`
	Supersedes string `json:"supersedes,omitempty"`
	Quote      string `json:"quote,omitempty"`
	Role       string `json:"role,omitempty"`
}

// Record is a run's decisions. A nil *Record means none were supplied and none
// were found; an empty one means supplied, none yet.
type Record struct {
	Items []Decision
	// Supplied is set when the caller supplied the record (--decisions), as
	// opposed to a list holding only decisions the intent step found.
	Supplied bool
}

type line struct {
	Key        *string `json:"key"`
	Text       *string `json:"text"`
	Source     *string `json:"source"`
	Outcome    *string `json:"outcome"`
	Finding    *string `json:"finding"`
	RecordedAt *string `json:"recorded_at"`
	Supersedes string  `json:"supersedes"`
	Quote      string  `json:"quote"`
	Role       string  `json:"role"`
}

// Parse validates a decisions file and redacts credentials in it. Every field
// is required and must be a string; finding may be empty. A bad line, a value
// outside its set, or a repeated key refuses the whole file.
func Parse(data []byte) (*Record, error) {
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("decisions file exceeds %d bytes", MaxFileBytes)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("decisions file must be UTF-8 text")
	}
	r := &Record{Items: []Decision{}, Supplied: true}
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), MaxFileBytes)
	n := 0
	for sc.Scan() {
		n++
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 {
			continue
		}
		if raw[0] != '{' {
			return nil, fmt.Errorf("decisions line %d: not a JSON object", n)
		}
		var l line
		if err := json.Unmarshal(raw, &l); err != nil {
			return nil, fmt.Errorf("decisions line %d: %w", n, err)
		}
		for name, v := range map[string]*string{"key": l.Key, "text": l.Text, "source": l.Source, "outcome": l.Outcome, "finding": l.Finding, "recorded_at": l.RecordedAt} {
			if v == nil {
				return nil, fmt.Errorf("decisions line %d: missing string field %q", n, name)
			}
		}
		d := Decision{Key: strings.TrimSpace(*l.Key), Text: *l.Text, Source: *l.Source, Outcome: *l.Outcome, Finding: *l.Finding, RecordedAt: *l.RecordedAt,
			Supersedes: strings.TrimSpace(l.Supersedes), Quote: l.Quote, Role: l.Role}
		switch {
		case d.Key == "":
			return nil, fmt.Errorf("decisions line %d: empty key", n)
		case strings.TrimSpace(d.Text) == "":
			return nil, fmt.Errorf("decisions line %d: empty text", n)
		case !sources[d.Source]:
			return nil, fmt.Errorf("decisions line %d: source %q is not gate, reviewer-question, firstmate-conversation or captain-in-window", n, d.Source)
		case !outcomes[d.Outcome]:
			return nil, fmt.Errorf("decisions line %d: outcome %q is not change or no-change", n, d.Outcome)
		case seen[d.Key]:
			return nil, fmt.Errorf("decisions line %d: key %q repeats", n, d.Key)
		case d.Role != "" && !roles[d.Role]:
			return nil, fmt.Errorf("decisions line %d: role %q is not captain or dispatcher", n, d.Role)
		case d.Supersedes == d.Key:
			return nil, fmt.Errorf("decisions line %d: key %q supersedes itself", n, d.Key)
		}
		at, err := time.Parse(time.RFC3339, d.RecordedAt)
		if err != nil {
			return nil, fmt.Errorf("decisions line %d: recorded_at: %w", n, err)
		}
		// The contract is RFC 3339 in UTC: a nonzero offset is refused rather
		// than converted, so every recorded time reads the same everywhere.
		if _, offset := at.Zone(); offset != 0 {
			return nil, fmt.Errorf("decisions line %d: recorded_at %q is not UTC", n, d.RecordedAt)
		}
		if len(r.Items) == maxDecisions {
			return nil, fmt.Errorf("decisions file has more than %d decisions", maxDecisions)
		}
		seen[d.Key] = true
		d.Text, d.Finding, d.Quote = intent.RedactSecrets(d.Text), intent.RedactSecrets(d.Finding), intent.RedactSecrets(d.Quote)
		r.Items = append(r.Items, d)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read decisions: %w", err)
	}
	return r, nil
}

// Encode renders the canonical JSON Lines form, which Parse reads back.
func (r *Record) Encode() []byte {
	var b bytes.Buffer
	for _, d := range r.Items {
		line, _ := json.Marshal(d)
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// SupersededBy maps each key that does not stand to the key of the decision
// that replaces it. A supersedes link holds only over an older statement: when
// the decision it names was recorded later (the caller re-recorded that key
// with a newer ruling), the named decision stands and the link's own decision
// does not. A key absent from the map stands.
func (r *Record) SupersededBy() map[string]string {
	out := map[string]string{}
	if r == nil {
		return out
	}
	byKey := make(map[string]Decision, len(r.Items))
	for _, d := range r.Items {
		byKey[d.Key] = d
	}
	replace := func(old, by Decision) {
		if cur, ok := out[old.Key]; ok && !RecordedBefore(byKey[cur], by) {
			return // an even later decision already replaces it
		}
		out[old.Key] = by.Key
	}
	for _, d := range r.Items {
		target, ok := byKey[d.Supersedes]
		if d.Supersedes == "" || !ok {
			continue
		}
		if RecordedBefore(target, d) {
			replace(target, d)
		} else {
			replace(d, target)
		}
	}
	return out
}

// RecordedBefore reports whether a was recorded strictly before b. Parse
// guarantees both times are RFC 3339; an unreadable one counts as the zero
// time.
func RecordedBefore(a, b Decision) bool {
	ta, _ := time.Parse(time.RFC3339, a.RecordedAt)
	tb, _ := time.Parse(time.RFC3339, b.RecordedAt)
	return ta.Before(tb)
}

// Merge is the one list every step reads: the caller's record followed by the
// intent step's additions, an addition whose key the record already holds
// being left out (the caller handed it back). Nil when both are empty.
func Merge(recorded *Record, additions []Decision) *Record {
	if len(additions) == 0 {
		return recorded
	}
	out := &Record{Items: []Decision{}}
	have := map[string]bool{}
	if recorded != nil {
		out.Items = append(out.Items, recorded.Items...)
		out.Supplied = recorded.Supplied
		for _, d := range recorded.Items {
			have[d.Key] = true
		}
	}
	for _, d := range additions {
		if !have[d.Key] {
			have[d.Key] = true
			out.Items = append(out.Items, d)
		}
	}
	return out
}

// Diff is what changed from a base record to the current one, keyed by key.
type Diff struct {
	// Added are keys the base does not have, Changed keys whose text or
	// outcome differ, both as they are now; Withdrawn are base keys no longer
	// present, as they were.
	Added, Changed, Withdrawn []Decision
}

// Empty reports whether nothing changed.
func (d Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Changed) == 0 && len(d.Withdrawn) == 0
}

// Compare diffs cur against base. A nil record counts as empty.
func Compare(base, cur *Record) Diff {
	var was, is []Decision
	if base != nil {
		was = base.Items
	}
	if cur != nil {
		is = cur.Items
	}
	byKey := make(map[string]Decision, len(was))
	for _, d := range was {
		byKey[d.Key] = d
	}
	present := make(map[string]bool, len(is))
	var diff Diff
	for _, d := range is {
		present[d.Key] = true
		old, ok := byKey[d.Key]
		switch {
		case !ok:
			diff.Added = append(diff.Added, d)
		case old.Text != d.Text || old.Outcome != d.Outcome:
			diff.Changed = append(diff.Changed, d)
		}
	}
	for _, d := range was {
		if !present[d.Key] {
			diff.Withdrawn = append(diff.Withdrawn, d)
		}
	}
	return diff
}

// Snapshot is a validated capture of a decisions file, bound to one
// submission (repository, branch, head) and claimed by ID.
type Snapshot struct {
	ID         string `json:"id"`
	RepoID     string `json:"repo_id"`
	Branch     string `json:"branch"`
	HeadSHA    string `json:"head_sha"`
	SourcePath string `json:"source_path"`
	SHA256     string `json:"sha256"`
	Count      int    `json:"count"`
	CapturedAt int64  `json:"captured_at"`
}

const (
	manifestName = "capture.json"
	bodyName     = "decisions.jsonl"
)

// Capture reads source once, validates and redacts it, and stores it under
// root. Nothing is written for an invalid file.
func Capture(root, source, repoID, branch, head string) (*Snapshot, error) {
	if !filepath.IsAbs(source) {
		return nil, fmt.Errorf("decisions path must be absolute")
	}
	f, err := os.Open(source)
	if err != nil {
		return nil, fmt.Errorf("read decisions: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read decisions: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("decisions must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read decisions: %w", err)
	}
	rec, err := Parse(data)
	if err != nil {
		return nil, err
	}
	body := rec.Encode()
	sum := sha256.Sum256(body)
	s := &Snapshot{
		ID: ulid.Make().String(), RepoID: repoID, Branch: branch, HeadSHA: head, SourcePath: source,
		SHA256: hex.EncodeToString(sum[:]), Count: len(rec.Items), CapturedAt: time.Now().Unix(),
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	prune(root, time.Now().Add(-retention))
	dir := filepath.Join(root, s.ID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	manifest, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(dir, bodyName), body, 0o400); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	// The manifest is written last: a capture without one is incomplete.
	if err := os.WriteFile(filepath.Join(dir, manifestName), manifest, 0o400); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return s, nil
}

// Resolve loads the capture id for exactly this submission. An empty id is
// "not supplied" (nil, nil); anything else that does not match, or whose bytes
// changed, is an error.
func Resolve(root, id, repoID, branch, head string) (*Record, error) {
	if id == "" {
		return nil, nil
	}
	if _, err := ulid.ParseStrict(id); err != nil {
		return nil, fmt.Errorf("invalid decisions capture ID")
	}
	dir := filepath.Join(root, id)
	b, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return nil, fmt.Errorf("decisions capture %s: %w", id, err)
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil || s.ID != id {
		return nil, fmt.Errorf("decisions capture %s: unreadable manifest", id)
	}
	if s.RepoID != repoID || s.Branch != branch || s.HeadSHA != head {
		return nil, fmt.Errorf("decisions capture %s belongs to another submission", id)
	}
	body, err := os.ReadFile(filepath.Join(dir, bodyName))
	if err != nil {
		return nil, fmt.Errorf("decisions capture %s: %w", id, err)
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != s.SHA256 {
		return nil, fmt.Errorf("decisions capture %s: digest mismatch", id)
	}
	return Parse(body)
}

func prune(root string, cutoff time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		id, err := ulid.ParseStrict(e.Name())
		if err != nil || !e.IsDir() {
			continue
		}
		if ulid.Time(id.Time()).Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}
