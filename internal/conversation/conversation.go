// Package conversation owns the captured captain/dispatcher conversation a run's
// intent step reconciles the dispatch intent against (`axi run --conversation`).
//
// The file is JSON Lines, produced by whoever drives the run (firstmate builds
// it from a crewmate's session transcript), so the format stays agent-agnostic:
//
//	{"kind":"provenance", ...string fields...}   optional, at most one
//	{"kind":"turn","role":"captain"|"dispatcher","at":"RFC3339","text":"...","basis":"...","context":"..."}
//
// Only captain and dispatcher turns are accepted. Assistant turns, tool output,
// and every other role are the producer's job to drop, and a line naming any
// other role or kind is refused rather than skipped, so a producer bug is loud.
// `at` and `basis` (how the producer attributed the turn) are optional.
// `context`, also optional, is what the turn answers when the captain replied
// to the coding agent's own question (an option picker, say): it is shown to
// the reconciler for meaning but is never the captain's words, so it can never
// be quoted as a citation.
//
// Every turn's text is credential-redacted at capture time, before anything is
// written to disk, so no later reader (the reconcile agent, the run record, a
// PR body) can see a credential the producer missed.
package conversation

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
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kunchenguid/no-mistakes/internal/intent"
	"github.com/oklog/ulid/v2"
)

const (
	RoleCaptain    = "captain"
	RoleDispatcher = "dispatcher"

	// MaxFileBytes bounds the source file. A crewmate window's captain and
	// dispatcher turns are tens of kilobytes; a megabyte means the producer
	// included something it should not have.
	MaxFileBytes = 1 << 20
	maxTurns     = 2000
	// maxProvenance bounds the provenance object, which is recorded verbatim.
	maxProvenance = 4096
	// retention is how long a capture outlives its run; captures are pruned
	// on the next Capture. ponytail: age-only pruning, add a count cap if a
	// fleet ever captures faster than this window drains.
	retention = 14 * 24 * time.Hour
)

// Turn is one captain or dispatcher message.
type Turn struct {
	Role    string `json:"role"`
	At      string `json:"at,omitempty"`
	Text    string `json:"text"`
	Basis   string `json:"basis,omitempty"`
	Context string `json:"context,omitempty"`
}

// Digest identifies a turn by its role and redacted text. The skip rule
// compares digests, so it needs no timestamps from the producer.
func (t Turn) Digest() string {
	sum := sha256.Sum256([]byte(t.Role + "\x00" + t.Text))
	return hex.EncodeToString(sum[:8])
}

// Conversation is a parsed, redacted capture.
type Conversation struct {
	Provenance map[string]string
	Turns      []Turn
	Redactions int
}

type line struct {
	Kind    string `json:"kind"`
	Role    string `json:"role"`
	At      string `json:"at"`
	Text    string `json:"text"`
	Basis   string `json:"basis"`
	Context string `json:"context"`
}

// Parse reads and redacts a conversation file's bytes.
func Parse(data []byte) (*Conversation, error) {
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("conversation exceeds %d bytes", MaxFileBytes)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("conversation must be UTF-8 text")
	}
	c := &Conversation{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), MaxFileBytes)
	n := 0
	for sc.Scan() {
		n++
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 {
			continue
		}
		var kind struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(raw, &kind); err != nil {
			return nil, fmt.Errorf("conversation line %d: %w", n, err)
		}
		switch kind.Kind {
		case "provenance":
			if c.Provenance != nil || len(c.Turns) > 0 {
				return nil, fmt.Errorf("conversation line %d: provenance must be the first line and appear once", n)
			}
			if len(raw) > maxProvenance {
				return nil, fmt.Errorf("conversation line %d: provenance exceeds %d bytes", n, maxProvenance)
			}
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				return nil, fmt.Errorf("conversation line %d: %w", n, err)
			}
			c.Provenance = map[string]string{}
			for k, v := range fields {
				if k == "kind" {
					continue
				}
				c.Provenance[k] = intent.RedactSecrets(fmt.Sprint(v))
			}
		case "turn":
			var l line
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&l); err != nil {
				return nil, fmt.Errorf("conversation line %d: %w", n, err)
			}
			if l.Role != RoleCaptain && l.Role != RoleDispatcher {
				return nil, fmt.Errorf("conversation line %d: role %q is not captain or dispatcher", n, l.Role)
			}
			if strings.TrimSpace(l.Text) == "" {
				return nil, fmt.Errorf("conversation line %d: empty turn text", n)
			}
			if l.At != "" {
				if _, err := time.Parse(time.RFC3339, l.At); err != nil {
					return nil, fmt.Errorf("conversation line %d: at: %w", n, err)
				}
			}
			if len(c.Turns) == maxTurns {
				return nil, fmt.Errorf("conversation has more than %d turns", maxTurns)
			}
			c.Redactions += intent.CountRedactions(l.Text) + intent.CountRedactions(l.Context)
			c.Turns = append(c.Turns, Turn{
				Role:    l.Role,
				At:      l.At,
				Text:    intent.RedactSecrets(l.Text),
				Basis:   intent.RedactSecrets(l.Basis),
				Context: intent.RedactSecrets(l.Context),
			})
		default:
			return nil, fmt.Errorf("conversation line %d: kind %q is not provenance or turn", n, kind.Kind)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read conversation: %w", err)
	}
	return c, nil
}

