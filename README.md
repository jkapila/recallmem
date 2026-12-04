# RecallMem

Local, low-token project memory for coding agents (Claude Code, Codex, Antigravity, oh-my-pi), built on [engram](https://github.com/Gentleman-Programming/engram).

At the start of a session, a coding agent knows what happened in the project before. RecallMem
summarizes finished sessions with a cheap LLM and saves the summaries to engram, which injects them at the
next session start. The main agent spends no tokens on memory.

Status: phase 1 (Claude Code and Codex CLI). See [SPEC.md](SPEC.md). Phase 1 is one Go binary, standard library only.

## Install

Requires Go 1.26 and a running engram server (default `http://localhost:7437`).

```sh
go install github.com/jkapila/recallmem@latest
# or from a clone:
go build -o recallmem .
```

## Config

`~/.config/recallmem/config.toml` (or `$XDG_CONFIG_HOME/recallmem/config.toml`). Every key is optional.
`config.example.toml` has two ready blocks, OpenRouter and a local llama.cpp server.

```toml
[llm]
base_url    = "http://localhost:8080/v1"   # any OpenAI-compatible endpoint
model       = "local"
api_key_env = ""                           # name of an env var holding the key; empty for none
api_key     = ""                           # optional key in this file, used only if the env var is unset
max_input_tokens  = 8000                   # hard cap on input per LLM call, about 4 characters per token
max_output_tokens = 600                    # cap on the reply (max_tokens); the brief uses at most 500

[summarize]
max_tokens = 8000                          # transcript budget, about 4 characters per token
```

`max_input_tokens` is enforced in code: the transcript is cut to the newest turns that fit, and any input still over the
ceiling is cut at its end. Each trim is logged. `max_output_tokens` is sent as `max_tokens` on every request.

Defaults: `base_url` `http://localhost:8080/v1` (llama.cpp, Ollama, LM Studio), model `local`, no key.
When `base_url` contains `openrouter.ai` and `api_key_env` is not set, `api_key_env` is `OPENROUTER_API_KEY`.

The key is read from the env var named by `api_key_env` when that var is set. Otherwise `api_key` is used.
A key in the file is stored in plain text. If it is set and the file is readable by other users, `summarize-run`
writes a warning to `~/.local/state/recallmem/summarize.log`. Run `chmod 600` on the file. RecallMem does not refuse to run.
`RECALLMEM_CONFIG` picks another file. `ENGRAM_URL` points at an engram that is not on `localhost:7437`.

## Privacy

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

- `remote_projects`: the engram projects that may use a remote `base_url`. Empty (the default) means no project may.
- `redact`: default `true`. It cannot be turned off for a remote endpoint.

**Fail closed.** For a remote endpoint, a session is skipped (no LLM call, not marked done, so it can be summarized later) when:

- its project is not in `remote_projects`, or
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
```

`install` adds a `SessionStart` entry (`inject`) and a `SessionEnd` entry (`summarize`) that run this binary by its absolute
path. Add `--dry-run` to print the resulting JSON without writing anything. The rules:

- Every other key and every other hook entry is kept. Running `install` twice adds nothing.
- Before a change, the file is copied to `<file>.recallmem.bak` (only the latest copy is kept).
- A file that is not one JSON object is refused and left unchanged. A missing file is created with only the hooks.
- Codex asks you to trust new hooks: run `codex` once interactively and accept them. `install --agent codex` prints this, and
  the optional `enabled = false` line for engram's own plugin.

`SessionStart` runs `inject`, which prints the session-start text to stdout. `SessionEnd` runs `summarize`,
which starts a detached `summarize-run` and returns at once, so ending a session never waits on the LLM.
`hooks/claude.json` and `hooks/codex.json` show the entries that `install` writes, with a placeholder path. For a step-by-step live test, see [INSTALL-codex.md](INSTALL-codex.md).

### What inject prints

Inject prints at most 6000 bytes, in this order:

1. `## Project brief`: the project brief, cut to 1500 bytes (see below).
2. `## Last session`: the Goal and Next steps text of the newest `session_summary` for the project, each cut to 1200 bytes.
3. `## Recent memory`: the 15 newest observation titles for the project, one line each: `- [type] title (YYYY-MM-DD)`.

Over the 6000-byte cap, recent titles are dropped first. Summary and brief titles are never listed under Recent memory.
A section that is cut ends with `(trimmed)` at the cut, so the agent can see that something is missing.

If engram is down, or the project has nothing, inject prints nothing and exits 0.
Every inject also writes exactly what it printed to `~/.local/state/recallmem/last-inject-<agent>.md`.

To see what a session would get, run `recallmem show [--cwd DIR]` (default: the current directory). It
prints the same text as inject, does not write the last-inject file, and exits 1 with a message if engram is down.
After the text, `show` writes one line to stderr, for example `~412 tokens (1650 bytes) injected; dropped: 3 recent titles`
or `dropped: none`. Inject prints only the context, with no budget line.

### Tell the agent about it

`instructions/AGENTS.snippet.md` is a short section you may paste into `AGENTS.md`, `CLAUDE.md` or `GEMINI.md`.
It tells the agent to read the injected memory first, and not to write summaries itself.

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

To start a brief for a project that already has summaries, run `recallmem brief --seed`. It reads the last 10 session summaries
in one LLM call and saves the result.

## Commands

| Command | What it does |
|---|---|
| `recallmem inject --agent claude\|codex` | Reads hook JSON on stdin and prints the last session and recent memory for the project, capped at 6000 bytes. Prints nothing if engram is down. |
| `recallmem show [--cwd DIR]` | Prints what inject would print for a directory, then a budget line on stderr. For humans; writes nothing. |
| `recallmem summarize --agent claude\|codex` | Reads hook JSON on stdin, starts `summarize-run` detached, returns at once. |
| `recallmem summarize-run ...` | Summarizes one session, saves it to engram, and updates the project brief. Normally run by `summarize`. Logs to `~/.local/state/recallmem/summarize.log`. |
| `recallmem brief [--cwd DIR] [--seed]` | Prints the project brief. `--seed` builds and saves a first brief from the last 10 session summaries (one LLM call). |
| `recallmem doctor [--cwd DIR] [--no-llm]` | Checks the setup: config, engram, project, API key, the LLM endpoint, privacy, hooks and recent runs. One line per check; exits 1 if a check fails. `--no-llm` skips the LLM request. |
| `recallmem hooks install\|uninstall\|status --agent claude\|codex [--dry-run]` | Adds, removes or shows RecallMem's `SessionStart` and `SessionEnd` hook entries in `~/.claude/settings.json` or `~/.codex/hooks.json`. See [Register the hooks](#register-the-hooks). |
| `recallmem redact-check [--cwd DIR] [--file PATH]` | Runs redaction over the brief seed input for the project (or over a file) and prints the rule counts and, for each match, 20 characters of context with the match shown as `<rule>`. Never prints a value. For finding false positives. |

A session is saved once. Its id goes into `~/.local/state/recallmem/done.json`. If the LLM or engram fails,
the session is not marked, so a later run can try again. Each summary is saved under the topic key
`recallmem/session/<session id>`, so a retry updates the same memory.

Set `RECALLMEM_INNER=1` and every subcommand exits 0 at once. Set it in any agent session that a summarizer
starts, so that session's own hooks do not recurse.

## Check the setup

`recallmem doctor [--cwd DIR] [--no-llm]` prints one line per check: `✓` ok, `!` warning, `✗` failure.
It exits 1 if any check fails. The checks cover the config file, engram (`/health`), the project for the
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

Antigravity, omp, the session-start sweep, a `recallmem install` command, and the subscription-backed
summarizer are later phases. See [SPEC.md](SPEC.md).
