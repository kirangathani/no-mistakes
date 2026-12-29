---
title: CLI Commands
description: Complete reference for all no-mistakes commands and flags.
---

## no-mistakes

Attach to the active pipeline run for the current branch when one exists. If none exists, bare `no-mistakes` can start the setup wizard to create a branch, commit changes, push through the gate, wait for the daemon to register the new run, and then attach. If the push succeeds but no run is registered, that wizard path now exits with an explicit error instead of silently falling through. By default this wizard path is interactive and only runs in a TTY session. In non-interactive contexts, bare `no-mistakes` falls back to showing the last 5 runs inline unless you pass `-y` or `--yes` to run the wizard and accept defaults automatically. When a TTY is available, `-y` keeps the wizard visible, shows a brief `waiting for run…` state after push, and auto-advances the default path; without a TTY it falls back to the headless path.

```sh
no-mistakes
no-mistakes --skip test,lint
```

| Flag          | Type     | Default | Description                                          |
| ------------- | -------- | ------- | ---------------------------------------------------- |
| `-y`, `--yes` | `bool`   | `false` | Run setup wizard and accept defaults automatically   |
| `--skip`      | `string` | (none)  | Comma-separated pipeline steps to skip for a new run |

Unlike `no-mistakes attach`, bare `no-mistakes` only auto-attaches to an active run on the current branch.
`--skip` only applies when bare `no-mistakes` starts a new pipeline run through the wizard; it does not skip a step on an already-active run.
The only valid `--skip` step names are `intent`, `rebase`, `review`, `test`, `document`, `lint`, `push`, `pr`, and `ci`. Repository gate names are refused.

## no-mistakes init

Initialize or refresh the gate for the current repository.

`init` requires an `origin` remote to identify the upstream repository: later pipeline steps push validated branches to the configured target and open pull requests against that upstream. If `origin` is missing, add it with `git remote add origin <url>`, replacing `<url>` with the upstream repository's URL, then re-run `init`.

```sh
no-mistakes init
no-mistakes init --fork-url git@github.com:you/my-repo.git
no-mistakes init --worktree-root ~/work/my-repo-runs
```

| Flag              | Type     | Default | Description                                                                                      |
| ----------------- | -------- | ------- | ------------------------------------------------------------------------------------------------ |
| `--fork-url`      | `string` | (none)  | GitHub fork remote URL to push branches to while opening PRs against `origin`                  |
| `--worktree-root` | `string` | (none)  | Directory to create this repository's run worktrees in; prints the `worktree_roots` entry to add |

Creates or refreshes a local bare repo, installs the managed pre-receive admission and post-receive notification hooks, best-effort isolates the gate repo's hook path from shared git config changes when Git supports `config --worktree`, adds or repairs the `no-mistakes` git remote, detects the default branch, records or updates the repo in SQLite, installs the `/no-mistakes` agent skill at user level into `~/.claude/skills/no-mistakes/SKILL.md` and `~/.agents/skills/no-mistakes/SKILL.md`, and ensures the daemon is running, installing the managed service when available and falling back to a detached daemon otherwise.
`init` writes no skill files into the repo; the user-level copies serve Claude Code (`~/.claude/skills`) and agents that use the vendor-neutral `~/.agents/skills` convention (Codex, OpenCode, Rovo Dev, and Pi) across all repos. Grok Build is a pipeline runner and does not consume this installed skill.
If the home `.claude` links to `.agents`, `.claude/skills` links to `.agents/skills`, or the reverse, `init` follows that layout and still makes the skill readable from both logical paths.
If the repo still contains a vendored skill copy written by an older no-mistakes version, `init` leaves it untouched and prints a notice that it is no longer needed and can be removed.
The gate advertises Git push-option support, so you can skip steps for one push with `git push -o no-mistakes.skip=test,lint no-mistakes <branch>`.

For GitHub fork contributions, keep `origin` pointed at the parent repository and pass `--fork-url` with your fork remote URL.
The Push step and the Merge step's pushed-branch containment check use the fork, while GitHub PR and CI commands stay scoped to the parent repository and create PRs with `--head <fork-owner>:<branch>`.
Fork routing currently requires both `origin` and `--fork-url` to be GitHub remotes with owner/repo paths.

Without `--fork-url`, `init` best-effort detects the opposite (and common) fork layout `gh repo fork --clone` leaves behind - `origin` is your own fork and a separate `upstream` remote names the parent - and refuses with guidance instead of silently treating your fork as the parent, which would open PRs and bind attestations inside your fork rather than the project you're contributing to. Detection only fires with positive proof (a GitHub API answer confirming `origin` is a fork of exactly what `upstream` names) and fails open whenever it cannot get that proof - no `upstream` remote, either remote off GitHub, or `gh` unavailable/unauthenticated/offline - so it never blocks a repo that merely happens to have an unrelated `upstream` remote. Fix a refusal by pointing `origin` back at the parent and passing your fork as `--fork-url`, per [CONTRIBUTING.md](https://github.com/kunchenguid/no-mistakes/blob/main/CONTRIBUTING.md).

