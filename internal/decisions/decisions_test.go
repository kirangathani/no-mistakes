package decisions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func dline(key, text string) string {
	return `{"key":"` + key + `","text":"` + text + `","source":"gate","outcome":"change","finding":"F1","recorded_at":"2026-12-26T10:00:00Z"}`
}

func TestParse_EmptyFileIsSuppliedWithNoDecisions(t *testing.T) {
	r, err := Parse([]byte("\n"))
	if err != nil || r == nil || len(r.Items) != 0 {
		t.Fatalf("Parse(empty) = %+v, %v; want an empty record", r, err)
	}
}

func TestParse_RefusesWhatTheContractRefuses(t *testing.T) {
	good := dline("k1", "do X")
	for name, body := range map[string]string{
		"not JSON":          "nope",
		"not an object":     `["k"]`,
		"missing field":     `{"key":"k","text":"t","source":"gate","outcome":"change","recorded_at":"2026-12-26T10:00:00Z"}`,
		"non-string field":  strings.Replace(good, `"finding":"F1"`, `"finding":7`, 1),
		"null field":        strings.Replace(good, `"finding":"F1"`, `"finding":null`, 1),
		"bad source":        strings.Replace(good, `"source":"gate"`, `"source":"slack"`, 1),
		"bad outcome":       strings.Replace(good, `"outcome":"change"`, `"outcome":"maybe"`, 1),
		"duplicate key":     good + "\n" + dline("k1", "do Y"),
		"bad timestamp":     strings.Replace(good, "2026-12-26T10:00:00Z", "yesterday", 1),
		"positive offset":   strings.Replace(good, "2026-12-26T10:00:00Z", "2026-12-26T10:00:00+05:30", 1),
		"negative offset":   strings.Replace(good, "2026-12-26T10:00:00Z", "2026-12-26T10:00:00-08:00", 1),
		"one-minute offset": strings.Replace(good, "2026-12-26T10:00:00Z", "2026-12-26T10:00:00+00:01", 1),
		"no zone":           strings.Replace(good, "2026-12-26T10:00:00Z", "2026-12-26T10:00:00", 1),
		"empty key":         dline("", "t"),
		"empty text":        dline("k", " "),
		"invalid UTF-8":     "\xff",
	} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if r, err := Parse([]byte(good + "\n" + strings.Replace(dline("k2", "y"), `"finding":"F1"`, `"finding":""`, 1))); err != nil || len(r.Items) != 2 {
		t.Fatalf("valid file refused: %v", err)
	}
}

func TestParse_RedactsCredentials(t *testing.T) {
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	r, err := Parse([]byte(dline("k", "use token "+secret)))
	if err != nil || strings.Contains(r.Items[0].Text, secret) {
		t.Fatalf("credential kept: %+v, %v", r, err)
	}
}

