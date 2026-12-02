---
title: Pipeline
description: The nine steps that run on every gated push.
---

The pipeline has a fixed, opinionated sequence of nine core steps. Their order is not configurable. What each core step runs is.

```
intent → rebase → review → test → document → lint → push → pr → ci
```

```mermaid
flowchart LR
  intent["Intent"] --> rebase["Rebase"] --> review["Review"] --> test["Test"] --> document["Document"] --> lint["Lint"] --> push["Push"] --> pr["PR"] --> ci["CI"]
  review -. findings .-> action["Coding agent fixes, commits, re-attaches / approve / skip / abort"]
  test -. findings .-> action
  document -. findings .-> action
  lint -. findings .-> action
  ci -. failures .-> action
```

This page is the overview. For each step's exact behavior, defaults, and skip rules, see [Pipeline Steps](/no-mistakes/reference/pipeline-steps/).

A repository can add to this sequence but never subtract from it: [`gates`](/no-mistakes/reference/repo-config/#gates) declares extra checks that run immediately after a core step, and nothing there can skip, reorder, or replace one.

## What a passed gate means

The pipeline is opinionated so that "passed the gate" has a stable meaning:

- the branch was checked against fresh remote upstream and the pushed-branch target first
- review, tests, user-facing test evidence when available, docs, and any configured lint command ran before any branch push to the configured target
- every repository-declared gate ran at its configured point before Push, unless the operator explicitly skipped it after a failure
- the human stayed in control when a step needed judgment
- the final branch update was guarded against discarding unincorporated commits already on the push target
- push, PR creation, and CI monitoring only happened after the local gate was satisfied

## The nine steps

| # | Step | What it does |
|---|---|---|
| 1 | **Intent** | Use supplied intent or infer it from recent local agent transcripts |
| 2 | **Rebase** | Fetch fresh remote upstream and the configured branch target, then rebase your branch onto them; a conflict parks for the coding agent |
| 3 | **Review** | AI code review of your diff |
| 4 | **Test** | Targeted local validation of the change and intent (not a full CI suite), plus evidence when intent is available |
| 5 | **Document** | Update docs when needed and report unresolved gaps; the only step whose agent may edit |
| 6 | **Lint** | Run the configured `commands.lint`; skipped when none is configured |
| 7 | **Push** | Safely push the validated branch to the configured target |
| 8 | **PR** | Create or update the pull request |
| 9 | **CI** | Watch CI and mergeability; park on a failing check or merge conflict |

## Why these steps, in this order

- **Intent first** so downstream agent prompts and generated PR descriptions can include author intent supplied by the agent or inferred from transcripts.
- **Rebase next** so everything else runs against the latest upstream and pushed-branch target.
  It also stops when the branch would silently bundle commits from a local default branch that were never pushed to `origin/<default_branch>`.
  If there's no diff left after the rebase, the pipeline skips the rest.
- **Review right after rebase** so it reads the integrated change as submitted, before the Document step edits anything.
- **Document after test** so docs are updated against code that's known to work.
- **Lint last among local checks** so it doesn't churn over code that may still change.
- **Push → PR → CI** happens after all local checks pass.
  CI owns remote validation after publication. It reports what it finds and repairs nothing. A repository gate command still runs before Push, although the command itself may contact an external service.

## What core steps can do

Core steps use these outcomes as applicable:

- **Complete** cleanly and advance the pipeline.
- **Return findings** with severity (`error`, `warning`, `info`) and an action (`auto-fix`, `ask-user`, `no-op`).
- **Pause for approval** if any finding is `error` or `warning`, any finding is `ask-user`, or the step itself asks for a decision. The [Review step reference](/no-mistakes/reference/pipeline-steps/#review) owns Review's additional coverage and carry-forward conditions.
- **Skip** when there's nothing to do (e.g., no diff, unsupported host, no lint command).
- **Fail** on fatal errors and stop the pipeline. An agent turn outside the Document step that changes the run worktree is one such error, as [Read-only agent turns](/no-mistakes/reference/pipeline-steps/#read-only-agent-turns) describes.

No step fixes a finding. The coding agent that wrote the change fixes it, commits, and re-attaches, which starts a new run on the new head; [Who fixes findings](/no-mistakes/concepts/gate-model/#who-fixes-findings) owns that model and the gate actions. See [Using the TUI](/no-mistakes/guides/tui/) for what the approval UI looks like.

## What you can configure

You can't reorder steps. You *can*:

- Swap the agent, or configure an ordered fallback list, globally or per-repo.
- Set explicit `commands.lint`, `commands.format`, and an optional **targeted** `commands.test` (local intent validation only; not a full CI suite), with the [repository preparation settings](/no-mistakes/reference/repo-config/#commandsprepare) when the isolated worktree needs dependencies for configured commands or agent-only Test.
- Store test evidence locally, upload GitHub.com/GHEC image/video attachments at PR time, and optionally publish an orphan evidence branch with `test.evidence`.
- Ignore paths during review and documentation checks.
- Disable or tune transcript-based intent extraction when intent is not supplied directly.
- Add repository gates after selected core steps.
- Skip steps for one run with `no-mistakes --skip <steps>`, `git push -o no-mistakes.skip=<steps>`, `no-mistakes axi run --skip <steps>`, or from the TUI.

See [Configuration](/no-mistakes/guides/configuration/).

## What you can't configure

- The step order.
- Skipping specific steps permanently - per-run skips are allowed, but the pipeline itself always has all nine.
- Removing or replacing a core step. A repository can add extra [`gates`](/no-mistakes/reference/repo-config/#gates) after one, which only ever adds to what a pass means.

This is intentional. A pass has the same core guarantees across repositories, and repository gates can add guarantees without removing any of them.