`--worktree-root` is for directory-scoped toolchain configuration (mise, direnv), which resolves by path ancestry and so never reaches a run worktree under `NM_HOME`.
The flag resolves the directory, then prints the [`worktree_roots`](/no-mistakes/reference/global-config/#worktree_roots) entry to add to `~/.no-mistakes/config.yaml`; the global config is hand-maintained, so `init` never rewrites it for you.
When the file already has a `worktree_roots:` block, `init` prints just the entry line to add under it - a second `worktree_roots:` key would make the config unparseable and stop the daemon.
Runs are created at `<dir>/<run id>` once the entry is in place; no-mistakes only ever touches the directories its own run records name, and everything else in that directory is left alone.
`init` rejects the directories the daemon would refuse to start on, so the entry it prints is always one you can paste: a directory inside `NM_HOME`, inside the repository being initialized or any other gated checkout, already used by another checkout (it names that checkout), or that exists as a non-directory.

Two refusals apply to every `init`, with or without the flag.
It refuses to register a checkout that contains a directory an existing [`worktree_roots`](/no-mistakes/reference/global-config/#worktree_roots) entry points at, naming that entry, because registering it is what would make the placement unusable and stop the daemon; place the checkout elsewhere or repoint the entry first.
It also refuses to register anything while `~/.no-mistakes/config.yaml` does not load, naming the fault, because the daemon refuses to start on that same config.

Re-running `init` on an already-initialized repo succeeds and reports `Gate already initialized (refreshed)`.
It refreshes managed gate wiring, origin/default-branch metadata, hook-path isolation, and the installed agent skill, overwriting any stale `SKILL.md` content from an older binary.
When a fork URL is already recorded, re-running `init` without `--fork-url` preserves it.
Passing `--fork-url` again replaces the stored fork URL after validation.
If you rename or move an initialized working directory and the old path no longer exists, re-running `init` from the new path reattaches the existing gate, preserves the repo ID and run history, and updates the stored working path.
If you copy an initialized working directory while the original still exists, the copy is treated as a separate repo and gets a fresh gate.
Fresh init rolls back gate setup when a required gate or daemon step fails; refresh does not eject a pre-existing gate if daemon startup fails.
Skill installation is best-effort: if the skill write fails, init reports it and leaves the working gate in place.

## no-mistakes ci-workflow

Generate `.github/workflows/ci.yml` from the repository's `.no-mistakes.yaml` commands, so GitHub Actions registers real checks that the gate's CI step can monitor.

```sh
no-mistakes ci-workflow
no-mistakes ci-workflow --force
```

| Flag            | Type   | Default | Description                      |
| --------------- | ------ | ------- | -------------------------------- |
| `-f`, `--force` | `bool` | `false` | Overwrite existing workflow file |

Run it from anywhere inside a repository with a `.no-mistakes.yaml`; the config is read from and the workflow written at the git toplevel, and `commands.test` must be configured or the command errors.
The generated workflow runs the configured test command (and lint command when `commands.lint` is set; with an empty `commands.lint` it emits a test-only workflow, since the Lint step runs configured commands only) on push to the repository's default branch, resolved from the `origin` remote and falling back to `main`, and on all pull requests.
Commands are inserted verbatim into YAML block scalars, with multi-line commands indented to stay inside the scalar. The workflow does not include `commands.lint_program`, and a `{files}` placeholder in `commands.lint` is copied as written, not expanded.
The template is Go-focused (it uses `actions/setup-go` with `go-version-file: go.mod`); non-Go repos can adapt the generated file.
An existing `.github/workflows/ci.yml` is never overwritten without `--force`, overwrites are atomic, and the command refuses to write through a symlinked `.github`, `workflows`, or `ci.yml`.
Commit and push the generated file to enable the checks.

## no-mistakes axi

Agent eXperience Interface for non-interactive agents.
Most agent workflows use the installed `/no-mistakes` skill, which drives this command surface underneath.
It prints TOON to stdout, prints progress to stderr, and uses structured stdout errors with exit code `1` for operational failures and `2` for bad usage.
At the TOON output boundary, unsupported C0 control bytes are rendered as visible `\xNN` escapes while tabs, carriage returns, newlines, printable Unicode, and the underlying durable logs remain unchanged.
If TOON encoding still fails, AXI prints a structured error instead of returning successful empty stdout.
The calling agent drives AXI approval gates but does not replace the configured pipeline agent that performs validation.

```sh
no-mistakes axi
```

With no subcommand, shows the executable path, description, repo, current branch, daemon state, recent runs, and next-step help, including a pointer to `no-mistakes axi run --help` and the installed `/no-mistakes` skill for full driving guidance.
When the current branch has an active run, that run appears as `active_run` with any approval gate and help for `axi respond` when it is parked or `axi status` when it is still running.
If an active run object is parked at a decision gate, it includes `awaiting_agent: parked <duration>` immediately after `status`.
That field is observability only; the `gate:` object still tells the agent which response to send.
If a step is actively `running`, the run object can also include an `active_steps` table with step-scoped `active_for`, current-round `round_active_for`, `last_activity`, native `agent_pid` when one is currently running, the step's `agent`, and the current round.
When only another branch has an active run, that run appears as `other_branch_active_run`; the help tells agents to leave it alone and start validation for the current branch.
AXI help and outputs always repeat the preserve-pipeline-commits contract: "Commit follow-up work on top of the existing branch so every pipeline commit (the Document step's edits) remains present: run `no-mistakes axi sync` first to take them. Never abort-and-restart, reset, or replace the branch in a way that drops them."
When a relevant `branch_sync` object is present, they also include version-matched synchronization guidance to follow before a post-pipeline local commit or fresh run.
Agents must not improvise Git recovery in a way that drops pipeline commits.
A fresh run re-validates the current branch state, so already-resolved findings do not re-surface.

## no-mistakes axi run

Start or reattach to validation for the current branch, blocking until the first approval gate, CI-ready decision point, or final outcome.
An active run on another branch does not block starting validation for the current branch.

```sh
no-mistakes axi run --intent "the user's goal"
no-mistakes axi run --intent "the user's goal" --skip test,lint
no-mistakes axi run --intent "the user's goal" --yes
no-mistakes axi run --intent "the user's goal" --base-branch epic/foo
no-mistakes axi run --intent "the user's goal" --no-publish-intent
```

| Flag            | Type     | Default | Description                                                                                          |
| --------------- | -------- | ------- | ---------------------------------------------------------------------------------------------------- |
| `--intent`      | `string` | (none)  | What the user set out to accomplish; required to start a new run                                     |
| `--verification-plan` | `string` | (none) | Path to a nonempty UTF-8 verification plan, at most 64 KiB (65,536 bytes), captured as separate evidence for a new run only |
| `--conversation` | `string` | (none) | JSON Lines file of captain and dispatcher turns the Intent step reconciles `--intent` with; see [Conversation reconciliation](#conversation-reconciliation) |
| `--decisions` | `string` | (none) | JSON Lines file of the decisions taken since `--intent` was written; they override it; see [Decisions](#decisions) |
| `-y`, `--yes`   | `bool`   | `false` | Approve gates that hold no actionable findings until a gate the coding agent must fix, a decision point, or an outcome |
| `--skip`        | `string` | (none)  | Comma-separated pipeline steps to skip                                                               |
| `--base-branch` | `string` | (none)  | Integration branch for this run only; overrides [`pr.base_branch`](/no-mistakes/reference/repo-config/#prbase_branch) |
| `--no-publish-intent` | `bool` | `false` | Keep the generated `## Intent` section out of the PR body for this run; tighten-only, see below |
| `--pr-text-author` | `string` | (global [`pr_text_author`](/no-mistakes/reference/global-config/#pr_text_author)) | `coding-agent` or `agent`: who writes this run's PR title and description. Stored with the run and wins over the global setting; a re-attach without the flag keeps it, a rerun (including the one a re-attach starts after a daemon restart) inherits it, and an attach asking for the other value is refused with exit code 2 |
| `--model` | `string` | (none) | Pi provider/model ID for an immutable [per-run profile](/no-mistakes/reference/global-config/#per-run-pi-profiles) |
| `--effort` | `string` | (none) | Pi reasoning effort for that profile; omitted fields inherit `agent_config.pi` |
| `--wait`        | `duration` | `8m`    | Maximum time for active-run lookup and run driving before the caller must reattach |
| `--launch-nonce` | `string` | (none) | Non-secret correlation identifier for a durable pre-drive receipt; requires `--validation-generation` |
| `--validation-generation` | `string` | (none) | Caller-selected validation generation bound to `--launch-nonce`; requires that flag |

`--intent` is not a description of the diff.
It is the user's goal or request, and no-mistakes uses it verbatim instead of transcript inference.
Err on the side of completeness: include the goal, important decisions and tradeoffs, constraints or approaches ruled in or out, and explicit requests that might otherwise look surprising in the diff.
When starting a new run, `axi run` refuses the default branch and uncommitted working trees with actionable errors instead of auto-branching or auto-committing.
Ordinary reattachment to an in-flight run does not require `--intent`; [strict launch receipts](#strict-launch-receipts) require the original intent bytes on every retry.

### Decisions

```sh
no-mistakes axi run --intent "the task text" --decisions /path/to/decisions.jsonl
```

`--intent` is the task as it was set. Decisions taken after that - at a gate, in answer to a reviewer's question, or in conversation with the person who owns the work - go in `--decisions`, apart from it. The file is JSON Lines, UTF-8, one object per decision:

```json
{"key":"csv-export","text":"Also export CSV.","source":"gate","outcome":"change","finding":"F2","recorded_at":"2026-12-26T10:00:00Z"}
```

- Every field is required and is a string. `source` is `gate`, `reviewer-question`, `firstmate-conversation`, `captain-in-window`, or `intent-conversation` (found in the conversation by the Intent step); `outcome` is `change` or `no-change` (a decision to keep behavior as it is); `finding` may be empty; `recorded_at` is an RFC 3339 time in UTC (`Z` or `+00:00`); any other offset refuses the file. A key appears once per file, carrying the decision's latest text.
- Three optional string fields: `supersedes` names the key of an earlier decision this one reverses (both stay; a decision may not supersede itself), and `quote` with `role` (`captain` or `dispatcher`) carry the turn a conversation decision was found in. A line without them is stored exactly as before.
- **Which decision stands.** A `supersedes` link holds only over an older statement: when the decision it names was recorded later (for example, the caller re-recorded that key with a newer ruling), the named decision stands and the linking one does not. Where two standing decisions conflict with no link between them, the one recorded later stands. Every rendering shows each decision's `recorded_at`, marks a decision that does not stand, and states the later-stands rule.
- An empty file means "decisions supplied, none yet". Omitting the flag means the caller does not use this channel, and the run behaves as before the flag existed.
- The file is read once, credential-redacted, and captured before the push, so a later edit cannot change what the run sees. Only the capture's ID rides the push, so there is no push-option size limit. An unreadable file, a line that is not an object with every field as a string, a `source` or `outcome` outside its set, a `recorded_at` that is not RFC 3339 UTC, or a repeated key refuses the run with exit code 2 and pushes nothing.
- The run stores its decisions as their own record, and writes a read-only copy to `decisions/decisions.jsonl` in its evidence directory for auditing. The copy is never published with the test evidence.
- Every step reads one decisions list: the record, then the decisions the [Intent step](/no-mistakes/reference/pipeline-steps/#intent) added from the conversation. An addition whose key the record already holds is left out, so handing additions back never repeats one. A decision an earlier run's record on the branch held and this run's record no longer does counts as withdrawn by the caller: an addition with that key stays out, and the Intent step does not add it again in any wording. A run started without `--decisions` withdraws nothing. Every review prompt, the deep review's turns included, and the Document step's prompt get it as a separate Decisions section stating that the decisions override the task text wherever they conflict, with each conversation decision's words and each superseded decision marked as not standing. It replaces the review's settled-questions list when the caller supplied a record. The PR body's `## Intent` section shows the task text and the whole list word for word, each conversation decision marked as found in the conversation, under the same publication rules as the intent.
- **Resuming.** The [resume check](/no-mistakes/reference/global-config/#resume_after_fix) refuses neither changed decisions nor a changed `--intent`. The resumed review covers the new commits as usual, and also checks the whole branch, from its merge base, against the decisions added, changed (text or outcome), or withdrawn since a review last checked them, a decision the Intent step added in this run included, and against an `--intent` that differs from the one a review last checked; what the branch does not satisfy becomes an ask-user finding, even when no commit touches it.
- A decision stays owed until a review that was asked to check it completes or parks, so a review that fails part-way passes it to the next run.
- Reattaching to an active run ignores the flag with a note; give a running or completed run a decision taken after it started with [`axi change-decisions`](#no-mistakes-axi-change-decisions). A rerun (what `axi run` falls back to when the push changes nothing, as on the same head) takes the decisions file it is given, and otherwise inherits the selected run's decisions with its intent.
- Support can be detected from `no-mistakes axi run --help`, which lists `--decisions`. A daemon older than the flag would drop the capture, so `axi run` refuses to drive a run that was given `--decisions` and did not record them.

### Main-test overrides

```sh
no-mistakes axi run --intent "the task text" --decisions /path/to/decisions.jsonl --main-test-overrides /path/to/overrides.jsonl
```

After a run stopped with `outcome: OLD_MAIN_TESTS_ONLY`, the coding agent proposes an override for each of main's old tests the task or a decision made outdated: JSON Lines, one object per test, with `file`, `name`, `status` (`failing` or `missing`) and `main_blob` copied from the run's `old_main_tests`, a `reason`, and exactly one of `decision` (a decision key) or `task` (words quoted from `--intent`). [Main's Old Tests](/no-mistakes/concepts/main-tests/#overrides) owns the rules. The file is validated and captured before the push like `--decisions`, and an invalid one refuses the run with exit code 2 and pushes nothing. Code refuses an override for a test the run did not report, one that cites a decision the run does not hold, or one quoting words the task text lacks, and voids one whose `main_blob` is not main's current version. With no code change and every stopped-on test covered, the run goes straight to Review. Reattaching to an active run ignores the flag with a note; a rerun with no file inherits the selected run's. A daemon older than the flag would drop the capture, so `axi run` refuses to drive a run that was given the file and did not record it.

### Verification plan attachment

```sh
no-mistakes axi run --intent "the user's goal, unchanged" --verification-plan /path/to/verification-plan.txt
```

The optional plan is author-supplied evidence, **not user intent or higher-priority instructions**. With this flag, the exact `--intent` bytes are preserved separately. Before pushing to the gate or taking branch custody, the daemon reads the source once and rejects missing, unreadable, nonregular, empty/whitespace-only, or non-UTF-8 files. Plans exceeding 64 KiB (65,536 bytes) are rejected, never truncated; accepted bytes are preserved unchanged. The read is bounded to 65,537 bytes to detect oversized input. Relative paths resolve from the caller's working directory. An older daemon that cannot capture this input is refused before the push.

The capture is bound to the repository, branch, and submitted commit. If HEAD advances during ordinary launch preparation and no longer matches the capture, launch is refused before changing the gate refs; retry the launch to capture the plan for the new commit.

The captured bytes live privately at `<NM_HOME>/run-inputs/<run-id>/verification-plan.txt`, outside the code worktree and the publishable Test-evidence directory. The run pins the snapshot location, SHA-256 digest, absolute source path and capture time. `axi status` reports these under `run.verification_plan` (`path`, `sha256`, `source_path`, `captured_at`, Unix seconds); a run without an attachment reports `verification_plan: none`. The IPC run representation uses JSON `null` for absence. The file is local input evidence, not automatically published on the PR.

Review receives the digest-checked snapshot as labeled evidence. Editing or deleting the original source cannot change it; a missing or altered snapshot fails closed when consumed. Reattach with `no-mistakes axi run` **without** `--verification-plan`; providing the flag for an existing run is refused, including strict-launch replay. A new run without the flag does not inherit a prior run's plan. Capture time records when no-mistakes read the file, not proof that its author wrote it before implementation.

Only attached runs receive plan-aware guidance. Review assesses the proposed scenarios and independent expected results against actual evidence; the attachment does not direct Review to execute verification, and the Test step runs no agent. Review follows repository testing rules; an attached plan alone is not a reason to ask for tests. A missing-test finding must identify the observable failure, why existing checks and product evidence do not cover it, and the independent expected result. Runs without a plan retain their existing Review guidance.

### Conversation reconciliation

```sh
no-mistakes axi run --intent "the dispatch brief" --conversation /path/to/conversation.jsonl
```

`--intent` is a summary somebody wrote at dispatch, and the person who owns the work usually settles more afterwards. `--conversation` hands no-mistakes that conversation so the [Intent step](/no-mistakes/reference/pipeline-steps/#intent) can add the decisions the run's [decisions list](#decisions) is missing before anything is scored; `--intent` itself is never rewritten. The file is JSON Lines, one object per line:

```json
{"kind":"provenance","task":"...","session":"..."}
{"kind":"turn","role":"captain","at":"2026-12-01T10:00:00Z","text":"...","basis":"..."}
{"kind":"turn","role":"dispatcher","text":"..."}
```

- `role` is `captain` (the human who owns the work) or `dispatcher` (whoever assigned it). Any other role or kind, invalid JSON, non-UTF-8 text, or a file over 1 MiB is refused before the push. Dropping assistant turns, tool output, and pasted material is the producer's job; no-mistakes refuses rather than filters them.
- `provenance` is optional, must be the first line, and is recorded with the capture (at most 4 KiB). `at` and `basis` (how the producer attributed the turn) are optional.
- `context`, also optional, is the question a turn answers when the captain replied to the coding agent's own question, such as an option picker. The Intent step's agent sees it for meaning, but it is not the captain's words and can never be quoted.
- Every turn is credential-redacted before it is written to disk, using the same patterns that guard intent text (Slack `xox*-`/`xapp-` tokens, `sk-` keys, GitHub tokens, JWTs, private-key blocks, and passwords among them).
- The capture is private, under `<NM_HOME>/run-inputs/conversations/`, bound to the repository, branch, and submitted commit, and pruned after 14 days. A run on that commit, including a rerun of it, reads the newest capture; a run on any other commit does not. Reattaching to an active run ignores the flag with a note, because that run read it at its start.

### Other run options

`--base-branch` is persisted on the run so the Merge step, Push's dry merge, PR, and CI honor it after resume.
Reattaching with a `--base-branch` that differs from the active run's stored target is refused rather than silently discarded; omit the flag to reattach, or abort the active run first.
`--no-publish-intent` is likewise persisted on the run, and reattaching with it against an active run started without it is refused rather than silently discarded; omit the flag to reattach, or abort the active run first.
Before starting a run that may omit the section (this flag set, the global `intent.publish_intent` default `false`, or a global config that cannot be read), `axi run` probes the running daemon for the capability and refuses to start anything when that daemon is too old to honor it (an older daemon would silently drop the field, never read the global default, and publish); restart the daemon with the current binary. Only a run that cannot omit (flag unset, global default `true`) may reuse an older daemon. `rerun` always probes, because it inherits omission from the selected prior run and only the daemon knows that selection.
Under the flag the PR-drafting turns receive no intent text at all and draft from the diff and commit messages only; every other step prompt keeps the full intent.
The same omit-to-reattach rule applies to `--model`/`--effort` against an active run's [pinned Pi profile](/no-mistakes/reference/global-config/#per-run-pi-profiles); a different selection cannot change that pin.
Ordinary reattachment accepts either the run's immutable submitted head or its current pipeline head, so pipeline-created commits do not detach an unchanged submitting worktree.
When neither identity matches, `axi run` keeps the fresh-run path but refuses a gate push while `branch_sync` says the pipeline still owns the branch.
That refusal returns the complete structured state and its `continue_active_run` or `recover_custody` next action instead of a raw Git non-fast-forward.
Reattaching to an in-flight run can proceed while the daemon is already running even if the global config file has become invalid, but starting a fresh run still requires valid global config.
Starting a fresh run also requires a runnable effective pipeline agent.
If the configured native agent or ACP runner is unavailable, the run fails before any pipeline step starts instead of reporting command-only validation as a passed gate.
No Mistakes runs no fixer, so `--yes` never hands findings to an agent. It approves a gate whose findings are all `action: no-op`, or that has none, and returns at any gate with an actionable (`auto-fix` or `ask-user`) finding, because the coding agent fixes those itself, commits, and re-attaches; see [Who fixes findings](/no-mistakes/concepts/gate-model/#who-fixes-findings).
`--yes` also returns, without responding, at a [`protected_paths` refusal](/no-mistakes/reference/repo-config/#protected_paths), at a review gate with an open reviewer question (answer it with [`axi answer`](#no-mistakes-axi-answer)), and at a review gate whose question history could not be read in full.
Without `--yes`, an agent driving `axi run` should stop when a gate contains `action: ask-user` findings and relay each finding's ID, file, and full description to the user before responding.
Except at a protected-path refusal, a gate's `help` names the two ways forward: `no-mistakes axi respond --action approve` to accept the step, or "To address findings, fix them yourself in your worktree, commit, and run `no-mistakes axi run --intent "..."`: the new run validates the new head. No Mistakes has no fixer and never fixes your code".
Re-attaching on a new head starts a new run that supersedes the parked one. While the parked run's own head has moved past its submitted head (an unpublished Document commit), `axi run` instead refuses the gate push with the `branch_sync` ownership state described above; a direct `git push no-mistakes` is refused at the gate's [admission hook](/no-mistakes/concepts/gate-model/#receive-hooks).
Long-running `axi run` calls are working, not stalled; if one returns a `gate:`, read that output and answer it with `axi respond`.
`--wait` defaults to 8m so an agent harness with a 10-minute tool cap gets a structured error instead of an unbounded hang. It bounds the active-run lookup, event-subscription acknowledgement, and subsequent run driving. Elapsed wait is not a pipeline failure and does not mean the daemon is dead: run `no-mistakes axi status` and reattach with `axi run`. A live daemon that is slow to answer a pre-drive `get_active_run` or `get_run` state read is retried after a health probe rather than reported as an I/O failure or mistaken for an absent run.
Backgrounding a call is fine for an agent harness, but the run never advances past a gate on its own.
When the CI step is still monitoring an open PR and checks are green - or the trusted default-branch config declares [`no_ci: true`](/no-mistakes/reference/repo-config/#no_ci) with no registered checks - `axi run` exits successfully with `outcome: checks-passed` instead of waiting for a human merge. A generic empty check list without that declaration is not ready.
Treat that as the agent stopping point: ask the user to review and merge the PR from the `help` line.
The `checks-passed` help carries the stale-monitor guidance: "If this PR later fails a check or hits a merge conflict, the CI monitor parks with a finding and repairs nothing: fix it yourself (for a conflict, merge the default branch into your branch and resolve it), commit, and re-attach with `no-mistakes axi run`."
A PR that is merely behind but still clean needs no command, and `axi run` with no new commit only reattaches to the running monitor.
After that monitor ends, see [`no-mistakes rerun`](#no-mistakes-rerun) for the restart conditions.
Successful outcomes (`checks-passed`, `passed`, `passed-with-override`, and `passed-with-skips`) also carry `help` instructions telling the agent to summarize the run.
`passed-with-override` is a completed run with an explicitly approved Test exception or a CI approval over still-failing checks.
It stays a success but is distinct from a clean `passed`.
`OLD_MAIN_TESTS_ONLY` is a failed run whose branch tests all passed and whose Test step stopped on [main's old tests](/no-mistakes/concepts/main-tests/#the-old_main_tests_only-outcome) alone: the output lists them as `old_main_tests` and its `help` is the whole protocol for the coding agent. No other failure carries it.
`BASE_MERGE_CONFLICT` is a failed run whose [Merge step](/no-mistakes/reference/pipeline-steps/#merge) could not merge the base into the branch: the merge conflicts, or the branch's own merge left a conflict marker. The output lists the files as `base_merge_conflicts` and its `help` is the whole protocol for the coding agent; the next run on the resolved head goes on from the Merge step without repeating Intent. No other failure carries it.
When the run's Merge step made a merge commit, `axi run` fast-forwards the caller's clean branch to it and reports `merge_commit` (`status` `taken`, `already_present`, or `not_taken` with the `reason` and the `next` action); `axi sync` takes it the same way first while the branch's newest run has not published.
A Test exception is an approval past a failing configured test command or a `no-go` verdict (or an `inconclusive` one an older daemon recorded); any other Test approval records its reason but completes as `passed`.
`run.test_override_reason` preserves the Test exception explanation in drive and status output, including at the `checks-passed` stopping point; CI overrides retain their separate reason.
Report those exceptions rather than describing Test as clean.
`passed-with-skips` is a completed run where PR publication or CI verification automatically skipped because its provider was unavailable, or CI had no PR URL.
It retains exit code 0: missing verification is not a failing code verdict.
`run.automatic_skips` names each affected step and cause, and `run.head_sha` gives the full recorded head in both drive output and `axi status`.
Report that missing evidence; this outcome does not establish CI readiness or a merge.
Explicit per-run skips retain their existing behavior.
If the run also has a Test or CI approval override, `passed-with-override` takes precedence and the automatic skip causes remain visible.
Legacy rows without a recorded skip cause keep their prior classification; their logs remain inspectable.
When the pipeline committed on top of the change, successful outcomes include a `pipeline_commits` table (`step`, `summary`) and a `help` instruction to list those commits for the user and run `no-mistakes axi sync` before any later commit. Only the Document step commits in a current run; a run recorded by an older daemon also lists its fix-round commits there.

### Strict launch receipts

Supply `--launch-nonce` and `--validation-generation` together to bind a launch to an exact request instead of reattaching by branch and head alone.
Both identifiers must be 1–128 ASCII characters from `A-Z`, `a-z`, `0-9`, `.`, `_`, `~`, and `-`; they are non-secret correlation values and must not contain credentials.
This mode requires the same exact `--intent` bytes on retries.

```sh
no-mistakes axi run --intent "the user's goal" \
  --launch-nonce request-42 --validation-generation validation-3 \
  --base-branch epic/foo
```

After durable creation or claim, AXI writes a TOON `launch_receipt` object to stdout **before** driving the run.
The receipt remains available to a caller that captures stdout even if driving later stops at a gate or fails.
It contains `run_id`, `disposition` (`created` or `reused`), `launch_nonce`, `validation_generation`, `branch`, `head_sha`, `submitted_head_sha`, and `intent_digest`.
Both head fields contain the full, immutable submitted commit SHA; `intent_digest` is the lowercase SHA-256 digest of the exact persisted intent bytes, including whitespace.
Raw intent is not included in receipts, and generic run/status output does not expose the nonce binding or intent digest.

The nonce is scoped to the repository and branch.
The first successful receipt claim returns `created`; subsequent matching claims return `reused` for that same run, including after the gate or pipeline head advances.
A conflicting submitted head, validation generation, intent, or [pinned Pi profile](/no-mistakes/reference/global-config/#per-run-pi-profiles) is refused.
A different nonce creates a distinct run rather than reattaching to a same-head run; both post-receive creation and the up-to-date-push fallback follow this contract.
The up-to-date-push fallback preserves the latest same-head run's PR URL unless its recorded PR state is closed or merged, including when an explicit `--base-branch` retargets that PR.
An explicit `--base-branch` is persisted on creation and must match the stored per-run base on replay; omitting it on replay preserves the stored base.
A replay that adds `--no-publish-intent` against a run bound to publish the section is refused for the same reason; the stored omit decision folds in the global [`intent.publish_intent`](/no-mistakes/reference/global-config/#intent) default at creation, so a replay without the flag still matches a run whose row omits publication.
Explicit `--model`/`--effort` must match a stored pin the same way; omitting both preserves it.
A conflicting claim does not consume the first `created` disposition.
Without the two proof flags, ordinary reattachment is unchanged, and historical runs without a nonce are not adopted into a proof binding.

## no-mistakes axi respond

Answer the current approval gate and continue until the next gate, CI-ready decision point, or final outcome.

```sh
no-mistakes axi respond --action approve
no-mistakes axi respond --action retry
no-mistakes axi respond --action skip
```

| Flag             | Type     | Default       | Description                                                          |
| ---------------- | -------- | ------------- | -------------------------------------------------------------------- |
| `--action`       | `string` | (none)        | `approve`, `retry`, or `skip`; required. A reviewer's open question is answered with [`axi answer`](#no-mistakes-axi-answer), not here |
| `--step`         | `string` | awaiting step | Step to respond to                                                   |
| `--reason`       | `string` | (none)        | Operator's exception explanation for Test approval only              |
| `-y`, `--yes`    | `bool`   | `false`       | Approve subsequent gates that hold no actionable findings until a gate the coding agent must fix, a decision point, or an outcome |
| `--wait`         | `duration` | `8m`        | Maximum time for pre-drive reads and post-response driving before the caller must reattach |

There is no fix action. `--action fix` exits with code `2` and the error "there is no fix action: fix the findings yourself, commit, and re-attach (no-mistakes axi run), which validates the new head", with the hint to fix the findings in your own worktree, commit, then run `no-mistakes axi run --intent "..."`.
The `--findings`, `--instructions`, and `--add-finding` flags no longer exist.
`--action retry` re-runs the parked step from the top with nothing handed to an agent and fixes nothing. The daemon accepts it only at a protected-path refusal and refuses it at any other gate. See [Gate actions](/no-mistakes/concepts/gate-model/#gate-actions).

For an explicitly authorized Test exception, use `no-mistakes axi respond --step test --action approve --reason "the operator's explanation"`.
The reason is optional: approval without one remains effective, and a qualifying exception is reported with no operator reason supplied.
The step retains its findings and exit code, and the reason is durable local evidence in `step_results.approval_reason`.
Revalidation or skipping the step clears that current-step approval so a later result cannot inherit it.
This is separate from the configured-command waiver and trusted repository opt-in used by [PR enforcement](/no-mistakes/reference/pipeline-steps/#pipeline-step-attestation); neither that policy nor approval authority changes.
After the explicit response, `--yes` uses the same [auto-resolution behavior and exceptions as `axi run --yes`](#no-mistakes-axi-run).
Each `axi respond` blocks until the next gate, CI-ready decision point, or final outcome, subject to the same default `--wait 8m` boundary as `axi run`. That boundary also covers its initial active-run and run-state reads plus event-subscription acknowledgement, so a caller can interrupt establishment as well as the later event wait.
If it returns another `gate:`, answer that gate; do not idle-wait for the run to move forward by itself.
When the daemon is already running, `axi respond` can continue an active run even if the global config file has become invalid, because it is not starting a fresh run.
The same successful-output reporting instructions apply to `axi respond` results.

## no-mistakes axi answer

Answer one question the run's reviewer asked while it was reviewing. See [The Review Conversation](/no-mistakes/concepts/review-conversation/) for the protocol and state machine.

Requires trusted [`review.conversation: true`](/no-mistakes/reference/repo-config/#reviewconversation), which is off by default: without it the reviewer was never told to ask, so this command refuses and names the setting. A question the reviewer already asked stays answerable if the setting is turned off mid-run - see [The Review Conversation](/no-mistakes/concepts/review-conversation/).

```sh
no-mistakes axi answer --question q1 --answer "Keep it behind a flag" --by captain
```

| Flag         | Type     | Default            | Description                                                              |
| ------------ | -------- | ------------------ | ------------------------------------------------------------------------ |
| `--question` | `string` | (none)             | Question ID, as carried by the review gate's `question-<id>` findings, or named by the gate's omission notice when more questions are open than the gate renders as rows; required |
| `--answer`   | `string` | (none)             | The answer, ideally one of the question's stated options; required       |
| `--by`       | `string` | (none)             | Who answered; recorded on the PR and in the branch's settled questions   |

The run is always the current branch's active run, and there is deliberately no `--run`: `axi`'s run resolution is branch-scoped, and this command mutates, so a second selection path could land an answer meant for one branch's reviewer on another's. Run it from a clone of the repository whose run it answers - the repository is resolved from the working directory, so a directory outside any initialized repository reports `repo not initialized` rather than answering.

This is not a gate response, and `axi respond` does not accept an answer. The answer is appended to the run's review conversation immediately, so a reviewer that is still working reads it at its next checkpoint and can redirect the rest of its pass. The output reports `open_questions` and `reviewer_resumed`: once no question is open, the daemon resumes that same reviewer session with the answers so it can finish its pass, rather than the caller approving or re-attaching to get past the gate.

Every answered question is recorded per branch, so a later cold reviewer receives it as settled and does not re-raise it, and the question and answer appear in the PR body's review conversation.

Answering requires an active run, because only its executor can resume the reviewer.

## no-mistakes axi pr-text

Send the PR title and description the run asked the coding agent for, under [`pr_text_author: coding-agent`](/no-mistakes/reference/global-config/#pr_text_author). The run asks as it enters Document: `axi run` returns (exit 0) and `axi status` shows `pr_text_request` with `flag: PR_TEXT_REQUESTED` and the `files` the reviewed code changes, and the protocol in `help`.

```sh
no-mistakes axi pr-text --title "feat(pipeline): merge the base in the Merge step" --body-file /tmp/what-changed.md
```

| Flag          | Type     | Default | Description |
| ------------- | -------- | ------- | ----------- |
| `--title`     | `string` | (none)  | The PR title: conventional commit, or the bare title when `pr.title_format` is set; required |
| `--body-file` | `string` | (none)  | A Markdown file, kept outside the repository, holding the `## What Changed` section (or the `pr.template` narrative); required |

The run is the current branch's active run, with no `--run`, for the reason [`axi answer`](#no-mistakes-axi-answer) gives. The daemon checks the text against the [PR rules](/no-mistakes/reference/pipeline-steps/#pr) and stores it (`accepted: true`), or refuses with exit code 1 naming the rule and stores nothing; the text is never rewritten. It is not a gate response: a PR step waiting for the text goes on by itself. Then run `axi run` to reattach.

## no-mistakes axi change-decisions

Give the current branch's run a decision taken after it started - added, changed, or withdrawn - for the run's own reviewer to judge. Works with [`review.conversation`](/no-mistakes/reference/repo-config/#reviewconversation) on or off and in the single and the [deep](/no-mistakes/reference/repo-config/#reviewdeep) review.

```sh
no-mistakes axi change-decisions --decisions /path/to/decisions.jsonl
```

| Flag          | Type     | Default | Description |
| ------------- | -------- | ------- | ----------- |
| `--decisions` | `string` | (none)  | The WHOLE current decisions list, JSON Lines in the [`--decisions`](#decisions) shape; required |

**Input.** The file is the caller's complete current list, exactly as `axi run --decisions` takes it, and is validated the same way. It carries decisions only: there is no free text for the reviewer and no way to give a verdict, so a worker cannot use it to tell the reviewer to pass its own code. The daemon compares it with the run's current decisions (its starting list with every earlier change applied) by key:

- a key the run lacks, or whose `text` or `outcome` differs, is stored as the next version of that key (`kind: set`);
- a key the run holds that the file lacks is stored as withdrawn (`kind: withdraw`). Decisions the Intent step found in the conversation stay unless the file names them, so leaving them out withdraws nothing;
- everything else stores nothing. Versions count from 1 per run and key; sending the same list again stores nothing.

From then on every step of the run reads its decisions with the newest version of each key applied.

**Which run.** The current branch's active run, else its most recent run. There is no `--run`, for the reason [`axi answer`](#no-mistakes-axi-answer) gives; run it from a clone on the branch. The caller's `HEAD` is sent too.

**What happens.**

- **Active run.** The reviewer gives every stored version a verdict before Review completes: a single reviewer may read it at its checkpoints, a deep review's lead gets every change stored before it starts, and any change still without a verdict when Review would complete resumes the reviewer's session with exactly that change. A change stored after Review completed holds the run before its next push, PR or CI outcome for the same verdict. See [Review](/no-mistakes/reference/pipeline-steps/#decision-changes).
- **Completed run.** Reopened straight at Review with the same reviewer, without repeating intent, the Merge step, lint or tests, when its code is unchanged apart from the Document step's commit (the run's head contains the caller's `HEAD`) and its PR is open. Every verdict unaffected completes the run again; anything else fails it at Review.
- **Failed or cancelled run, or none.** Refused: start a run with the decisions file instead.

**Output** (TOON on stdout):

| Field | Present | Meaning |
| ----- | ------- | ------- |
| `outcome` | always | `stored` (on an active run, which judges it itself), `reopened` (a completed run reopened at Review), `unchanged` (nothing differed; nothing stored), or `refused` (nothing stored) |
| `run` | when a run was found | the run ID |
| `run_status` | when a run was found | the run's status after the call (`running` for a reopened run) |
| `stored` | always | the versions stored by this call: `key`, `version`, `kind` (`set` or `withdraw`); empty unless `outcome` is `stored` or `reopened` |
| `refusal` | when `outcome` is `refused` | `no-run`, `run-not-completed` (failed or cancelled), `review-not-completed`, `new-commits` (the branch has commits the run did not validate: push them for a new run), `pr-merged`, `pr-closed`, or `pr-state-unreadable` (the live PR lookup failed) |
| `detail` | usually | a sentence on what happens next |

The verdicts are read from the run: `axi status` for its state, and the run fails at Review naming the decision when a change needs code.

**Exit codes.** `0` when `outcome` is `stored`, `reopened` or `unchanged`; `1` for an operational failure (repository not initialized, daemon unreachable, store failed); `2` for bad input (no `--decisions`, or a file that cannot be read or is not the `--decisions` shape - nothing is sent); `3` when `outcome` is `refused`.

## no-mistakes axi status

When `--run` is omitted, show this branch's run: its active run, else its most recent one.
Resolution is scoped to the current branch and never falls back to another branch's run, because one clone commonly has several worktrees on different branches.
On a successful status response, when the current branch has no run of its own - including a detached `HEAD`, which owns no branch and so reports `current_branch: unknown` - the output carries no run object at all.
It reports `current_branch`, `runs_on_current_branch: 0` where a branch is known, and the recent-runs listing, so an unrelated run can never be read as this worktree's.
If the implicit current-branch lookup itself fails, status returns that error instead of presenting the failure as a detached or no-run result.
Detached-`HEAD` help offers deliberate `--run <id>` inspection or checking out a branch; it does not offer `axi run`, which requires a branch.
With `--run <id>`, inspect exactly that run regardless of branch; when its branch differs from a known current branch, it is rendered under `other_branch_run:` instead of `run:`, alongside a top-level `current_branch`, so a parser keyed on `run:` never picks up a run proven to be on another branch.
An explicit `--run <id>` rendered under `run:` while the current branch is unknown (detached `HEAD` or a branch-lookup failure) encodes no branch relationship.

```sh
no-mistakes axi status
no-mistakes axi status --run <id>
```

| Flag    | Type     | Default            | Description               |
| ------- | -------- | ------------------ | ------------------------- |
| `--run` | `string` | current-branch run | Inspect a specific run ID |

When the resolved run is parked at an `awaiting_approval` gate (or a legacy `fix_review` gate recorded by an older daemon), its top-level `run:` or `other_branch_run:` object includes `awaiting_agent: parked <duration>` immediately after `status`.
The field disappears after that run's gate is answered, on cancel, and on terminal outcomes; use it to distinguish a run waiting for the driving agent from one actively running or watching CI.
A pinned run also includes `pi_profile` with `model` and `effort`; see [per-run Pi profiles](/no-mistakes/reference/global-config/#per-run-pi-profiles).
Status offers branch-scoped `axi respond` commands only for the current branch's implicitly resolved run. An explicitly selected gate stays inspection-only even when its branch matches, because a newer active run on that branch could receive the bare response command instead; the gate remains visible and its log commands retain `--run <id>`.
A run recorded by an older daemon whose Document step ran the retired combined Document/Lint housekeeping invocation includes `shared_work` evidence naming its `document+lint housekeeping` scope and the duration attributed to Document.
When the resolved run has a `running` step, the run object includes `active_steps`.
Each row reports the whole step's elapsed time as `active_for`, the current round's elapsed time as `round_active_for`, the latest meaningful log or native-agent lifecycle activity, the native agent PID if one is currently running, the step's `agent` (from the local `step_agents` record, such as `council of 4, model opus, effort high`, `council (planning)`, or `single, model sonnet`; empty for a step that has launched no agent), and the current round such as `round 1`. A legacy `fixing` step recorded by an older daemon reports its fix round instead, such as `auto-fix 1` or `fix 2`.
Older active runs created before round timing was recorded show `round_active_for` as empty.
If no activity arrives for longer than `step_quiet_warning`, `last_activity` is prefixed with `quiet`; this is only a liveness signal and does not cancel the step.
For older active runs with no recorded activity timestamp, AXI falls back to the step log file modification time.
Finding descriptions are always rendered in full, so an `ask-user` finding can be relayed verbatim. Gate summaries are bounded in this default status view because a command gate's summary carries its command output; a truncated summary discloses its original length, and the gate help points to `no-mistakes axi logs --step <step> --full` for an implicitly resolved run or `no-mistakes axi logs --run <id> --step <step> --full` for an explicitly selected run.
Relevant current-branch states also include a cached `branch_sync` object with full SHAs, the run's status, the persisted pipeline push binding, target kind and ref, relation, safety result, PR lifecycle, and a structured next action.
Cached home and status rendering performs no network read and labels the remote observation `pipeline_push`; only explicit sync check or apply reports `live` freshness.

## no-mistakes axi sync

Freshly check or apply the guarded synchronization offered by a `branch_sync.next_action`.

```sh
no-mistakes axi sync --check
no-mistakes axi sync
no-mistakes axi sync --recover
no-mistakes axi sync --recover --keep-local
no-mistakes axi sync --bind-archive-ref refs/heads/archive/<name>
no-mistakes axi sync --adopt-published
```

| Flag                 | Type     | Default | Description                                                                  |
| -------------------- | -------- | ------- | ---------------------------------------------------------------------------- |
| `--check`            | `bool`   | `false` | Verify the live target and exact plan without changing `HEAD`                |
| `--recover`          | `bool`   | `false` | Return custody of a branch stranded by a terminal run with unpublished pipeline commits (a no-op when cancellation already released the branch), or perform `recover_remote_rewritten` |
| `--keep-local`       | `bool`   | `false` | With `--recover`: keep the current local head; never touches the worktree   |
| `--bind-archive-ref` | `string` | (none)  | Bind one existing `refs/heads/archive/*` commit as exact evidence for a keep-local recovery; never creates or moves a Git ref |
| `--adopt-published`  | `bool`   | `false` | Adopt a clean diverged local head into its stale gate lane only when the configured push target has that exact head |

The default command is an explicit non-interactive apply request and never prompts.
All modes return the complete `branch_sync` object as TOON.
Exit code `0` means an eligible check, applied synchronization or recovery, already-synchronized, a live-verified custody-returned no-op, a user-owned no-op, or an expected merged-and-removed no-op; blocked operational states return `1`.
The ordinary worktree mutation is either a strict fast-forward of the invoking clean checked-out branch to the freshly verified pipeline-owned pushed SHA, or an equivalent-diverged advance.
When a clean local branch and the pipeline-pushed head are diverged but the local unique work is content-equivalent to work already represented in the live pipeline head, `sync` reports `safety: safe_equivalent_advance`, anchors the pre-sync head under `refs/no-mistakes/sync-anchor/<run>`, and moves to the pipeline head with reset semantics.
Genuine divergence still reports `safety: blocked_diverged` and changes nothing during ordinary synchronization.
Under `--recover`, the possible worktree mutation is a strict fast-forward to the preserved pipeline head, or an adoption of a preserved head proven to carry every local change, both after relation-specific preservation checks. The bound-archive exception described below never changes the worktree at all.
When the local gate branch is exactly at a newer same-branch pushed binding and Git proves that an older terminal run's unpublished preserved head is its ancestor, branch synchronization selects the newer binding; missing gate evidence, non-ancestor heads, or different or ambiguous target provenance remain blocked.
Fork configurations verify the configured fork URL and exact feature ref rather than assuming `origin`.
Dirty, in-progress, ahead, genuinely diverged, detached, wrong-branch, offline, changed-target, rewritten, deleted, legacy, or retired states fail closed without destructive recovery.
Run `axi sync` only when structured output offers `next_action.code: sync`; process any blocked state instead of substituting reset, stash, merge, rebase, force, or branch replacement.

### Rewritten push target recovery

When a fresh check finds the configured push target no longer equals the persisted push binding and the bound head is not its ancestor (the branch was force-rewritten outside the pipeline), it reports `state: remote_rewritten` and `safety: blocked_remote_rewritten` and never adopts the rewrite on its own. Unless the PR is merged or closed, the next action is `continue_active_run` while the owning run is active, or `next_action.code: recover_remote_rewritten` with the exact command `no-mistakes axi sync --recover` once that run is terminal. A merged or closed PR gets no recovery action for a rewritten remote.

That recovery re-reads the live target, anchors the superseded pipeline head under `refs/no-mistakes/recover-rewritten/<run>/<push_generation>` in the worktree or, when only the gate has it, the local gate, confirms the live head did not change again, and then compare-and-swaps the persisted push binding (`pushed_head`, the run head, and `push_generation`) to the verified live head. It reports `recovered: true` with `recovery.source: remote_rewritten`, never changes the worktree, a branch, the gate branch, or the remote, and does not return custody. `--keep-local`, a merged or closed PR with a rewritten remote (no action is offered there), a dirty or changed invoking worktree, an unanchorable superseded head, a live head that moved again, or a binding, run, or configured push target that changed during recovery refuse without rebinding. For any terminal run with a push binding (published or custody-returned), `--recover` reports `recovered: true` only when this rebind commits for the run that still owns the branch, or when a fresh live check proves the binding already equals the live head. The latter remains an idempotent no-op for a custody-returned run even if its PR is merged or closed. An offline, deleted, advanced, changed, or otherwise unverified target refuses with `recovered: false`. A successful rebind exits `0` without a top-level `error`; any relation to the new binding, such as divergence, is reported in `branch_sync.note` and `next_action`. Afterwards, follow the ordinary `next_action` reported against the new binding.

### Published-rebase gate recovery

A custody-returned branch can later be rebased and force-with-lease pushed to its configured target. Its local head then diverges from the preserved gate lane, so an ordinary gate push correctly rejects it as non-fast-forward. Status reports `state: custody_returned`, `relation: diverged`, and `next_action.code: adopt_published` instead of directing another rejected `axi run`.

`axi sync --adopt-published` is the explicit recovery. It requires a clean exact checked-out branch, the same recovered lane at its recorded preserved head, and a live configured push target whose branch exactly equals local `HEAD`. It fetches that verified object into the local gate, preserves the old gate head under the run's recovery ref, then compare-and-swaps only the current lane. It never pushes to the configured target or changes the worktree. A missing, changed, or different target head, a changed gate lane, or changed local assumptions refuses without replacing the lane.

### Custody recovery

A run that goes terminal (cancelled, failed, or completed without a push stage) after moving the pipeline head leaves the branch `pipeline_owned`. Status offers `next_action.code: recover_custody` only when recovery can establish the same eligibility it will enforce: an equal or ahead local head proves the source locally and can create the local anchor when the gate is unavailable, but any existing gate recovery ref must still match the recorded head; importing a missing preserved head requires an exact run-specific gate anchor (or legacy commit evidence that can be anchored), a clean worktree, and either local ancestry or the content-preservation proof described below. The archive-backed keep-local exception has its own stricter proof below. An eligible state reports `safety: blocked_pipeline_owned_recoverable`, the run's terminal `pipeline.status`, and the exact `submitted_head`/`current_head`/`relation` ownership facts.
A run whose terminalization verifies that the managed worktree head never changed from the submitted head releases the branch instead: the terminal outcome, including cancellation, ends ownership; status reports `state: user_owned` with the same exact ownership facts and no `next_action`; the branch and head are immediately usable for any separately authorized delivery; and nothing blocks a direct push or PR.
Without positive evidence that the submitted head stayed unchanged, custody is not guessed away. Conflicting evidence, import cases with a dirty worktree, and genuinely divergent history retain manual-reconciliation guidance instead of being labeled as a missing preserved head. When a verified recorded head is absent from both the invoking worktree and an accessible local gate, with compatible recovery refs, status reports `safety: blocked_recover_preserved_head_missing` with `next_action.code: recover_custody` and `no-mistakes axi sync --recover --keep-local`: that flag is the operator's explicit choice to keep the current local head and discard the missing preserved commits. An unavailable gate remains blocked because absence cannot be established there. The archive-backed keep-local exception has its own stricter proof below.
While a run is still active, it reports `state: pipeline_owned`, the exact submitted/current heads and their relation, and `next_action.code: continue_active_run` with `no-mistakes axi status`, even when its head has not moved yet.
`--recover` verifies the run is terminal, anchors the preserved head under `refs/no-mistakes/recover/<run>` in the invoking repository, and stamps custody returned so a fresh run can start.
For equal or ahead worktrees where the preserved head is already locally reachable, recovery writes that anchor locally without requiring gate access. If the gate is available, an existing symbolic, non-commit, or mismatched recovery ref is conflicting evidence and recovery refuses without overwriting it.
For behind or diverged worktrees, recovery verifies the preserved head at the run-specific recovery ref in the local gate and fetches it into the anchor before moving or refusing. Legacy recorded heads that remain available as unreferenced gate objects are anchored before recovery continues.
A clean behind worktree fast-forwards.
A diverged worktree is adopted only when the preserved head provably carries every local change, proven by an executable three-way merge whose result is exactly the preserved head's tree.
This covers a preserved head that an older daemon rebased onto a newer base (the pipeline no longer rebases), without requiring the gate branch to advance to the preserved head.
Terminalization pins a verified unpublished pipeline head under a run-specific recovery ref, so recovery does not require the gate branch itself to have advanced. If the verified recorded head is absent from both the worktree and an accessible gate and the recovery refs are compatible, status still offers `recover_custody`, but the command is `--recover --keep-local` rather than taking that head. Plain `--recover` without `--keep-local` still refuses.
That adoption anchors the pre-recovery local head under `refs/no-mistakes/recover-local/<run>`, then moves the branch with Git operations that refuse on their own rather than after a preceding check: an atomic compare-and-swap on the branch ref, and a working-tree update that aborts instead of overwriting a modified or untracked file.
The proof is deliberately narrow and never uses patch identity, which discards hunk locations and whitespace and so cannot tell a genuine replay from a same-shaped edit elsewhere.
Anything it cannot decide - unlanded local commits, or a pipeline rebase or commit that also rewrote your own lines - still refuses with the anchor named, because only escalation can tell a deliberate pipeline edit apart from a dropped change.
A dirty worktree refuses with explicit choices.
When you explicitly keep a behind or diverged local head instead of taking the preserved head, `--keep-local` returns custody at the current head without touching the worktree and atomically points the gate branch at it. `--keep-local` is also the recovery when an accessible gate confirms that the verified recorded head is missing and the recovery refs are compatible: the operator is keeping the current local head and discarding those unpublished commits, so that missing object does not block the path. One `--keep-local` call releases the full stranded stack: genuinely missing heads are explicitly discarded, while still-available heads are anchored under their run-specific recovery refs first. Unverified or conflicting evidence on any run blocks the release before any custody stamp. If the gate branch moved independently, recovery first preserves that head under `refs/no-mistakes/recover-gate/<run>`; a conflicting pre-existing anchor makes recovery refuse, and a concurrent gate push wins the compare-and-swap and also makes recovery refuse.

A narrower archive-backed path handles a divergent later validation head that must be preserved but must not become the working result. First create the archive ref through a trusted preservation workflow, then explicitly bind that already-existing ref with `--bind-archive-ref`. Binding writes only an append-only recovery-archive record; it never creates, moves, fetches, or deletes a Git ref. The record snapshots the repository ID, lookup and evidence run IDs, branch, exact required working head, exact preserved later head, archive ref, and creation time.

Status uses the same `recoverySourceAvailable` classification as recovery and accepts this path only when exactly one record matches the selected terminal run, the clean checked-out branch remains at an exact submitted, reviewed, or successfully pushed required head, the later recorded head genuinely diverges, the raw archive ref is a non-symbolic commit at that exact later head, and the gate's run-specific recovery ref independently still pins it. The gate branch itself must be at either the required head or the preserved head. It revalidates the repository, run, branch, both full SHAs, archive ref, gate branch, and every existing recovery anchor before each action. Missing, moved, replaced, symbolic, malformed, cross-repository, wrong-run, wrong-branch, stale, hash-mismatched, or multiple records fail closed with `next_action.code: inspect_and_reconcile_manually`; similarly named branches, reflogs, loose objects, remote-tracking refs, and tags are never scanned or inferred as proof.

A verified archive plan reports its evidence in `branch_sync.recovery`, keeps `next_action.code: recover_custody`, and sets the command to exactly `no-mistakes axi sync --recover --keep-local`. That action leaves the worktree and local branch at `recovery.required_head`, leaves the divergent archive at `recovery.preserved_head`, and never merges, replays, fast-forwards, resets to, or otherwise selects the archived history. Running plain `--recover` against this plan refuses without adding an anchor or moving a ref.

For the alternative validation path and its refusal conditions, see [`no-mistakes rerun`](#no-mistakes-rerun); it is not offered for the archive-backed keep-local plan.
A recovered never-pushed run reports `state: custody_returned`; a recovered pushed run reports its ordinary classification against the last push binding, typically `local_ahead`.
On a `user_owned` branch, `--recover` is an idempotent no-op success: nothing pipeline-created exists to recover, and no file, ref, or database row changes.

## no-mistakes axi logs

Show one pipeline step's recorded findings and log output.

```sh
no-mistakes axi logs --step review
no-mistakes axi logs --step review --full
no-mistakes axi logs --step review --run <id>
no-mistakes axi logs --step gate.test.mutation-budget
```

| Flag     | Type     | Default            | Description                                                                          |
| -------- | -------- | ------------------ | ------------------------------------------------------------------------------------ |
| `--step` | `string` | (none)             | Step name; required                                                                  |
| `--run`  | `string` | current-branch run | Run ID to inspect                                                                    |
| `--full` | `bool`   | `false`            | Show the complete summary and the entire log instead of the bounded summary and tail |

When `--run` is omitted, the run is resolved the same way as [`axi status`](#no-mistakes-axi-status): this branch's run, never another branch's.
With `--run <id>`, logs are read from exactly that run regardless of branch.
An unknown explicit run ID exits nonzero with `error: run "<id>" not found` instead of reporting that the current branch has no run.
When the step recorded findings, the output leads with its `summary` and a `findings` table whose descriptions are always complete, including after the step's gate was resolved.
If the recorded findings cannot be parsed, a `findings_error` field reports the parse error in their place and the step log still renders.
Without `--full`, the summary is bounded like the gate's and long logs show the last 40 lines; when either is cut, a help hint names the `--full` command, retaining the run ID when `--run <id>` selected the log.
Step logs include native subprocess agent lifecycle lines such as `codex started pid=4242`, `codex exited pid=4242 status=success`, and transient retry messages when the selected agent supports lifecycle events.
They also include re-entry markers such as `retry requested; re-running test after round 1` and `answers received; resuming the review after round 2`.
`--step` accepts the ten core step names and valid repository gate names such as `gate.test.mutation-budget`. Use the exact gate name shown by `axi status`.

## no-mistakes axi decisions

Print the decisions the [Intent step](/no-mistakes/reference/pipeline-steps/#intent) found in the captured conversation that the run's [decisions record](#decisions) lacks.

```sh
no-mistakes axi decisions
no-mistakes axi decisions --run <id>
```

| Flag    | Type     | Default            | Description       |
| ------- | -------- | ------------------ | ----------------- |
| `--run` | `string` | current-branch run | Run ID to inspect |

The output is JSON Lines in exactly the shape `--decisions` accepts, one decision per line, with `source` `intent-conversation`, a stable `key`, the `quote`, the `role` of the turn it came from (`captain` or `dispatcher`), and `supersedes` when it reverses a decision. Append the lines to the decisions file to keep them: no-mistakes never writes to a file outside its own state. A decision whose key the run's record already holds is not printed, and the same key arriving through `--decisions` is never listed twice, so a round trip never duplicates one. Nor is a decision the caller withdrew from its record after taking it. The output is readable as soon as the Intent step ends, includes what earlier runs on the branch found, and is empty when there is nothing to add. The run is resolved like [`axi logs`](#no-mistakes-axi-logs). It is a read-only query and emits no telemetry.

## no-mistakes axi main-tests

Print the record of [main's old tests](/no-mistakes/concepts/main-tests/) the run's Test step ran, and the overrides its Review approved, as JSON Lines.

```sh
no-mistakes axi main-tests
no-mistakes axi main-tests --run <id>
```

| Flag    | Type     | Default            | Description       |
| ------- | -------- | ------------------ | ----------------- |
| `--run` | `string` | current-branch run | Run ID to inspect |

Every line has `type`, `run_id`, `head` and `base_tip`, the head and base tip the record holds for, and `ran_in`, the run whose Test step ran the tests (another run on the direct route).

- `{"type":"record",...,"branch_tests_passed":true,"note":"..."}` first. A run whose Test step stored no record prints only this line, with `note` set.
- `{"type":"old-test",...,"file","name","status","main_blob","branch_file","browser","detail"}` per test run; `status` is `pass`, `failing`, `missing`, `fails-on-main`, `skipped` or `not-run` (`detail` says why).
- `{"type":"override",...,"file","name","status","main_blob","reason","decision"|"task","review_reason","approved_by"}` per approved override: `approved_by` is `reviewer`, or `captain` when the run's Review completed by a human approving its gate over a rejected or ask-captain override.

The run is resolved like [`axi logs`](#no-mistakes-axi-logs). It is a read-only query and emits no telemetry.

## no-mistakes axi abort

Cancel the active run for the current branch.
Active runs on other branches are left alone.

```sh
no-mistakes axi abort
```

If there is no active run, this succeeds as a no-op.

Pass `--run <id>` to cancel a specific run by its id instead of resolving the current branch:

```sh
no-mistakes axi abort --run <id>
```

`--run` does not need a repo, branch, or worktree, so it works from anywhere.
Use it to reap an orphaned CI monitor whose worktree was torn down before the PR merged - the run id is shown in `axi run` output and in the `axi` home view.
A `--run` id that is not currently active is resolved against the exact run's durable record rather than trusted blindly: a known already-terminal run returns an idempotent success carrying its terminal `run_status` with no fabricated new cancellation, a positively proven unknown id keeps the documented successful no-op with no fabricated state, and a run that is recorded as still nonterminal or cannot be read returns the nonzero terminal-unconfirmed contract.
When the daemon is not running, nothing can be cancelled and abort never starts one: the durable record alone decides the same three outcomes, and a recorded nonterminal run reports that cancellation could not be requested.
When the daemon is already running, `axi abort` can cancel an active run even if the global config file has become invalid, because it is not starting a fresh run.
Both abort surfaces report a completed cancellation only after the exact run positively confirms a terminal state within the bounded wait; success then includes the terminal `run_status`, and branch-scoped abort renders the refreshed `branch_sync` object and its exact next action, if any.
When terminal quiescence cannot be confirmed - the bounded wait expires, the wait is cancelled, or a status read fails - abort exits nonzero, states explicitly that cancellation was requested but terminal quiescence is unconfirmed, includes the last structured run state when one is available, and never claims `aborted: true` or presents user-owned or recoverable ownership guidance as authoritative; re-run the abort or watch `axi status --run <id>` until a terminal status is confirmed.
Pipeline-created commits remain preserved in the gate and a recoverable cancellation points directly to `no-mistakes axi sync --recover`; when the submitted head never moved, cancellation instead reports `state: user_owned` with no sync action.
Aborting is not needed to fix a finding: commit the fix on the same branch and run `no-mistakes axi run`, which starts a new run on the new head and supersedes the parked one, subject to the [ownership refusal](#other-run-options) when the parked run holds an unpublished pipeline commit.

## no-mistakes eject

Remove the gate from the current repository.

```sh
no-mistakes eject
```

Removes the `no-mistakes` remote, deletes the bare repo directory, cleans up worktrees, and deletes the database record (cascades to runs and steps).
It does not remove any legacy repo-local agent skill files left by older versions; current `init` installs the skill at user level instead.

## no-mistakes attach

Attach to the active pipeline run.

```sh
no-mistakes attach [--run <id>]
```

| Flag    | Type     | Default | Description                                           |
| ------- | -------- | ------- | ----------------------------------------------------- |
| `--run` | `string` | (none)  | Attach to a specific run ID instead of the active run |

Opens the TUI for the active run anywhere in the current repo. If `--run` is specified, attaches to that specific run regardless of branch. Unlike bare `no-mistakes`, this does not stay branch-scoped before falling back.

## no-mistakes rerun

Rerun the pipeline for the current branch.

```sh
no-mistakes rerun
no-mistakes rerun --intent "the revised user goal"
no-mistakes rerun --model openai-codex/gpt-5.4 --effort high
no-mistakes rerun --no-publish-intent
```

`--model` and `--effort` opt this new run into a [pinned Pi profile](/no-mistakes/reference/global-config/#per-run-pi-profiles), with the same precedence and validation as `axi run`. Omitting both retains current global-config behavior; a prior run's model pin is not inherited.

Starts a new pipeline run from the current gate branch, except when the latest
terminal run has a verified unpublished head whose custody has not been
returned: rerun then uses that preserved terminal head even if the gate branch
is stale. The command refuses instead of falling back to the gate branch when
the run-specific recovery ref is conflicting, invalid, or the recorded head is
unavailable. Use `no-mistakes axi status` and reconcile custody first in that
case.
When invoked from a clean worktree, `rerun` also refuses if that worktree's HEAD
differs from the selected gate or preserved head, before starting or superseding
any run. The error names both full commit SHAs;
inspect `no-mistakes axi status` and follow its custody guidance, then use
`no-mistakes axi run` to submit local commits. The refusal leaves both branches
unchanged; rerun never replaces its selected head with the caller's head.
The same check applies to `axi run`'s rerun fallback after an up-to-date push.
Dirty worktrees and callers without clean-head evidence, including TUI reruns,
retain the existing selection behavior.
If the selected prior run has explicit intent, rerun inherits it exactly by default;
otherwise it performs fresh intent inference. `--intent` supplies a new canonical
explicit intent in either case. Inherited intent keeps distinct rerun provenance;
an override is recorded as newly supplied explicit intent, while fresh inference
records the transcript source. Omission of the generated Intent section is always
inherited from the selected prior run; `--no-publish-intent` and the global
[`intent.publish_intent`](/no-mistakes/reference/global-config/#intent)
default can only add omission, never remove it. If another run is active on that branch, rerun
cancels it before starting over. Treat rerun as a between-runs action after a
failed or cancelled outcome; use `axi run` for separate local fixes, and do not
use rerun to bypass a gate.

| Flag | Type | Default | Description |
| ---- | ---- | ------- | ----------- |
| `--intent` | `string` | (none) | Explicit intent overriding inherited intent or fresh inference |
| `--no-publish-intent` | `bool` | `false` | Keep the generated `## Intent` section out of the PR body for this rerun (adds to the inherited decision; tighten-only) |
| `--model` | `string` | (none) | Pi provider/model ID for an immutable [per-run profile](/no-mistakes/reference/global-config/#per-run-pi-profiles) |
| `--effort` | `string` | (none) | Pi reasoning effort for that profile; omitted fields inherit `agent_config.pi` |

## no-mistakes sync

Freshly verify and, with confirmation, safely move the invoking branch to an exact pipeline-owned push binding.

```sh
no-mistakes sync
no-mistakes sync --check
no-mistakes sync --yes
no-mistakes sync --recover
no-mistakes sync --recover --keep-local
no-mistakes sync --bind-archive-ref refs/heads/archive/<name>
no-mistakes sync --adopt-published
```

| Flag                 | Type     | Default | Description                                                     |
| -------------------- | -------- | ------- | --------------------------------------------------------------- |
| `--check`            | `bool`   | `false` | Verify and print the fresh plan without changing `HEAD`         |
| `-y`, `--yes`        | `bool`   | `false` | Apply an eligible guarded synchronization without an interactive prompt |
| `--recover`          | `bool`   | `false` | Return custody of a branch stranded by a terminal run with unpublished pipeline commits (a no-op when cancellation already released the branch), or perform `recover_remote_rewritten` |
| `--keep-local`       | `bool`   | `false` | With `--recover`: keep the current local head; never touches the worktree |
| `--bind-archive-ref` | `string` | (none)  | Bind one existing `refs/heads/archive/*` commit as exact keep-local recovery evidence without changing Git refs |
| `--adopt-published`  | `bool`   | `false` | Adopt a clean diverged local head into its stale gate lane only when the configured push target has that exact head |

Without `--yes`, apply prints the exact full-SHA plan and requires TTY confirmation; `--recover` and `--adopt-published` also prompt before their guarded changes. Rewritten-remote recovery confirms that it will anchor the superseded head and rebind the recorded push binding without moving the worktree. Archive binding is itself explicit, does not prompt, and cannot be combined with synchronization, recovery, or `--yes`.
A non-TTY apply or recovery refuses with a direct `--yes` hint.
The command uses the same service and safety contract as `no-mistakes axi sync`, including the guarded equivalent advance and custody recovery documented there; it never stashes, rebases, creates a merge commit, switches branches, deletes a branch, or updates an external remote.

## no-mistakes status

Show repo, daemon, active run, and relevant cached local-branch synchronization status.

```sh
no-mistakes status
```

Displays:

- Repo path, upstream URL, and fork URL when configured
- Gate path
- Daemon status (running/stopped, PID)
- Active run details: ID, branch, status, head SHA, start time

## no-mistakes runs

List recorded pipeline runs for the current repo.

```sh
no-mistakes runs [--limit <n>]
```

| Flag      | Type  | Default | Description                       |
| --------- | ----- | ------- | --------------------------------- |
| `--limit` | `int` | `10`    | Maximum number of runs to display |

Shows runs newest-first with branch, status (styled), short SHA, timestamp, and PR URL if set.

## no-mistakes eval

Inspect the locally collected review-case corpus before spending tokens, replay an explicit agent and model with isolated no-mistakes state and a throwaway worktree, and report finding-level scores, token cost, wall time, and the recall-versus-cost frontier. Eligible cases are collected automatically as runs finish; `eval capture <run-id>` collects one on demand; `eval miss ingest <run-id> --finding '<json>'` labels a confirmed post-PR miss (review passed green, later caught) as false-negative gold.

See [Evaluation toolkit](/no-mistakes/reference/eval/) for the local-only boundary, collection and retention, command flags, label policy, and reporting semantics.

## no-mistakes stats

Show historical usage stats across all repos.

```sh
no-mistakes stats
```

Displays total changes, rescued changes, rescue rate, reported and fixed mistakes, fixes by pipeline step, and the top repos by rescue activity.

Use `--agents` for local, per-purpose agent performance aggregates: duration and the subprocess-vs-model time split, session mode, errors, the token totals (input, output, cache-read, cache-creation, fresh input, reasoning), and the model round-trip and tool-category activity histogram, with a `METRICS` coverage count that tells a real zero apart from missing instrumentation.
Use `--run <id>` to inspect the individual agent invocations for one run - including each invocation's per-round token deltas next to the raw counters (cumulative across a resumed session for codex; per-invocation for pi), tool-category breakdown, workload size, finding count, and fallback reason - plus the total time parked at approval gates; it implies `--agents`.
Pinned runs also print the requested [Pi profile](/no-mistakes/reference/global-config/#per-run-pi-profiles) above that table; `MODEL` there is served evidence, not the pin.
An invocation recorded by an older daemon's retired combined Document/Lint pass is labeled `housekeeping (document+lint)` and attributed to `document+lint`.
Nullable fields an adapter did not report, including raw input, output, and cache-read token counts, render as `-` (unknown), which is distinct from a recorded `0`.
A `--agents` token total is all-or-nothing: it reads `-` for the whole purpose unless every invocation in it reported that field, so one failed round that reported no usage leaves the group's total unknown instead of silently under-counted.

```sh
no-mistakes stats --agents
no-mistakes stats --run <id>
```

This detailed performance evidence stays local in `state.sqlite`; it is not sent to telemetry.
The field definitions and their local/remote split are owned by [the environment reference](/reference/environment/#what-stays-local-and-what-leaves-the-machine).

## no-mistakes doctor

Check system health and dependencies.

```sh
no-mistakes doctor
```

Checks:

- `git` binary
- `gh` CLI (optional, needed for GitHub PR and CI steps)
- `az` CLI (optional, needed for Azure DevOps PR and CI steps)
- Data directory (`~/.no-mistakes/`)
- SQLite database
- Daemon status
- Agent runners: native binaries `claude`, `codex`, `grok`, `acli`, `opencode`, `pi`, `copilot`, and `agy` (Antigravity), plus the optional ACP bridge `acpx`
- ACP alias default binaries: `cursor-agent` plus `acpx` for `cursor`, and `devin` plus `acpx` for `devin`
- Effective global agent configuration, reported as `gate validation`; an unavailable configured runner is a failed check because the gate cannot validate without it
- Every configured [`forge_profiles`](/no-mistakes/reference/global-config/#forge_profiles) entry, reported as `forge <host>`: the profile resolves and validates, its provider CLI is installed, and that CLI is authenticated for the profile's host

Uses indicators: `✓` (available), `–` (not found, optional), `✗` (problem detected).

The standalone runner rows inspect default binary names; each ACP alias row (`cursor`, `devin`) reports whichever of its command binary and `acpx` are missing.
The [Global Config Reference](/no-mistakes/reference/global-config/) owns ACP gate-validation availability and probing semantics.
Each validation run performs the authoritative agent resolution again after applying any trusted repository-level override.

`doctor` checks `gh` and `az` availability. [Provider Integration](/no-mistakes/guides/provider-integration/) owns the separate setup checks for GitLab, Forgejo, Bitbucket Cloud, Gitea, and the Azure DevOps extension and PAT.

`tea` stays docs-only like `glab`, `forgejo-axi`, and Bitbucket's env vars, rather than an active `doctor` check like `gh`/`az`: Gitea is almost always self-hosted, so a bare "`tea` not found" row would be a near-universal, low-value warning for the vast majority of users who have no Gitea instance at all.

## no-mistakes update

Update the installed binary and reset the daemon.

```sh
no-mistakes update
no-mistakes update --beta
no-mistakes update -y
no-mistakes update --force
```

Downloads the latest release, verifies the SHA-256 checksum, atomically replaces the running binary, and resets the daemon when it is running or stale daemon artifacts exist so the new executable is picked up, preferring the managed service path and falling back to a detached daemon if service startup is unavailable or fails.
By default this installs the latest stable release.
Pass `--beta` to include prereleases and install the latest beta when one is newer than the current stable release.
Version discovery reads a `channels.json` manifest from the GitHub release-asset CDN (`releases/download/channels/channels.json`) so it does not consume the unauthenticated REST API rate limit. If the manifest is unavailable or invalid, the update fails without falling back to the REST API.
If the daemon is running from a different executable path, update still prompts before replacing it; pass `-y`/`--yes` to answer that prompt non-interactively.
If the daemon executable path cannot be determined, the update aborts before replacement.
If the daemon does not come back cleanly after a successful replacement, the command reports that failure.
On macOS, removes the quarantine extended attribute.
[Daemon & Worktrees](/no-mistakes/concepts/daemon/#starting-and-stopping)
owns the active-run guard, the scope of `--force` and `--yes`, and recursive
validation-step containment.

Because `update` installs the latest official release binary, the replacement binary includes the default self-hosted telemetry host and website ID. Disable telemetry with `NO_MISTAKES_TELEMETRY=0`, or override the host and website ID with `NO_MISTAKES_UMAMI_HOST` and `NO_MISTAKES_UMAMI_WEBSITE_ID`.

Background update checks run automatically on each CLI invocation (except `update` itself and version queries `--version` / `-v`, which stay side-effect-free). If a newer version is available, a notification is printed to stderr. Suppressed for dev builds or when `NO_MISTAKES_NO_UPDATE_CHECK=1` is set.

## no-mistakes daemon start

Start the daemon, installing or refreshing the managed service when possible.

```sh
no-mistakes daemon start
```

Prefers the managed service path and falls back to a detached daemon if service install or startup is unavailable or fails. If the daemon is already running, the command refreshes a stale macOS `launchd` or Linux `systemd` service definition and restarts through the managed service; if the definition is unchanged, it reports that the daemon is already running. [Daemon & Worktrees](/no-mistakes/concepts/daemon/#starting-and-stopping) owns the startup readiness, timeout, fallback cleanup, and singleton lifecycle details.

## no-mistakes daemon stop

Stop the running daemon process.

```sh
no-mistakes daemon stop
no-mistakes daemon stop --force
```

[Daemon & Worktrees](/no-mistakes/concepts/daemon/#starting-and-stopping)
owns the active-run guard, the scope of `--force`, and recursive
validation-step containment.

This does not remove the managed service. A later `no-mistakes`, `no-mistakes daemon start`, `init`, `attach`, `rerun`, or `update` can start the daemon again through the same service manager when available, or as a detached daemon otherwise.

## no-mistakes daemon restart

Restart the daemon.

```sh
no-mistakes daemon restart
no-mistakes daemon restart --force
```

Stops the current daemon and starts it again. This works whether the daemon is currently running or not.
[Daemon & Worktrees](/no-mistakes/concepts/daemon/#starting-and-stopping)
owns the active-run guard, the scope of `--force`, and recursive
validation-step containment.

## no-mistakes daemon status

Check whether the daemon is running.

```sh
no-mistakes daemon status
```

Shows the PID if the daemon is running.
