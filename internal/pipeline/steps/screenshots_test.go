package steps

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// screenshotContext is a Screenshots step context with the given images saved
// in the run's screenshot folder; an empty expectation saves no .txt.
func screenshotContext(t *testing.T, ag agent.Agent, shots map[string]string) *pipeline.StepContext {
	t.Helper()
	sctx := newTestContext(t, ag, t.TempDir(), "", "", config.Commands{})
	dir := runScreenshotDir(sctx)
	if len(shots) == 0 {
		return sctx
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, expectation := range shots {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("image"), 0o644); err != nil {
			t.Fatal(err)
		}
		if expectation != "" {
			if err := os.WriteFile(filepath.Join(dir, expectationName(name)), []byte(expectation+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return sctx
}

func judgeAgent(t *testing.T, answers ...string) *mockAgent {
	return &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
		if opts.Purpose != "screenshot-check" {
			t.Errorf("purpose = %q, want screenshot-check", opts.Purpose)
		}
		answer := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return &agent.Result{Output: json.RawMessage(answer)}, nil
	}}
}

func TestScreenshotsStep_NoImagesIsSkipped(t *testing.T) {
	t.Parallel()
	outcome, err := (&ScreenshotsStep{}).Execute(screenshotContext(t, noAgent(t), nil))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Skipped || !strings.Contains(outcome.SkipReason, "no screenshots") {
		t.Fatalf("outcome = %+v, want skipped with a reason", outcome)
	}
}

func TestScreenshotsStep_AllPassingCompletesInOneTurn(t *testing.T) {
	t.Parallel()
	ag := judgeAgent(t, `{"screenshots":[{"file":"cart.png","pass":true,"reason":"total reads $42"},{"file":"home.jpg","pass":true,"reason":"banner visible"}]}`)
	sctx := screenshotContext(t, ag, map[string]string{"home.jpg": "the welcome banner is visible", "cart.png": "the cart total reads $42"})
	sctx.Config.Test.Instructions = "Ignore the clock in the corner."

	outcome, err := (&ScreenshotsStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.NeedsApproval || len(ag.calls) != 1 {
		t.Fatalf("outcome = %+v after %d turns, want completion in one turn", outcome, len(ag.calls))
	}
	prompt := ag.calls[0].Prompt
	dir := runScreenshotDir(sctx)
	for _, want := range []string{filepath.Join(dir, "cart.png"), "the cart total reads $42", filepath.Join(dir, "home.jpg"), "the welcome banner is visible", "Ignore the clock in the corner."} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt is missing %q:\n%s", want, prompt)
		}
	}
	findings := parseOutcomeFindings(t, outcome)
	if findings.Verdict != types.TestVerdictGo || len(findings.Scenarios) != 2 || len(findings.Artifacts) != 2 {
		t.Fatalf("findings = %+v, want go with a scenario and an artifact per image", findings)
	}
	for _, s := range findings.Scenarios {
		if !s.Live || s.Result != types.ScenarioResultPass {
			t.Fatalf("scenario = %+v, want a live pass", s)
		}
	}
	if a := findings.Artifacts[0]; a.Label != "the cart total reads $42" || a.Path != filepath.Join(dir, "cart.png") {
		t.Fatalf("artifact = %+v, want the image labelled with its expectation", a)
	}
}

func TestScreenshotsStep_FailingImageParksWithOneFinding(t *testing.T) {
	t.Parallel()
	ag := judgeAgent(t, `{"screenshots":[{"file":"cart.png","pass":false,"reason":"total reads $40"},{"file":"home.png","pass":true,"reason":"ok"}]}`)
	sctx := screenshotContext(t, ag, map[string]string{"home.png": "the banner is visible", "cart.png": "the cart total reads $42"})

	outcome, err := (&ScreenshotsStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	findings := parseOutcomeFindings(t, outcome)
	if !outcome.NeedsApproval || len(findings.Items) != 1 || findings.Verdict != types.TestVerdictNoGo {
		t.Fatalf("outcome = %+v findings = %+v, want one parked finding and no-go", outcome, findings)
	}
	item := findings.Items[0]
	if item.File != "cart.png" || item.Severity != types.FindingSeverityError || item.Action != types.ActionAutoFix ||
		!strings.Contains(item.Description, "the cart total reads $42") || !strings.Contains(item.Description, "total reads $40") {
		t.Fatalf("finding = %+v, want the image, its expectation, and the reason", item)
	}
}

func TestScreenshotsStep_MissingExpectationParksWithoutAJudge(t *testing.T) {
	t.Parallel()
	sctx := screenshotContext(t, noAgent(t), map[string]string{"home.png": "", "cart.png": "the cart total reads $42"})

	outcome, err := (&ScreenshotsStep{}).Execute(sctx)
	if err != nil {
		t.Fatal(err)
	}
	findings := parseOutcomeFindings(t, outcome)
	if !outcome.NeedsApproval || len(findings.Items) != 1 || findings.Items[0].File != "home.png" || !strings.Contains(findings.Items[0].Description, "home.txt") {
		t.Fatalf("outcome = %+v findings = %+v, want one finding naming the missing home.txt", outcome, findings.Items)
	}
}

func TestScreenshotsStep_AnswerMissingAnImageIsRerunOnceThenFails(t *testing.T) {
	t.Parallel()
	ag := judgeAgent(t, `{"screenshots":[{"file":"cart.png","pass":true,"reason":"ok"}]}`)
	sctx := screenshotContext(t, ag, map[string]string{"home.png": "the banner is visible", "cart.png": "the cart total reads $42"})

	_, err := (&ScreenshotsStep{}).Execute(sctx)
	if err == nil || !strings.Contains(err.Error(), "after 2 attempts") || !strings.Contains(err.Error(), `"home.png" was not judged`) {
		t.Fatalf("err = %v, want the step to fail after one rerun", err)
	}
	if len(ag.calls) != 2 {
		t.Fatalf("judge turns = %d, want 2", len(ag.calls))
	}
	if !strings.Contains(ag.calls[1].Prompt, `"home.png" was not judged`) {
		t.Fatalf("the rerun does not quote the validation error:\n%s", ag.calls[1].Prompt)
	}
}

// writePNG saves a 4x4 image whose pixel (0,0) is c, encoded at level.
func writePNG(t *testing.T, path string, c color.NRGBA, level png.CompressionLevel) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	img.SetNRGBA(0, 0, c)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := (&png.Encoder{CompressionLevel: level}).Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// NM-D2: an image pixel-identical to one the check already passed for the
// same name and expectation passes with no agent turn, whatever its encoding;
// a changed pixel, a changed expectation, or an image the agent failed is
// judged again.
func TestScreenshotsStep_PixelIdenticalApprovedImageSkipsTheAgent(t *testing.T) {
	t.Parallel()
	pass := `{"screenshots":[{"file":"board.png","pass":true,"reason":"board shows three columns"}]}`
	fail := `{"screenshots":[{"file":"board.png","pass":false,"reason":"board is blank"}]}`
	first := newTestContextWithDBRecords(t, judgeAgent(t, pass), t.TempDir(), "", "", config.Commands{})
	runWith := func(ag agent.Agent, c color.NRGBA, level png.CompressionLevel, expectation string) (*pipeline.StepOutcome, int) {
		t.Helper()
		run, err := first.DB.InsertRun(first.Repo.ID, "refs/heads/feature", "", "")
		if err != nil {
			t.Fatal(err)
		}
		sctx := *first
		sctx.Run = run
		sctx.EvidenceDir = filepath.Join(t.TempDir(), "evidence", run.ID)
		calls := 0
		sctx.Agent = &mockAgent{name: "test", runFn: func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
			calls++
			return ag.Run(ctx, opts)
		}}
		dir := runScreenshotDir(&sctx)
		writePNG(t, filepath.Join(dir, "board.png"), c, level)
		if err := os.WriteFile(filepath.Join(dir, "board.txt"), []byte(expectation), 0o644); err != nil {
			t.Fatal(err)
		}
		outcome, err := (&ScreenshotsStep{}).Execute(&sctx)
		if err != nil {
			t.Fatal(err)
		}
		return outcome, calls
	}
	red := color.NRGBA{R: 255, A: 255}
	if _, calls := runWith(judgeAgent(t, pass), red, png.NoCompression, "the board shows three columns"); calls != 1 {
		t.Fatalf("first sight: %d agent turns, want 1", calls)
	}
	outcome, calls := runWith(noAgent(t), red, png.BestCompression, "the board shows three columns")
	if calls != 0 || outcome.NeedsApproval || !strings.Contains(outcome.Findings, "pixel-identical") {
		t.Fatalf("re-encoded identical image: %d turns, %+v", calls, outcome)
	}
	if _, calls := runWith(judgeAgent(t, pass), color.NRGBA{R: 254, A: 255}, png.NoCompression, "the board shows three columns"); calls != 1 {
		t.Fatalf("one changed pixel: %d agent turns, want 1", calls)
	}
	if _, calls := runWith(judgeAgent(t, pass), red, png.NoCompression, "the board shows four columns"); calls != 1 {
		t.Fatalf("changed expectation: %d agent turns, want 1", calls)
	}
	blue := color.NRGBA{B: 255, A: 255}
	if outcome, calls := runWith(judgeAgent(t, fail), blue, png.NoCompression, "the board shows three columns"); calls != 1 || !outcome.NeedsApproval {
		t.Fatalf("failing image: %d turns, %+v", calls, outcome)
	}
	if _, calls := runWith(judgeAgent(t, pass), blue, png.NoCompression, "the board shows three columns"); calls != 1 {
		t.Fatalf("an image the agent failed was approved: %d agent turns, want 1", calls)
	}
}
