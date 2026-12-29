---
title: Pipeline
description: The ten steps that run on every gated push.
---

The pipeline has a fixed, opinionated sequence of ten core steps. Their order is not configurable. What each core step runs is.

```
intent → rebase → lint → test → review → screenshots → document → push → pr → ci
```

```mermaid
flowchart LR
  intent["Intent"] --> rebase["Merge"] --> lint["Lint"] --> test["Test"] --> review["Review"] --> screenshots["Screenshots"] --> document["Document"] --> push["Push"] --> pr["PR"] --> ci["CI"]
  lint -. findings .-> action["Coding agent fixes, commits, re-attaches / approve / skip / abort"]
  test -. findings .-> action
  review -. findings .-> action
  screenshots -. findings .-> action
  ci -. failures .-> action
```

This page is the overview. For each step's exact behavior, defaults, and skip rules, see [Pipeline Steps](/no-mistakes/reference/pipeline-steps/).

A repository can add to this sequence but never subtract from it: [`gates`](/no-mistakes/reference/repo-config/#gates) declares extra checks that run immediately after a core step, and nothing there can skip, reorder, or replace one.

## What a passed gate means

The pipeline is opinionated so that "passed the gate" has a stable meaning:

- the branch was merged first: it contains the pushed branch's remote tip and the freshly fetched base, merged in by code when the merge was clean and by the coding agent when it conflicted
- any configured lint and test commands, review, the screenshot check when browser tests saved screenshots, and docs ran before any branch push to the configured target, and the branch still merged cleanly with a freshly fetched base immediately before that push
- every repository-declared gate ran at its configured point before Push, unless the operator explicitly skipped it after a failure
- the human stayed in control when a step needed judgment
- the final branch update was guarded against discarding unincorporated commits already on the push target
- push, PR creation, and CI monitoring only happened after the local gate was satisfied

## The ten steps

| # | Step | What it does |
|---|---|---|
| 1 | **Intent** | Use supplied intent or infer it from recent local agent transcripts |
| 2 | **Merge** (stored as `rebase`) | Check that the branch contains the pushed branch's remote tip, then merge the fresh base into it with an ordinary merge commit; a conflict stops the run for the coding agent |
| 3 | **Lint** | Run the configured `commands.lint_program` (whole-program), then `commands.lint` (per-file); skipped when neither is configured |
| 4 | **Test** | Run the configured `commands.test` (`commands.test_related` under `test.mode: weak`), then `commands.test_browser`; no agent; skipped when none is configured |
| 5 | **Review** | AI code review of your diff |
| 6 | **Screenshots** | One agent turn judges each screenshot the browser tests saved against its one-line expectation; skipped when there are none |
| 7 | **Document** | Update docs and comments within mechanically checked limits; the only step whose agent may edit, and it never parks on its own findings |
| 8 | **Push** | Re-check the merge with a freshly fetched base, then safely push the validated branch to the configured target |
| 9 | **PR** | Create or update the pull request |
| 10 | **CI** | Watch CI and mergeability; park on a failing check or merge conflict |

## Why these steps, in this order

- **Intent first** so downstream agent prompts and generated PR descriptions can include author intent supplied by the agent or inferred from transcripts.
  Intent runs on its own agent and must not be handed to the coding agent.
  The coding agent already records decisions as they are made, so Intent exists to catch the ones it forgot, and the same agent would likely miss them again.
  A long conversation gets compressed, so the coding agent can lose a small ruling, while a separate agent rereads the original conversation.
  Review judges the code against that list, so the coding agent would be marking its own work.
  It is cheap: about 1.6 minutes a run on average over 63 runs (this machine, 26 to 29 December 2026).
  Building, and resolving a merge conflict, belong to the coding agent because they need someone who knows the code.
- **Merge next** so every later step tests and reviews the branch merged with the latest base, and nothing runs on a branch that lacks commits already on its pushed branch.
  A clean merge is made by code; nothing is ever rebased, and a conflict is resolved by the coding agent, never by an agent inside No Mistakes.
  The check also stops when the branch would silently bundle commits from a local default branch that were never pushed to `origin/<default_branch>`, and the pipeline skips the rest when the branch has no diff against the base.
- **Lint and Test before Review** so the reviewer reads a change that already passes the deterministic checks.
- **Review before Document** so it reads the change as submitted, before the Document step edits anything.
- **Screenshots after Review** so the one agent turn about tests judges only what the images show; Review owns the code and whether the tests cover it.
- **Document last among local steps**, because nothing can send a run back to an earlier step: its edits are limited to documentation, comments, and names, and a check that fails on them fails the run rather than re-opening an earlier step. [The pipeline executor](/no-mistakes/concepts/gate-model/#pipeline-executor) owns that rule.
- **Push → PR → CI** happens after all local checks pass.
  CI owns remote validation after publication. It reports what it finds and repairs nothing. A repository gate command still runs before Push, although the command itself may contact an external service.

## What core steps can do

Core steps use these outcomes as applicable:

- **Complete** cleanly and advance the pipeline.
- **Return findings** with severity (`error`, `warning`, `info`) and an action (`auto-fix`, `ask-user`, `no-op`).
- **Pause for approval** if any finding is `error` or `warning`, any finding is `ask-user`, or the step itself asks for a decision. The [Review step reference](/no-mistakes/reference/pipeline-steps/#review) owns Review's additional coverage and carry-forward conditions. The Document step never pauses on its own findings, which it records as informational notes.
- **Skip** when there's nothing to do (e.g., no diff, unsupported host, no lint command).
- **Fail** on fatal errors and stop the pipeline. An agent turn outside the Document step that changes the run worktree is one such error, as [Read-only agent turns](/no-mistakes/reference/pipeline-steps/#read-only-agent-turns) describes.

No step fixes a finding. The coding agent that wrote the change fixes it, commits, and re-attaches, which starts a new run on the new head; [Who fixes findings](/no-mistakes/concepts/gate-model/#who-fixes-findings) owns that model and the gate actions. See [Using the TUI](/no-mistakes/guides/tui/) for what the approval UI looks like.

## What you can configure

You can't reorder steps. You *can*:

- Swap the agent, or configure an ordered fallback list, globally or per-repo.
- Set explicit `commands.lint_program`, `commands.lint`, `commands.format`, `commands.test`, and `commands.test_browser`, with the [repository preparation settings](/no-mistakes/reference/repo-config/#commandsprepare) when the isolated worktree needs dependencies for configured commands.
- Store test evidence locally, upload GitHub.com/GHEC image/video attachments at PR time, and optionally publish an orphan evidence branch with `test.evidence`.
- Ignore paths during review and documentation checks.
- Disable or tune transcript-based intent extraction when intent is not supplied directly.
- Add repository gates after selected core steps.
- Skip steps for one run with `no-mistakes --skip <steps>`, `git push -o no-mistakes.skip=<steps>`, `no-mistakes axi run --skip <steps>`, or from the TUI.

See [Configuration](/no-mistakes/guides/configuration/).

## What you can't configure

- The step order.
- Skipping specific steps permanently - per-run skips are allowed, but the pipeline itself always has all ten.
- Removing or replacing a core step. A repository can add extra [`gates`](/no-mistakes/reference/repo-config/#gates) after one, which only ever adds to what a pass means.

This is intentional. A pass has the same core guarantees across repositories, and repository gates can add guarantees without removing any of them.
