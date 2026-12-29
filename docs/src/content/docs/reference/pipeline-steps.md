---
title: Pipeline Steps
description: Reference for each step in the validation pipeline.
---

This is the per-step reference. For the overview and rationale, see [Pipeline](/no-mistakes/concepts/pipeline/). For who fixes findings and which gate actions exist, see [Who fixes findings](/no-mistakes/concepts/gate-model/#who-fixes-findings).

```text
intent → rebase (Merge) → lint → test → review → screenshots → document → push → pr → ci
```

Each step can complete, produce findings, park for a decision, or be skipped. Apart from the Document step's documentation edits, no step changes the code under validation. When a step parks with findings, the coding agent that wrote the change fixes them, commits, and re-attaches, which starts a new run. Steps that encounter fatal errors stop the pipeline. No step can send a run back to an earlier step; [the pipeline executor](/no-mistakes/concepts/gate-model/#pipeline-executor) owns that rule. Every step that scopes its work to the branch's changes (Lint's `{files}` expansion, Review, Test under `test.mode: weak`, Document, and PR drafting) first fetches the base branch's live remote tip and computes the branch base against it; if that fetch fails, the step fails instead of falling back to a possibly stale cached base ref. Steps can also be pre-skipped when starting a run, skipped by the user, or skipped automatically by the pipeline.
Pipeline steps do not treat missing, malformed, or semantically incomplete structured analyzer output as a clean result. Such output never creates a gate that unattended AXI mode can accept.
Review runs a fresh review up to three times in total, and the Screenshots step reruns its judging turn once, when no-mistakes rejects the agent's final output; exhausting either bound, and every other step's invalid analyzer output, still stops the affected step.
Beyond these core steps, a repository can declare extra checks that run immediately after one of them. [`gates`](/no-mistakes/reference/repo-config/#gates) owns their placement, failure handling, and limits.
See [TUI yolo mode](/no-mistakes/guides/tui/#action-bar) for automatic gate handling and its exceptions.
Every pipeline agent invocation is prompt-steered to keep intentional writes inside the run worktree and avoid mutating system state outside it.
This is a soft boundary, not OS-level sandbox enforcement.
The steering still allows requested test evidence under the run's managed evidence directory, plus incidental temp or cache writes from normal development tools.
Inside the run worktree the boundary is enforced: every agent turn outside the Document step must leave the worktree unchanged, as [Read-only agent turns](#read-only-agent-turns) describes.
Configured shell commands and one-shot agent subprocesses are scoped to their step: when the invocation exits, fails, or is cancelled, no-mistakes terminates remaining child processes it spawned so background workers do not outlive the run.
When configured Test, Lint, or repository gate command output exceeds 64 KiB, the complete output remains in the authoritative step log while findings and IPC responses receive a valid-UTF-8 head-and-tail projection capped at 64 KiB. The truncation marker reports the exact original and omitted byte counts and points to `no-mistakes axi logs --step <step> --full` for the complete output.
The Document step's commit uses the configurable [`commit.fix_message`](/no-mistakes/reference/global-config/#commitfix_message) template.
That commit inspects the staged index after staging. An empty index succeeds without creating a commit, even if an earlier worktree status reported changes; a real `git commit` failure still fails the step. If the Document agent already advanced `HEAD`, the step still records that head through the existing review and publication guards. [Private mirror reconciliation](/no-mistakes/concepts/gate-model/#private-mirror-reconciliation) owns the shared-ref preservation rules for that recording.
Pipeline agent prompts prohibit independently initiated edits to `AGENTS.md` and `CLAUDE.md`, not review of memory-file changes already in the diff. Reviewers assess those changes like any other file: being changed is not itself a finding, but inaccurate content can be. This is a prompt contract; the read-only rule above is what stops every agent outside Document from editing any file. The document step's own documentation work has the correction-only rule described under [`document.instructions`](/no-mistakes/reference/repo-config/#documentinstructions).
The Document step's commit is the one machine-authored commit of pipeline output; Push commits nothing. It is created with the complete local commit-hook family suppressed by combining `--no-verify` with an empty temporary `core.hooksPath` for that invocation, so `pre-commit`, `prepare-commit-msg`, `commit-msg`, and `post-commit` do not run. This lets a disposable run worktree commit even when a tracked hook depends on generated untracked runtime files that do not exist there - the canonical case is `core.hooksPath=.husky` with a tracked hook that sources the absent `.husky/_/husky.sh`.
The suppression is limited to those invocations. It does not change the repository, Git configuration, or daemon environment, and all other commit paths keep normal hook behavior. Pipeline gates remain authoritative.
The Review prompt carries a test-quality rule: tests whose only evidence is matching implementation source text, tokens, syntax, or incidental snapshots are rejected in favor of an executable interface or a typed or normalized semantic model that proves observable behavior.
Reading a file remains valid when that file is itself an owned output or data contract, and deterministic tests may inspect the final emitted agent prompt as a generated interface; model interpretation is reserved for development-only evaluation.
Review flags every newly added violation and requires same-pattern tests encountered directly in the accepted change's scope to be removed or made semantic, without expanding the change into a repository-wide test cleanup.

## Network drops

A step can stop part-way when the network drops (wifi lost, laptop asleep). While every step runs, the executor probes the network every 30 seconds with a verified TLS handshake to [`network_probe_hosts`](/no-mistakes/reference/global-config/#network_probe_hosts), which a captive portal cannot fake. An attempt is an interruption, not a result, when:

- it failed and the network is down now, or went down at any point during the attempt, which covers an agent that hung on a dead connection and only timed out after the network returned;
- an agent turn is running and two probes in a row failed: the attempt is cancelled at once instead of running into the agent's timeout. Only a running agent turn is cut short, never a commit or a push in progress;
- it is Lint or Test, it parked on failures, the network was up when it started, and it went down during it. A failure that began offline is a result, so working offline still reports real failures;
- an agent call failed with a transport error (a reset connection, a DNS failure, an overloaded provider) while the network is up, at most three times.

On an interruption the run stays on that step, logs that it is waiting, probes every 15 seconds, and once the network is back runs the same step again. Earlier steps never re-run, because the run never left the step. The wait is bounded by [`network_wait`](/no-mistakes/reference/global-config/#network_wait). A cancelled run, a [read-only guard](#read-only-agent-turns) violation, and every other failure are results as before.

The re-run resumes from the step's recorded progress rather than starting over:

- **Lint, Test:** the results ledger and the browser coverage record keep every finished batch and test that passed. What failed during the interrupted attempt runs again, since the drop may have caused it.
- **Review:** the reviewer appends one line per judged file to a progress journal in the run's evidence directory, outside the worktree and never published. The resumed turn carries those files, with their findings, into the result and reviews only the rest; the coverage gate still decides certification on the union. A line cut off by the drop, or one carrying an invalid finding, is ignored, so that file is reviewed again. A resumed review never takes the deep review.
- **Screenshots:** per-image verdicts go to a journal the same way, and only unjudged images are judged.
- **Document:** the first attempt's starting tree is kept, so edits the agent made before the drop are checked and committed as its own.
- **Intent, Push, PR, CI:** each re-runs whole. Push re-reads the remote before it publishes, and PR lookup matches by branch, so a repeated publication is safe.

A run that ends interrupted, because the wait expired or the daemon restarted mid-step, records the step it was in. A later run on the same head resumes there, as [`resume_after_fix`](/no-mistakes/reference/global-config/#resume_after_fix) describes.

## Read-only agent turns

No Mistakes runs no fixer. The Document step is the only step whose agent may edit the run worktree, within the limits [Document](#document) checks, and it commits what it edits with [`commit.fix_message`](/no-mistakes/reference/global-config/#commitfix_message). Every agent turn in every other step must leave the run worktree and `HEAD` exactly as it found them.

The executor enforces this around each such turn:

- Before the turn, it snapshots `HEAD` plus the tree of every tracked and untracked, non-ignored file as it sits on disk. The tree is written through a scratch copy of the index, so the real index is never touched.
- After the turn ends, including a turn that timed out or was cancelled, it takes the same snapshot again.
- If the two snapshots differ, the turn fails with an `agent turn changed the run worktree` error that names the step and both snapshots, and the step fails. If the turn had also failed, both errors are reported.
- The comparison is between the state before and after the turn, so files a configured command created before the turn (coverage output, build artifacts) are not attributed to the agent. Ignored files are outside the snapshot, because they can never be committed or published.
- If either snapshot cannot be taken, the turn fails closed. A work directory that is not a Git repository is one such case.

## Finding decision history

When a human resolves a findings gate with Approve, Skip, or Abort, no-mistakes records that round's findings as declined. A gate with no findings records no decision. Rounds an older daemon recorded may also carry a human fix selection: its selected findings read as chosen to fix and its unselected complement reads as declined.

The Review and Document prompts receive a sanitized history containing the current step's earlier rounds, decisions from other steps in the same run, and a bounded window of decisions from earlier runs on the same branch. A recorded decision takes precedence over conflicting user-intent wording, and later decisions about the same concern supersede earlier ones. The history instructs agents to respect every recorded decision - never implementing what a human declined and never reverting, undoing, or working around what a human chose to fix - and to report a genuine conflict rather than resolve it themselves. Completing Review does not clear branch decisions.

This context is advisory and fails open. It tells agents not to implement or re-report a declined finding unless the current code introduces a materially different problem, but it does not block a step or commit and is not a reversion detector.

## Intent

Uses explicit intent when a run provides it, including exact explicit intent inherited by a rerun, otherwise infers the author's intent from recent local Claude Code, Codex, OpenCode, Rovo Dev, Pi, or GitHub Copilot CLI transcripts.
This is best-effort context, and when available it is included in review, test evidence validation, documentation, and PR drafting.

**Behavior:**

- Treats newly supplied explicit intent (`agent`) and exact inherited rerun intent (`rerun`) as authoritative acceptance criteria, while preserving their distinct sources, and skips transcript-based inference even when `intent.enabled` is false
- Runs transcript-based inference only when `intent.enabled` is true
- Matches local agent transcripts against non-deleted changed files when present, falling back to all changed files for all-deletion diffs, may use the configured pipeline agent to disambiguate plausible matches, and summarizes the likely author intent with that agent
- Stores the derived summary, source, session ID, and match score on the run
- Logs accepted candidate diagnostics, including source, session, CWD, score, confidence, overlap, decision, and acceptance reason
- Logs the matched source, score, and sanitized inferred intent when a transcript matches
- Skips instead of failing when disabled, no matching transcript is found, the diff is empty, extraction errors, or persistence fails

This step does not block the pipeline for missing transcripts, summarization that exceeds the five-minute extraction cap, or other extraction failures, which are reported as skipped outcomes.
It can fail the run only if cleanup fails after the disambiguation agent leaves worktree side effects.

**Conversation reconciliation:** when a run has explicit intent and [`axi run --conversation`](/no-mistakes/reference/cli/#conversation-reconciliation) captured a conversation for its submitted commit, the step reads the whole conversation, the task text, and the run's [decisions list](/no-mistakes/reference/cli/#decisions) for one purpose: to add the settled decisions the list is missing. A decision nobody recorded would have Review judge the code against an out-of-date goal.

- A fresh, session-free pipeline agent reads it, never the agent that wrote the code. It reads no repository file, and the step fails if that agent changes the worktree (see [Read-only agent turns](#read-only-agent-turns)). The agent writes nothing itself: it proposes, and the step adds what passes the checks below.
- The task text is never rewritten: `--intent` reaches every later step exactly as given.
- The list is append-only. No existing decision is edited, removed, merged, or reworded. When a later turn reverses a decision, the new decision names the key it supersedes (`supersedes`); both stay, and every reader is told which one stands.
- What may be added: a settled decision about what this change does, from a captain turn or a dispatcher turn (which relays the captain), marked with which (`role`). Never the coding agent's own proposal unless a captain turn accepts it, never an instruction about the process (when to start, wait, push, or report), and never a decision the list already holds. A turn the agent cannot settle is logged as ambiguous and not added. When in doubt between adding a real, quoted decision and leaving it out, the agent is told to add it.
- Checked in code, not left to the prompt: every addition quotes its captain or dispatcher turn verbatim (3 to 1000 characters of the turn's own text, never the question it answers). It must be about this change, have text and an outcome, not repeat a decision already in the list (the same text in any spacing or case, or the same words of the same turn), and name only a key the list holds in `supersedes`. An addition failing any check is dropped, and the step log says why.
- An addition has the source `intent-conversation`, a stable key (`conv-` and a hash of the quoted turn and words), the `quote`, and the `role`. Its `recorded_at` is the quoted turn's own time (`at`, in UTC) when the turn has one, otherwise the time of the pass, so a later ruling outranks it by when it was made ([which decision stands](/no-mistakes/reference/cli/#decisions)). A decision the caller withdrew from its record is never added again: the agent is shown the withdrawn decisions, and one proposed again with the same text or the same quoted words is dropped. [`axi decisions`](/no-mistakes/reference/cli/#no-mistakes-axi-decisions) prints a run's additions in the `--decisions` shape as soon as this step ends.
- The step never parks or fails the run over the code, the docs, or a missing decision. An agent failure or an unreadable answer adds nothing and the run goes on. Whether the repository's documents record the decisions is the [Document](#document) step's job.
- When no captain or dispatcher turn is newer than the branch's last pass against the same task text and decisions list, the step skips without an agent call. Additions an earlier run on the branch found still apply: each run starts from the branch's latest additions, so they hold when this step skips, has no conversation, or the run [resumes](/no-mistakes/reference/global-config/#resume_after_fix) an earlier one.

## Merge

Merges the latest base into the branch, so every later step - Lint, Test, Review, Screenshots, Document and Push - runs on the merged head. The step's stored name is still `rebase` (in step lists, `--skip`, gate anchors and the PR attestation), so older records and scripts keep working; it is shown as **Merge**. It never rebases or rewrites history, and no agent runs in it.

The base used below is the [PR base branch](/no-mistakes/reference/repo-config/#prbase_branch): the repository's forge default branch, or the trusted [`pr.base_branch`](/no-mistakes/reference/repo-config/#prbase_branch) when configured.

**Behavior:**
- Fetches `origin/<PR base branch>` from the remote into the worktree, and also fetches the pushed branch for non-base branches unless the push rewrote branch history. A failed base-branch fetch fails the step before any check or head update, rather than merging a possibly stale cached `origin/<PR base branch>`; the empty-diff check below reuses that same fetched ref. A failed pushed-branch fetch is logged and the step continues
- Without fork routing, the pushed-branch target is `origin/<branch>`
- With GitHub fork routing, the pushed-branch target is the fork branch fetched into `refs/remotes/no-mistakes-push/<branch>`
- If the push rewrote the PR base branch and `origin/<PR base branch>` advanced after that rewrite, pauses for manual approval before updating the branch
- If the local default tip equals the branch `HEAD`, treats those local-only commits as the intended delivery work and continues
- If the local default tip is a strict ancestor of the branch `HEAD`, pauses with an `ask-user` finding instead of silently bundling potentially unrelated local work into the PR
- The local-default check is best-effort and only fires when the local default tip is ahead of `origin/<PR base branch>` and a strict ancestor of the branch `HEAD`
- **Pushed-branch containment** (a branch other than the PR base branch, when the push did not rewrite history): passes when the pushed-branch target does not exist or is already contained in the head. A head strictly behind the target is fast-forwarded to it, which adds nothing the published branch does not already carry. A head that has diverged from the target fails the run: the target carries commits the head lacks (typically an earlier run's Document edits that were never synced), and the error tells the coding agent to run `no-mistakes axi sync`, bring those commits into its branch itself, commit, and re-attach. After a history rewrite the check is skipped, so commits the rewrite dropped from the remote branch are not demanded back
- **The merge** (a branch other than the PR base branch):
  - When `origin/<PR base branch>` does not exist, or the head already contains it, nothing is created and the head stays as pushed.
  - Otherwise the step merges the head with that base in memory (`git merge-tree --write-tree`). A clean result becomes an ordinary two-parent merge commit, `Merge origin/<base> into <branch>`, made by code alone: first parent the pushed head, second parent the base tip, no hook. The run's head moves to it, it is anchored in the gate at `refs/no-mistakes/merge/<run>`, and it is recorded as the run's merge commit.
  - A conflict stops the step and fails the run with the fixed outcome `BASE_MERGE_CONFLICT`, which code emits only here. The head and the worktree are left exactly as pushed. The findings carry one `base-merge-conflict` item per conflicting file, and `axi run` and `axi status` print `outcome: BASE_MERGE_CONFLICT`, `base_merge_conflicts` (the files), and a `help` block holding the whole protocol: merge the base into your branch (never rebase), resolve every conflict additively, commit, and run `axi run` again. The coding agent runs this step itself; no agent inside No Mistakes resolves a conflict.
  - Every merge on the branch's own first-parent line since the base is checked for conflict markers: in each file that merge conflicted in, a marker line (`<<<<<<<`, `=======`, `|||||||`, `>>>>>>>`) in the head's version that neither of the merge's parents has stops the step with the same outcome, naming the file and line. A head that still does not contain the base is merged again, so a resolution that left the base out conflicts again.
- **After a conflict:** when the previous run on the branch stopped with `BASE_MERGE_CONFLICT`, never published, and the new head descends from its head, the new run goes on from this step: Intent is carried from the stopped run (with the same trusted config, skips, PR base, task text and decisions, and no conversation captured for the new head) instead of running again, and this step checks the new head as above. With [`resume_after_fix`](/no-mistakes/reference/global-config/#resume_after_fix) on, the later steps resume as usual, so Review covers the coding agent's merge by its resolution only (`git show --remerge-diff`), never what the base brought in.
- **The worker's copy:** when `axi run` returns (at a gate or with an outcome) for a run whose Merge step made a merge commit, it fast-forwards the caller's checked-out branch to that commit, fetched from the gate, so the next commit sits on top of it. It does so only when the branch is the run's branch, attached to one worktree, completely clean, and its head is an ancestor of the merge commit; it never touches uncommitted work. The output's `merge_commit` field says `taken`, `already_present`, or `not_taken` with the reason and what to do next: make the worktree clean and run `no-mistakes axi sync`, which takes the merge commit of the branch's newest unpublished run the same way before anything else.
- A push to the gate while the run's head is only that merge commit is admitted: the merge holds no work of the pipeline's own, and the next run merges the base again.
- The [Push](#push) step repeats a dry merge against a freshly fetched base immediately before publishing; a base that moved during the run is not merged again
- If the diff against the PR base branch is empty, completes the step and skips all remaining pipeline steps

## Review

AI code review of your diff. This is probabilistic evidence, not a security or compliance certification, and does not replace deterministic repository-owned authorization and privacy tests, static analysis, threat modeling, or human security review.

**Behavior:**

- Diffs the base commit against head
- Filters out files matching `ignore_patterns` from the repo config
- Sends the filtered diff to the agent with structured review instructions and a structured output schema
- On a run's first review round of a large change (see [`review.deep`](/no-mistakes/reference/repo-config/#reviewdeep)), runs a deep first review instead of the single review turn:
  a planner turn reads the pinned intent and the diff and returns 2 to `max_reviewers` end-to-end behavior assignments (entry points, changed files on the path, boundaries crossed, risks to check);
  one independent, session-free reviewer per assignment gets the complete single-review prompt plus its assignment and follows that behavior across files, callers and subsystem boundaries in the whole candidate worktree, at most `max_parallel` at once, never seeing another reviewer's report;
  a lead turn gets the complete review prompt plus every report as quoted data, verifies each finding against the code, merges duplicates, settles disagreements, reviews the gaps between assignments (state written on one path and read on another, ordering, retries, deletion, permissions that differ between two doors) and every changed file no completed reviewer judged, and returns the round's findings in the ordinary schema.
  The round's `reviewed_paths` is the lead's record plus each completed reviewer's in-scope record, so the coverage rules below hold unchanged. A failed reviewer is retried once; if it fails again its assignment is named INCOMPLETE to the lead, which reviews that behavior itself, and in the round's summary and step log. A planner failure, a plan with a single behavior, every reviewer failing, or a lead failure falls back to the single review turn, logged; only cancellation fails the step.
  Every later round (an answer round or a retry), a run recovered after a daemon restart, a repository with `review.conversation` on, and a smaller change keep the single review.
- Requires the `reviewed_paths` coverage record before a clean review can certify the head: the exact changed files the reviewer actually read and judged. On a clean review it must exactly cover the trusted reviewable set computed from the current diff (the paths that survive `ignore_patterns`); omitted, empty, partial, fabricated, out-of-scope, or mixed coverage parks the round for approval instead of certifying the whole head, and the step log names the files left unverified. The field is optional in the output schema only so an older payload still parses; an absent record is treated as no coverage, never as a pass. Omitted or invalid coverage likewise cannot clear an outstanding selected finding during carry-forward verification.
- Before parking a clean round on an incomplete coverage record, runs one focused coverage completion turn over exactly the uncovered files and merges its findings and coverage record into the round's. The completion prompt is the full review prompt plus the uncovered-file list, so the merge preserves the strict coverage rule: whatever is still uncovered (and any fabricated or invalid entry from either turn) parks with the remainder named. The turn is skipped for rounds that already carry blocking findings or an already-invalid coverage entry, is auditable under the `review-coverage` purpose, and any failure of the turn parks on the incomplete record rather than failing the run. It can still raise a review question (see the [review conversation](/no-mistakes/concepts/review-conversation/), below) or, when it reports a finding of its own, a risk assessment at least as high as the round it completes; either overrides the round's own record instead of being lost, while a completion turn with no remaining finding never raises the round's risk. Branch-controlled filenames in both coverage prompts are escaped so they cannot be read as extra review instructions. `eval replay` skips the turn: it scores findings against captured gold and never consumes the coverage certification, so the replay runs exactly the captured review pass.
- When the reviewer's final output is rejected, reruns the review with the same prompt plus a note quoting the validation error, up to three attempts in total; the rerun is a fresh, session-free review, except in a pass that holds a reviewer session, where it stays in that session, which already holds the work it just did
  It reruns when the agent adapter marks that output as rejected against the schema, which covers Pi when its final JSON fails validation (for example a missing required `risk_level`, or `tested` given as a boolean) and opencode once its own internal StructuredOutput retries run out, and when Review's own checks refuse the output.
  Claude Code's `--json-schema` re-prompts within its own limit and reports exhaustion as `error_max_structured_output_retries`; that result is not marked as a rejection, so it fails the step as before.
  Findings come only from the attempt that validates, and nothing else from a rejected attempt carries over.
  Exhausting the attempts fails the step as a parse failure, so an unreadable review is never treated as a pass.
  Ordinary agent failures (exit, timeout, cancellation) are not retried here.
- Appends the [`review.path_instructions`](/no-mistakes/reference/repo-config/#reviewpath_instructions) blocks whose glob matches at least one changed file, in configured order, each labelled with its own `path` and the files it matched so a scoped rule cannot read as a repository-wide instruction; a change that matches nothing, or a repo with none configured, gets the prompt unchanged
- Selects those blocks against the complete changed-file list rather than the `ignore_patterns`-filtered one, so a pushed-branch ignore entry cannot suppress a trusted rule, and reads them from the trusted default-branch config copy regardless of `allow_repo_commands`
- Logs which of those rules it applied and which matched no changed path
- Includes user intent when the run has supplied intent or transcript matching found a relevant local agent session; the detailed provenance semantics are documented in [Intent extraction](/no-mistakes/guides/agents/#intent-extraction)
- Treats authoritative intent as enforceable for source-verifiable acceptance criteria, except where a later recorded human decision supersedes conflicting original intent; it does not report the absence of a remote branch, push, pull request, or CI state that this run's later Push, PR, or CI step owns
- Treats conformance with those criteria as necessary, not sufficient: an authoritative intent obliges flagging contradictions but never substitutes for checking that the algorithm is correct
- Removes any returned finding whose sole claim is that one of those same-run delivery outcomes is not present yet, while keeping findings about pre-existing or external pull requests, third-party artifacts, and lifecycle state that the current run does not own
- Keeps the later Push, PR, and CI steps responsible for strictly validating their own outcomes after review completes
- For any new or changed logic, constructs at least one concrete input or state and traces it, looking for a case that produces a wrong result without erroring; a computation that returns a wrong value, label, or set without failing is in scope
- When changed behavior processes potentially protected resources or user data, traces identity and unauthenticated reachability, authorization at the earliest shared boundary used by every caller, ownership/role/tenant/organization/admin scope and alternate call paths, public serialization, secondary disclosures through projections, caches, logs, telemetry, errors, exports, or generated artifacts, and fail-open, missing-context, preview/bypass, or stale-authorization behavior
- Reports an authorization or privacy finding only from a concrete source-backed operation or disclosure path, naming the protected resource or field, missing control, and unauthorized impact; equivalent controls and intentionally public data are accepted, and the absence of middleware, a specifically named authorization call, or an auth-related test is not evidence by itself
- Leaves access policy to repository project instructions and trusted [`review.path_instructions`](/no-mistakes/reference/repo-config/#reviewpath_instructions) rather than inventing it; when changed behavior introduces a concrete material operation or disclosure involving potentially protected resources or user data whose permissibility is not established, it must use the existing `ask-user` action and name the missing policy decision, while immaterial or pre-existing ambiguity is not reported and a source-proven routine defect retains the existing `auto-fix` semantics
- For changes that claim a durable bug fix, reconstructs the concrete failing sequence and required invariant, inspects relevant sibling paths and shared state transitions, and reports an inadequate fix only when source evidence proves the same authorized failure remains reachable; the recommendation targets the earliest supported shared boundary
- Does not treat code shape or duplication alone as evidence of a systemic defect, demand speculative redesign, block explicitly authorized short-term containment merely because a later durable fix is possible, expand the user's scope, or promote optional improvements into blockers
- Reports a finding only from a concrete sequence that occurs during the change's intended usage; a rare but real sequence under that usage still qualifies, while a hypothetical unused path that intended callers, the public API, or documented usage never take does not
- Runs a dedicated Simplification pass over every component the change introduced (a new branch, acceptance or matching path, fallback, alias, mode, flag, option, second definition of a concept the code already defines once, or parallel copy of a rule) and judges each against the stated intent, or the change's own stated purpose when no intent is available; a component not strictly required to satisfy that intent is reported as a `warning` with action `ask-user` that names the component and recommends removing it, never hardening, validating, or documenting it, and a defect finding located inside such a component names removal as its remedy. Refactor-only simplification opportunities (deduplication, clearer control flow) keep their existing meaning and never remove features
- Agent returns findings with severity (`error`, `warning`, `info`), file location, description, and an `action` (`no-op`, `auto-fix`, `ask-user`)
- Reports a defect class once: a defect finding is anchored to one primary file and line and enumerates, in that same description, every other place in the changed code where the same invariant is violated or must hold (another axis, direction, or representation; a sibling call path, command, action, or state transition; another consumer of the same input, field, or record), each as file:line, and an incomplete-validation finding lists every consumed field still unvalidated, so one fix can close the class instead of the next review reporting the sibling the fix left behind
- Also returns a `risk_level` (`low`, `medium`, `high`) and `risk_rationale`
- Does not report styling, formatting, linting, compilation, or type-checking issues as findings; the deterministic [Lint](#lint) step owns them
- Runs every review turn as a fresh invocation, unless trusted [`review.conversation: true`](/no-mistakes/reference/repo-config/#reviewconversation) and [`session_reuse`](/no-mistakes/reference/global-config/#session_reuse) are both on, where one session spans exactly one review PASS (the asking turn plus the finalize turn that receives its answers); the finalize prompt is the complete review prompt plus the answers, so a failed resume degrades to a cold review rather than a meaningless one. With `session_reuse` on, the turn that writes the pass's final result (the single review turn, or the deep review's lead) keeps its session whatever `review.conversation` says, so a later [decision change](#decision-changes) can resume it; nothing else resumes it, and a new run or another entry into the step starts cold
- Keeps an append-only outstanding finding set within the step. An answer round carries it into the finalize prompt, which re-adjudicates each carried finding; the [review conversation](/no-mistakes/concepts/review-conversation/) owns that rule. A finding an older daemon's fix round selected still leaves the set only when a later round lists that finding's file in `reviewed_paths`, the path belongs to the trusted reviewable set for that round, and the round reports neither the finding nor any other finding in that file, or when the operator explicitly approves, skips, or aborts the gate. A selected finding with no file anchor clears on a positive verification round whose `reviewed_paths` covers every reviewable path and that no longer reports it, and any file-less finding in the current round blocks positive verification of every selected finding in that round
- With trusted [`review.conversation: true`](/no-mistakes/reference/repo-config/#reviewconversation) - off by default, and the gate for every conversation bullet that follows - emits each substantiated larger question to the run's [review conversation](/no-mistakes/concepts/review-conversation/) the moment it has one, keeps reviewing other areas while a question is open, and re-reads answers at its own checkpoints so an answer that arrives mid-pass can redirect the rest of it; minor questions it decides itself, as before
- Parks when a pass ends with an unanswered question, carrying one `ask-user` warning per open question; the agent turn has already ended, so the parked wait consumes no `review_agent_timeout` and is accounted as park time. `no-mistakes axi answer --question <id> --answer "..."` records each answer, and once none are open the reviewer is resumed - in that pass's own session when one is held, cold with the answers in the prompt otherwise - to finish the pass; approve is not how a question is answered
- Emits a single `ask-user` warning (`review-questions-unreadable`) INSTEAD of any per-question row when the reviewer's question history could not be read in full, whatever remains open, because answers are refused for such a conversation and every per-question row would instruct an `axi answer` the daemon is guaranteed to refuse; the warning names the ids and count of the questions that were still open in the part of the history that was read and points at the run's `questions.ndjson` as the full record. It deliberately carries no review-question category, so nothing resumes a reviewer off a history it could not read, and both automatic resolvers (`axi --yes` and the TUI's yolo) stand aside on it by finding ID while a human's own approve or skip stays allowed
- Records every answered question per branch, so a later cold reviewer - including one in the run the coding agent's re-attach started - receives them as a settled-questions section it must not re-raise, rendered separately from the acceptance criteria
- Receives the most recent other run's review rounds on the same branch as a superseded-rounds section, so a run that replaced a parked one still sees what was found and answered; that section carries no pipeline-authored provenance framing and does not characterise who wrote those commits
- Reads, but never writes, an uncertified commit range: a branch can still carry one recorded by an older daemon's review fix round whose re-review did not complete. The next run's initial review of that range receives pipeline-authored provenance framing so the reviewer treats those commits as unreviewed code. The base check never rewrites the head, so the recorded range stays bindable. The range is cleared only after a completed review whose approved head equals or descends from the range tip; parked, failed, skipped, and aborted reviews leave it in place
- Bounds each review turn independently with [`review_agent_timeout`](/no-mistakes/reference/global-config/#review_agent_timeout); a finalize turn resumed after a park receives the full wall-clock limit too. Reaching the hard limit cancels that agent and fails the step with measured last-activity or no-output evidence rather than leaving the run active indefinitely
- Atomically records the exact commit examined when a full review completes successfully; a parked review retains its candidate only for recovery, while failed, skipped, superseded, and legacy reviews grant no inferred approval authority

**Approval:** required if any finding has severity `error` or `warning`, any finding has `action: ask-user`, or a selected finding from an older daemon's fix round is still outstanding. Findings with `action: no-op` are informational only. The coding agent fixes every finding at the gate itself and re-attaches; the shared [finding-action model](/no-mistakes/concepts/gate-model/#finding-actions) owns what each `action` asks of it and the behavior for a missing `action`.

### Decision changes

A decision taken after the run started - added, changed or withdrawn - reaches the run through [`axi change-decisions`](/no-mistakes/reference/cli/#no-mistakes-axi-change-decisions). Each is stored as a version of its key, and every step from then on reads the run's decisions with the newest version of each key applied. The same reviewer judges it, and code, not the reviewer, decides when it is handled. With no change sent, every prompt, schema and step is as above.

- **What the reviewer returns.** One verdict per change in a `decision_verdicts` list: the key, the version, `unaffected` or `needs-change`, and a short reason. A `needs-change` verdict is turned into an `error` finding that names the decision. A verdict without a reason, or for a version that was never stored, counts as none.
- **What the reviewer is told.** Decision changes come from the captain through the workflow, have the same standing as the decisions in the first prompt, and the newest version of a key replaces the older one even where the reviewer already relied on it. It judges the code against them; they never tell it what verdict to give.
- **Pending.** A change is pending while the newest version of its key has no verdict for exactly that version. An older version's verdict never covers a newer one, and a superseded version needs none.
- **During the review.** The turn that writes the final result is given every change pending when it starts. A single review is also given the read-only `decisions/changes.jsonl` in the run's evidence directory to re-read at its checkpoints, so a change stored while it works can be judged in the same output; the file is a convenience, the pending check is the guarantee. In a deep review the lead owns the verdicts: changes stored before it starts are in its prompt only, and the behavior reviewers are not interrupted. A verdict in the turn's own output handles the change: no extra turn.
- **At Review's completion.** Review cannot complete while anything is pending, and the check and the completion are one database transaction, so a change stored at that moment is either judged before Review completes or stored after it, for the next point below. Anything pending resumes the session that wrote the result with exactly the pending changes and nothing already judged. If the session cannot be resumed (none kept, `session_reuse` off, a review-role agent, a failed resume), the turn runs cold on the full review prompt with the current decisions and the pending changes.
- **After Review.** A change stored once Review completed holds the run before its next push, PR or CI outcome (and before the run completes, under the same one-transaction rule) for the same verdict turn. Every verdict `unaffected` lets the run carry on with nothing re-read and no other step re-run.
- **After the run completed.** The change reopens the run straight at Review with the same reviewer while its code is unchanged apart from the Document step's commit and its PR is open; unaffected completes it again.
- **Stopping.** A `needs-change` verdict from a verdict turn stops the run at Review: the review step fails with the finding, recorded on a `decision` round, before anything further is published. A version the resumed reviewer gave no verdict on is asked for once more, alone; still missing, the run stops at Review naming it. Nothing passes by default and the asks are counted in the database, so a daemon restart cannot extend them. The coding agent then fixes it and re-attaches as for any finding. Stopping keeps the head the review passed certified, so the fix - before or after a push, or on a reopened run - [continues from it](/no-mistakes/reference/global-config/#resume_after_fix): only the fix commits are reviewed, and the whole branch is checked against the version found unmet. A `needs-change` verdict in the review's own output is an ordinary blocking finding at the review gate.
- **Next run.** A version judged `unaffected` counts as checked for the next run's [decisions check](/no-mistakes/reference/cli/#decisions); a pending or `needs-change` one stays owed.
- **Restarts.** Versions, verdicts, ask counts and the reviewer's session identity are durable, so a restart with a change pending judges it when the recovered gate completes.
- **Independence.** A reviewer session still never spans a code change: the only commit between the review and a verdict turn is the Document step's.

### Overrides of main's old tests

When the Test step applied [overrides of main's old tests](/no-mistakes/concepts/main-tests/#overrides) that have no verdict yet, the turn that writes the final result (the deep review's lead, in a deep review) gets a separate section with main's and the branch's version of each test file, the reason and the cited decision or task words, and returns one verdict per override in `main_test_verdicts`: `approved`, `rejected` (an `auto-fix` error finding) or `ask-captain` (an `ask-user` finding; an approved test that looks like it guards security, permissions or data loss goes to the captain too). A missing verdict is asked for once more, then fails Review, and Review cannot complete while one is pending. An approval for the same main and branch file versions in an earlier run of the branch is not judged again. With no override pending, no prompt or schema changes. [Main's Old Tests](/no-mistakes/concepts/main-tests/#review) owns the details.

### Pipeline HEAD continuity

At entry to every repository gate and to Lint, Test, Document, Push, PR, and CI, no-mistakes compares the live worktree `HEAD` with the pipeline-recorded head. An equal head or a pipeline-descendant commit continues. A backward reset, divergent sibling, or unverifiable relationship fails the run before that step performs work, including for steps that would not create a commit.

## Test

Runs the repository's configured test commands and nothing else. No agent runs in this step: it does not drive the product, judge results, or fix anything.

**Behavior:**

- If none of [`commands.test`](/no-mistakes/reference/repo-config/#commandstest), [`commands.test_browser`](/no-mistakes/reference/repo-config/#commandstest_browser) and [`commands.test_main`](/no-mistakes/reference/repo-config/#commandstest_main) is configured, the step is skipped with the reason `no test command configured (commands.test, commands.test_browser); the Test step runs configured commands only`.
- Otherwise ensures [`commands.prepare`](/no-mistakes/reference/repo-config/#commandsprepare) has succeeded once for the isolated worktree, then runs each configured command via the platform shell (`sh -c` on POSIX, `cmd.exe /c` on Windows): `commands.test` (the unit tests) first, then `commands.test_browser` (the browser tests). Every configured command runs, so one failure never hides another.
- A `commands.test` naming `{files}` runs over the files [`commands.test_files`](/no-mistakes/reference/repo-config/#commandstest_files) lists, once per batch of [`commands.batch_size`](/no-mistakes/reference/repo-config/#commandsbatch_size), with a results ledger like the per-file lint prong's. An empty list fails the step, because it would run no unit test.
- Before the browser command, empties `<run evidence dir>/screenshots` and passes it as `NO_MISTAKES_SCREENSHOT_DIR`, and passes an empty `NO_MISTAKES_COVERAGE_DIR` for the [browser coverage record](/no-mistakes/reference/repo-config/#commandstest_browser). The screenshot folder is outside the worktree, so screenshots never enter the branch; the [Screenshots](#screenshots) step judges what the browser tests save there. The coverage record is the browser tests' results ledger and the run's coverage map.
- A [`command_timeout`](/no-mistakes/reference/global-config/#command_timeout) is incomplete, never a pass or a fail. A batched unit-test command keeps every finished batch; browser tests keep every test the coverage record shows finished, with its screenshots. `retry` runs only the unfinished files or tests, and the same files, or the same browser test, timing out again fail the run as an infrastructure problem. A browser harness that writes no coverage record re-runs whole.
- Under trusted [`test.mode: weak`](/no-mistakes/reference/repo-config/#testmode), skips `commands.test` locally and delegates it to the PR's CI (a red check there parks the CI step), running [`commands.test_related`](/no-mistakes/reference/repo-config/#commandstest_related) in its place when set. `commands.test_browser` is unchanged, and the Testing summary opens with a line naming the suite that was not run locally.
- Records each command it ran in `tested`, one scenario per command (`pass` or `fail`, `live` for the browser command only), a `testing_summary` naming each command, its result, and how many screenshots the browser command saved, and a `verdict`: `go` when every command passed, `no-go` when any failed. A failing batched command names its failed test files, and failing browser tests are named by id.
- A run that [resumes the previous one](/no-mistakes/reference/global-config/#resume_after_fix) re-runs only what the fix can affect, as that setting describes.
- Once every branch test passed, runs **main's old tests**: main's version of each test file the branch changed, moved or deleted, against the branch's code, with a baseline on main for any that does not pass ([Main's Old Tests](/no-mistakes/concepts/main-tests/) owns the rules). When only those fail, with no current override, the step and the run stop with `outcome: OLD_MAIN_TESTS_ONLY`, which lists each test and carries the coding agent's protocol; the step's findings are one `old-main-test` item per test. Overrides from [`--main-test-overrides`](/no-mistakes/reference/cli/#main-test-overrides) that cover every one let the step pass; a refused override fails it. A run whose only change is its overrides takes the [direct route](/no-mistakes/concepts/main-tests/#the-direct-route): Lint and Test are carried and no test runs.

**Approval:** each failing command is one `error` finding with action `auto-fix` and category `test-command`, with the command output as the summary, and the step parks for the coding agent. Approving that gate records an explicit override on the step (`step_results.override_reason`) and copies it onto the PR attestation as `steps[].override_reason`; the [`require-no-mistakes`](#pipeline-step-attestation) check treats that as non-compliant unless trusted [`test.allow_approve_over_failure`](/no-mistakes/reference/repo-config/#testallow_approve_over_failure) is set.

## Screenshots

Judges the screenshots the browser tests saved, each against its one-line expectation. This is the only agent turn about tests, and it looks only at the images: Review owns the code, the intent, and whether the tests cover it.

**Behavior:**

- Reads every `.png`, `.jpg`, `.jpeg`, or `.webp` file under `<run evidence dir>/screenshots` (`NO_MISTAKES_SCREENSHOT_DIR` during the browser command). Each image needs a sibling text file with the same name and a `.txt` extension holding its expectation, for example `checkout-total.png` and `checkout-total.txt`.
- With no images, the step is skipped with a reason.
- An image without an expectation is an `error` finding naming the missing file, and the step parks without judging any image. More than 50 images is one `error` finding, and the step parks the same way.
- An image pixel-identical to one this check already passed in the repository, for the same name and expectation, passes with no agent turn. Pixels are compared after decoding (PNG and JPEG; other formats by their bytes), so a different encoding of the same picture matches and any differing pixel does not. Every image the agent passes is recorded for that comparison; one it fails is not.
- Otherwise runs exactly one read-only agent turn (purpose `screenshot-check`) over the remaining images, bounded by [`test_agent_timeout`](/no-mistakes/reference/global-config/#test_agent_timeout). The prompt lists every image's absolute path with its expectation, plus trusted [`test.instructions`](/no-mistakes/reference/repo-config/#testinstructions) as the repository's judging guidance, and tells the agent to open each image and judge it against its expectation only. The agent returns `{"screenshots":[{"file","pass","reason"}]}`.
- An answer that does not judge every listed image exactly once is rerun once with the validation error; a second bad answer fails the step. An expired budget fails the step.
- Records one scenario per image (`live`, `pass` or `fail`) and each image as an artifact labelled with its expectation, so the PR's Testing section shows them and evidence publication carries them.

**Approval:** each failing image is one `error` finding with action `auto-fix`, the image as its file, and its expectation plus the agent's reason as its description; the step parks for the coding agent.

## Document

Updates matching documentation for code changes and reports only unresolved gaps. It is the one step whose agent may edit the run worktree, and what it may change is checked mechanically.

**Behavior:**

- Diffs the base commit against head and skips the step if there are no non-ignored changed files to document
- Asks the agent to find what the change made stale, fix each stale fact in its one authoritative location, verify its edits, and report only what it could not resolve
- The placement policy gives each fact one authoritative owner, prefers removing stale duplicates or replacing them with pointers, avoids new documentation surfaces for perceived gaps, and keeps durable incident lessons near their owner instead of in `AGENTS.md`
- `document.instructions` can add trusted default-branch ownership rules for the repository
- Includes user intent and the [finding decision history](#finding-decision-history) when available
- Records settled decisions: when the run's [decisions list](/no-mistakes/reference/cli/#decisions) has a decision (the `--decisions` record and what the [Intent step](#intent) added from the conversation), the agent writes each one about what the change does into the one document that owns that fact when that document omits or contradicts it, in plain words and once. A superseded decision does not stand and is not recorded. It does not copy the decisions wholesale, record anything ambiguous or deferred as done, or create a new document for them; a decision already stated needs no edit. `AGENTS.md` and `CLAUDE.md` stay human-owned: a missing or contradicted decision there is reported as a note, never edited. Recording a decision never parks the step. A run without a decision gets the prompt unchanged
- Bounds the documentation agent with [`agent_timeout`](/no-mistakes/reference/global-config/#agent_timeout): an expired budget cancels the agent and fails the step with a timeout diagnostic rather than leaving the run active indefinitely
- Fails the step when the agent returns no structured findings or findings that do not validate, rather than creating a gate an unattended driver could accept
- Never parks on its own findings and never sends the run back to an earlier step: every finding it returns is recorded with severity `info` and action `no-op`, as a note on what it could not resolve

**What the agent may change.** After the agent finishes, the step takes the agent's own edits - what changed in the worktree during its turn, so files an earlier command left behind are neither checked as its edits nor committed - and checks them before anything is committed. The agent may not commit; a moved HEAD fails the step. An edit passes only when it is one of:

- a documentation file (`.md`, `.mdx`, `.markdown`, `.rst`, `.adoc`), which may be added, edited, moved, or deleted
- an ordinary comment in a Go, JavaScript, or TypeScript file: the file's token stream without comments is unchanged. Directive comments (`//go:build` and other `//go:` lines, `//line`, `//export`, `//nolint`, every comment in a cgo file; `@ts-` comments, `eslint` and `prettier-ignore` comments, `#__PURE__`, `/// <reference>`, and similar tool directives) count as code, and so does a line break that changes JavaScript's automatic semicolon insertion
- a function rename: the only token changes are identifiers renamed consistently in every edited file, each one a function declared in an edited file before the edit
- a test-file rename: a pure move of a Go, JavaScript, or TypeScript test file (`_test.go`, `.test.` or `.spec.` in the name, or under `__tests__/`) to another test-file name in the same language, whose content passes the same comment-and-rename check

Any other staged edit is refused, including any other code token, a string literal, adding or deleting a code file, moving a non-test file, and any file type with no comment-aware check (YAML and workflow files among them). A refusal fails the step with `docs edits may not change code: <path>: <reason>` for every refused path, and nothing is committed.

**Commit and checks.**

- Commits the checked edits with [`commit.fix_message`](/no-mistakes/reference/global-config/#commitfix_message). A dirty path matching [`protected_paths`](/no-mistakes/reference/repo-config/#protected_paths) refuses staging before the check, preserves the index and worktree, and parks with a `protected-path-refusal` finding; after the operator resolves the edit, `retry` re-runs the step, including its check and commit
- After a function rename, re-runs the repository's own checks inside this step: the whole-program [`commands.lint_program`](/no-mistakes/reference/repo-config/#commandslint_program), the per-file [`commands.lint`](/no-mistakes/reference/repo-config/#commandslint) on the edited code files (`{files}` expands to those files), and [`commands.test_related`](/no-mistakes/reference/repo-config/#commandstest_related) (or `commands.test` when that is empty). Each runs only when configured. Comment-only edits run no checks. A failing check fails the step, so the edits are never published and no earlier step re-runs

## Lint

Runs the repository's configured lint commands and nothing else. No agent lints, formats, or fixes anything in this step. It has two prongs, run in this order.

**Behavior:**

- If none of [`commands.lint_program`](/no-mistakes/reference/repo-config/#commandslint_program), [`commands.lint`](/no-mistakes/reference/repo-config/#commandslint), and [`commands.format`](/no-mistakes/reference/repo-config/#commandsformat) is set, the step is skipped with the reason `no lint command configured (commands.lint_program, commands.lint, commands.format); lint runs configured commands only`
- Otherwise ensures [`commands.prepare`](/no-mistakes/reference/repo-config/#commandsprepare) has succeeded once for the isolated worktree, then runs each configured command via the platform shell (`sh -c` on POSIX, `cmd.exe /c` on Windows)
- **Whole-program prong first:** `commands.lint_program` runs on all code. A non-zero exit fails the run and the per-file prong does not run, because the coding agent's fix may touch files that prong would then have to check again
- **Per-file prong second:** `commands.lint` runs as written, except that a literal `{files}` in it is replaced with the branch's changed files that still exist (measured against the freshly fetched base, renames counted at their new path), each quoted as one shell word for the platform shell. When `{files}` is present and no such file exists, the prong is skipped. With `{files}` the command runs once per batch of [`commands.batch_size`](/no-mistakes/reference/repo-config/#commandsbatch_size) files, and each batch's result is written to the run's results ledger as it finishes; a failing batch fails its own files and the other batches still run
- A non-zero exit from the per-file prong parks with one `warning` finding naming the failed files (with `{files}`) or the exit code, with the failing output as the summary; the coding agent fixes the reported issues, commits, and re-attaches
- **The formatter is a check:** [`commands.format`](/no-mistakes/reference/repo-config/#commandsformat) runs after the per-file prong. Every file it changed, created, or deleted is restored (a path already dirty before it ran gets its earlier bytes back), so its output never reaches a later step or a commit. A changed file parks with one `warning` finding naming the files; a non-zero exit parks naming the exit code and output. The coding agent formats, commits, and re-attaches
- A [`command_timeout`](/no-mistakes/reference/global-config/#command_timeout) is incomplete, never a pass or a fail. In a batched prong it stops at the timed-out batch: every finished batch keeps its result, and `retry` re-runs the whole-program prong (it has no partial result) and then only the files with no result. The same files timing out again fail the run as an infrastructure problem
- Zero exits from every configured prong complete the step

## Push

Pushes the validated branch to the configured push target.

**Behavior:**

- Publishes the validated head and commits nothing: the formatter is a [Lint](#lint) check, the Document step commits its own edits, and anything a configured command left in the worktree is not part of the change and is not pushed
- For a branch other than the PR base branch, fetches `origin/<PR base branch>` again and dry-merges the head with it in memory, because the base may have moved while the run validated. A failed fetch or a conflict fails the run before anything is published; a conflict names the files and tells the coding agent to merge the base into its branch itself. A clean moved base is not merged in: the head published is the one the run validated
- Without fork routing, successful run-start validation selects the upstream URL from the working clone; when it matches the gate worktree's `origin`, the worktree URL is used so embedded credentials retained outside the database can authenticate. If validation fails, the run continues with its prior routing.
- With GitHub fork routing, the push target is `repos.fork_url`
- Immediately before remote mutation, reloads the durable review-approved commit and refuses to push when that binding is missing, malformed, or unreachable
- Requires the commit proposed for push to equal or descend from the review-approved commit, allowing commits made by later pipeline steps without authorizing unrelated history
- Re-reads the push target via `git ls-remote` before pushing
- Before pushing a non-base branch, refreshes an existing PR attestation using the [pre-push attestation protocol](#pipeline-step-attestation), which owns provider coverage, snapshot selection, and failure behavior.
- For existing branches, refuses to force-push when the live remote carries commits the pipeline has not incorporated by patch-id
- Fails closed when the remote safety check cannot verify whether the push would discard existing remote work
- Uses `--force-with-lease=<ref>:<sha>` with an explicit SHA anchor for allowed existing-branch rewrites
- Pushes the exact verified commit SHA instead of mutable worktree `HEAD`
- Treats the branch as already pushed when the remote already points at that verified commit
- Uses regular push for new branches, and for an append-only update to an existing branch - one whose remote head is already an ancestor of the head being pushed, so nothing can be discarded and the remote itself, rather than a lease anchor, enforces the no-rewrite property an open PR's head depends on
- When the local gate mirror exists, applies the [private mirror reconciliation contract](/no-mistakes/concepts/gate-model/#private-mirror-reconciliation), including Decision 41-A for the run's exact submitted or last pushed head, while preserving newer descendants through shared worktree refs; skips a missing mirror
- Only after the remote and gate mirror settle, atomically records the exact delivered commit as both the run head and successful-push binding; until that database write succeeds, the durable database head and binding remain unchanged, so a partial failure records nothing and is safe to re-enter

A remote branch can move without being rejected when all remote commits are already represented in the validated head, or when a run is intentionally rewriting history it already knew about.
Any other out-of-band commit stops the push instead of being overwritten.
Pre-skipping or later skipping Review leaves no approval binding, so Push fails closed unless Push is also skipped.

Apart from a protected-path refusal, this step never requires approval - it runs automatically once every earlier step passes.

## PR

Creates or updates a pull request.

**Skipped when:**
- The branch is the [PR base branch](/no-mistakes/reference/repo-config/#prbase_branch) (the repository's forge default branch, or the trusted `pr.base_branch` when configured)
- The upstream host is not GitHub, GitLab, Forgejo, Bitbucket Cloud (`bitbucket.org`), Azure DevOps (`dev.azure.com` / `*.visualstudio.com`), or Gitea
- The provider CLI (`gh`, `glab`, `forgejo-axi`, or `tea`) is not installed for GitHub, GitLab, Forgejo, or Gitea (GitHub also skips when `gh` is missing from `PATH`)
- The provider CLI is not authenticated for GitHub, GitLab, Forgejo, or Gitea (GitHub reports a timed-out or interrupted `gh auth status` separately from auth failure; either still skips)
- Bitbucket Cloud credentials are missing (`NO_MISTAKES_BITBUCKET_EMAIL` or `NO_MISTAKES_BITBUCKET_API_TOKEN`)
- The `az` CLI with the `azure-devops` extension is not installed or not authenticated for Azure DevOps
- A legacy or manually edited non-GitHub repo record has `fork_url` set, because fork MR/PR routing is currently GitHub-only

**Behavior:**
- Checks for an existing PR on the branch, matching by branch alone rather than filtering by base, so a still-open PR against a since-changed [`pr.base_branch`](/no-mistakes/reference/repo-config/#prbase_branch) is found and updated instead of orphaned behind a duplicate
- If one exists, updates it. If not, creates a new one against the configured base branch, or the per-run `--base-branch` override when set.
- A per-run `--base-branch` that disagrees with an existing PR's live forge base retargets that PR (GitHub `gh pr edit --base`, GitLab `glab mr update --target-branch`, Gitea `tea api` PATCH) before updating title and body, but only the run's persisted PR URL or number after `GetPRState` proves it is still open. A sibling first-list-hit is ignored in favor of that identity; a closed or merged persisted identity, a run with no persisted identity, or a provider that cannot retarget, fails closed instead of moving another review object. A rerun inherits the selected run's PR URL only when that PR is not already merged or closed. A repo-config `pr.base_branch` change still does not retarget.
- If existing-PR discovery fails or its provider response cannot be decoded and validated as a PR listing for the configured repository, stops instead of treating the result as no PR and creating a duplicate.
- Uses `gh` for GitHub, `glab` for GitLab, `forgejo-axi` for Forgejo, `tea` for Gitea, the Bitbucket API for Bitbucket Cloud, and `az` for Azure DevOps
- For GitHub fork routing, keeps `gh --repo` pointed at the parent repository from `origin`, checks existing PRs with the bare branch name, filters matching PRs by head owner, and creates PRs with `--head <fork-owner>:<branch>`
- Honors the configured draft setting. The [global](/no-mistakes/reference/global-config/#providersgithubdraft_pull_requests) and [per-repo](/no-mistakes/reference/repo-config/#providersgithubdraft_pull_requests) config references own provider support and create-versus-update behavior.
- PR title: agent-generated from the final branch delta with user intent when available. With no `pr.title_format`, it uses conventional commit format (`type(scope): description` or `type: description`); user-facing product impact should use `feat` or `fix` so release automation can pick it up; when a scope is used, it should be the primary affected real module/package from the changed paths and kept broad rather than file-level. A configured `pr.title_format` replaces that default and can use `{{.Branch}}` and `{{.Title}}` to apply repository-specific conventions after the agent returns only the bare title text. If drafting fails, the ordinary fallback is `chore: update pull request`; with a configured format, the formatter receives `update pull request` as its `{{.Title}}` value.
- Bounds the PR-drafting agent with [`agent_timeout`](/no-mistakes/reference/global-config/#agent_timeout): an expired budget cancels the agent; ordinary drafting uses that same fallback, while template drafting fails as described below. A late successful title after the deadline is not used
- For repository-owned headings and author-preserving regeneration, see [`pr.template`](/no-mistakes/reference/repo-config/#prtemplate). That mode replaces the default narrative and fails on drafting or body-budget errors rather than applying the ordinary fallback/truncation below.
- The PR stage exclusively owns the complete branch-scope description. It drafts `## What Changed` from the actual final diff after local mutating stages finish, and its fallback lists the final changed paths and statuses.
- By default, the PR body includes a `## Intent` section when user intent is available and [`pr.publish_intent`](/no-mistakes/reference/repo-config/#prpublish_intent) permits it and the run recorded no caller-side omission (`axi run --no-publish-intent` or the global [`intent.publish_intent`](/no-mistakes/reference/global-config/#intent) default), the final-diff `## What Changed`, and regenerated `## Risk Assessment`, `## Testing`, and `## Pipeline` sections from recorded step results and rounds. [`pr.appendix`](/no-mistakes/reference/repo-config/#prappendix) controls the presentation of that recorded tail. Only `## What Changed` describes the complete final branch scope; when published, the deterministic sections remain evidence for the commit each step inspected. In the full appendix, fix rounds an older daemon recorded still render in `## Pipeline` as an issue -> fix -> verification narrative using recorded outcomes: applied changes, a confirmed no-change attempt, or an attempt whose result was not recorded. Test and Screenshots details show the verdict, scenario table, and recorded commands in both `## Testing` and the relevant Pipeline rounds; `## Testing` also shows each judged screenshot labelled with its expectation.
- In `full` and `collapsed` modes, `## Pipeline` keeps the existing human-readable signature and includes the stable structured step attestation documented below. In `minimal` mode, only the attestation is retained. Ordinary Bitbucket Cloud PR descriptions omit HTML-only features (`<details>`, `<code>`, `<video>`, and the attestation comment) because Cloud renders Python-Markdown and escapes raw HTML. Owned templates retain the Markdown evidence skin and add the exact attestation as visible text; [`pr.template`](/no-mistakes/reference/repo-config/#prtemplate) owns the provider caveats.
- Generated PR bodies are capped at 63,488 bytes, leaving a 2 KB safety buffer below GitHub's 65,536-character body limit.
- In the default `full` mode, when an ordinary, non-template body would exceed that cap, the PR step first omits older `## Pipeline` update rounds at clean update boundaries, keeps the newest rounds when possible, and points reviewers to the run log for the full pipeline history. See [`pr.appendix`](/no-mistakes/reference/repo-config/#prappendix) for the other modes.
- In `full` mode, ordinary, unowned bodies keep Intent, `## What Changed`, risk, and testing sections ahead of pipeline history; if those sections or the newest pipeline update are still too large, the PR step truncates at line or section boundaries and adds an explicit marker.
- The regenerated `## Testing` section prefers the recorded `testing_summary` as prose, uses a compact recorded-check count when no summary is available, includes produced evidence artifacts from `path`, `url`, or `content` fields when available, and only adds an outcome with run count and total duration when it is failed or needed as a fallback
- Evidence artifacts render compactly in PR bodies: repository-relative `path` artifacts and `url` artifacts become `Evidence` links, `content` artifacts appear in collapsible details blocks, GitHub PRs convert repository-relative paths to blob URLs and published evidence to commit-pinned blob or raw URLs, readable UTF-8 text files from the run's evidence directory are embedded inline with truncation for large files, and binary, visual, or over-budget local artifacts render as non-link local file references
- Before the PR is created or updated, the assembled title and body pass through a final home-directory redaction. The home-directory portion of any absolute path - the operator's own home, and `/home/<user>`, `/Users/<user>`, or `C:\Users\<user>` generally - is rewritten to `~` while the rest of the path survives, so the run's evidence and worktree locations, captured command output, artifact paths, and agent prose cannot publish the operator's account name. Redaction is unconditional. Ordinary bodies apply it after length caps; author-preserving template composition applies it before stamping its integrity guard and enforcing its non-truncating budget.
- For ordinary, unowned Azure DevOps PRs, the description is capped at 4000 characters (UTF-16 code units, matching .NET's measurement): the agent is told about the cap and asked to keep the `## What Changed` section compact. In `full` mode, if the assembled body still overruns, `## Testing` is dropped first because it can embed artifact and log content, preferentially preserving Intent, What Changed, Risk Assessment, and Pipeline; a final connector-level clamp truncates with a visible marker as a last-resort backstop. Other modes follow [`pr.appendix`](/no-mistakes/reference/repo-config/#prappendix).

Stores the PR URL in the database and streams it to the TUI.

### Pipeline step attestation

Immediately after the existing `Updates from [git push no-mistakes](https://github.com/kunchenguid/no-mistakes)` signature, no-mistakes writes one stable HTML comment:

```html
<!-- no-mistakes-pipeline-attestation:v1 {"head_sha":"0123456789abcdef0123456789abcdef01234567","steps":[{"step":"review","status":"completed"}]} -->
```

The `v1` payload is compact JSON with these required fields:

- `head_sha`: the exact git commit SHA recorded for the run when no-mistakes writes the PR body
- `steps`: the ordered pipeline step snapshot; every item has the required fields below and may carry the optional Test override field described afterward

- `step`: the raw pipeline step name, such as `intent`, `rebase`, `lint`, `test`, `review`, `document`, `push`, `pr`, or `ci`; a repository-declared [gate](/no-mistakes/reference/repo-config/#gates) appears as `gate.<anchor>.<name>`
- `status`: the raw [step status](#step-statuses) recorded for that step, such as `completed`, `skipped`, or `failed`

When the Test step validated the same `head_sha`, the payload also includes `live_validation` with `verdict`, `live` (the number of scenarios that drove the real product), and `total`. A Screenshots step that judged images for the same head adds its scenarios to both counts, and a `no-go` from it makes the verdict `no-go`; a Screenshots verdict for another head omits the field. The field is omitted for pre-contract findings and whenever a later Document or Push commit changes the head without validating that new commit. Consumers therefore never receive a previous head's live-validation verdict as a claim about the current head.

Two additional fields are additive and omitted when empty, so older attestations remain valid:

- `steps[].override_reason`: present on a Test step that was approved over a failing configured test command. Absent on an ordinary green completion and on pre-field attestations, which must be read as not approved over failure.
- `allow_test_command_override`: the trusted [`test.allow_approve_over_failure`](/no-mistakes/reference/repo-config/#testallow_approve_over_failure) reason copied at PR-write time from the current trusted config rather than a previous attestation, and only when the Test step carries `override_reason`. The required check refuses a Test `override_reason` unless this field is a non-empty recorded reason.

A CI step approved over still-failing checks also stores `override_reason` on the step result (and surfaces as `passed-with-override` in AXI), but that CI mark is not copied onto the attestation.

Items follow pipeline order, with each repository gate immediately after its anchor. They represent the exact database snapshot when no-mistakes creates or updates the PR body. The attestation includes `pr` and `ci` records even though their human-readable details are not shown in `## Pipeline`; at the normal PR write point those records are commonly `running` and `pending`. The `head_sha` binds that snapshot to the commit it describes, so consumers can reject a stale comment after the PR head changes.

For an existing PR on a non-base branch on any supported provider, every later no-mistakes publication rewrites an existing attestation for the proposed head **before** pushing the branch. This ordering ensures a `synchronize` check cannot observe a newly pushed legitimate head with the old binding. The Push step replaces the step list with its own current snapshot. A PR that never carried an attestation remains unchanged. A rewrite error aborts before branch mutation, while an unavailable SCM host skips the rewrite and leaves strict head equality to reject any stale binding. If the attestation write succeeds but the subsequent git push fails, the body can temporarily point ahead of the PR head, and the Push step reports the failure.

The comment is intentionally data only. It does not declare any step required, passed for a policy, compliant, or mergeable. Consumers can parse the versioned JSON without scraping prose and apply their own policy. In `full` and `collapsed` modes, the comment stays with the Pipeline header when no-mistakes truncates older human-readable update details to fit a PR-body limit; `minimal` retains the marker without the header. It is omitted on ordinary, unowned Bitbucket Cloud descriptions. For owned template bodies, see the [provider caveats](/no-mistakes/reference/repo-config/#prtemplate).

## CI

Monitors PR health after creation and parks when a settled observation finds an issue. It repairs nothing and never rebases: the coding agent fixes each reported issue, commits, and re-attaches, which starts a new run. Mergeability polling and merge-conflict reporting apply to GitHub, GitLab, Forgejo, and Azure DevOps.

**Active for GitHub, GitLab, Forgejo, Bitbucket Cloud (`bitbucket.org`), Azure DevOps (`dev.azure.com` / `*.visualstudio.com`), and Gitea**.

- GitHub requires `gh` CLI, installed and authenticated, version >= 2.50 (older versions reject the `gh pr checks --json` call the monitor reads checks with).
- GitLab requires `glab` CLI, installed and authenticated.
- Forgejo requires `forgejo-axi`, installed and authenticated.
- Bitbucket Cloud requires `NO_MISTAKES_BITBUCKET_EMAIL` and `NO_MISTAKES_BITBUCKET_API_TOKEN`.
- Azure DevOps requires the `az` CLI with the `azure-devops` extension, authenticated with a PAT.
- Gitea requires `tea` CLI, installed with a login configured for the instance.

**Behavior:**

- Polls provider CI status at increasing intervals: every 30s for the first 5 minutes, every 60s for 5-15 minutes, every 120s after that
- Continues its normal monitoring loop until the PR is merged, closed, declined, or the configured `ci_timeout` idle window elapses, then parks at an approval gate instead of ending the run
- If the provider check read keeps failing (6 consecutive polls while the PR is still open), parks at an ask-user approval gate instead of spinning invisibly to `ci_timeout`; the provider-neutral finding names the provider CLI or credentials and includes the underlying error (for GitHub, `gh` < 2.50 rejecting `gh pr checks --json`), and the streak resets as soon as one read succeeds
- The [`ci_timeout` reference](/no-mistakes/reference/global-config/#ci_timeout) owns idle re-arming, unlimited monitoring, and fail-closed reconciliation while that gate is parked
- On GitHub, GitLab, Forgejo, and Azure DevOps, polls provider mergeability alongside CI checks while the PR remains open
- On GitHub, combines the exact current PR head commit's check rollup with Actions workflow runs for that same commit, so a workflow rejected during validation before it creates a job or check-run still blocks readiness
- On GitHub, collapses repeated same-name runs of one workflow to the newest run that provider timestamps or Actions run identity can order. Independent workflows and same-named commit status contexts remain separate requirements, and check runs whose order cannot be established remain visible so readiness fails closed
- While the PR stays open, the TUI and terminal title show `Checks passed` once CI readiness is established and known mergeability is clear, and `no-mistakes axi` returns `outcome: checks-passed` with successful-output reporting instructions so agents can summarize the run, ask the user to review and merge, and list any pipeline commits instead of waiting
- An empty forge check list is never treated as green unless the trusted default-branch config declares [`no_ci: true`](/no-mistakes/reference/repo-config/#no_ci). That declaration is positive durable evidence the repository intentionally has no CI; absence means CI is expected and delayed registration stays not-ready. If checks still appear on a declared no-CI repo, their actual states are honored
- If the [PR base branch](/no-mistakes/reference/repo-config/#prbase_branch) moves after `checks-passed`, keeps watching the same PR; a clean behind PR needs no action, while an actual GitHub, GitLab, Forgejo, or Azure DevOps merge conflict parks with a merge-conflict finding for the coding agent, which merges the base branch into its branch, resolves the conflict, commits, and re-attaches
- Once the PR exists, its actual forge base branch (read live from the provider) takes precedence over the configured `pr.base_branch` for base-branch tip monitoring, so a resumed run is not misled by a base-branch config change made after the PR was created
- The ready signal clears if checks start running again, new failures appear, workflow-run discovery fails or reports an unknown state, provider state otherwise becomes uncertain, or the PR is merged, closed, or declined
- If CI failures or, on GitHub, GitLab, Forgejo, or Azure DevOps, a merge conflict are already known while other checks are still pending: waits for all checks to finish before parking. On GitHub, a workflow run held for maintainer approval is not waited on here; [`ci.rerun_transient`](/no-mistakes/reference/repo-config/#cirerun_transient) owns how that hold is handled
- Once every check has finished, classifies each terminally failed check by the provider's own reported outcome before anything escalates; [`ci.rerun_transient`](/no-mistakes/reference/repo-config/#cirerun_transient) owns which outcomes count as the provider reporting itself
- On GitHub, a positive transient rerun budget also enables structural detection of jobs that failed before any repository step ran because their setup/action-resolution phase failed, such as during a "Failed to resolve action download info" / HTTP 503 action-download outage. Detection reads the job's own setup-step conclusion (never log text) and fails closed, so an unreadable job or a real test or lint failure remains a genuine failure
- On GitHub, when the configured budget authorizes a rerun, re-runs such a check for the same commit instead of escalating it, targeting the job identified by a job link or the whole workflow identified by a cancelled run link, and naming each rerun in the step log so a run waiting on one is visible in the TUI and `axi`
- Escalates every other failure, and any merge conflict, on its first observation with no added latency, and waits out the poll or two a provider can take to publish an accepted rerun rather than escalating the outcome that rerun was meant to replace
- When a provider-attributed failure is the only remaining issue and no rerun is going to replace it, parks with an `ask-user` warning. This includes a check cancelled again after its rerun and a detected GitHub setup failure that persists after its budget. On the default budget of `0`, once the budget is spent, or on a provider with no rerun API, a cancelled or stopped check itself reaches that gate. These outcomes are terminal and will not resolve on their own, there is nothing in the code to repair, and the PR must not look green either
- Keeps waiting, rather than pausing, while any check can still finish on its own, so a cancellation observed alongside a running check is decided only once the rollup has stopped moving
- Never re-runs checks across a head change: if the published branch head no longer equals the commit the run delivered, the step clears any ready-to-merge signal and pauses for user approval with the expected and observed commits, because re-running checks would certify a revision this run never produced
- Once every check has settled and every authorized rerun is spent, reports each remaining issue as one finding carrying an `action` and parks. A failing check the provider attributes to the job itself, and a merge conflict, are `auto-fix` errors for the coding agent; a provider-attributed outcome no rerun will replace is an `ask-user` warning; a red check published by a supported review bot (currently Greptile, identified on GitHub by the check suite's app, never by the check's name) becomes one `ask-user` warning per unresolved review comment, anchored to the comment's file and line. Each check finding names its check and carries the provider's reported state and details link
- On GitHub, the review-bot findings carry the bot's unresolved review-thread comments (at most 50 per gate, each bounded, with a count of any omitted)
- Approving a parked CI gate over a still-failing condition records an override on the step and surfaces as `passed-with-override`; a new run started by the coding agent's re-attach supersedes the parked one
- Exits cleanly when the PR is merged, closed, or declined
- If the idle timeout is reached while the PR is still open: pauses for user approval, even when CI checks are currently healthy
- If the idle timeout is reached while CI failures or, on GitHub, GitLab, Forgejo, or Azure DevOps, a merge conflict are still known: pauses for user approval with findings for the remaining issues
- If the idle timeout is reached while GitHub, GitLab, Forgejo, or Azure DevOps PR mergeability is still unresolved: pauses for user approval with a finding describing the unresolved mergeability state

**Default transient rerun budget:** `0` reruns per provider-attributed check per run. GitHub pre-run failure detection is disabled at this value.

## Step statuses

Each step progresses through these statuses:

| Status | Meaning |
| --- | --- |
| `pending` | Not yet started |
| `running` | Currently executing |
| `awaiting_approval` | Paused, waiting for user action. Every gate parks with this status |
| `completed` | Finished successfully |
| `skipped` | Pre-skipped for the run, skipped by the user, or skipped automatically by the pipeline |
| `failed` | Step failed; the step log includes the returned error message so command stderr and provider errors are visible in the per-step log, not only in the daemon log |

`fixing` and `fix_review` are legacy statuses. Nothing writes them any more, but rows an older daemon wrote still carry them and readers still recognize them.

When a non-terminal run has a step in `awaiting_approval`, AXI run objects also expose `awaiting_agent: parked <duration>` as a run-level observability signal.
The signal clears as soon as the approval wait ends, including `axi respond` and cancellation, and does not change how gates resolve.
For the `active_steps` status fields, including active-round timing and compatibility with older runs, see [`axi status`](/no-mistakes/reference/cli/#no-mistakes-axi-status).
If the latest activity is older than `step_quiet_warning`, AXI prefixes it with `quiet` to make possible wedges visible without changing the run state.
Step logs also record native subprocess start, exit, and retry lifecycle lines, plus a marker when a step re-runs after a `retry` response or resumes after its review questions are answered.

Each execution of a step is recorded as a round. A round's trigger is `initial` for the first execution, `answer` for a review finalize turn after every open question was answered, and `retry` for a re-run requested at a retry gate. Rounds an older daemon recorded may carry `auto_fix` or `user_fix`.