func TestCompare(t *testing.T) {
	rec := func(lines ...string) *Record {
		r, err := Parse([]byte(strings.Join(lines, "\n")))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	base := rec(dline("a", "A"), dline("b", "B"), dline("c", "C"))
	cur := rec(dline("a", "A"), dline("b", "B2"), dline("d", "D"))
	d := Compare(base, cur)
	if len(d.Added) != 1 || d.Added[0].Key != "d" || len(d.Changed) != 1 || d.Changed[0].Text != "B2" || len(d.Withdrawn) != 1 || d.Withdrawn[0].Key != "c" {
		t.Fatalf("diff = %+v", d)
	}
	outcome := rec(strings.Replace(dline("a", "A"), `"change"`, `"no-change"`, 1))
	if d := Compare(rec(dline("a", "A")), outcome); len(d.Changed) != 1 {
		t.Fatalf("an outcome change is not a change: %+v", d)
	}
	if !Compare(base, base).Empty() || len(Compare(nil, cur).Added) != 3 {
		t.Fatal("nil or identical records diffed wrong")
	}
}

func TestCaptureAndResolveAreBoundToTheSubmission(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(t.TempDir(), "decisions.jsonl")
	if err := os.WriteFile(src, []byte(dline("k", "do X")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Capture(root, src, "repo", "b", "h")
	if err != nil {
		t.Fatal(err)
	}
	// A later edit cannot change what the run sees.
	if err := os.WriteFile(src, []byte(dline("k", "do Y")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Resolve(root, s.ID, "repo", "b", "h")
	if err != nil || len(r.Items) != 1 || r.Items[0].Text != "do X" {
		t.Fatalf("Resolve = %+v, %v", r, err)
	}
	if _, err := Resolve(root, s.ID, "repo", "b", "other"); err == nil {
		t.Fatal("a capture resolved for another head")
	}
	if r, err := Resolve(root, "", "repo", "b", "h"); r != nil || err != nil {
		t.Fatal("an empty ID must mean not supplied")
	}
	if err := os.WriteFile(src, []byte("bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Capture(root, src, "repo", "b", "h"); err == nil {
		t.Fatal("an invalid file was captured")
	}
}

// recorded_at is RFC 3339 in UTC: Z, or an explicit zero offset, with or
// without fractional seconds.
func TestParse_AcceptsUTCTimes(t *testing.T) {
	for _, at := range []string{"2026-12-26T10:00:00Z", "2026-12-26T10:00:00.123Z", "2026-12-26T10:00:00+00:00"} {
		if _, err := Parse([]byte(strings.Replace(dline("k", "t"), "2026-12-26T10:00:00Z", at, 1))); err != nil {
			t.Errorf("%s refused: %v", at, err)
		}
	}
}

// The optional fields read back and encode only when set, so a line without
// them encodes exactly as before; a bad role or a self-supersede is refused.
func TestParse_OptionalFields(t *testing.T) {
	plain := dline("a", "A")
	r, err := Parse([]byte(plain))
	if err != nil || string(r.Encode()) != plain+"\n" || !r.Supplied {
		t.Fatalf("a plain line did not round-trip byte for byte: %q, %v", r.Encode(), err)
	}
	full := strings.Replace(strings.TrimSuffix(dline("b", "B"), "}"), "2026-12-26T10", "2026-12-27T10", 1) + `,"supersedes":"a","quote":"do B","role":"dispatcher"}`
	r, err = Parse([]byte(plain + "\n" + full))
	if err != nil || r.Items[1].Supersedes != "a" || r.Items[1].Quote != "do B" || r.Items[1].Role != "dispatcher" {
		t.Fatalf("optional fields lost: %+v, %v", r, err)
	}
	if got := string(r.Encode()); got != plain+"\n"+full+"\n" {
		t.Fatalf("encode = %q", got)
	}
	if by := r.SupersededBy(); by["a"] != "b" || len(by) != 1 {
		t.Fatalf("SupersededBy = %v", by)
	}
	for name, body := range map[string]string{
		"bad role":        strings.Replace(full, `"dispatcher"`, `"coding-agent"`, 1),
		"self supersedes": strings.Replace(full, `"supersedes":"a"`, `"supersedes":"b"`, 1),
	} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Merge puts the record first, then the additions, leaving out an addition
// whose key the record holds; nothing to add keeps the record as it is.
func TestMerge(t *testing.T) {
	rec, _ := Parse([]byte(dline("a", "A") + "\n" + dline("c", "C")))
	add := []Decision{{Key: "c", Text: "C again"}, {Key: "d", Text: "D"}}
	m := Merge(rec, add)
	if len(m.Items) != 3 || m.Items[2].Key != "d" || m.Items[1].Text != "C" || !m.Supplied {
		t.Fatalf("merge = %+v", m)
	}
	if Merge(rec, nil) != rec || Merge(nil, nil) != nil {
		t.Fatal("nothing to add must leave the record alone")
	}
	if only := Merge(nil, add); only.Supplied || len(only.Items) != 2 {
		t.Fatalf("additions alone = %+v", only)
	}
}

// A supersession holds only over an older statement: when the caller records
// the superseded key again after the addition, that newer ruling stands and the
// addition does not.
func TestSupersededBy_TheNewerStatementStands(t *testing.T) {
	k := func(at string) Decision {
		return Decision{Key: "K", Text: "K", Source: "gate", Outcome: "change", RecordedAt: at}
	}
	conv := Decision{Key: "conv-1", Text: "reverses K", Source: SourceIntentConversation, Outcome: "change", RecordedAt: "2026-12-28T10:00:00Z", Supersedes: "K"}
	if by := (&Record{Items: []Decision{k("2026-12-27T10:00:00Z"), conv}}).SupersededBy(); by["K"] != "conv-1" || len(by) != 1 {
		t.Fatalf("an older K: SupersededBy = %v, want K superseded by conv-1", by)
	}
	if by := (&Record{Items: []Decision{k("2026-12-29T10:00:00+00:00"), conv}}).SupersededBy(); by["conv-1"] != "K" || len(by) != 1 {
		t.Fatalf("K re-recorded after conv-1: SupersededBy = %v, want conv-1 superseded by K", by)
	}
}
