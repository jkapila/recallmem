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

[summarize]
max_tokens = 8000                          # transcript budget, about 4 characters per token
```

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

Before the LLM call, RecallMem masks secrets and PII in every turn. Each match becomes `[REDACTED:<rule>]`:

1. **Env values**: the value of any env var whose name contains KEY, TOKEN, SECRET, PASSWORD, PASSWD, CREDENTIAL, AUTH, BEARER or PRIVATE, when the value is at least 8 characters.
2. **Patterns**: provider keys (OpenAI, OpenRouter, Anthropic, GitHub, AWS, Google, Slack, Stripe), JWTs, `Bearer` and `Authorization:` values, PEM private keys, `key/token/secret/password = "value"` assignments (the name stays), passwords in URLs, email addresses and international phone numbers.
3. **High-entropy tokens**: a 32+ character random-looking token. Git SHAs, UUIDs, file paths and plain words are not masked.

Redaction is a best effort, not a guarantee. Set `redact = true` (the default) for a local model too, and do not paste secrets into agent sessions.

Config (`[privacy]`):

- `remote_projects`: the engram projects that may use a remote `base_url`. Empty (the default) means no project may.
- `redact`: default `true`. It cannot be turned off for a remote endpoint.

**Fail closed.** For a remote endpoint, a session is skipped (no LLM call, not marked done, so it can be summarized later) when:

- its project is not in `remote_projects`, or
- redaction found a PEM private key or a high-entropy token, since a secret may have been missed.

The reason goes to `~/.local/state/recallmem/summarize.log`, with one line per session that counts the hits per rule (no values).
A local `base_url` (`localhost`, `127.0.0.1` or `::1`) is never skipped.

## Register the hooks

The files in `hooks/` are examples. Nothing is installed for you.

- Claude Code: merge `hooks/claude.json` into `~/.claude/settings.json` (or a project's `.claude/settings.json`).
- Codex CLI: merge `hooks/codex.json` into `~/.codex/hooks.json`, appending to any arrays that already exist.
  Codex asks you to trust new hooks. For a step-by-step live test, see [INSTALL-codex.md](INSTALL-codex.md).

`SessionStart` runs `inject`, which prints the session-start text to stdout. `SessionEnd` runs `summarize`,
which starts a detached `summarize-run` and returns at once, so ending a session never waits on the LLM.

### What inject prints

Inject prints at most 6000 bytes, in this order:

1. `## Last session`: the Goal and Next steps text of the newest `session_summary` for the project, each cut to 1200 bytes.
2. `## Recent memory`: the 15 newest observation titles for the project, one line each: `- [type] title (YYYY-MM-DD)`.

If engram is down, or the project has nothing, inject prints nothing and exits 0.
Every inject also writes exactly what it printed to `~/.local/state/recallmem/last-inject-<agent>.md`.

To see what a session would get, run `recallmem show [--cwd DIR]` (default: the current directory). It
prints the same text as inject, does not write the last-inject file, and exits 1 with a message if engram is down.

### Tell the agent about it

`instructions/AGENTS.snippet.md` is a short section you may paste into `AGENTS.md`, `CLAUDE.md` or `GEMINI.md`.
It tells the agent to read the injected memory first, and not to write summaries itself.

## Commands

| Command | What it does |
|---|---|
| `recallmem inject --agent claude\|codex` | Reads hook JSON on stdin and prints the last session and recent memory for the project, capped at 6000 bytes. Prints nothing if engram is down. |
| `recallmem show [--cwd DIR]` | Prints what inject would print for a directory. For humans; writes nothing. |
| `recallmem summarize --agent claude\|codex` | Reads hook JSON on stdin, starts `summarize-run` detached, returns at once. |
| `recallmem summarize-run ...` | Summarizes one session and saves it to engram. Normally run by `summarize`. Logs to `~/.local/state/recallmem/summarize.log`. |

A session is saved once. Its id goes into `~/.local/state/recallmem/done.json`. If the LLM or engram fails,
the session is not marked, so a later run can try again. Each summary is saved under the topic key
`recallmem/session/<session id>`, so a retry updates the same memory.

Set `RECALLMEM_INNER=1` and every subcommand exits 0 at once. Set it in any agent session that a summarizer
starts, so that session's own hooks do not recurse.

## Test

```sh
go test ./...
```

The tests use fixture transcripts in `testdata/` and fake LLM and engram servers. No real engram or LLM is needed.

## Not yet

Antigravity, omp, the session-start sweep, a `recallmem install` command, and the subscription-backed
summarizer are later phases. See [SPEC.md](SPEC.md).
