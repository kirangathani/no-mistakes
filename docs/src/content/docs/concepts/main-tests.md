---
title: Main's Old Tests
description: How the Test step runs main's version of the tests a branch changed, how the coding agent proposes overrides, and how Review judges them.
---

A branch that changes or deletes a test file can drop behavior main's version of that test guarded, and the branch's own green suite cannot show it. The Test step therefore runs **main's version** of each test file the branch changed, moved or deleted, against the branch's code, once the branch's own tests pass. When a test is outdated because the task or a decision changed the behavior on purpose, the coding agent proposes an **override**, and the Review step approves or rejects each one. A merge step that trusts the result has nothing left to run: [`axi main-tests`](/no-mistakes/reference/cli/#no-mistakes-axi-main-tests) prints the record it relies on.

Code decides every step of this. The coding agent only proposes.

## What runs

Only when every branch test passed (the unit tests, the related tests under [`test.mode: weak`](/no-mistakes/reference/repo-config/#testmode), and the browser tests), the Test step:

1. Takes **main** to be the base tip this run's [Merge step](/no-mistakes/reference/pipeline-steps/#merge) verified (and merged into the head), and the branch's changes to be `git diff -M <merge-base> <head>`.
2. For each file the branch modified, moved (renamed) or deleted that main still has at the base tip, decides what it is: a unit test file (`tests/*.test.sh` at any depth, `test_*.py`, `*_test.py`, `*.test.<js|jsx|ts|tsx|mjs|cjs|mts|cts>`, `*.spec.<same>`, `*_test.go`), or a browser case file: a file this run's own browser tests recorded in their [coverage record](/no-mistakes/reference/repo-config/#commandstest_browser), or, for a file the branch deleted, one main's browser suite lists in its plan (read in list mode in a checkout of main). A browser harness that records no coverage names no per-test result, so its case files are not run. Anything else is not a test file.
3. **Unit test files**, one at a time: writes main's version over the branch's file in the run's worktree (removing the branch's moved copy), runs [`commands.test_main`](/no-mistakes/reference/repo-config/#commandstest_main) with `{files}` set to that file and `NO_MISTAKES_TEST_REPORT` naming where it writes its per-test report, and restores the worktree to the head exactly, failing the step if it cannot.
4. **Browser case files**, in one invocation: the same overlay, then `commands.test_browser` with `NO_MISTAKES_BROWSER_TESTS` naming main's case files, its per-test coverage records being the report, and a throwaway screenshot directory so main's cases never reach the [Screenshots](/no-mistakes/reference/pipeline-steps/#screenshots) step.
5. Only for a file with a test that did not pass, or whose run exited non-zero, runs the same command on main's own checkout (a detached worktree of the base tip, outside the run's worktree, prepared with [`commands.prepare`](/no-mistakes/reference/repo-config/#commandsprepare) when set). That baseline is what decides whether a failure counts.
6. For a file with a counted failure, runs the branch's own version of it (at its moved path, when moved) to name the tests it still has.

Each old test then gets one status:

| Status | Meaning | Stops the step |
| --- | --- | --- |
| `pass` | passed against the branch | no |
| `failing` | passes on main, does not pass against the branch, and the branch's version of the file still has a test of that name | yes, unless overridden |
| `missing` | passes on main, does not pass against the branch, and the branch's version of the file no longer has it (or the branch deleted the file) | yes, unless overridden |
| `fails-on-main` | fails on main itself, so it is not blamed on the branch | no |
| `skipped` | an explicit skip | no |
| `not-run` | nothing could vouch for it: no `commands.test_main`, no readable report, no result on one side, or a file that names no test | no |

A test that cannot be run is recorded as `not-run` with the reason, never as a pass. A non-zero exit with a test missing from the branch-side report (a build or import failure, say) counts that test as failing when it passed on main.

A [`command_timeout`](/no-mistakes/reference/global-config/#command_timeout) of any of these commands parks the step as incomplete, like every configured command.

## The OLD_MAIN_TESTS_ONLY outcome

When a counted test has no current override, the step stops: the Test step and the run fail with their own outcome, kept apart from a failure of the branch's tests (which parks the step as before, and runs no old test at all). Its findings carry one `old-main-test` item per such test and the record's tests, and `axi run` and `axi status` print:

- `outcome: OLD_MAIN_TESTS_ONLY`, a fixed flag code emits in exactly this case;
- `old_main_tests`: each test's `file`, `name`, `status` (`failing` or `missing`) and `main_blob`;
- a `help` block holding the whole short protocol: what happened, how to decide (fix the code if it broke behavior that should survive; otherwise propose an override, never both for one test), the exact override line, the exact command to go on, and that overrides with no code change go straight to Review.

The protocol rides with the outcome and nowhere else, so the coding agent needs no second lookup and carries none of it otherwise. An old test an override already covers does not stop the step.

## Overrides

The coding agent proposes overrides in a JSON Lines file kept outside the repository and passes it to [`axi run --main-test-overrides`](/no-mistakes/reference/cli/#main-test-overrides), which captures it before the push like `--decisions`:

```json
{"file":"src/lib/strains/model.test.ts","name":"strain > holds one construct","status":"failing","main_blob":"<main_blob from old_main_tests>","reason":"a strain now carries several constructs","decision":"one-strain-many-constructs"}
```

- One line per test. `file`, `name`, `status`, `main_blob` and `reason` are required strings; `status` is `failing` or `missing`; exactly one of `decision` (a decision key) and `task` (words quoted from `--intent`) is required. No other field is accepted, a `(file, name)` appears once, and matching is by equality, so nothing is a pattern.
- **Tied to main's content.** `main_blob` is the git blob of main's version of the file. When main's version changes, the override is void and covers nothing: the test stops the step again with the new blob.
- **Checked by code.** An override is refused, failing the Test step with each refusal named, when this run reported no such test `failing` or `missing`, when its status differs from the reported one, when it cites a decision key the run does not hold, or when its task words are not in the task text.
- Overrides are a per-run record, like decisions: pass the file to every run. A rerun with no file inherits the selected run's.

## The direct route

A run whose only change is its overrides goes straight to Review. The executor takes this route when, with [`resume_after_fix`](/no-mistakes/reference/global-config/#resume_after_fix) on:

- the run has overrides, and the previous run on the branch has the same head, failed with `OLD_MAIN_TESTS_ONLY` alone (its Test findings are `old-main-test` items and nothing else, so an override never carries a failing branch test), never published, and was not interrupted;
- the trusted config, skips and PR base are unchanged;
- this run's Merge step verified the same base tip the stopped run's old tests ran against, and left the head as it was (it had nothing to merge);
- this run's overrides, checked as above against the decisions as Intent left them, cover every test that run stopped on.

Then Lint (when it passed there on its own) and Test are carried from the stopped run, Test with the overridden tests listed for Review, and **no test command runs**. The Merge step always runs, because it confirms the base tip; Intent runs as on every run, and its own skip rule makes it a no-op when nothing it reads changed. Anything that fails a condition leaves the run on its ordinary path, with the reason in the run's resume note.

Any code change is a new head, so the route is closed and [today's resume rules](/no-mistakes/reference/global-config/#resume_after_fix) apply: Test runs again, old tests included, and the overrides file must be passed again. A Test step carried on a fix that changed no product file carries its old-test record too, but only against the same base tip and only when this run's overrides still cover every counted test.

## Review

When the run's record has overrides with no verdict, the turn that writes the final review result - the single review, or the deep review's lead (behavior reviewers never see them) - gets a separate section, present only then. For each override it shows main's version of the test file, the branch's version (or that the branch deleted it), the reason and the cited decision's text or the quoted task words, and asks: does the task or decision really make this test outdated, and does the branch still test whatever behavior of it should survive?

It returns one verdict per override in `main_test_verdicts`, required by code:

- `approved`: the override stands.
- `rejected` (the code broke something, or the reason does not hold): an `error` finding, action `auto-fix`, category `old-main-test`.
- `ask-captain` (nothing in the task or decisions settles it, or the test guards security, permissions or data loss): a `warning` finding, action `ask-user`. An `approved` verdict on a test whose file or name looks like it guards security, permissions or data loss is turned into `ask-captain` by code.

A turn that leaves a verdict out is asked once more for exactly those (resuming its session when it can, cold otherwise); still missing, Review fails naming them. Review's completion also refuses in the same database transaction while one is pending. With nothing reviewable but an override pending, the review turn still runs. An override approved in an earlier run of the branch for the same main and branch versions of the file is recorded as approved and not judged again.

## The result

[`no-mistakes axi main-tests`](/no-mistakes/reference/cli/#no-mistakes-axi-main-tests) prints the run's record as JSON Lines: a `record` line (run, head, base tip, whether the branch's own tests passed), one `old-test` line per test run, and one `override` line per approved override (approved by the reviewer, or by the captain when the run's Review completed by a human approving its gate over a rejected or ask-captain override). Every line repeats the head and base tip it holds for, so a merge step can rely on it only when they are the head and base it is about to land. The PR body's Testing section lists the approved overrides with their reasons under `### Overridden main tests`.

## Limits

- A test's identity is the name its runner reports. Two cases with one name in one file (pytest classes, say) are one test. A name built from a runtime value differs between the two sides, so it is `not-run`, never compared: name tests with constant strings.
- In Go, main's file is compiled with the branch's other test files of its package. When the branch moved a helper between them, main's file may not build against the branch, and every test in it is `failing` with the build output in the step log.
- The Merge step merges the base into the head before Test runs, so main's old tests always run against a head that contains the base tip they come from.
- What `commands.test_main` runs is the repository's choice: an empty report, a report that names nothing, or a command that is not set, is `not-run` and left to whatever runs the tests later.
