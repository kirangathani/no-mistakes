---
title: Global Config Reference
description: All fields for ~/.no-mistakes/config.yaml.
---

Global configuration lives at `~/.no-mistakes/config.yaml`. Set `NM_HOME` to relocate the config directory.

```yaml
# ~/.no-mistakes/config.yaml

agent: auto

acpx_path: acpx

forgejo_axi_path: forgejo-axi

acp_registry_overrides:
  local-gemini: node /opt/mock-acp-agent.mjs

agent_path_override:
  claude: /Users/you/bin/claude
  codex: /opt/homebrew/bin/codex
  grok: /Users/you/.grok/bin/grok
  rovodev: /usr/local/bin/acli
  opencode: /usr/local/bin/opencode
  pi: /usr/local/bin/pi
  copilot: /usr/local/bin/copilot

agent_config:
  codex:
    model: gpt-5.4
    effort: low

agent_args_override:
  codex:
    - -c
    - service_tier="priority"

ci_timeout: "168h"

step_quiet_warning: "10m"

agent_timeout: "30m"

review_agent_timeout: "30m"

test_agent_timeout: "30m"

command_timeout: "60m"

daemon_connect_timeout: "3s"

branch_sync_remote_timeout: "60s"

gate_reconcile_interval: "2m"

gate_reconcile_timeout: "30s"

log_level: info

session_reuse: true

resume_after_fix: true

network_wait: 12h

network_probe_hosts:
  - api.anthropic.com:443
  - github.com:443

worktree_roots:
  /Users/you/src/my-repo: /Users/you/work/my-repo-runs

forge_profiles:
  github-personal:
    gh_config_dir: ~/.config/gh-personal
  github-work:
    gh_config_dir: ~/.config/gh-work
  gitlab-work:
    glab_config_dir: ~/.config/glab-work

ci:
  rerun_transient: 0

commit:
  fix_message: "chore(no-mistakes-{{.Step}}): {{.Summary}}"
  # branch_pattern: '^PROJ/([0-9]+)$'
  # branch_replacement: 'PROJ-${1}'
  # To use the captured identifier in the subject:
  # fix_message: "{{.Branch}}: {{.Summary}}"

intent:
  enabled: true
  threshold: 0.2
  slack_days: 3
  disabled_readers: []
  # publish_intent: false # Keep the generated Intent section out of PR bodies by default

test:
  evidence:
    store_in_repo: false
    attach_media: true
    dir: .no-mistakes/evidence
    branch: no-mistakes/evidence
    retention: 336h
    max_runs: 200

providers:
  github:
    draft_pull_requests: false
  gitlab:
    draft_pull_requests: false
  bitbucket:
    draft_pull_requests: false
  azuredevops:
    draft_pull_requests: false
```

## Fields

### agent

Default agent for all repos and setup-wizard suggestions. Can be overridden per-repo.

|         |                                                                                             |
| ------- | ------------------------------------------------------------------------------------------- |
| Type    | `string` or `string[]`                                                                      |
| Values  | `auto`, `claude`, `codex`, `grok`, `rovodev`, `opencode`, `pi`, `copilot`, `antigravity`, `cursor`, `devin`, `acp:<target>` |
| Default | `auto`                                                                                      |

`auto` resolves to the first supported native agent or ACP alias in this order: `claude`, `codex`, `grok`, `opencode`, `acli` with `rovodev` support, `pi`, `copilot`, `antigravity`, `cursor`, then `devin`.
`cursor` is an ACP alias for the `cursor` target with default command `cursor-agent acp`, and `devin` is an ACP alias for the `devin` target with default command `devin acp`.
With default paths, `auto` only selects an alias when both its command binary (`cursor-agent` or `devin`) and `acpx` resolve; `acp_registry_overrides.<target>` and `acpx_path` replace those respective defaults during availability checks.
`acp:<target>` uses the user-installed `acpx` binary to run an ACP target, for example `acp:gemini`; `acp:cursor` and `acp:devin` use the same default commands as `cursor` and `devin`.
Arbitrary `acp:<target>` agents are opt-in and are not considered by `agent: auto`.
The effective agent configuration must resolve to a runnable runner before a new validation gate starts.
If an explicit agent is unavailable, `auto` finds no native agent or ACP alias, or no fallback-list entry is available, the gate fails before its first pipeline step rather than reporting a partial command-only validation as passed.
`no-mistakes doctor` checks the global configuration, while every run repeats resolution after applying any trusted repository-level `agent` override.

You can also set an ordered fallback list:

```yaml
agent: [codex, grok]
```

The list is filtered to entries available to the daemon at run startup, and the first available entry becomes the primary agent.
After resolving `auto`, entries that resolve to the same ACP target are deduplicated in list order, so `cursor` and `acp:cursor` (or `devin` and `acp:devin`) provide one fallback and preserve whichever spelling appears first.
If no entry is available, the gate fails before its first pipeline step.
If a pipeline invocation fails because that agent process cannot start or exits with an error, no-mistakes retries that invocation with the next available fallback.
Fallback candidates share the invocation's existing bounded context and use only its remaining time; once that context expires or is cancelled, no further candidate is announced or started.
Structured findings and schema/output validation problems do not trigger fallback.

### acpx_path

Path to the user-installed `acpx` binary used for `agent: acp:<target>` and ACP aliases such as `agent: cursor` and `agent: devin`.

|         |          |
| ------- | -------- |
| Type    | `string` |
| Default | `acpx`   |

### forgejo_axi_path

Executable used for Forgejo PR and CI operations.

|         |               |
| ------- | ------------- |
| Type    | `string`      |
| Default | `forgejo-axi` |

A bare name is resolved from the daemon's effective `PATH`; an explicit path is executed directly. See [Provider Integration](/no-mistakes/guides/provider-integration/#forgejo) for setup and the [environment reference](/no-mistakes/reference/environment/#forgejo_base_url) for host and token configuration.

### acp_registry_overrides

Map an ACP target name to a raw ACP agent command.
When `agent: acp:<target>` matches an override key, no-mistakes runs `acpx --agent <command>` instead of `acpx <target>`.
ACP aliases use the same target keys. For example, `agent: cursor` and `agent: acp:cursor` resolve to the `cursor` target, so set `cursor` to override the default `cursor-agent acp` command; `devin` likewise overrides the default `devin acp` command.
Values are trimmed; a blank or whitespace-only value behaves as no override, so an alias keeps its default command.
Availability checks always resolve `acpx_path`. They also probe the executable named first in the effective non-blank raw command when it is a bare command name or clean absolute path. Relative, quoted, or escaped raw commands are not pre-probed; `acpx` executes them from the worktree. These checks do not invoke the ACP target or test its credentials.

|         |                     |
| ------- | ------------------- |
| Type    | `map[string]string` |
| Default | Empty               |

Example:

```yaml
agent: acp:local-gemini
acp_registry_overrides:
  local-gemini: node /opt/mock-acp-agent.mjs
```

