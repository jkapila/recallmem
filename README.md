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

```toml
[llm]
base_url    = "http://localhost:8080/v1"   # any OpenAI-compatible endpoint
model       = "local"
api_key_env = ""                           # name of an env var holding the key; empty for none

[summarize]
max_tokens = 8000                          # transcript budget, about 4 characters per token
```

Defaults: `base_url` `http://localhost:8080/v1` (llama.cpp, Ollama, LM Studio), model `local`, no key.
`RECALLMEM_CONFIG` picks another file. `ENGRAM_URL` points at an engram that is not on `localhost:7437`.

## Privacy

Summaries are made from the transcript's user and assistant text, which can contain code, paths and
secrets. **A remote `base_url` (for example OpenRouter) sends those transcripts off this machine.**
Keep the default local endpoint if that is not acceptable. RecallMem does not redact anything.

## Register the hooks

The files in `hooks/` are examples. Nothing is installed for you.

- Claude Code: merge `hooks/claude.json` into `~/.claude/settings.json` (or a project's `.claude/settings.json`).
- Codex CLI: `hooks/codex.json` has the same shape. The Codex hook file format is not checked yet; confirm it
  against the Codex docs, and trust the hook as Codex requires, before relying on it.

`SessionStart` runs `inject`, which prints the engram context to stdout. `SessionEnd` runs `summarize`,
which starts a detached `summarize-run` and returns at once, so ending a session never waits on the LLM.

## Commands

| Command | What it does |
|---|---|
| `recallmem inject --agent claude\|codex` | Reads hook JSON on stdin and prints engram's compact context for the project, capped at 6000 bytes. Prints nothing if engram is down. |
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
