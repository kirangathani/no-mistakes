package maintests

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/types"
	"github.com/oklog/ulid/v2"
)

// The overrides file is captured the way --decisions is (internal/decisions):
// the CLI snapshots it before the push, so a later edit cannot change what a
// run saw, and a push option carries only the snapshot's ID. It is kept
// outside the repository.

// Snapshot is one captured overrides file.
type Snapshot struct {
	ID         string `json:"id"`
	RepoID     string `json:"repo_id"`
	Branch     string `json:"branch"`
	HeadSHA    string `json:"head_sha"`
	SHA256     string `json:"sha256"`
	Count      int    `json:"count"`
	CapturedAt int64  `json:"captured_at"`
}

const (
	manifestName = "capture.json"
	bodyName     = "overrides.jsonl"
	retention    = 14 * 24 * time.Hour
)

// Capture reads source once, validates it, and stores it under root. Nothing
// is written for an invalid file.
func Capture(root, source, repoID, branch, head string) (*Snapshot, error) {
	if !filepath.IsAbs(source) {
		return nil, fmt.Errorf("main-test overrides path must be absolute")
	}
	f, err := os.Open(source)
	if err != nil {
		return nil, fmt.Errorf("read main-test overrides: %w", err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("main-test overrides must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxOverridesBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read main-test overrides: %w", err)
	}
	ovs, err := ParseOverrides(data)
	if err != nil {
		return nil, err
	}
	body := EncodeOverrides(ovs)
	sum := sha256.Sum256(body)
	s := &Snapshot{ID: ulid.Make().String(), RepoID: repoID, Branch: branch, HeadSHA: head, SHA256: hex.EncodeToString(sum[:]), Count: len(ovs), CapturedAt: time.Now().Unix()}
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
	if err := os.WriteFile(filepath.Join(dir, manifestName), manifest, 0o400); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return s, nil
}

// Resolve loads the capture id for exactly this submission. An empty id is
// "not supplied" (nil, nil); anything else that does not match, or whose bytes
// changed, is an error.
func Resolve(root, id, repoID, branch, head string) ([]types.MainTestOverride, error) {
	if id == "" {
		return nil, nil
	}
	if _, err := ulid.ParseStrict(id); err != nil {
		return nil, fmt.Errorf("invalid main-test overrides capture ID")
	}
	dir := filepath.Join(root, id)
	b, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return nil, fmt.Errorf("main-test overrides capture %s: %w", id, err)
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil || s.ID != id {
		return nil, fmt.Errorf("main-test overrides capture %s: unreadable manifest", id)
	}
	if s.RepoID != repoID || s.Branch != branch || s.HeadSHA != head {
		return nil, fmt.Errorf("main-test overrides capture %s belongs to another submission", id)
	}
	body, err := os.ReadFile(filepath.Join(dir, bodyName))
	if err != nil {
		return nil, fmt.Errorf("main-test overrides capture %s: %w", id, err)
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != s.SHA256 {
		return nil, fmt.Errorf("main-test overrides capture %s: digest mismatch", id)
	}
	ovs, err := ParseOverrides(body)
	if err != nil {
		return nil, err
	}
	if ovs == nil {
		ovs = []types.MainTestOverride{}
	}
	return ovs, nil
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