For `devin`, an override is also the way to select a model slug from `devin models list` that Devin does not advertise over ACP, since [`agent_config.devin.model`](#agent_config) accepts only ACP-advertised ids:

```yaml
agent: devin
acp_registry_overrides:
  devin: devin acp --model <slug>
```

### agent_path_override

Custom binary paths for native agents.
When set, `no-mistakes` uses this path instead of looking up the binary on `PATH`.
ACP agents and aliases use `acpx_path` for the bridge; use `acp_registry_overrides` to replace a raw target command such as `cursor-agent acp`.

|         |                                   |
| ------- | --------------------------------- |
| Type    | `map[string]string`               |
| Default | Empty (uses default binary names) |

Default native binary names when no override is set:

| Agent      | Binary     |
| ---------- | ---------- |
| `claude`   | `claude`   |
| `codex`    | `codex`    |
| `grok`     | `grok`     |
| `rovodev`  | `acli`     |
| `opencode` | `opencode` |
| `pi`       | `pi`       |
| `copilot`  | `copilot`  |
| `antigravity` | `agy`      |

### agent_config

Model and reasoning effort per agent, in one common spelling. no-mistakes maps each field down to whatever mechanism that harness actually uses, so you no longer have to know each CLI's own flag.

|         |                                                                                     |
| ------- | ----------------------------------------------------------------------------------- |
| Type    | `map[string]{model, effort}`                                                        |
| Keys    | `claude`, `codex`, `grok`, `rovodev`, `opencode`, `pi`, `copilot`, `antigravity`, `cursor`, `devin`, `acp:<target>` |
| Default | Empty (every harness keeps its own defaults)                                        |

```yaml
agent_config:
  codex:
    model: gpt-5.4
    effort: low
  claude:
    model: sonnet
    effort: high
  opencode:
    model: openai/gpt-5
  cursor:
    model: gpt-5
```

`effort` is one of `minimal`, `low`, `medium`, `high`, `xhigh`, `max`. The value is passed to the harness as written, so a level that harness does not implement is rejected by the harness itself rather than silently downgraded.

How each field maps:

| Agent             | `model`                                       | `effort`                          | Accepted effort levels                              |
| ----------------- | --------------------------------------------- | --------------------------------- | --------------------------------------------------- |
| `claude`          | `--model`                                     | `--effort`                        | `low`, `medium`, `high`, `xhigh`, `max`             |
| `codex`           | `-m`                                          | `-c model_reasoning_effort="…"`   | `minimal`, `low`, `medium`, `high`                  |
| `grok`            | `--model`                                     | `--reasoning-effort`              | whatever the selected reasoning model accepts       |
| `copilot`         | `--model`                                     | `--effort`                        | `minimal`, `low`, `medium`, `high`, `xhigh`, `max`  |
| `pi`              | `--model`                                     | `--thinking`                      | `minimal`, `low`, `medium`, `high`, `xhigh`, `max`  |
| `opencode`        | session-message `model` (needs `provider/model`) | session-message `variant`      | provider-specific                                   |
| `cursor`, `devin`, `acp:*` | `acpx --model`                       | not expressible                   | -                                                   |
| `rovodev`         | not expressible                               | not expressible                   | -                                                   |
| `antigravity`     | not expressible                               | not expressible                   | -                                                   |

`opencode` needs the `provider/model` form (for example `openai/gpt-5`) because its session API takes the provider and the model as separate fields; a bare model name is refused at config load rather than dropped. Both of its knobs travel in the session message, not in the launch command, because `opencode serve` exits with usage on an unknown flag.

`rovodev` and `antigravity` have no mechanism no-mistakes can set - `acli rovodev serve` plus its REST session API take no model parameter, and the `agy` CLI parses flags strictly - so `agent_config` for them is a config error rather than a request that quietly does nothing. Reach for [`agent_args_override`](#agent_args_override) there if your build of the CLI accepts a flag. Reasoning effort is likewise unavailable for ACP targets: no-mistakes drives them through `acpx`, which exposes `--model` but no effort surface. acpx also accepts only the model ids a target advertises over ACP; for `devin` that is a subset of `devin models list`, and [`acp_registry_overrides`](#acp_registry_overrides) is the escape hatch for the rest.

`agent_config` is global-only. Like `agent_args_override`, it decides which model runs with your credentials, so an `agent_config` block in a repository's `.no-mistakes.yaml` is ignored. For first-class ACP aliases, `cursor` and `acp:cursor` share a profile, as do `devin` and `acp:devin`: the selected spelling's entry wins when both are configured; otherwise the other spelling's entry applies. This also applies to review-agent profiles.

**Precedence for unpinned runs.** `agent_args_override` wins. Opt-in [per-run Pi profiles](#per-run-pi-profiles) have a separate, immutable selection contract. If a raw flag already pins a knob natively - for example, `-m`, `--model`, or a `-c`/`--config` assignment whose exact key is `model` or `model_reasoning_effort` for Codex, plus the other harnesses' `--effort`, `--reasoning-effort`, or `--thinking` forms - then `agent_config` does not emit its value for that knob. Text such as `model=` nested inside an unrelated option's value is not a pin. Any knob the raw flags leave alone still comes from `agent_config`, so adding `agent_config` to an existing configuration never changes the arguments that configuration already supplied:

```yaml
agent_config:
  codex:
    model: gpt-5.4   # ignored: the raw -m below pins it
    effort: low      # applied: nothing raw pins reasoning depth
agent_args_override:
  codex:
    - -m
    - o3
```

### Per-run Pi profiles

Select a profile when creating a validation run, without editing global config:

```sh
no-mistakes axi run --intent "the user's goal" \
  --model openai-codex/gpt-5.4 --effort high
```

`--model` and/or `--effort` opt in. Each explicit field overrides
`agent_config.pi`; an omitted field inherits that global default. Both must
resolve to nonempty values before a run starts. Use a provider-qualified model
ID from Pi's catalog, not a bare name, URL, glob, or `:thinking` suffix.
Supported effort spellings are `minimal`, `low`, `medium`, `high`, `xhigh`, `max`.
Availability, authentication, and model-specific reasoning support remain Pi's
responsibility; no-mistakes does not inspect subscriptions or query quotas.

A pin applies to **every pipeline duty**, including the review roles.
The effective trusted agent selection must be Pi-only (no `auto`, non-Pi
fallbacks, or non-Pi `review_agents`), including `agent` / fallbacks from the
trusted default-branch `.no-mistakes.yaml`. That check runs before any active
validation is cancelled. Pi role-specific model/effort values are
superseded by the run pin. Native `--model`, `--provider`, `--models`,
`--thinking` (including `--flag=value`), or `--` in
`agent_args_override.pi` conflict at launch: move defaults to `agent_config.pi`
rather than combining two selection mechanisms.

The daemon resolves the values once and stores `runs.pi_profile` atomically
with run creation. That field cannot be changed or cleared. Each invocation,
retry, fresh review, resumed reviewer session, and daemon recovery uses that pin; later
global model, effort, agent-chain, role, or raw selection-flag changes cannot
replace it. Recovery still enforces trusted repository policies and refuses
unusable configuration or a missing Pi binary rather than switching harnesses.
The pin fixes selection parameters, not provider credentials, model-catalog
contents, or other agent settings; credentials are never stored in it.

Reattaching with omitted flags preserves the existing pin. Explicit fields must
match it; a different profile requires a new run. The same rule binds nonce
replays and receipt claims. `rerun --model ... --effort ...` selects a profile
for a **new** run; without those flags a rerun uses current global configuration,
not its predecessor's pin. Existing runs and all callers omitting both flags
remain unpinned and keep the previous global-config behavior. Concurrent runs
hold independent pins without modifying shared configuration.

Structured AXI status and daemon run/receipt responses expose `pi_profile:
{model, effort}` only for pinned runs. `no-mistakes stats --run <id>` shows that
requested profile alongside per-invocation served-model and usage evidence;
a pin is not a claim that a provider reported usage. These values stay local,
not in remote analytics. The CLI checks daemon support before a fresh pinned
submission, so an older daemon cannot silently launch it without a pin.

### review_agents

Optional, **global-only** harness and model/effort overrides for the Review step.
Repository `.no-mistakes.yaml` cannot set these profiles. Omitted roles keep the
normal `agent` selection and fallback chain; other pipeline steps are unchanged.

```yaml
review_agents:
  reviewer:
    agent: pi
    model: anthropic-vertex/claude-opus-4-8
    effort: max
```

The role keys are `reviewer` and its optional later-round overlay
`reviewer_after_round`. Each configured role requires one explicit `agent` (the
same harness names as `agent_config`; no `auto` or lists). Model and effort are
optional and inherit `agent_config` for that harness when empty. Nonempty role
values override that profile, but native `agent_args_override` flags still win.
Model availability, credentials, and supported effort levels remain the
harness/provider's responsibility.

The `fixer` and `fixer_after_round` keys are retired with the fixer: No Mistakes
runs no fixer agent, because the coding agent fixes every finding itself (see
[Who fixes findings](/no-mistakes/concepts/gate-model/#who-fixes-findings)). An
existing entry still parses, logs `review_agents.fixer is retired: no-mistakes
runs no fixer agent and this setting has no effect` (or the same line for
`fixer_after_round`) at load, and is ignored.

#### Later-round role overrides

`reviewer_after_round` is an opt-in overlay that takes the same `agent` /
`model` / `effort` fields plus `after_round`: the number of leading Review rounds
that stay on the base `reviewer` role. `after_round` defaults to `1`, so the
overlay takes over from round 2. A Review round is one execution of the step
within a run: the initial review, then one answer round each time the reviewer's
open questions are all answered. A re-attached change starts a new run at round 1.

```yaml
review_agents:
  reviewer:
    agent: pi
    model: anthropic-vertex/claude-opus-4-8
  reviewer_after_round:
    agent: pi
    model: google-vertex/gemini-3.8-flash
    after_round: 1
```

Without the overlay nothing changes: every round runs on the base role. It only
selects the harness for a round and never changes how many rounds happen. The
overlay applies to a round the pipeline numbered; an invocation outside a
numbered round keeps the base role. Only `reviewer` accepts plain `agent` /
`model` / `effort`: setting `after_round` on `reviewer`, or a value below 1, is a
configuration error. `no-mistakes stats --run <id>` shows the agent and served
model per invocation alongside its round, so which tier served which round is
visible after the fact.

A configured reviewer role runs every review turn session-free, including the
finalize turn of a [review conversation](/no-mistakes/reference/repo-config/#reviewconversation).
An opt-in [per-run Pi profile](#per-run-pi-profiles) supersedes these role
values for that run. Eval capture strips these profiles so replay candidates
remain authoritative.

### agent_args_override

Extra CLI flags to pass to each native agent.
Use this for anything [`agent_config`](#agent_config) does not cover - service tier, permission mode, profiles, or any other flag the underlying agent supports - and as the escape hatch for a harness whose model or effort flag no-mistakes cannot map. For model and reasoning effort on a mapped harness, prefer `agent_config`: one spelling instead of seven.

|         |                                                           |
| ------- | --------------------------------------------------------- |
| Type    | `map[string][]string`                                     |
| Keys    | `claude`, `codex`, `grok`, `rovodev`, `opencode`, `pi`, `copilot`, `antigravity` |
| Default | Empty (no extra flags)                                    |

User-supplied flags are normally inserted ahead of no-mistakes' managed flags, so your choices usually take precedence. Security suppression selected by trusted [`disable_project_settings`](/no-mistakes/reference/repo-config/#disable_project_settings) may be placed first while preserving a compatible operator pin. A few flags are reserved because no-mistakes depends on them to communicate with the agent - setting any of these returns a config error on load:

| Agent      | Reserved flags                                                                                              |
| ---------- | ----------------------------------------------------------------------------------------------------------- |
| `claude`   | `-p`, `--print`, `--verbose`, `--output-format`, `--json-schema`, `-r`, `--resume`, `--session-id`, `-c`, `--continue`, `--fork-session` |
| `codex`    | `exec`, `resume`, `--resume`, `--session`, `--session-id`, `--thread`, `--thread-id`, `--last`, `--json`, `--color` |
| `grok`     | `-p`, `--single`, `--prompt-file`, `--prompt-json`, `--output-format`, `--json-schema`, `-r`, `--resume`, `-c`, `--continue`, `--fork-session`, `--session-id`, `--system-prompt-override`, `--system-prompt`, `--rules`, `--append-system-prompt`, `--agent`, `--agents`, `--verbatim`, `--no-subagents`, `--no-auto-update`, `--cwd`, `--restore-code`, `--worktree`, `--worktree-ref` |
| `rovodev`  | `rovodev`, `serve`, `--disable-session-token`                                                               |
| `opencode` | `serve`, `--hostname`, `--port`, `--print-logs`                                                             |
| `pi`       | `--mode`, `--no-session`, `-c`, `--continue`, `-r`, `--resume`, `--session`, `--session-id`, `--fork`     |
| `copilot`  | `-p`, `--prompt`, `--output-format`, `--no-color`                                                          |
| `antigravity` | `--dangerously-skip-permissions`, `--print`, `--json-schema`, `--output-format`, `--conversation`, `-c`, `--continue` |

For structured `codex` runs, no-mistakes also appends its own `--output-schema <tempfile>` after your overrides. Treat that flag as managed even though config validation does not currently reject it.
The Claude, Codex, Grok, Pi, and Antigravity session-control forms are reserved so no-mistakes alone decides session continuity: review turns stay session-free except for the one reviewer session described under [`session_reuse`](#session_reuse).

Smart defaults:

- For `claude`, supplying `--permission-mode` (or `--dangerously-skip-permissions`) suppresses the default `--dangerously-skip-permissions`.
- For `codex`, supplying `--ask-for-approval`, `--sandbox`, or `--dangerously-bypass-approvals-and-sandbox` suppresses the default `--dangerously-bypass-approvals-and-sandbox`.
- For `grok`, supplying `--permission-mode` or `--always-approve` suppresses the default `--permission-mode bypassPermissions`. No model flag is added: Grok uses its current configured default unless you explicitly set `-m` or `--model`.
- For `antigravity`, supplying `-t` or `--print-timeout` suppresses the default `--print-timeout 24h`.

Permission and sandbox flags affect the underlying agent, but they do not disable no-mistakes' pipeline prompt steering.
Pipeline agents are still told to keep intentional writes inside the worktree and avoid mutating system state outside it.

Example:

```yaml
agent_args_override:
  claude:
    - --model
    - sonnet
    - --permission-mode
    - acceptEdits
  codex:
    - -m
    - gpt-5.4
    - -c
    - service_tier="priority"
    - -c
    - model_reasoning_effort="low"
  grok:
    - --reasoning-effort
    - high
  rovodev:
    - --profile
    - work
  pi:
    - --provider
    - google
```

Do not put a model flag under `opencode` here: these flags go to `opencode serve`, which exits with usage on an unknown option. Use `agent_config.opencode.model` instead.

For Codex, `service_tier` and reasoning effort tune different things: `service_tier` selects the speed or priority lane, while reasoning depth is what [`agent_config`](#agent_config)'s `effort` sets (as `-c model_reasoning_effort`). no-mistakes reloads global config while setting up each run, so edits made before `no-mistakes axi run` apply to that run. An opt-in [per-run Pi profile](#per-run-pi-profiles) still keeps its pinned model and effort for that run's lifetime. For repeatable profiles, use separately initialized `NM_HOME` directories; each has its own `config.yaml` and no-mistakes state.

### forge_profiles

Optional machine-local routing for repositories that use different GitHub or GitLab identities. Keys are the raw host tokens recorded in the repository remote, including SSH aliases such as `github-personal`. Each entry must set exactly one provider config directory:

```yaml
forge_profiles:
  github-personal:
    gh_config_dir: ~/.config/gh-personal
  github-work:
    gh_config_dir: /Users/you/.config/gh-work
  gitlab-work:
    glab_config_dir: ~/.config/glab-work
    expected_login: team-bot
```

Paths must be absolute or begin with `~/`; environment variables and other shell expansion are not supported. Host keys are case-insensitive.

When a repository matches a profile, no-mistakes validates it before starting the pipeline and applies an immutable environment to every subprocess in that run: built-in provider commands, custom shell commands, agents, managed agent servers, and the run's Git commands together with any hooks or credential helpers they spawn. A GitHub profile sets `GH_CONFIG_DIR` and removes higher-precedence GitHub token, host, and repository variables; a GitLab profile does the equivalent for `GLAB_CONFIG_DIR` and GitLab variables. The daemon process environment is never changed.

Each selected GitHub config must contain the target host and exactly one account for it, with that account active. A selected GitLab config must contain the target host. An optional `expected_login` pins the account name the profile must be signed in as; resolution fails closed when the config's active login differs or is missing, so a swapped or re-authenticated config directory can never route a run through the wrong account. It carries an account name only, never credentials. `no-mistakes doctor` validates every configured profile and its online authentication.

Profile activation is provider-specific and fail-closed: after at least one GitHub profile is configured, a GitHub repository must match a GitHub profile; GitLab remains ambient unless a GitLab profile is also configured, and vice versa. With no `forge_profiles`, provider detection and ambient CLI authentication behave exactly as before.

For a GitHub fork, no-mistakes considers both the parent and fork host tokens. A match on either side is sufficient. If both match, they must select the same account: the same effective provider config directory *and* the same `expected_login` pin. Otherwise startup fails as ambiguous, so two host tokens sharing a config directory while pinning different logins can never silently resolve to one of them. Fork PR topology itself is unchanged.

Deliberate scope boundaries, so profiles never duplicate what other layers own:

- **Commit identity stays with Git.** Author and committer for pipeline commits come from the effective Git configuration (for example remote-keyed `includeIf` sections), which resolves naturally inside run worktrees. Profiles carry no name/email fields.
- **Two accounts on the same host are distinguished by remote host tokens.** Give each account its own SSH alias (`github-personal`, `github-work`) and key a profile per alias; a profile cannot disambiguate two accounts behind one identical remote URL.
- **Executable selection stays with the machine.** Which `gh`, `glab`, or `git` runs is owned by `PATH` and the existing command resolution, not by profile configuration.
- **Credential-helper context stays with Git configuration.** Profiles point at provider CLI config directories and never model or store credential material; credentials remain in the CLI's own store.

### ci_timeout

How long the CI step monitors an open PR, including provider CI status and on GitHub, GitLab, Forgejo, or Azure DevOps PR mergeability, before giving up.

|         |                                                 |
| ------- | ----------------------------------------------- |
| Type    | `string` (Go duration, or an unlimited keyword) |
| Default | `168h` (7 days)                                 |

Accepts any Go `time.ParseDuration` string: `30m`, `2h`, `4h30m`, etc.

This is an idle timeout, not an absolute deadline: every time the base branch advances, the monitor re-arms it.
So an actively-updated green PR keeps its monitor no matter how long it stays open.
If it later develops an actual GitHub, GitLab, Forgejo, or Azure DevOps merge conflict, the CI step parks with a finding for the coding agent and repairs nothing; a clean behind PR needs no command. The [CI step reference](/no-mistakes/reference/pipeline-steps/#ci) owns what parks.
A genuinely idle/abandoned PR still parks at an approval gate after the timeout elapses.
While that CI gate is parked, the daemon continues bounded read-only PR-state checks.
If the PR is merged or closed externally, the stale gate completes automatically; an open, unknown, or temporarily unreachable PR remains parked for a user decision.

Set it to `unlimited` (`none`, `off`, and `never` are accepted aliases), `0`, or any non-positive duration to monitor until the PR is merged, closed, or the run is aborted with `no-mistakes axi abort --run <id>`.

Legacy alias: `babysit_timeout`.

### step_quiet_warning

How long a running step can go without recorded step-log or native-agent lifecycle activity before AXI status marks the step as quiet.

|         |                        |
| ------- | ---------------------- |
| Type    | `string` (Go duration) |
| Default | `10m`                  |

Accepts any positive Go `time.ParseDuration` string: `30s`, `5m`, `1h`, etc.
Non-positive values are ignored and keep the default.

This is observability only.
It does not cancel the step, change gate behavior, or mark the run failed.
AXI renders the quiet signal in the `active_steps` table as part of `last_activity`, for example `quiet 12m3s ago: codex started pid=4242`.
For older active runs that do not yet have activity rows, AXI falls back to the step log file's modification time.

### agent_timeout

Maximum wall-clock time for one pipeline agent invocation that does not already have a more specific deadline.
This is the default-by-construction budget: Document, PR drafting, and any future agent-spawning step are bounded even if they forget to install their own timer.
Review still uses [`review_agent_timeout`](#review_agent_timeout) for each review invocation, Screenshots uses [`test_agent_timeout`](#test_agent_timeout) for its judging turn, and Intent keeps its five-minute extraction cap and its ten-minute reconciliation cap; any existing deadline is honored rather than capped.
When this deadline expires, the agent is cancelled and the invocation returns a timeout diagnostic instead of remaining active indefinitely. Document fails the run, and PR drafting follows its existing agent-error fallback and continues with deterministic content.
A late successful return after the deadline is rejected, so post-agent commits and PR content cannot use work from a timed-out turn.

The diagnostic identifies expiration as an **absolute wall-clock limit** and separately reports what activity was actually measured. Activity does not reset or extend the hard limit. Evidence resets whenever a retry or fallback starts a replacement attempt, including provider fallback, failed session resume, and OpenCode's prompt-only structured-output fallback, so the diagnostic describes only the attempt that reached the deadline:

- `agent produced no output at all in 30m0s after its subprocess started (pid=1234)` - the current attempt launched and then emitted nothing. Check that the agent CLI is authenticated and responsive.
- `agent last produced output 4s ago (312 observed)` - the current attempt was working right up to the deadline. The turn needs a larger budget, or the request is too large for one turn.
- `agent produced no output at all in 30m0s and never reported a subprocess start` - the current attempt never reached a running agent process.

Output means anything observable: streamed assistant text, or raw bytes on the agent subprocess's stdout or stderr. Subprocess bytes matter because an agent spends most of a long turn running tools rather than writing prose, so prose alone cannot tell a working agent from a wedged one.
There is no activity-reset idle watchdog: [`step_quiet_warning`](#step_quiet_warning) is a separate status-only signal and does not cancel work. The absolute limit is the bounded safety policy for both active and no-output invocations.
Any substantive report from the agent adapter - for a native agent, its exit status and captured stderr - is appended to the diagnostic as `agent reported: ...`; credential-bearing URLs are redacted and the report is length-bounded before it can reach logs or findings. A bare context cancellation is omitted because it adds no evidence.

|         |                        |
| ------- | ---------------------- |
| Type    | `string` (Go duration) |
| Default | `30m`                  |

Accepts any positive Go `time.ParseDuration` string: `5m`, `30m`, `1h`, etc.
Non-positive values are rejected when loading the global config.
Raise it for repositories whose document or PR agent turns legitimately run long.
It is global-only: repository config and environment variables cannot override it.

### review_agent_timeout

Maximum wall-clock time for **one** Review-step agent invocation.
Every review invocation, including a rerun after rejected output and an answer round's finalize turn, gets a new full limit; no invocation inherits time spent by an earlier turn.
When an invocation reaches this absolute deadline, the review agent is cancelled and the run fails with a diagnostic naming the wall-clock limit instead of remaining active indefinitely.
That diagnostic carries the same measured evidence and adapter report described under [`agent_timeout`](#agent_timeout).

|         |                        |
| ------- | ---------------------- |
| Type    | `string` (Go duration) |
| Default | `30m`                  |

Accepts any positive Go `time.ParseDuration` string: `5m`, `30m`, `1h`, etc.
Non-positive values are rejected when loading the global config.
Raise it for repositories whose reviews legitimately run long; it bounds only the Review step, and no other step or environment variable overrides it.

### test_agent_timeout

Maximum wall-clock time for the [Screenshots](/no-mistakes/reference/pipeline-steps/#screenshots) step's agent turn, which judges the screenshots the browser tests saved (the key keeps its name; the Test step itself runs no agent).
When the deadline expires, the agent is cancelled and the Screenshots step fails with the same measured evidence and adapter report described under [`agent_timeout`](#agent_timeout).
A late structured result from the expired turn is not used.
The turn may not edit the worktree: a turn that changes it fails the step under the [read-only rule](/no-mistakes/reference/pipeline-steps/#read-only-agent-turns).

|         |                        |
| ------- | ---------------------- |
| Type    | `string` (Go duration) |
| Default | `30m`                  |

Accepts any positive Go `time.ParseDuration` string: `5m`, `30m`, `1h`, etc.
Non-positive values are rejected when loading the global config.
The shipped default stays a stall bound and is not raised automatically.
It bounds only the Screenshots step's turn, and no other step or environment variable overrides it.

### daemon_connect_timeout

Maximum time a CLI client waits for an existing daemon socket to accept a connection before failing instead of hanging. Guards against a daemon process that is alive but stuck or unresponsive.

|         |                        |
| ------- | ---------------------- |
| Type    | `string` (Go duration) |
| Default | `3s`                   |

Accepts any positive Go `time.ParseDuration` string. Overridable per-invocation with the `NM_DAEMON_CONNECT_TIMEOUT` environment variable; see [Environment Variables](/no-mistakes/reference/environment/#nm_daemon_connect_timeout).

### branch_sync_remote_timeout

Maximum time guarded branch synchronization (`sync`, `axi sync`, and the TUI's sync action) waits for each remote Git operation - `ls-remote` or `fetch` - before remote verification fails closed and synchronization is refused.

|         |                        |
| ------- | ---------------------- |
| Type    | `string` (Go duration) |
| Default | `60s`                  |

Accepts any positive Go `time.ParseDuration` string.

Raise this if your environment's Git credential helper (for example `gh auth git-credential`, invoked by Git as a child process against a private remote) legitimately takes longer than the default - this is a real, non-outage latency characteristic that has been observed taking 19-22s in some environments, not a hang. It is a machine/environment setting, not a per-repository one: it is read only from global config and has no matching field in a repository's `.no-mistakes.yaml`, so a pushed branch cannot widen or narrow how long the local service waits before failing closed. It never changes the fail-closed guarantee itself - a timeout or unknown remote state still always refuses synchronization without changing files or refs, whatever this value is set to.

### gate_reconcile_interval

How often the daemon rechecks a parked approval gate while waiting for user approval. Today this applies to the CI step's parked gate, which re-probes provider availability (including `gh auth status`) and clears the gate when the PR was merged or closed.

|         |                        |
| ------- | ---------------------- |
| Type    | `string` (Go duration) |
| Default | `2m`                   |

Accepts any positive Go `time.ParseDuration` string. Global-only: there is no matching field in a repository's `.no-mistakes.yaml`.

### gate_reconcile_timeout

Maximum wall time one parked approval-gate reconcile attempt may spend before the attempt stops, the gate stays parked, and the next interval wait begins. Covers host probes such as `gh auth status` that can hang without returning.

|         |                        |
| ------- | ---------------------- |
| Type    | `string` (Go duration) |
| Default | `30s`                  |

Accepts any positive Go `time.ParseDuration` string. Global-only: there is no matching field in a repository's `.no-mistakes.yaml`. Raise this if a legitimate credential helper or network path routinely needs longer than the default for auth probes during reconcile. Timeout and interruption are reported distinctly from authentication failure; that distinction does not require raising this value.

### log_level

Daemon log verbosity.

|         |                                  |
| ------- | -------------------------------- |
| Type    | `string`                         |
| Values  | `debug`, `info`, `warn`, `error` |
| Default | `info`                           |

### command_timeout

Maximum wall-clock time for one configured command invocation: `commands.prepare`, `commands.lint_program`, `commands.lint`, the Test commands, a repository gate's command, and `commands.format`.
Default `60m`.
A command that runs past it is incomplete - neither a pass nor a fail. Lint, Test, and repository gates park on a `command-timeout` finding: approval is refused, and `retry` runs the command again. A second timeout of the same command in the same step fails the step as an infrastructure problem rather than a code failure.
A `{files}` command ([`commands.lint`](/no-mistakes/reference/repo-config/#commandslint), [`commands.test`](/no-mistakes/reference/repo-config/#commandstest)) is bounded per batch and keeps every finished batch's result, so `retry` runs only the files with no result, and the same files timing out twice is the infrastructure failure; browser tests with a [coverage record](/no-mistakes/reference/repo-config/#commandstest_browser) keep every finished test the same way. Whole-program commands always re-run whole.

### resume_after_fix

Whether a new run continues from code that already passed review instead of validating from the start. Default `true`; set `false` to always validate everything.
Code that passed review is not reviewed again because it was pushed or has a PR. A run continues from one of two sources, and the run log and `axi status` (`run.resume`) say which run and commit it continued from and what its review covers, or the first reason it could not:
- **The nearest reviewed head.** The nearest commit, an ancestor of the new head, that a Review passed cleanly in this repository, on any branch, whatever its run did after: published, went green, failed later, or was cancelled, with its PR open, merged, or closed. The commit is found by its ancestry, never by a branch name. A Review counts only when it completed with nothing left to decide and its coverage gate satisfied; one that stopped with findings, was skipped, or was approved over findings or a short coverage record certifies nothing. When that run's Document step completed, its own commit after the review counts as the pipeline's: the new run continues from after it and never reviews it as new code.
- **The coding agent's fix.** When the previous run on the branch failed or was cancelled without publishing, and its Review ran without passing (it parked on findings), the new run resumes it and reviews the fix against those findings. A run that stopped before Review (at the intent step, the Merge step, lint, or test) does not lose the review's place: the latest run on the branch whose Review ran is resumed, past any number of such runs, and its findings come with it.

Either way the fence must hold: the new head strictly descends from that head, and its first-parent history starts there, so every added commit is new (a rewritten history, or code copied without its commits, is reviewed in full; an octopus merge refuses); the content of the trusted config, the PR base, and the skips are unchanged; and that run passed its Merge step. For the coding agent's fix, the new run's Merge step must also see the same base tip, or a moved one the fix merged (below); a reviewed head takes any base tip, since the base moves while a PR is open and once it merges. Any mismatch validates everything.
The task text and the [decisions](/no-mistakes/reference/cli/#decisions) may differ without a full review: the new commits get the normal review, and the code already reviewed is checked against what changed (below).
**An interrupted run on the same head (NM-I3).** When the previous run was cut short at a step - [`network_wait`](#network_wait) expired, or the daemon restarted mid-step - a new run on the same head resumes it even though nothing was committed. Its Merge step runs as always; when the base moved and the Merge step merged it, the run is on a new head, so nothing is carried and it continues as a fix whose only commit is that merge. Every later step that run finished on its own (not one a human approved or overrode) is carried with its status and findings, and Review only with its recorded approved head, so nothing it covered runs again. When the decisions or the task text changed, Review and Document read different inputs and run again. A run that published is never resumed on its own head this way, since its Push and PR would be carried without the new run publishing anything. The interrupted step resumes from that run's progress: its results ledgers, coverage map, and review or screenshot journal. Steps after it run normally.
**A merge of the base (NM-F3).** The [Merge step](/no-mistakes/reference/pipeline-steps/#merge) merges a moved base itself when the merge is clean, and that merge is reviewed by its resolution only (a clean merge has none), so a resumed run still reviews only the branch's new commits. When it or Push's dry merge stopped the previous run on a conflict, the coding agent merges the base into its branch and re-attaches. The resume holds when the new head contains the base tip this run's Merge step saw and every merge's second parent is on the base, so a merge brings in nothing but the base. A base that moved again past the merge, or a merge of anything else, validates everything.
A resumed run re-checks only what the new commits affect, as below; a published run's PR and CI checks never carry. The fix's files are the net diff from the validated head; with a merge, they are the files the fix's own commits changed, plus each merge's conflict resolution (`git show --remerge-diff`), plus, for tests and lint, the files both sides of the merge changed. Then:
- **Lint:** the whole-program prong always runs. The per-file prong checks the fix's files plus every file without a pass in the previous run's results ledger; a previous run that passed lint without a ledger carries every untouched file.
- **Test:** when the previous Test passed or was carried, a fix that changed no product file (documentation, or whitespace outside Python, YAML, and Makefiles) carries the Test result. Otherwise unit tests run `commands.test_related` with the fix's files, plus, for a `{files}` command, the test files without a pass in the previous ledger; a passing untouched test file is kept only when `commands.test_related` exists to catch what the fix affects. Browser tests run what the [coverage record](/no-mistakes/reference/repo-config/#commandstest_browser) selects.
- **Review:** when the resumed run's review ran, Review reviews only the commits after its head, under a rule that reports only problems they introduce or cause and re-raises an earlier finding only when they fail to fix it or reintroduce it. A merge is reviewed by its conflict resolution alone, never by what it brought in from the base. [Decisions](/no-mistakes/reference/cli/#decisions) added, changed, or withdrawn since a review last checked them are checked against the whole branch, and so is an explicit `--intent` that differs from the one a review last checked: a changed ruling or goal can reopen code that already passed.
- **Lint and Test** carry only results that passed: a step a human approved over a failure carries nothing.
- **Screenshots:** only the screenshots the re-run browser tests retook are judged.

### pr_text_author

Who writes the PR title and description narrative, machine-wide; a run started with [`axi run --pr-text-author`](/no-mistakes/reference/cli/#no-mistakes-axi-run) uses its own choice instead. Default `agent`: a fresh pipeline agent drafts them at the [PR](/no-mistakes/reference/pipeline-steps/#pr) step, as upstream does. Set `coding-agent` to have the coding agent that built the change write them:

```yaml
pr_text_author: coding-agent
```

With `coding-agent`, the run asks for the text when it enters [Document](/no-mistakes/reference/pipeline-steps/#document) (Review and Screenshots have passed, so the code is no longer going back) and carries on with Document without waiting. `axi run` and `axi status` hand the request back as `pr_text_request` (flag `PR_TEXT_REQUESTED`, the files the reviewed code changes) with the protocol in `help`; the coding agent answers with [`axi pr-text`](/no-mistakes/reference/cli/#no-mistakes-axi-pr-text). No agent is started inside No Mistakes for the text. The PR step uses the text when it is there, and otherwise waits for it, shown as waiting for PR text. Text accepted by an earlier run on the branch for the same code (the branch's diff against the base tip, before Document's edits) is reused and nothing is asked. The wait has no timeout: it lasts until the text arrives, the PR step is skipped (`axi respond --action skip`), or the run is aborted or superseded by a new push. A run with nobody driving it therefore waits at the PR step, so keep `agent` for unattended runs.

### network_wait

How long a run waits for the network when a step failed while it was down, before failing the run. Default `12h`.
While it waits, the run stays on the interrupted step and nothing earlier re-runs; once the network is back the step runs again from its recorded progress ([Network drops](/no-mistakes/reference/pipeline-steps/#network-drops)). A run that waits out the whole budget records the interrupted step, so re-attaching on the same head resumes there.

### network_probe_hosts

The `host:port` pairs whose reachability decides that the network is down. A completed TLS handshake whose certificate verifies for the host, with any one of them, means it is up; a captive portal that accepts the connection does not count. Prefix an entry with `tcp:` (`tcp:proxy.corp:3128`) to accept a plain TCP connect instead, for a proxy, which speaks no TLS itself.

|         |                                                                                       |
| ------- | ------------------------------------------------------------------------------------- |
| Type    | list of `host:port`                                                                   |
| Default | `api.anthropic.com:443`, `api.openai.com:443`, `github.com:443`; or `tcp:` plus the `HTTPS_PROXY` (or `ALL_PROXY`) host when one is set |

An empty list (`network_probe_hosts: []`) turns the probe off: the network always reads as up, so only agent transport errors are retried. Behind a proxy that the environment variables do not name, list the proxy here, since the default hosts are dialled directly.

### session_reuse

Per-run agent session reuse for the reviewer of a [review conversation](/no-mistakes/reference/repo-config/#reviewconversation).

|         |        |
| ------- | ------ |
| Type    | `bool` |
| Default | `true` |

The reviewer session is the only durable agent session a run keeps. It exists when this setting is on, the run's review conversation can be read, the agent supports native session resume (Claude or Grok via `--resume`, Codex via `exec resume`, Pi via `--session <UUID>`, Antigravity via `--conversation <id>`), and no [`review_agents`](#review_agents) reviewer role is configured. It spans exactly one review pass - the asking turn and the finalize turn that receives its answers - and never a code change. With `session_reuse: false` that finalize turn runs cold, which costs a re-read rather than the answers, because the finalize prompt is the complete review prompt plus the answers.
Every other review turn and every other pipeline step runs as a fresh, session-free invocation, and different runs never reuse identities.
When resume is unavailable or fails, the turn falls back to a cold run or a fresh session and the fallback is recorded in the local `agent_invocations` performance record. Pi emits per-invocation usage after a resume, unlike Codex's cumulative session counters.
Session identities are persisted only as minimum local resume metadata, never as prompts or transcripts; Pi's own session directory retains its native transcript. Keep Pi's session directory private, and keep any `--session-dir` or `PI_CODING_AGENT_SESSION_DIR` setting stable while a run is active so a daemon restart can find the reviewer session.
The [daemon crash-recovery reference](/no-mistakes/concepts/daemon/#crash-recovery) owns which parked gates can resume or reconcile after a restart.
Set `false` to force every agent invocation cold.

### worktree_roots

Where a repository's pipeline run worktrees are created.

|         |                                                 |
| ------- | ----------------------------------------------- |
| Type    | `map[string]string`                             |
| Keys    | Absolute registered checkout paths (what you ran `no-mistakes init` in) |
| Values  | Absolute directory paths                        |
| Default | Empty (`<NM_HOME>/worktrees/<repo id>/<run id>`) |

By default a run worktree is created under `NM_HOME`, outside every checkout, so directory-scoped toolchain configuration (mise, direnv) never reaches it: those tools resolve their settings by path ancestry.
Point a checkout at a directory of your own and its runs are created at `<value>/<run id>` instead, inheriting whatever that directory configures.
A relative value is rejected at load time, because the daemon that reads it has an unrelated working directory.

The directory stays yours. no-mistakes never enumerates it: the only directories it touches there are the exact ones its own run records name, which is what startup cleanup, orphan-process reaping, and `no-mistakes eject` all go by. Anything else in it - your files, your scratch checkouts, and a directory that merely looks like a run worktree but no run created - is never read, never swept, never signalled, and never removed.

Each checkout needs its own root: two entries pointing at the same directory, two spellings of one checkout, or a root equal to its checkout are rejected at load time, and `init --worktree-root` refuses a directory another checkout already claims.

Two more values are refused at daemon startup, because they cannot work:

- **Inside `NM_HOME`.** It collides with no-mistakes' own state - under `worktrees` a run worktree is indistinguishable from the per-repository directories the default placement owns, and under `logs` a run's worktree *is* its log directory, so removing the worktree at run end would take the run's logs with it.
- **Inside any checkout.** The run worktree is then an untracked directory in that checkout while the run executes, so the checkout is dirty and [branch synchronization](/no-mistakes/reference/cli/#no-mistakes-sync) refuses to move it until the run finishes. That holds whether the victim is the checkout whose own runs land there or an unrelated gated one, so the daemon refuses a root inside any repository it has registered. Registering a repository *around* an already configured root is refused by `no-mistakes init` itself, so you can still place that checkout elsewhere or repoint the entry; anything that reaches the configuration another way is caught at the next daemon start.

Changing an entry affects new runs only.
Each run records the directory it was created in, so editing, adding, or removing an entry never retargets a run that already exists - resuming it after a restart, reading its diff, cleaning it up, reaping processes left standing in it, and ejecting its repository all keep using the directory that run actually has, including after you point the checkout somewhere else.

The key is matched against the checkout path recorded at `init`. After moving a checkout, re-run `no-mistakes init` from the new path and update the key; a key that matches no registered repository is reported in the daemon log at startup and otherwise does nothing.

`no-mistakes init --worktree-root <dir>` prints the exact entry to add for the checkout you are initializing. The global config is hand-maintained, so init never rewrites it for you.

### auto_fix

Retired. No Mistakes runs no fixer agent: the coding agent fixes every finding itself, commits, and re-attaches (see [Who fixes findings](/no-mistakes/concepts/gate-model/#who-fixes-findings)).
The key remains a parse-only tombstone so an existing config still loads. Setting any of its fields (including the legacy `auto_fix.babysit`) logs `auto_fix is retired: no-mistakes runs no fixer agent and this setting has no effect` at load, and the value has no effect. Remove it from your config.

### ci.rerun_transient

How many times the CI step may re-run a single provider-attributed check before that check reaches an approval gate.
This covers cancellations on supported providers and, when the value is positive, opts GitHub into detecting jobs that failed before any repository step ran.

| | |
|---|---|
| Type | `int` |
| Default | `0` |
| Range | `0` to `5`; values outside it are clamped |

```yaml
ci:
  rerun_transient: 0
```

Each rerun is another provider-side workflow run billed to the repository being contributed to.
Set `0` here to never spend someone else's CI minutes; this is the only place to make that choice for a repository whose default branch you do not control.

The per-repo [`ci.rerun_transient`](/no-mistakes/reference/repo-config/#cirerun_transient) overrides this value and owns the classification, the trust boundary, and every case that skips the rerun.

### ci.revalidate_repairs

Retired with the CI repair it configured: the CI step monitors the pull request and parks with findings, and repairs nothing.
The key remains a parse-only tombstone so an existing config still loads. A set value logs `ci.revalidate_repairs is retired: the CI step repairs nothing and this setting has no effect` at load, and has no effect. Remove it from your config.

### rebase.strategy

Retired with the integration shape it chose: the [Merge step](/no-mistakes/reference/pipeline-steps/#merge) always merges the base into the branch with an ordinary merge commit and never rebases.
The key remains a parse-only tombstone so an existing config still loads. A set value logs `rebase.strategy is retired: the Merge step always merges the base with an ordinary merge commit and never rebases, and this setting has no effect` at load, and has no effect. Remove it from your config.

### commit.fix_message

Template for the subject of the commit the Document step creates for its documentation edits. Document is the only step whose agent may edit the worktree, so it is the only step that commits with this template.

| | |
| --- | --- |
| Type | `string` |
| Default | `no-mistakes({{.Step}}): {{.Summary}}` |

The template supports literal text and three Go-style placeholders:

| Variable | Value |
| --- | --- |
| `{{.Step}}` | Pipeline step name, which is `document` for every commit this template renders |
| `{{.Summary}}` | Sanitized one-line summary returned by the Document agent, or the deterministic fallback summary `update documentation` |
| `{{.Branch}}` | Normalized branch name, or the identifier captured and optionally transformed by [`commit.branch_pattern`](#commitbranch_pattern) and [`commit.branch_replacement`](#commitbranch_replacement) |

The value must be a valid UTF-8 template that renders to a non-empty, single-line commit subject.
The template source is limited to 1,024 bytes and 16 placeholders.
The agent summary and final rendered subject are each limited to 4,096 bytes.
Before rendering, no-mistakes predicts the subject size from the validated literal text and placeholders, then rejects oversized output without allocating the expanded message.
Template functions, control actions, named templates, unknown placeholders, malformed syntax, control characters, unsafe Unicode format characters, and Unicode line or paragraph separators cause configuration loading to fail.
The blocked format set includes every Unicode `Bidi_Control` code point plus `U+00AD`, `U+180E`, `U+200B`, `U+2060` through `U+2064`, the deprecated bidi controls `U+206A` through `U+206F`, `U+FEFF`, `U+FFF9` through `U+FFFB`, and Unicode tag characters in `U+E0000` through `U+E007F`.
Legitimate `U+200C` zero-width non-joiner and `U+200D` zero-width joiner text shaping remains allowed.
The final rendered subject is validated again, so unsafe characters in an agent-provided summary are also rejected.
A per-repo [`commit.fix_message`](/no-mistakes/reference/repo-config/#commitfix_message) value overrides this global setting.

### commit.branch_pattern

Optional regular expression for extracting the value exposed as `{{.Branch}}` to commit and PR title templates.

| | |
| --- | --- |
| Type | `string` regular expression |
| Default | Unset, so `{{.Branch}}` is the normalized full branch name |

The expression is limited to 1,024 bytes, must be valid UTF-8, must exclude the same control and unsafe Unicode format characters as `commit.fix_message`, and must compile with exactly one capture group.
Without [`commit.branch_replacement`](#commitbranch_replacement), that capture group becomes `{{.Branch}}`, so `([A-Z]+-[0-9]+)` extracts `PROJ-123` from `feature/PROJ-123-add-widget`.
For example, this global configuration renders `PROJ-123: preserve legacy drafts` from branch `PROJ/123`:

```yaml
commit:
  branch_pattern: '^PROJ/([0-9]+)$'
  branch_replacement: 'PROJ-${1}'
  fix_message: "{{.Branch}}: {{.Summary}}"
```

When a template uses `{{.Branch}}` and the pattern does not find a non-empty identifier, rendering fails safely instead of producing an empty prefix.
A per-repo [`commit.branch_pattern`](/no-mistakes/reference/repo-config/#commitbranch_pattern) value overrides this global setting.

### commit.branch_replacement

Optional expression that adds literal text around the branch pattern's capture group before exposing it as `{{.Branch}}`. Set it under global `commit` for the machine-wide default, or under a matching [`repository_overrides`](#repository_overrides) entry for one remote. It is not available in a repository's `.no-mistakes.yaml`.

| | |
| --- | --- |
| Type | `string` replacement expression |
| Default | Unset, so the capture group is used unchanged |

Use exactly one `${1}` reference to insert the capture group; other dollar syntax is rejected.
Under global `commit`, the replacement must be configured with `commit.branch_pattern` in that block. Under `repository_overrides`, pair it with `commit.branch_pattern` in the same remote entry.
It is limited to 1,024 bytes, must be valid UTF-8, and must exclude the same control and unsafe Unicode format characters as `commit.fix_message`.
Malformed replacement syntax fails configuration loading with an actionable error.
The expanded identifier is subject to the existing UTF-8, control-character, unsafe-Unicode, and rendered-subject validation.
A `commit.branch_pattern` in `.no-mistakes.yaml` takes precedence and clears any inherited machine-wide replacement, including one from a matching repository override, so a replacement cannot be applied to a different pattern.

### repository_overrides

Machine-local settings scoped to one repository by remote host and full repository path.
This lets one machine apply ticket conventions to a single repository without adding settings to that repository.
Remote hosts are matched case-insensitively.
HTTP, HTTPS, SSH, and Git-protocol URLs, plus scp-style remotes, are accepted; the transport scheme is not part of the match.
A URL's scheme-default port (80, 443, 22, or 9418 for HTTP, HTTPS, SSH, or Git) matches an omitted port; non-default ports remain distinct.
IPv6 addresses are canonicalized, with bracket boundaries preserved so a port cannot be confused with address text.
For `github.com`, `gitlab.com`, and `bitbucket.org`, repository paths are also matched case-insensitively and without a trailing `.git`, across equivalent HTTPS, SSH URL, and scp-style remotes.
On every other host, repository path case and a trailing `.git` are significant.
GitLab subgroup paths are preserved.
On other SSH hosts, rooted paths (`host:/...` or `ssh://host/...`) remain distinct from home-relative scp paths (`host:...`).

```yaml
repository_overrides:
  https://github.com/acme/widget.git:
    commit:
      branch_pattern: '([A-Z]+-[0-9]+)'
      fix_message: '{{.Branch}}: {{.Summary}}'
    pr:
      title_format: '{{.Branch}}: {{.Title}}'
```

Supported fields are `commit.branch_pattern`, `commit.branch_replacement`, `commit.fix_message`, and `pr.title_format`; each retains the same fail-closed validation as its global or repository-config equivalent.
A `commit.branch_replacement` must be paired with `commit.branch_pattern` in the same override.
Precedence is explicit: `.no-mistakes.yaml` wins for every field it sets, then a matching machine-local override, then the plain global value, then the built-in default.
As with the global replacement, a repository `commit.branch_pattern` replaces the matching machine-local pattern and clears its replacement.
Repositories matching no block keep existing global and built-in behavior.

### intent

Transcript-based user-intent extraction settings.
When enabled and no intent was supplied directly for the run, no-mistakes can read recent local agent transcripts, match the session that produced the change, summarize the author's intent, and pass that summary to review, test, document, and PR prompts. For publication of the generated Intent section, see [`pr.publish_intent`](/no-mistakes/reference/repo-config/#prpublish_intent).

|      |          |
| ---- | -------- |
| Type | `object` |

| Field                     | Type       | Default | Description                                                |
| ------------------------- | ---------- | ------- | ---------------------------------------------------------- |
| `intent.enabled`          | `bool`     | `true`  | Enable transcript-based intent extraction                  |
| `intent.threshold`        | `float`    | `0.2`   | Minimum raw match score for selecting a transcript session |
| `intent.slack_days`       | `int`      | `3`     | Extra days to look back before the change window           |
| `intent.disabled_readers` | `string[]` | Empty   | Transcript readers to disable                              |
| `intent.publish_intent`   | `bool`     | `true`  | Publish the generated Intent section on PR bodies by default |

Valid `disabled_readers` values are `claude`, `codex`, `opencode`, `rovodev`, `pi`, and `copilot`.

`intent.publish_intent: false` is a global, operator-side default that keeps the generated `## Intent` section out of the PR body for runs started without an explicit override. It is the caller-side counterpart of the repository's trusted [`pr.publish_intent`](/no-mistakes/reference/repo-config/#prpublish_intent): both are tighten-only, the repository's trusted policy remains the ceiling a caller can never exceed, and review, test, document, lint, and CI auto-fix prompts keep the full intent. Under the caller-side omission the PR-drafting turns receive no intent text at all and draft from the diff and commit messages only; the intent is withheld from them, never scanned out of their output. A run records the folded decision (the `axi run --no-publish-intent` flag OR this global default) at start; reruns inherit it, and a mid-run config change never re-publishes. This field is global-only: a pushed branch's `.no-mistakes.yaml` cannot express it.

The match score is the share of matching files mentioned in a transcript session; deleted files are ignored when the diff also contains non-deleted changes.
All-deletion diffs still match against the deleted changed files.
Mentioning extra files does not reduce the score.
For multi-file diffs, no-mistakes still requires at least two overlapping files and an effective minimum score of `0.5`.
Partial matches older than 24 hours are rejected unless their raw score is at least `0.8`.
If exactly one accepted candidate has a raw score of at least `0.85`, that decisive candidate wins before recency ranking.
Otherwise, accepted candidates are ranked by confidence, which combines the raw score with a small recency boost, with ties going to the most recent matching session, and ambiguous accepted candidates may be disambiguated by the configured pipeline agent.

### test.evidence

Test-step evidence storage settings.
By default, evidence artifacts are written to `<NM_HOME>/evidence/<run-id>`. On GitHub.com/GHEC, supported image and video artifacts are also uploaded when the PR is rendered; see `attach_media` below.

|      |          |
| ---- | -------- |
| Type | `object` |

| Field                         | Type     | Default                  | Description                                                                |
| ----------------------------- | -------- | ------------------------ | -------------------------------------------------------------------------- |
| `test.evidence.store_in_repo` | `bool`   | `false`                  | Publish test evidence artifacts to the repository's orphan evidence branch |
| `test.evidence.attach_media`  | `bool`   | `true`                   | Upload image and video evidence to GitHub user-attachments when the PR is rendered |
| `test.evidence.dir`           | `string` | `.no-mistakes/evidence`  | Directory prefix inside the evidence branch                                |
| `test.evidence.branch`        | `string` | `no-mistakes/evidence`   | Name of the orphan evidence branch                                         |
| `test.evidence.local_root`    | `string` | `<NM_HOME>/evidence`     | Absolute directory where run evidence is written on local disk             |
| `test.evidence.retention`     | `string` | `336h` (14 days)         | How long a run's evidence survives; `unlimited`/`none`/`off`/`never` or a non-positive duration disables the bound |
| `test.evidence.max_runs`      | `int`    | `200`                    | How many run directories survive regardless of age; `0` disables the bound |

The test step always collects evidence outside the worktree, so artifacts never enter the branch under validation.
On GitHub.com and GitHub Enterprise Cloud, image and video artifacts that pass GitHub's attach rules (png, jpg, jpeg, gif, webp, svg, mp4, mov, webm; images at most 10 MiB and videos at most 100 MiB) are uploaded to GitHub user-attachments when the PR body is rendered, unless `attach_media` is false and `store_in_repo` is also false.
The testing section embeds the returned image markdown or bare video URL so remote reviewers can open the media. Upload is fail-closed: any error, unsupported type, oversize file, GitHub Enterprise Server, non-GitHub forge, or GitHub App/Actions token keeps today's rendering (a commit-pinned evidence-branch link if `store_in_repo` published, otherwise a local path) rather than a dead attachment URL. Text artifacts stay inlined as they are today.
When `store_in_repo` is true for a GitHub repository, the PR step copies that directory onto `branch` under `<dir>/<branch-slug>` in the code branch's push-target repository (the fork when fork routing is configured), pushes it, and links the artifacts from the pull request body.
When both `attach_media` and `store_in_repo` apply, the testing section carries the user-attachments embed in addition to the commit-pinned git link.
The branch is an orphan: it shares no history with your code branches, so evidence never reaches the default branch. Links use the evidence commit rather than the branch, so they keep resolving after later runs.
Branch slashes become nested directories, unsafe branch characters are replaced, and an empty branch slug falls back to the run ID.
`branch` must be a valid Git branch name; an invalid value fails the config with the offending key and value.
The publisher never force-pushes. It appends to the fetched evidence-branch tip with a fast-forward push, retries one lost race, and refuses to use the run branch, default branch, or an existing branch whose tip lacks the `.no-mistakes-evidence` marker.
Publication is also refused when the remote cannot be read or pushed, an artifact exceeds 64 MiB, a run exceeds 500 files or 256 MiB, or another writer wins the retry. The PR body then keeps its local rendering instead of adding links that would not resolve.
Evidence-branch publication currently supports GitHub links only. On other providers, no evidence branch is pushed and the PR body keeps its local rendering.
Enabling this pushes a branch to your remote, so pick a `branch` name your CI workflows do not build.

#### Local storage and cleanup

Evidence lives under the app root rather than the system temp directory. On Linux the daemon runs from a service unit that does not export `TMPDIR`, so the old temp-directory default resolved to the shared `/tmp`, which current Ubuntu mounts as a RAM-backed `tmpfs`. The app root is disk backed on macOS, Linux, and Windows alike.

no-mistakes reaps its recorded run directories itself rather than relying on an operating-system temp cleaner. Unrecognized directories under a custom `local_root` are left untouched.

- A finished run that produced no artifacts leaves nothing behind.
- Recorded run directories older than `retention` are removed.
- Whatever recorded run evidence survives is trimmed to `max_runs`, oldest first.
- A run that is still pending or running is never touched.

Reaping runs after each finished run and again at daemon startup. An upgraded daemon also drains the pre-relocation directory in the system temp directory under the same rules; nothing is migrated, because absolute paths recorded in older pull request bodies name the old location.

`local_root` must be an absolute path outside `<NM_HOME>/worktrees`; a relative or managed-worktree path fails daemon startup and prevents new or recovered runs from starting. Because `retention` bounds how long a PR body's local artifact links keep resolving, raise it rather than lowering it if your reviews run long.

The publication fields are global defaults. Repo config can override `store_in_repo`, `attach_media`, and `dir`; it can override `branch` only through the trusted default-branch copy. `local_root`, `retention`, and `max_runs` are global-only: a repository does not get to name a filesystem path this machine's daemon writes to, or set the retention budget for a directory every repository on the machine shares.

### eval

Local review-evaluation corpus settings for [`no-mistakes eval`](/no-mistakes/reference/eval/).

|      |          |
| ---- | -------- |
| Type | `object` |

| Field                     | Type   | Default | Description                                                            |
| ------------------------- | ------ | ------- | ---------------------------------------------------------------------- |
| `eval.capture_provenance` | `bool` | `true`  | Record the exact commit and configuration inputs a replay needs        |
| `eval.auto_capture`       | `bool` | `true`  | Collect eligible review cases and recorded CI false negatives automatically |
| `eval.max_cases`          | `int`  | `200`   | Retention target for automatic collection; `0` keeps every case        |
| `eval.diversified_size`   | `int`  | `32`    | Cap on the official gold-only `diversified` set; `0` is one gold case per stratum |

`capture_provenance` is what makes a review pass replayable at all. It is recorded when the round is written and cannot be added afterwards, because the pinned configuration is a point-in-time snapshot, so a run reviewed with it off can never be captured later.

`auto_capture` collects without any command: when an eligible run finishes, its decided review rounds become cases, and `ci-check` and `ci-review-bot` findings an older daemon's CI fix round repaired become Review false negatives. It does nothing while `capture_provenance` is off. Collection runs after the pipeline has already reported its outcome and can never change it; a failure is logged and nothing else. The [Evaluation toolkit](/no-mistakes/reference/eval/#how-cases-are-collected) owns eligibility and labeling details.

`max_cases` sets the retention target enforced after automatic collection. When it is exceeded the oldest unprotected cases are dropped first. A case with a replay in progress or recorded candidate replays is protected, so the corpus can remain above the target rather than invalidate a comparison you have spent tokens on. Cases from the same repository share one local object pool, so a case costs its own records plus the objects its commits introduced rather than a copy of the repository.

`diversified_size` caps the official gold-only eval set used by `eval run --cases diversified`. Selection is stratified and pinned; unlabeled cases never fill it. `0` keeps one gold case per stratum with no Hamilton bound. Corpus retention (`max_cases`) and this official-set cap are different knobs.

These are operator settings for this machine's local disk, so they are global-only: an `eval` block in a repository's `.no-mistakes.yaml` is ignored. Corpus storage stays under `<NM_HOME>/eval` and no-mistakes never uploads it; replay still sends code to the selected agent's configured model provider as described in the [Evaluation toolkit](/no-mistakes/reference/eval/).

### providers.github.draft_pull_requests

Open pull requests created on GitHub as drafts (`gh pr create --draft`).

| | |
|---|---|
| Type | `bool` |
| Default | `false` |

Only affects PR creation; existing PRs are not toggled between draft and ready. GitHub only — ignored for other providers.
This is a global default. Per-repo config can override it via `providers.github.draft_pull_requests`.

### providers.gitlab.draft_pull_requests

Open merge requests created on GitLab as drafts (`glab mr create --draft`).

| | |
|---|---|
| Type | `bool` |
| Default | `false` |

Only affects MR creation; existing MRs are not toggled between draft and ready. GitLab only — ignored for other providers.
This is a global default. Per-repo config can override it via `providers.gitlab.draft_pull_requests`.

### providers.bitbucket.draft_pull_requests

Open pull requests created on Bitbucket Cloud as drafts (`"draft": true` in the create-PR API request).

| | |
|---|---|
| Type | `bool` |
| Default | `false` |

Only affects PR creation; existing PRs are not toggled between draft and ready. Bitbucket only — ignored for other providers.
This is a global default. Per-repo config can override it via `providers.bitbucket.draft_pull_requests`.

### providers.azuredevops.draft_pull_requests

Open pull requests created on Azure DevOps as drafts (`az repos pr create --draft true`).

| | |
|---|---|
| Type | `bool` |
| Default | `false` |

Only affects PR creation; existing PRs are not toggled between draft and ready. Azure DevOps only — ignored for other providers.
This is a global default. Per-repo config can override it via `providers.azuredevops.draft_pull_requests`.

## Environment variables

See [Environment Variables](/no-mistakes/reference/environment/) for `NM_HOME`, `NM_DAEMON_CONNECT_TIMEOUT`, Forgejo host and token settings, Bitbucket Cloud credentials, and update-check suppression.
