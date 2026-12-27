package cli

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/db"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/paths"
)

// getRunReply is the get_run result exactly as the daemon serializes it: an
// ipc.GetRunResult envelope ({"run": {...}}), never a bare RunInfo.
func getRunReply(decisions string) string {
	return `{"run":{"verification_plan":null,` + decisions + `"id":"01JRUN","repo_id":"repo-1","branch":"feature","head_sha":"abc123","base_sha":"def456","status":"running","steps":[{"step_name":"intent","step_order":0,"status":"running"}],"state_rev":3,"created_at":1767000000,"updated_at":1767000001}}`
}

func TestRequireRunRecordedDecisions(t *testing.T) {
	cases := []struct {
		name    string
		reply   string // raw JSON result; empty means the handler returns rpcErr
		rpcErr  error
		wantErr string // "" means the run is accepted
	}{
		// Populated and explicitly empty decisions both record a row, so the
		// daemon reports decisions_supplied for either.
		{name: "recorded decisions", reply: getRunReply(`"decisions_supplied":true,`)},
		// An older daemon never sets the field (it is omitempty), and a run
		// whose decisions were genuinely not recorded looks the same.
		{name: "older daemon or absent record", reply: getRunReply(``), wantErr: "did not record its --decisions"},
		{name: "explicit false", reply: getRunReply(`"decisions_supplied":false,`), wantErr: "did not record its --decisions"},
		{name: "nil run", reply: `{"run":null}`, wantErr: "returned no run"},
		{name: "empty result", reply: `{}`, wantErr: "returned no run"},
		{name: "malformed reply", reply: `{"run":"not-an-object"}`, wantErr: "confirm the run recorded its decisions"},
		{name: "missing run", rpcErr: errors.New("get run: run not found: 01JRUN"), wantErr: "run not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			socketPath := filepath.Join(makeSocketSafeTempDir(t), "decisions.sock")
			srv := ipc.NewServer()
			srv.Handle(ipc.MethodGetRun, func(context.Context, json.RawMessage) (interface{}, error) {
				if tc.reply == "" {
					return nil, tc.rpcErr
				}
				return json.RawMessage(tc.reply), nil
			})
			startIPCServer(t, srv, socketPath)
			client := dialReady(t, socketPath)
			defer client.Close()

			err := requireRunRecordedDecisions(client, "01JRUN")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("refused a run that recorded its decisions: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

// TestRequireRunRecordedDecisions_LiveDaemon drives the check against a real
// in-process daemon, so the reply shape is whatever get_run actually sends.
func TestRequireRunRecordedDecisions_LiveDaemon(t *testing.T) {
	p := paths.WithRoot(makeSocketSafeTempDir(t))
	if err := p.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	startTestDaemon(t, p, d)

	repo, err := d.InsertRepo(t.TempDir(), "https://example.invalid/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	newRun := func(body *string) string {
		t.Helper()
		run, err := d.InsertRun(repo.ID, "feature", strings.Repeat("a", 40), strings.Repeat("b", 40))
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			if err := d.RecordRunDecisions(run.ID, *body); err != nil {
				t.Fatal(err)
			}
		}
		return run.ID
	}
	populated, empty := `{"key":"csv","text":"Also export CSV"}`+"\n", ""

	client, err := ipc.Dial(p.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	for name, body := range map[string]*string{"populated": &populated, "explicitly empty": &empty} {
		if err := requireRunRecordedDecisions(client, newRun(body)); err != nil {
			t.Fatalf("%s decisions refused: %v", name, err)
		}
	}
	if err := requireRunRecordedDecisions(client, newRun(nil)); err == nil || !strings.Contains(err.Error(), "did not record its --decisions") {
		t.Fatalf("absent decisions: err = %v, want a refusal", err)
	}
	if err := requireRunRecordedDecisions(client, "no-such-run"); err == nil || !strings.Contains(err.Error(), "run not found") {
		t.Fatalf("missing run: err = %v, want run not found", err)
	}
}
