---
title: Using the TUI
description: Terminal UI layout, keybindings, and approval workflow.
---

The TUI is how you interact with running pipelines. Launch it with
`no-mistakes` or `no-mistakes attach`.

Think of it as the control surface for the gate. It is optimized for one job:
show you where the run is, why it paused, what changed, and what your choices
are without making you bounce between logs, diffs, and provider tabs.

Bare `no-mistakes` can also open the [Setup Wizard](/no-mistakes/guides/setup-wizard/) first when there is no active run on the current branch and you need to create one.

## What the TUI is for

```mermaid
flowchart LR
  running["Step running"] --> decision{"Needs human judgment?"}
  decision -- "no" --> next["Advance to next step"]
  decision -- "yes" --> pause["Pause in TUI"]
  pause --> approve["Approve"]
  pause --> retry["Retry (retry gates only)"]
  pause --> skip["Skip"]
  pause --> abort["Abort"]
```

The TUI has no fix action. No Mistakes runs no fixer: the coding agent that wrote the change fixes the findings, commits, and re-attaches, which starts a new run that supersedes the parked one. See [Who fixes findings](/no-mistakes/concepts/gate-model/#who-fixes-findings).

In practice, each part of the screen answers a different question:

- **Pipeline box** - where am I in the run?
- **Findings panel** - why did this pause?
- **Log tail** - what is the step doing right now?

## Layout

The layout adapts to terminal width:

- **Wide (100+ columns):** pipeline box on the left, findings/log/diff panel on the right, side by side
- **Narrow (<100 columns):** pipeline box stacked above the findings panel

### Pipeline box

Shows the branch name and run status in the header, followed by each step:

```
  feature/login-fix  running
  ────────────────────────────
  – Intent
  │
  ✓ Rebase            320ms
  │
  ✓ Lint              2.1s
  │
  ✓ Test              48.0s
  │
  ⏸ Review     - awaiting approval
  │
  ○ Document
  │
  ○ Push
  │
  ○ PR
  │
  ○ CI
```

Step status icons:

| Icon | Status |
|---|---|
| `○` | Pending |
| (spinner) | Running |
| `⏸` | Awaiting approval |
| `✓` | Completed |
| `–` | Skipped |
| `✗` | Failed |

Completed steps show their duration.
Configured repository gates appear immediately after their anchor under names such as `gate.test.mutation-budget`.
When a later round of a step in the same run (a retry or an answered review question) no longer reports a finding an earlier round reported, the step shows a right-aligned count such as `1/3 fixed`.
Runs recorded by an older daemon also show that count for their fix rounds, and label a Document row that ran the retired combined pass `Document + Lint housekeeping`.
Connectors (`│`) between steps are hidden when the terminal height is under 30 lines.

### Findings panel

When a step pauses for approval, the findings panel shows structured results:

```
  Risk: MEDIUM
  Potential null pointer in error path

  > E src/handler.go:42
        Missing nil check before dereferencing resp.Body
    W src/handler.go:78
        Error string should not be capitalized
    I src/handler.go:95
        Consider extracting this into a helper function
```

- Severity icons: `E` (error, red), `W` (warning, yellow), `I` (info, blue)
- Blue `>` marks the focused finding; there are no checkboxes and no selection
- Findings recorded by an older daemon keep their `[user]` tag and inline `> ...` notes
- Bottom hint shows `↑ N above / ↓ N more below (j/k)` when scrolling, or `(j/k)` whenever there are multiple findings

### Diff panel

The diff panel exists only for a `fix_review` gate recorded by an older daemon; nothing writes that status now. At such a gate, press `d` to toggle the diff view:

- Stats header showing files changed, additions, and deletions
- Syntax-colored unified diff with line number gutter
- Finding context line showing which finding you're viewing
- Scroll position in the box title: `Diff (45/312)`

The TUI loads that working-tree diff on demand when the gate opens. If loading it fails, approval actions stay disabled and the action bar offers `r retry`. Diff previews are capped at 512 KiB; when a preview is truncated, the TUI shows a warning because approval still applies to the complete working-tree diff.

### Log tail

During running steps, shows streaming agent output. Lines starting with `PASS` are green, `FAIL` are red, everything else is dim.

On narrow terminals, the log panel expands to fill the remaining vertical space below the pipeline box instead of staying at the compact fixed height used in shorter layouts.

### CI panel

While the CI step is active, the TUI shows a dedicated CI panel instead of the generic findings view.
It shows the PR label, the latest CI activity, and a log tail.
The CI step repairs nothing: a failing check or merge conflict parks it with findings for the coding agent.
Once the CI monitor reports readiness and known mergeability is clear, the panel shows `✓ Checks passed` with `still monitoring until merged or closed`, and the terminal title switches to `Checks passed`. Readiness includes the trusted [`no_ci: true` declaration](/no-mistakes/reference/repo-config/#no_ci) when no checks are registered; an empty forge response alone is not ready.
That text means the CI monitor is still active; it can still pause later if the configured idle timeout elapses with no base-branch movement.
That ready signal clears if checks start running again, new failures appear, provider state becomes uncertain, or the PR is merged or closed.
The ready signal is persisted, so a fresh attach shows `Checks passed` without depending on delivery of an earlier log line.

### Local branch

When the pipeline creates a commit in its isolated worktree (the Document step's edits), one compact `Local branch` box explains whether the invoking branch is unchanged, behind, dirty, diverged, synchronized, or retired after PR merge or close.
Passive TUI rendering uses cached pipeline push provenance and never fetches or mutates the checkout.
When a clean strict-behind relation is eligible, or a diverged relation may be equivalent after refresh, the box alone offers `u sync branch`.
Pressing `u` explicitly refreshes the configured upstream or fork target, then opens a confirmation with both full SHAs, the exact target ref, and the clean-worktree proof.
Confirm with `u` or Enter, or cancel with Escape.
The apply path rechecks every mutable assumption and can only perform the same exact strict fast-forward or anchored equivalent-diverged advance as `no-mistakes sync`; blocked states never trigger destructive Git recovery.
When the owning run ended without publishing its pipeline commits, the same box offers `u recover custody` instead: `u` opens a confirmation naming the terminal status, the local head, and the preserved head, and applying routes through the guarded recovery documented in [`no-mistakes axi sync`](/no-mistakes/reference/cli/#no-mistakes-axi-sync). When the structured proof is a bound archive for divergent later work, the confirmation also names the archive and required head, and `u` uses the keep-local recovery so the archived head is never selected. If the preserved head is unavailable, the box instead tells you to keep the current local head; complete that missing-head recovery through the AXI path documented in the linked reference, because the TUI action does not discard a missing head.

### Footer

The footer shows detach/help/yolo actions and, when `no-mistakes attach` has a cached newer release available, a right-aligned `<version> available` indicator. That update indicator stays visible after reruns in the same TUI session.
When yolo mode is on, the footer changes from `y yolo` to `y end yolo`.

## Keybindings

### Navigation

| Key | Action |
|---|---|
| `j` / `k` | Scroll down / up |
| `g` / `G` | Jump to start / end |
| `Ctrl+d` / `Ctrl+u` | Half-page down / up |
| `n` / `p` | Next / previous finding |

### Actions (when a step is awaiting approval)

| Key | Action |
|---|---|
| `a` | Approve - continue to next step |
| `r` | Retry - re-run the step, at a protected-path refusal or leftover Test work only |
| `s` | Skip - skip this step and continue |
| `x` | Abort - press twice to confirm (first press shows warning) |
| `o` | Open PR URL in browser (when available) |

There is no fix key and no finding selection. To address findings, the coding agent fixes them in its own worktree, commits, and re-attaches.
`r` re-runs the parked step with nothing handed to an agent; it fixes nothing. It applies only at the two gates that accept a retry, described under [Gate actions](/no-mistakes/concepts/gate-model/#gate-actions).

### View

| Key | Action |
|---|---|
| `d` | Toggle diff view (legacy `fix_review` gate only) |
| `esc` | Exit diff view back to findings |
| `?` | Toggle help overlay |
| `y` | Toggle yolo mode, which approves paused steps that hold no actionable findings |
| `r` | At a retry gate, retry the step; otherwise retry a failed run-state or diff load, or start a rerun after a failed or cancelled run |
| `u` | Refresh and confirm local branch synchronization, or confirm custody recovery, when offered |
| `q` | Detach from TUI (or quit if run is done) |

In diff view, `n`/`p` jumps the viewport to the file and line of the next/previous finding.

## Action bar

The action bar appears below the pipeline box when a step is awaiting approval:

```
Review awaiting action:
 a approve  s skip  x abort
```

At a protected-path refusal or a Test gate reporting `test-agent-unvalidated-work`, the bar adds `r retry` after `a approve`. `d diff` appears only when a legacy `fix_review` diff is loaded.
While the authoritative run state or that diff is loading or failed to load, the bar shows `loading diff...` or `r retry` with `x abort` instead of the approval actions.

Press `y` to toggle yolo mode when you want paused approval gates to resolve automatically.
Yolo approves a gate whose findings are all `action: no-op`, or that has none, and stands aside at any gate with an actionable (`auto-fix` or `ask-user`) finding, because the coding agent fixes those.
It also stands aside at a [`protected_paths` refusal](/no-mistakes/reference/repo-config/#protected_paths), at a review gate with an open reviewer question or an unreadable question history, and at a Test budget-cut gate that reports `test-agent-unvalidated-work`, where approval is refused and the choice between retry and abort is yours (see [`test_agent_timeout`](/no-mistakes/reference/global-config/#test_agent_timeout)).

## Outcome banner

When a run finishes, a one-line banner appears:

- `✓ Pipeline passed  4.2s` (green) - the run finished successfully, even if later steps were auto-skipped
- `✗ Review failed  1.8s` (red) - names the failing step
- `✗ Pipeline cancelled` (red) - user aborted

After a failed or cancelled run, press `r` to start a rerun. The TUI switches to the new run automatically.

## Detaching

Press `q` to detach from the TUI. The pipeline continues running in the background. Run `no-mistakes` again to reattach to the active run on your current branch, or `no-mistakes attach` to reattach to the repo's active run without branch scoping.

If the run is already finished, `q` exits the TUI.
