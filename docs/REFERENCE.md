# RecallMem reference

The full reference that was the README before v0.1.3. For a short start, read the [README](../README.md).

Local, low-token project memory for coding agents (Claude Code, Codex, Antigravity, oh-my-pi), built on [engram](https://github.com/Gentleman-Programming/engram).

At the start of a session, a coding agent knows what happened in the project before. RecallMem
summarizes finished sessions with a cheap LLM and saves the summaries to engram; RecallMem injects them at the
next session start. The main agent spends no tokens on memory.

Status: phase 1 is done (Claude Code and Codex CLI). Phase 2 (Antigravity, oh-my-pi, pi, `retry`, PostToolUse checkpoints) is in progress. See [SPEC.md](SPEC.md). One Go binary, standard library only, plus the `sqlite3` CLI for Antigravity.

```text
  coding agent session                      background, no agent tokens
 ┌────────────────────────┐   hooks    ┌─────────────────────────────┐
 │ Claude Code / Codex /  │──────────► │ recallmem summarize/checkpt │
 │ Antigravity / omp / pi │            │  read transcript (text only)│
 └───────────▲────────────┘            │  drop <private>, redact     │
             │                         │  cheap LLM: summary + brief │
             │ session start           └──────────────┬──────────────┘
             │ recallmem inject                       │ save
             │ (brief, last session,                  ▼
             │  repo now, recent titles)     ┌──────────────────┐
             └───────────────────────────────│ engram (local)   │
                                             │ + local brief    │
                                             └──────────────────┘
```

## Install

Requires Go 1.26 and a running engram server (default `http://localhost:7437`).

```sh
go install github.com/jkapila/recallmem/cmd/recallmem@latest
# or from a clone:
go build -o recallmem ./cmd/recallmem
```

Check the installed version with `recallmem --version` (release builds set it with `-ldflags "-X github.com/jkapila/recallmem/internal/cli.version=vX.Y.Z"`).

## Quick start

```sh
recallmem init --agent codex --seed 20   # config (if missing), hooks, doctor, brief for this folder
recallmem doctor                         # re-check any time
```

`init` writes `~/.config/recallmem/config.toml` from the defaults only when it is missing (an existing file is never
touched), installs the hooks for each `--agent` (claude, codex; repeat the flag for both), runs the short `doctor --no-llm`, and with
`--seed N` builds the brief for the current folder's project from its last N session summaries. `--dry-run` prints each
step and writes nothing.

## Config

`~/.config/recallmem/config.toml` (or `$XDG_CONFIG_HOME/recallmem/config.toml`). Every key is optional.
`config.example.toml` has the defaults, all commented out, and two ready blocks, OpenRouter and a local llama.cpp server.

```toml
[llm]
base_url    = "http://localhost:8080/v1"   # any OpenAI-compatible endpoint
model       = "local"
api_key_env = ""                           # name of an env var holding the key; empty for none
api_key     = ""                           # optional key in this file, used only if the env var is unset
max_input_tokens       = 8000              # hard cap on input per LLM call, about 4 characters per token
max_output_tokens      = 2000              # cap on the session summary reply (max_tokens)
brief_max_output_tokens = 1000             # cap on the project brief reply
reasoning              = "default"         # "off" or "low" turn off or lower hidden reasoning (openrouter.ai only)
```

`max_input_tokens` is enforced in code: the transcript is cut to the newest turns that fit, and any input still over the
ceiling is cut at its end. Each trim is logged. The output caps are sent as `max_tokens`.

Some reasoning models spend the whole reply limit on hidden reasoning and return no text. RecallMem then fails with the
finish reason and token counts, for example `model returned no text (finish_reason=length, 1000 completion tokens, 980 reasoning)`.
Set `reasoning = "off"`, or raise the reply limit. `recallmem doctor` fails the router check on an HTTP 200 with no text.

Defaults: `base_url` `http://localhost:8080/v1` (llama.cpp, Ollama, LM Studio), model `local`, no key.
When `base_url` contains `openrouter.ai` and `api_key_env` is not set, `api_key_env` is `OPENROUTER_API_KEY`.

The key is read from the env var named by `api_key_env` when that var is set. Otherwise `api_key` is used.
A key in the file is stored in plain text. If it is set and the file is readable by other users, `summarize-run`
writes a warning to `~/.local/state/recallmem/summarize.log`. Run `chmod 600` on the file. RecallMem does not refuse to run.
`RECALLMEM_CONFIG` picks another file. `ENGRAM_URL` points at an engram that is not on `localhost:7437`.

### Config reference

Every key, its default and what it does. Integers must be positive; a bad value stops the command with the key name.
A warning goes to stderr when `inject.max_bytes` is smaller than `inject.brief_bytes`.
`summarize.max_tokens` is the old name of `llm.max_input_tokens`. It is still read when the new key is not set, and a deprecation note goes to stderr.

| Key | Default | Meaning |
|---|---|---|
| `llm.base_url` | `http://localhost:8080/v1` | OpenAI-compatible endpoint for every LLM call |
| `llm.model` | `local` | model name sent with each call |
| `llm.fallback_models` | `[]` | one-line array of model names tried in order when `model` fails (network error, HTTP 404/408/429/5xx, no usable reply); same `base_url` and key; 400/401/403 do not fall back |
| `llm.api_key_env` | `""` (`OPENROUTER_API_KEY` for openrouter.ai) | env var that holds the key; it wins over `api_key` |
| `llm.api_key` | `""` | key stored in the file (plain text; keep the file `chmod 600`) |
| `llm.max_input_tokens` | `8000` | hard input ceiling per call, about 4 characters per token |
| `llm.max_output_tokens` | `2000` | reply cap for a session summary |
| `llm.brief_max_output_tokens` | `1000` | reply cap for the project brief |
| `llm.reasoning` | `"default"` | `"off"` sends `reasoning: {enabled: false}`, `"low"` sends `reasoning: {effort: low}`; both only for openrouter.ai, other endpoints get a one-time note |
| `brief.seed_count` | `20` | session summaries that `brief --seed` reads (`--count N` overrides it) |
| `checkpoint.enabled` | `true` | `false` makes `recallmem checkpoint` do nothing |
| `checkpoint.every_tools` | `40` | tool calls since the last checkpoint that trigger one |
| `checkpoint.every_minutes` | `20` | minutes since the last checkpoint that trigger one |
| `checkpoint.min_new_tokens` | `1500` | new user and assistant text (estimated) needed before a checkpoint runs |
| `inject.max_bytes` | `6000` | total cap on the session-start text |
| `inject.brief_bytes` | `1500` | cap on the project brief when it is injected; the stored brief keeps a full reply (up to 4 x `llm.brief_max_output_tokens` bytes) |
| `inject.recent_titles` | `15` | observation titles listed under Recent memory |
| `fade.recent_max_age_days` | `30` | Recent memory rows older than this (by `created_at`) are left out |
| `fade.brief_fade_days` | `45` | brief bullets whose `(seen DATE)` marker is older than this are dropped |
| `fade.brief_keep` | `["Overall goal", "Decisions"]` | brief sections whose bullets never fade |
| `privacy.remote_projects` | `[]` | projects allowed to send transcripts to a non-local `base_url` |
| `privacy.redact` | `true` | mask secrets and PII before the LLM call; always on for a remote endpoint |
| `privacy.auto_allow_new` | `false` | list a new project in `remote_projects` without asking; weakens the privacy gate (see [First session](#first-session-in-a-new-project)) |

## Privacy

```text
 session text ─► base_url is localhost? ── yes ──► summarize locally
                        │ no (e.g. OpenRouter)
                        ▼
              project allowed (below)? ── no ──► skip, log, send nothing
                        │ yes
                        ▼
              drop <private>…</private>, redact secrets and PII
              unterminated PEM key? ── yes ──► skip (fail closed)
                        │ no
                        ▼
              send to the remote LLM
```


Summaries are made from the transcript's user and assistant text. Tool calls and tool output are never sent.
**A remote `base_url` (for example OpenRouter) sends the redacted transcript text off this machine.**
With a local model (the default), nothing leaves the machine.

Text between `<private>` and `</private>` (any case, may span lines) is removed from the transcript before anything else, so it
is never sent to the LLM and never stored. An unclosed `<private>` hides the rest of that turn. The summarize log counts the
spans as `private=N`.

Before the LLM call, RecallMem masks secrets and PII in every turn. Each match becomes `[REDACTED:<rule>]`:

1. **Env values**: the value of any env var whose name contains KEY, TOKEN, SECRET, PASSWORD, PASSWD, CREDENTIAL, AUTH, BEARER or PRIVATE, when the value is at least 8 characters.
2. **Patterns**: provider keys (OpenAI, OpenRouter, Anthropic, GitHub, AWS, Google, Slack, Stripe), JWTs, `Bearer` and `Authorization:` values, PEM private keys, `key/token/secret/password = "value"` assignments (the name stays), passwords in URLs, email addresses and international phone numbers.
3. **High-entropy tokens**: a 32+ character random-looking token. Git SHAs, UUIDs, file paths and plain words are not masked. A masked token is gone before the LLM call, so the text is still sent.

The project brief call sends the current brief and the new summary through the same redaction. For a remote endpoint, a brief call is skipped
(and logged) when redaction finds an unterminated PEM key.

Redaction is a best effort, not a guarantee. Set `redact = true` (the default) for a local model too, and do not paste secrets into agent sessions.

Config (`[privacy]`):

- `remote_projects`: the engram projects, and folders, that may use a remote `base_url`. Empty (the default) means no project may.
- `redact`: default `true`. It cannot be turned off for a remote endpoint.
- `auto_allow_new`: default `false`. When `true`, a new project is listed in `remote_projects` on its first session, with no question.

**Which projects are allowed.** A project is allowed when it is listed in `remote_projects`, or when its folder sits inside a plain folder (one without its own `.git`) whose name is listed. The folder name is lower-cased before the match, so a folder entry must be in lower case. The walk up never leaves a git repository: a folder with its own `.git` must be listed itself, and the walk stops at the first folder holding `.git` (that folder's own name is still checked). `recallmem deny PROJECT` blocks an inherited allowance; if `projects.json` cannot be read, an inherited allowance is refused, while a project listed directly stays allowed. Known limit: matching is by name, so another folder with the same name as a listed project also passes to its subfolders.

**Fail closed.** For a remote endpoint, a session is skipped (no LLM call, not marked done, so it can be summarized later) when:

- its project is not allowed (see above), or
- redaction found an unterminated PEM private key (a BEGIN line with no END), since masking may have cut it short.

A complete PEM block or an entropy token is masked like any other match, and the text is sent. Masking has already removed the value.

The reason goes to `~/.local/state/recallmem/summarize.log`, with one line per session that counts the hits per rule (no values).
A local `base_url` (`localhost`, `127.0.0.1` or `::1`) is never skipped.

## Register the hooks

```sh
recallmem hooks install --agent claude      # ~/.claude/settings.json
recallmem hooks install --agent codex       # ~/.codex/hooks.json
recallmem hooks status --agent codex        # installed / not installed, per event
recallmem hooks uninstall --agent codex     # removes only RecallMem's entries
recallmem hooks install --agent antigravity # ~/.gemini/config/hooks.json, group "recallmem" only
recallmem hooks install --agent omp         # extension in ~/.omp/agent/recallmem, listed in config.yml
recallmem hooks install --agent pi          # extension in ~/.pi/agent/extensions/recallmem.ts
```

### Hook matrix

```text
  session ▏──────────────── work ────────────────▏ end
          │                                       │
  start   inject: print memory   each tool call / turn      end
          (+ sweep on AGY)       checkpoint: cheap check,    summarize:
                                 rolling summary when due    final summary
                                                             + brief update
  Claude, Codex   SessionStart   PostToolUse, Stop           SessionEnd
  Antigravity     SessionStart   PostToolUse, Stop           (none: the next
                                                              start's sweep)
  omp, pi         session_start  turn_end                    session_shutdown
```


Each row is an event and the RecallMem command it runs. "none" means the agent has no such event.

| Event | Claude Code | Codex | Antigravity | omp | pi |
|---|---|---|---|---|---|
| Session start | `inject` (SessionStart) | `inject` (SessionStart) | `inject` (SessionStart), also starts `sweep` | `inject` (before the first prompt, via extension) | `inject` (via extension) |
| After each tool call | `checkpoint` (PostToolUse) | `checkpoint` (PostToolUse) | `checkpoint` (PostToolUse) | `checkpoint` (turn_end) | `checkpoint` (turn_end) |
| After each turn | `checkpoint` (Stop) | `checkpoint` (Stop) | `checkpoint` (Stop) | (turn_end) | (turn_end) |
| Before compaction | `checkpoint` (PreCompact) | `checkpoint` (PreCompact) | none | not hooked | not hooked |
| Session end | `summarize` (SessionEnd) | `summarize` (SessionEnd) | none (the sweep covers it) | `summarize` (session_shutdown) | `summarize` (session_shutdown) |

Antigravity injects its reply as JSON, `{"injectSteps":[{"systemMessage":{"systemMessage":"..."}}]}`, as its hooks doc requires.
Every hook reply is a JSON object on stdout.

PostToolUse checkpoints mean a long turn still gets memory. A scan that runs less than 15 seconds after the last one returns
at once, without reading the transcript. A scan reads only the bytes added since the last scan.
A PreCompact hook skips that wait and the `every_tools`, `every_minutes` and `min_new_tokens` thresholds, so a long
session that compacts and never fires SessionEnd still has its text checkpointed before compaction.

### Antigravity sweep

Antigravity has no SessionEnd hook. At session start, `inject` starts `recallmem sweep --agent antigravity --cwd DIR` detached
and returns at once. The sweep reads `~/.gemini/antigravity-cli/conversation_summaries.db` through `sqlite3 -readonly -json`, takes
the conversations of this folder that were last modified more than 10 minutes ago and after the last sweep's cut-off, skips
sub-agent conversations, and summarizes each one from its `brain/<id>/.system_generated/logs/transcript.jsonl` (user and
assistant text only). A conversation whose attempt fails is recorded and left to `retry`, so the sweep does not retry it on
every session start.

### Catch-up for sessions that ended without their end event

If an agent is closed or killed, SessionEnd (or `session_shutdown`) never fires and the session keeps only its checkpoints. At
session start, `inject` also starts `recallmem catchup --session ID` detached, at most once per 10 minutes. It runs the end
summary for sessions of any agent but Antigravity that have a session state file, are not done, have no recorded failure and
are not waiting for allow, and whose transcript has not changed for 30 minutes; at most 5 per run, oldest first. Each one is
logged as `recallmem: catch-up: session ID (agent) ended without its end event; summarizing`. `doctor` shows the last run and
the count. Sessions with no state file (no checkpoint ever ran) are not found.

### omp and pi

`hooks install --agent omp` copies the extension into `~/.omp/agent/recallmem/index.ts` and adds that folder to the
`extensions:` list in `~/.omp/agent/config.yml`. The config is edited as text, with a backup. The edit refuses any
structure it does not know (a flow list, a second `extensions` key, an odd indent). `hooks install --agent pi` writes one file,
`~/.pi/agent/extensions/recallmem.ts`, which pi loads by itself. Both extensions only call the `recallmem` binary, whose absolute
path is written into the copy. `uninstall` reverses both; a file that is not RecallMem's is never overwritten.

`install` adds a `SessionStart` entry (`inject`), a `PostToolUse`, a `Stop` and a `PreCompact` entry (`checkpoint`, 5 s timeout) and a `SessionEnd` entry (`summarize`), each running this binary by its absolute
path. Add `--dry-run` to print the resulting JSON without writing anything. The rules:

- Every other key and every other hook entry is kept. Running `install` twice adds nothing.
- Before a change, the file is copied to `<file>.recallmem.bak` (only the latest copy is kept).
- A file that is not one JSON object is refused and left unchanged. A missing file is created with only the hooks.
- Codex asks you to trust new hooks: run `codex` once interactively and accept them. `install --agent codex` prints this, and
  the optional `enabled = false` line for engram's own plugin.

`SessionStart` runs `inject`, which prints the session-start text to stdout. `Stop` runs `checkpoint` after each turn; it
returns at once (see [Checkpoints](#checkpoints)). `SessionEnd` runs `summarize`,
which starts a detached `summarize-run` and returns at once, so ending a session never waits on the LLM.
`hooks/claude.json` and `hooks/codex.json` show the entries that `install` writes, with a placeholder path. For a step-by-step live test, see [INSTALL-codex.md](INSTALL-codex.md).

### What inject prints

Inject prints at most `inject.max_bytes` (default 6000) bytes, in this order:

1. `## Project brief`: the project brief, cut to `inject.brief_bytes` (default 1500) at a bullet, with `(trimmed)` after it. The `(seen DATE)` markers are removed.
2. `## Repo now`: computed at inject time from the hook's folder with `git` (1 second at most): the branch, the last three commits (short SHA and subject, subjects cut to 60 characters) and the number of uncommitted files. It catches commits made outside a hooked session, which the brief can miss. It is capped at 400 bytes, is never sent to the LLM, and is left out when the folder is not a git repository or git is missing.
3. `## Last session`: the Goal and Next steps text of the newest `session_summary` for the project, each cut to 1200 bytes.
4. `## Recent memory`: the `inject.recent_titles` (default 15) newest observation titles for the project, from the last
   `fade.recent_max_age_days` days, one line each: `- [type] title (YYYY-MM-DD)`.

Over the cap, recent titles are dropped first. Summary and brief titles are never listed under Recent memory.
A section that is cut ends with `(trimmed)` at the cut, so the agent can see that something is missing.

If engram is down, inject prints nothing and exits 0. A project with no memory gets the [first-session block](#first-session-in-a-new-project) instead.
Every inject also writes what it printed to `~/.local/state/recallmem/last-inject-<agent>-<project>.md`, and to `last-inject-<agent>.md` with a first line `<!-- recallmem project: <project> -->`. `status` reads the per-project file, so it shows only this folder's inject (or `none here (last <time> in <project>)`).

To see what a session would get, run `recallmem show [--cwd DIR]` (default: the current directory). It
prints the same text as inject, does not write the last-inject file, and exits 1 with a message if engram is down.
After the text, `show` writes one line to stderr, for example `~412 tokens (1650 bytes) injected; dropped: 3 recent titles`
or `dropped: none`. Inject prints only the context, with no budget line.

### Tell the agent about it

`instructions/AGENTS.snippet.md` is a short section you may paste into `AGENTS.md`, `CLAUDE.md` or `GEMINI.md`.
It tells the agent to read the injected memory first, and not to write summaries itself.
The [RecallMem skill](../skills/recallmem/SKILL.md) guides agents through memory inspection, missing context, and setup.

### Project brief

After each summary is saved, a second LLM call merges the session summary into one brief per project. The brief has five sections:
`## Overall goal`, `## Current state`, `## Decisions` (with why), `## Open ideas` and `## Pitfalls`. It is stored in engram as one
`project_brief` observation (topic key `recallmem/project/<project>`), so each run replaces the previous brief.
Each saved brief is also written to `~/.local/state/recallmem/brief-<project>.md`. Engram reads only its newest rows, so
an older brief can be missing from them; the merge, `brief --seed` and inject then use the local copy instead of starting over.
Summaries tag notable items inline as `[decision]`, `[gotcha]`, `[bugfix]` or `[discovery]`; the brief maps
`[decision]` to Decisions, `[gotcha]` to Pitfalls and open `[discovery]` items to Open ideas.
The brief call uses the same privacy policy as the summary. If it fails, the summary is kept and the error goes to the log;
the session is still marked done.

Each brief bullet ends with a `(seen YYYY-MM-DD)` marker. The model refreshes the marker when the new input mentions an
item again; code adds today's marker to a bullet that has none. Code then drops a bullet outside `fade.brief_keep` whose
marker is older than `fade.brief_fade_days`. `recallmem brief` shows the markers; inject does not.

To start a brief for a project that already has summaries, run `recallmem brief --seed [--count N]`. It reads the last
`brief.seed_count` (default 20) session summaries in one LLM call and saves the result. When that input would go over
`llm.max_input_tokens`, the oldest summaries are left out and the log says how many were used.
With `--force`, summaries skipped as low value (agentmemory, "User asks") are used too, a newest summary that is too big is trimmed
after redaction (`llm.max_input_tokens` stays a hard cap), and a project with no summaries gets the starter brief
instead. `--force` never bypasses `privacy.remote_projects` or redaction, and it needs `--seed`.

Replies are read by their headings, not only the exact spelling: any heading level, bold lines, a trailing colon, any case
and common names (Goal, Project goal, Next Steps) are mapped to the canonical `## Overall goal` (brief) or `## Goal` and
`## Next steps` (summary). Title lines and trailing count lines such as `**Word count:** 249` are never saved. A reply that
lacks a required section (Overall goal for the brief; Goal and Next steps for the summary) is retried once with the exact
skeleton. If the retry also fails, nothing is saved, and both raw replies go to `~/.local/state/recallmem/last-bad-reply-<brief|summary>.md`;
the error names that file.

## First session in a new project

```text
 session start ─► project has memory? ── yes ──► normal inject
                        │ no (engram up, 0 memories, no brief)
                        ▼
                  denied before? ── yes ──► print nothing
                        │ no
                        ▼
      local LLM, allowed (see Privacy), or auto_allow_new?
             │ yes                                │ no
             ▼                                    ▼
   tell agent: memory starts now        agent asks you once per session:
   starter brief from README,           allow redacted summaries?
   AGENTS.md, CLAUDE.md (bg)            recallmem allow X | recallmem deny X
```


When engram has no memory for a project (no observations and no local brief), the first session gets a short
`## RecallMem` block instead of nothing. What it says depends on the endpoint:

- **Local `base_url`**: the session will be summarized locally.
- **Remote, project already allowed**: summaries go to the remote host, redacted.
- **Remote, project not listed**: the agent asks you once whether to send redacted summaries of this project to that host. Answer with:
  - `recallmem allow <project>` to list it in `privacy.remote_projects`. The config keeps its comments, the previous file goes to `config.toml.bak`, and `--dry-run` shows the change first.
  - `recallmem deny <project>` to record the refusal in `~/.local/state/recallmem/projects.json`. RecallMem stops asking and prints nothing new for that project. The config is not changed.

Until you decide, the question comes back at each session start, and the sessions are not summarized. `recallmem doctor`
lists the projects that were asked and are still undecided.

For an allowed project (local, or remote and listed), inject also starts a starter brief once, in the background. It reads
`README.md`, `AGENTS.md` and `CLAUDE.md` at the git root (or the working directory without one), up to 8000 bytes in all,
removes `<private>` spans, redacts the text like a summary, and saves it as the first project brief. Later summaries merge
into it. A project with none of those files gets no starter brief. If the brief fails (an LLM timeout or refusal), the
next session retries it, at most once an hour and three times in all; the brief is recorded as done only when it is saved.

`privacy.auto_allow_new = true` skips the question and lists the new project at once. The block says so and how to undo it
(`recallmem deny <project>`, and remove the name from `remote_projects`). This weakens the privacy gate, so use it only if
every new project on this machine may send redacted summaries to that endpoint. A denied project is still skipped.

## Checkpoints

A session that never ends cleanly still gets memory. The `PostToolUse` hook (after each tool call) and the `Stop` hook (after each turn) run `recallmem checkpoint --agent <a>`,
which takes a fast path with no LLM call and no engram call. It reads only the transcript lines added since the last checkpoint
and counts tool calls (Claude `tool_use` blocks, Codex `function_call` and `custom_tool_call` items). When `checkpoint.every_tools`
calls or `checkpoint.every_minutes` minutes have passed, and the new user and assistant text is at least `checkpoint.min_new_tokens`
(estimated), it starts `summarize-run --mode checkpoint` detached and returns.

A checkpoint sends the current session summary and the new slice only, and gets back an updated session summary in the same
sections. It saves that under the session's topic key, then merges the project brief as usual. The offset and the time move only
after a success, so a failed run is retried at the next trigger. A per-session lock file stops two runs at once; a lock older than
10 minutes is ignored. The state is in `~/.local/state/recallmem/sessions/<session id>.json`.

`SessionEnd` is incremental too: it sends only the transcript after the last checkpoint, merged into the session summary. A session
with no checkpoints is summarized from its whole transcript, as before. `done.json` still stops a second end summary.

## Commands

| Command | What it does |
|---|---|
| `recallmem init [--agent claude\|codex ...] [--seed N] [--dry-run]` | Sets up the config (only if missing), the hooks for each agent, runs doctor with `--no-llm`, and with `--seed N` seeds this folder's brief. |
| `recallmem checkpoint --agent claude\|codex\|antigravity\|omp\|pi` | PostToolUse, Stop and PreCompact hook. Reads hook JSON on stdin; returns at once, and starts a checkpoint detached when a threshold is reached. See [Checkpoints](#checkpoints). |
| `recallmem retry [--project P] [--dry-run] [--clear [--waiting]]` | Runs again, one at a time, each session whose last attempt failed and is not done, in the mode that failed. `--dry-run` lists them and makes no request. `--clear` drops the failed sessions from the queue for good (marks them done; `--waiting` also drops those waiting for allow). |
| `recallmem starter [--cwd DIR] [--yes]` | Builds the starter brief for this folder now. For an unlisted project on a remote endpoint it asks once (or takes `--yes`), runs `allow`, then builds. Without a terminal or `--yes` it prints the `allow` command and sends nothing. |
| `recallmem allow <project> [--dry-run]` | Lists the project in `privacy.remote_projects` with a text edit that keeps the comments. Backs up `config.toml` to `config.toml.bak` first and refuses a multi-line list. Marks the project allowed and summarizes, in the background, earlier sessions that waited for it. |
| `recallmem deny <project> [--dry-run]` | Records the refusal in `projects.json`, so RecallMem stops asking. The config is not changed. |
| `recallmem starter-run --project P --cwd DIR` | Internal: started detached by `inject` for a new allowed project. Builds the starter brief from the repo docs. |
| `recallmem catchup [--session ID]` | Internal: started detached by `inject`, at most every 10 minutes. Summarizes sessions that ended without their end event. |
| `recallmem sweep --agent antigravity --cwd DIR` | Internal: started detached by `inject` for Antigravity. Summarizes the folder's finished conversations. |
| `recallmem inject --agent claude\|codex` | Reads hook JSON on stdin and prints the last session and recent memory for the project, capped at 6000 bytes. Prints nothing if engram is down. |
| `recallmem show [--cwd DIR]` | Prints what inject would print for a directory, then a budget line on stderr. For humans; writes nothing. |
| `recallmem summarize --agent claude\|codex` | Reads hook JSON on stdin, starts `summarize-run` detached, returns at once. |
| `recallmem summarize-run ...` | Summarizes one session, saves it to engram, and updates the project brief. Normally run by `summarize`. Logs to `~/.local/state/recallmem/summarize.log`. |
| `recallmem brief [--cwd DIR] [--seed [--count N] [--force]]` | Prints the project brief (with its seen markers). `--seed` builds and saves a brief from the last `brief.seed_count` (default 20) session summaries, or N with `--count` (one LLM call). `--force` uses low-value summaries, trims an oversized newest one to fit, or falls back to the starter. |
| `recallmem doctor [--cwd DIR] [--no-llm] [--full]` | Checks the setup: config, engram, project, API key, the LLM endpoint, privacy, hooks and recent runs. The default output is short: one green row per group for the checks that passed, then each failure and each warning that needs action, with the fix; `--full` prints every check under group headings. Exits 1 if a check fails, in both modes. `--no-llm` skips the LLM request. |
| `recallmem sessions [--cwd DIR] [--all] [--limit N]` | Lists the sessions of claude, codex (also archived), omp, pi and antigravity for a folder (default: the current one), newest first, with date, size, session id and what is known about it. States: `saved` (engram has a `session_summary` row for it, read with a local GET of the project's newest 200 rows; a `:resume:N` suffix is ignored; or done with a checkpoint summary), `processed` (in `done.json` only: saved but outside engram's newest 200 rows, or skipped as too short or without a transcript, or cleared with `retry --clear`; the file cannot tell which), `waiting for allow`, `failed (recallmem retry)`, `checkpointed` (a checkpoint summary, not finished), `not seen` (no record anywhere) and `unknown` (engram was unreachable, or the session is older than the rows engram returns, so "not seen" or "processed" cannot be told; a footnote says which). Codex subagent threads are not sessions: they are left out and shown as `+N subagent`. Also counts sessions started in a subfolder, in a parent folder up to the git root, or under another case or Windows spelling, and labels them. `--all` prints one row per folder with counts per agent. Antigravity needs the `sqlite3` CLI; if it cannot be read that is said, not shown as 0. Reads metadata only, never message text; sends nothing and writes no state. |
| `recallmem instructions install\|uninstall\|status --agent claude\|codex\|antigravity\|omp\|pi [--dry-run]` | Adds, replaces or removes the marked block `<!-- recallmem:begin v1 ... recallmem:end -->` in the global rules file (`~/.claude/CLAUDE.md`, `~/.codex/AGENTS.md`, `~/.gemini/GEMINI.md`; omp and pi have none). Does not install the skill: that is `npx skills add jkapila/recallmem -g -s recallmem -a <claude-code|codex|antigravity|pi>` (omp: copy the SKILL.md by hand). `status` and `doctor` show the skill as "installed (skills CLI)" (a SKILL.md named recallmem, a file or link, in that agent's own skills folder; the lock file alone is not enough), "installed (old RecallMem copy...)" or "missing (...)"; `uninstall` also removes old managed copies. Refuses malformed markers, backs up to `<file>.recallmem.bak`, keeps CRLF, never touches a foreign skill. `init` runs it unless `--no-instructions`; `doctor` reports it. |
| `recallmem hooks install\|uninstall\|status --agent claude\|codex [--dry-run]` | Adds, removes or shows RecallMem's `SessionStart`, `Stop` and `SessionEnd` hook entries in `~/.claude/settings.json` or `~/.codex/hooks.json`. See [Register the hooks](#register-the-hooks). |
| `recallmem mcp` | Stdio MCP server (JSON-RPC, one message per line) with tools `rm_save {kind, key?, value, tags?, cwd?}`, `rm_forget {key, cwd?}` and `rm_status {cwd?}`: the same as `recallmem save`, `forget` and `status`, for the project of the server's working directory (or `cwd`). Register it by hand: Claude Code `claude mcp add -s user recallmem -- recallmem mcp`; Codex, in `~/.codex/config.toml`: `[mcp_servers.recallmem]` with `command = "recallmem"` and `args = ["mcp"]`. Nothing edits those configs for you. |
| `recallmem redact-check [--cwd DIR] [--file PATH]` | Runs redaction over the brief seed input for the project (or over a file) and prints the rule counts and, for each match, 20 characters of context with the match shown as `<rule>`. Never prints a value. For finding false positives. |

A session is saved once. Its id goes into `~/.local/state/recallmem/done.json`. If the LLM or engram fails,
the session is not marked, so a later run can try again. Each summary is saved under the topic key
`recallmem/session/<session id>`, so a retry updates the same memory.

Set `RECALLMEM_INNER=1` and every subcommand exits 0 at once. Set it in any agent session that a summarizer
starts, so that session's own hooks do not recurse.

## Check the setup

```text
 ~/.config/recallmem/config.toml          settings, remote_projects
 ~/.local/state/recallmem/
   last-inject-<agent>[-<project>].md     what the agent was given (the global file has a project comment line)
   summarize.log                          every summary, skip and error
   sessions/<id>.json                     per-session offsets, failures (retry)
   projects.json                          first-session asks, allow/deny
   brief-<project>.md                     local copy of the project brief
 engram (localhost:7437)                  summaries, briefs, other memories
```


`recallmem doctor [--cwd DIR] [--no-llm] [--full]` shows `✓` ok, `!` warning, `✗` failure. By default it is short: a green row per
group lists only the checks that passed, and every failure and every warning that needs action follows with its fix (repeated
warnings are grouped). `--full` prints every check under its group heading. Colour is used only on a terminal, and not with
`NO_COLOR` set or `TERM=dumb`. It exits 1 if any check fails, in both modes. The checks cover the config file, engram (`/health`), the project for the
directory, the API key source, the LLM endpoint, the privacy rule for remote endpoints, the agents' hook
files (read only) and the recent runs.

The router check sends one tiny request (`Reply with OK`, 5 tokens, 20 s timeout). `--no-llm` skips it.
The key value is never printed.

## Test

```sh
go test ./...
```

The tests use fixture transcripts in `testdata/` and fake LLM and engram servers. No real engram or LLM is needed.

## Not yet

Phase 3 (a local read-only viewer), the code map, the subscription-backed summarizer and the optional graph. See the phases in [SPEC.md](SPEC.md).