// Encode renders the canonical (already redacted) JSON Lines form.
func (c *Conversation) Encode() []byte {
	var b bytes.Buffer
	if c.Provenance != nil {
		p := map[string]string{"kind": "provenance"}
		for k, v := range c.Provenance {
			p[k] = v
		}
		line, _ := json.Marshal(p)
		b.Write(line)
		b.WriteByte('\n')
	}
	for _, t := range c.Turns {
		line, _ := json.Marshal(struct {
			Kind string `json:"kind"`
			Turn
		}{"turn", t})
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// Snapshot is a capture bound to one submission: repository, branch, head.
type Snapshot struct {
	ID         string            `json:"id"`
	RepoID     string            `json:"repo_id"`
	Branch     string            `json:"branch"`
	HeadSHA    string            `json:"head_sha"`
	SourcePath string            `json:"source_path"`
	SHA256     string            `json:"sha256"`
	CapturedAt int64             `json:"captured_at"`
	Turns      int               `json:"turns"`
	Redactions int               `json:"redactions"`
	Provenance map[string]string `json:"provenance,omitempty"`
	dir        string
}

const (
	manifestName = "capture.json"
	bodyName     = "conversation.jsonl"
)

// Capture reads source once, redacts it, and stores it under root bound to
// (repoID, branch, head). The intent step finds it with Latest. Binding to the
// submitted head, not to a run ID, is what lets the CLI capture before the push
// that creates the run, with no daemon round trip: a run on that head - the
// push it starts, or a rerun of the same commit - reconciles against it, and a
// run on any other head does not.
func Capture(root, source, repoID, branch, head string) (*Snapshot, error) {
	if !filepath.IsAbs(source) {
		return nil, fmt.Errorf("conversation path must be absolute")
	}
	f, err := os.Open(source)
	if err != nil {
		return nil, fmt.Errorf("read conversation: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read conversation: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("conversation must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read conversation: %w", err)
	}
	conv, err := Parse(data)
	if err != nil {
		return nil, err
	}
	body := conv.Encode()
	sum := sha256.Sum256(body)
	s := &Snapshot{
		ID: ulid.Make().String(), RepoID: repoID, Branch: branch, HeadSHA: head,
		SourcePath: source, SHA256: hex.EncodeToString(sum[:]), CapturedAt: time.Now().Unix(),
		Turns: len(conv.Turns), Redactions: conv.Redactions, Provenance: conv.Provenance,
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	prune(root, time.Now().Add(-retention))
	s.dir = filepath.Join(root, s.ID)
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		return nil, err
	}
	manifest, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(s.dir, bodyName), body, 0o400); err != nil {
		_ = os.RemoveAll(s.dir)
		return nil, err
	}
	// The manifest is written last: a directory without one is incomplete and
	// Latest ignores it.
	if err := os.WriteFile(filepath.Join(s.dir, manifestName), manifest, 0o400); err != nil {
		_ = os.RemoveAll(s.dir)
		return nil, err
	}
	return s, nil
}

// Latest returns the newest capture for (repoID, branch, head), or nil.
func Latest(root, repoID, branch, head string) (*Snapshot, error) {
	if root == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	// ULIDs sort by creation time.
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, name := range names {
		if _, err := ulid.ParseStrict(name); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, name, manifestName))
		if err != nil {
			continue
		}
		var s Snapshot
		if json.Unmarshal(b, &s) != nil || s.ID != name {
			continue
		}
		if s.RepoID == repoID && s.Branch == branch && s.HeadSHA == head {
			s.dir = filepath.Join(root, name)
			return &s, nil
		}
	}
	return nil, nil
}

// Read loads the capture, refusing one whose bytes no longer match its digest.
func (s *Snapshot) Read() (*Conversation, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, bodyName))
	if err != nil {
		return nil, fmt.Errorf("read captured conversation: %w", err)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != s.SHA256 {
		return nil, fmt.Errorf("captured conversation digest mismatch")
	}
	return Parse(b)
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
