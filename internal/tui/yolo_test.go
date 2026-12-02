package tui

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
	"github.com/muesli/termenv"
)

func TestModel_Yolo_RefusalGatesSendNoAutomaticResponse(t *testing.T) {
	unvalidatedWork, err := types.MarshalFindingsJSON(types.Findings{Items: []types.Finding{
		{ID: types.FindingIDTestAgentTimeout, Severity: "warning", Action: types.ActionAskUser, Description: "budget cut"},
		{ID: types.FindingIDTestAgentUnvalidatedWork, Severity: "error", Action: types.ActionAskUser, Description: "uncommitted changes to fix_test.go"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, refusal := range []struct {
		step     types.StepName
		findings string
	}{
		{types.StepDocument, pipeline.ProtectedPathOutcome(&pipeline.ProtectedPathError{Path: "ledger.json", Rule: "ledger.json"}).Findings},
		{types.StepTest, unvalidatedWork},
	} {
		for _, status := range []types.StepStatus{types.StepStatusAwaitingApproval, types.StepStatusFixReview} {
			t.Run(string(refusal.step)+"/"+string(status), func(t *testing.T) {
				sock, client, snapshot := captureRespond(t)
				run := testRun()
				run.Steps = []ipc.StepResultInfo{{StepName: refusal.step, Status: status, FindingsJSON: &refusal.findings}}
				m := NewModel(sock, client, run)
				m.yoloMode = true
				m.stepDiffLoaded[refusal.step] = true
				for range 2 {
					if cmd := m.maybeAutoApproveCmd(); cmd != nil {
						if msg := cmd(); msg != nil {
							t.Fatalf("automatic response failed: %v", msg)
						}
					}
				}
				if calls := snapshot(); len(calls) != 0 {
					t.Fatalf("refusal gate sent automatic responses: %+v", calls)
				}
				if m.yoloApproved[refusal.step] {
					t.Fatal("refusal consumed yolo bookkeeping without an operator decision")
				}
			})
		}
	}
}

// A protected-path refusal is answered by retry, which only a human sends: the
// r key responds retry there and nowhere else.
func TestModel_RetryKeyRespondsRetryOnlyAtARetryGate(t *testing.T) {
	refusal := pipeline.ProtectedPathOutcome(&pipeline.ProtectedPathError{Path: "ledger.json", Rule: "ledger.json"}).Findings
	ordinary := `{"findings":[{"id":"review-1","severity":"warning","description":"design choice","action":"ask-user"}]}`
	for _, tc := range []struct {
		findings string
		want     int
	}{{refusal, 1}, {ordinary, 0}} {
		sock, client, snapshot := captureRespond(t)
		run := testRun()
		run.Steps = []ipc.StepResultInfo{{StepName: types.StepReview, Status: types.StepStatusAwaitingApproval, FindingsJSON: &tc.findings}}
		m := NewModel(sock, client, run)
		if _, cmd := m.handleKey(keyMsg("r")); cmd != nil {
			if msg := cmd(); msg != nil {
				t.Fatalf("retry response failed: %v", msg)
			}
		}
		calls := snapshot()
		if len(calls) != tc.want || (tc.want == 1 && calls[0].Action != types.ActionRetry) {
			t.Fatalf("r at findings %s sent %+v, want %d retry response(s)", tc.findings, calls, tc.want)
		}
	}
}

// TestModel_Yolo_OpenReviewQuestionSendsNoAutomaticResponse is the TUI half of
// the carve-out `axi --yes` has: only an answer settles an open question, so
// yolo must send nothing. Both loop iterations matter: a repeated tick must not
// send a response either.
//
// It still runs the legacy fix_review status because old rows can carry it.
func TestModel_Yolo_OpenReviewQuestionSendsNoAutomaticResponse(t *testing.T) {
	for _, status := range []types.StepStatus{types.StepStatusAwaitingApproval, types.StepStatusFixReview} {
		t.Run(string(status), func(t *testing.T) {
			sock, client, snapshot := captureRespond(t)
			run := testRun()
			fj := `{"findings":[{"id":"question-q1","severity":"warning","description":"Review question awaiting an answer: keep the legacy route?","action":"ask-user","category":"review-question"}],"summary":"one open question"}`
			run.Steps = []ipc.StepResultInfo{{StepName: types.StepReview, Status: status, FindingsJSON: &fj}}
			m := NewModel(sock, client, run)
			m.yoloMode = true
			m.stepDiffLoaded[types.StepReview] = true
			for range 2 {
				if cmd := m.maybeAutoApproveCmd(); cmd != nil {
					if msg := cmd(); msg != nil {
						t.Fatalf("automatic response failed: %v", msg)
					}
				}
			}
			if calls := snapshot(); len(calls) != 0 {
				t.Fatalf("an open review question was auto-resolved: %+v", calls)
			}
			if m.yoloApproved[types.StepReview] {
				t.Fatal("an open question consumed yolo bookkeeping without an answer")
			}
		})
	}
}

// TestModel_Yolo_UnreadableQuestionHistorySendsNoAutomaticResponse is the TUI
// half of the second carve-out. The unreadable-history marker carries no
// review-question category on purpose - an answer is what the daemon refuses
// there - so the question guard above does not cover it; only a human decides
// this gate.
func TestModel_Yolo_UnreadableQuestionHistorySendsNoAutomaticResponse(t *testing.T) {
	for _, status := range []types.StepStatus{types.StepStatusAwaitingApproval, types.StepStatusFixReview} {
		t.Run(string(status), func(t *testing.T) {
			sock, client, snapshot := captureRespond(t)
			run := testRun()
			fj := `{"findings":[{"id":"review-questions-unreadable","severity":"warning","description":"The reviewer's question history could not be read in full. Decide this gate yourself.","action":"ask-user"}],"summary":"unreadable question history"}`
			run.Steps = []ipc.StepResultInfo{{StepName: types.StepReview, Status: status, FindingsJSON: &fj}}
			m := NewModel(sock, client, run)
			m.yoloMode = true
			m.stepDiffLoaded[types.StepReview] = true
			for range 2 {
				if cmd := m.maybeAutoApproveCmd(); cmd != nil {
					if msg := cmd(); msg != nil {
						t.Fatalf("automatic response failed: %v", msg)
					}
				}
			}
			if calls := snapshot(); len(calls) != 0 {
				t.Fatalf("an unreadable question history was auto-resolved: %+v", calls)
			}
			if m.yoloApproved[types.StepReview] {
				t.Fatal("an unreadable question history consumed yolo bookkeeping without a human decision")
			}
		})
	}
}

// A review gate carrying ORDINARY actionable findings is the coding agent's to
// fix, commit, and re-attach: there is no fixer, so yolo neither fixes nor
// approves it.
func TestModel_Yolo_OrdinaryReviewFindingsAreLeftToTheCodingAgent(t *testing.T) {
	sock, client, snapshot := captureRespond(t)
	run := testRun()
	run.Steps[0].Status = types.StepStatusAwaitingApproval
	fj := `{"findings":[{"id":"review-1","severity":"warning","description":"design choice","action":"ask-user"}],"summary":"1 issue"}`
	run.Steps[0].FindingsJSON = &fj
	m := NewModel(sock, client, run)
	m.yoloMode = true

	if cmd := m.maybeAutoApproveCmd(); cmd != nil {
		if msg := cmd(); msg != nil {
			t.Fatalf("automatic response failed: %v", msg)
		}
	}
	if calls := snapshot(); len(calls) != 0 {
		t.Fatalf("yolo auto-resolved a gate with actionable findings: %+v", calls)
	}
	if m.yoloApproved[types.StepReview] {
		t.Fatal("actionable findings consumed yolo bookkeeping without an operator decision")
	}
}

func TestModel_Update_YoloKeyTogglesMode(t *testing.T) {
	run := testRun()
	m := NewModel("/tmp/sock", nil, run)
	if m.yoloMode {
		t.Fatal("expected yolo mode off by default")
	}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	model := updated.(Model)
	if !model.yoloMode {
		t.Fatal("expected first y press to enable yolo mode")
	}

	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	model = updated.(Model)
	if model.yoloMode {
		t.Fatal("expected second y press to disable yolo mode")
	}
}

func TestModel_Yolo_AutoApprovesAwaitingStep(t *testing.T) {
	sock := testSocketPath(t)
	srv := startTestIPCServer(t, sock)

	var mu sync.Mutex
	var calls []ipc.RespondParams
	srv.Handle(ipc.MethodRespond, func(_ context.Context, raw json.RawMessage) (interface{}, error) {
		var params ipc.RespondParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		mu.Lock()
		calls = append(calls, params)
		mu.Unlock()
		return &ipc.RespondResult{}, nil
	})

	client, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	run := testRun()
	run.Steps[0].Status = types.StepStatusAwaitingApproval
	m := NewModel(sock, client, run)
	m.yoloMode = true

	cmd := m.maybeAutoApproveCmd()
	if cmd == nil {
		t.Fatal("expected auto-approve command when yolo on and step awaiting")
	}
	if msg := cmd(); msg != nil {
		t.Fatalf("expected nil msg from auto-approve, got %#v", msg)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("expected exactly 1 respond call, got %d", len(calls))
	}
	if calls[0].Action != types.ActionApprove {
		t.Fatalf("action = %s, want %s", calls[0].Action, types.ActionApprove)
	}
	if calls[0].Step != types.StepReview {
		t.Fatalf("step = %s, want %s", calls[0].Step, types.StepReview)
	}
}

// captureRespond wires a model-facing IPC server that records every Respond
// call, returning the connected client plus accessors for the captured params.
func captureRespond(t *testing.T) (string, *ipc.Client, func() []ipc.RespondParams) {
	t.Helper()
	sock := testSocketPath(t)
	srv := startTestIPCServer(t, sock)

	var mu sync.Mutex
	var calls []ipc.RespondParams
	srv.Handle(ipc.MethodRespond, func(_ context.Context, raw json.RawMessage) (interface{}, error) {
		var params ipc.RespondParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		mu.Lock()
		calls = append(calls, params)
		mu.Unlock()
		return &ipc.RespondResult{}, nil
	})

	client, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })

	return sock, client, func() []ipc.RespondParams {
		mu.Lock()
		defer mu.Unlock()
		return append([]ipc.RespondParams(nil), calls...)
	}
}

func TestModel_Yolo_ApprovesNonActionableFindings(t *testing.T) {
	sock, client, snapshot := captureRespond(t)

	run := testRun()
	run.Steps[0].Status = types.StepStatusAwaitingApproval
	fj := `{"findings":[{"id":"review-1","severity":"info","description":"fyi","action":"no-op"}],"summary":"1 note"}`
	run.Steps[0].FindingsJSON = &fj
	m := NewModel(sock, client, run)
	m.yoloMode = true

	cmd := m.maybeAutoApproveCmd()
	if cmd == nil {
		t.Fatal("expected a yolo command for an awaiting step")
	}
	if msg := cmd(); msg != nil {
		t.Fatalf("expected nil msg, got %#v", msg)
	}

	calls := snapshot()
	if len(calls) != 1 {
		t.Fatalf("expected 1 respond call, got %d", len(calls))
	}
	t.Logf("yolo response action=%s", calls[0].Action)
	if calls[0].Action != types.ActionApprove {
		t.Fatalf("action = %s, want %s (non-actionable findings should be approved)", calls[0].Action, types.ActionApprove)
	}
}

func TestModel_Yolo_DoesNotAutoApproveTwiceForSameStep(t *testing.T) {
	run := testRun()
	run.Steps[0].Status = types.StepStatusAwaitingApproval
	m := NewModel("/tmp/sock", nil, run)
	m.yoloMode = true

	if cmd := m.maybeAutoApproveCmd(); cmd == nil {
		t.Fatal("expected first auto-approve command")
	}
	if cmd := m.maybeAutoApproveCmd(); cmd != nil {
		t.Fatal("expected no second auto-approve command for the same awaiting step")
	}
}

func TestModel_Yolo_NoAutoApproveWhenOff(t *testing.T) {
	run := testRun()
	run.Steps[0].Status = types.StepStatusAwaitingApproval
	m := NewModel("/tmp/sock", nil, run)

	if cmd := m.maybeAutoApproveCmd(); cmd != nil {
		t.Fatal("expected no auto-approve command when yolo off")
	}
}

func TestModel_View_FooterShowsYoloLabel(t *testing.T) {
	lipgloss.SetColorProfile(termenv.Ascii)
	run := testRun()
	m := NewModel("", nil, run)
	m.width = 120
	m.height = 40

	plain := stripANSI(m.View())
	if !footerContains(plain, "y", "yolo") {
		t.Errorf("footer should show 'y yolo' when yolo off, got:\n%s", plain)
	}

	m.yoloMode = true
	plain = stripANSI(m.View())
	if !footerContains(plain, "y", "end yolo") {
		t.Errorf("footer should show 'y end yolo' when yolo on, got:\n%s", plain)
	}
}

func footerContains(plain string, needles ...string) bool {
	for _, line := range strings.Split(plain, "\n") {
		all := true
		for _, n := range needles {
			if !strings.Contains(line, n) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}
