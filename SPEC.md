# RecallMem: spec

Status: draft, 2026-12-04. Nothing is built yet.

## Goal

At the start of a session, any coding agent knows what is happening in the project. Nothing more.

- Local only. One portable Go binary. No Node, no Docker, no cloud account.
- The main agent spends no tokens on memory. A separate, cheap LLM writes the summaries.
- About 1-2k tokens are injected at session start.
- Open source.

## Non-goals

- A new memory store. Engram (Go, brew, SQLite + FTS, HTTP API on :7437) already stores, searches and injects. RecallMem writes into engram.
- Orchestration, review gates, personas, delegation rules (the heavy parts of gentle-ai).
- A graph in phase 1.

## Agents (phase 1)

Claude Code, Codex CLI, Antigravity CLI (`agy`), oh-my-pi (`omp`). Later: pi, OpenCode.

Hook surface, from local binaries, config and bundled docs (web docs not yet checked):

| | Claude Code | Codex | Antigravity | omp / pi |
|---|---|---|---|---|
| Session start | SessionStart | SessionStart | SessionStart | `session_start`, `before_agent_start` |
| Session end | SessionEnd | SessionEnd, Stop | none (Stop fires every turn) | `session_shutdown` |
| Compaction | PreCompact / PostCompact | PreCompact / PostCompact | none | `session_before_compact` / `session_compact` |
| Inject | stdout | stdout -> additionalContext | stdout JSON `injectSteps` | extension return value |
| Session id field | `session_id` | `session_id` | `conversationId` | `ctx` |
| Transcript | `~/.claude/projects/<cwd>/<id>.jsonl` | `~/.codex/sessions/Y/M/D/rollout-*.jsonl` | `~/.gemini/antigravity-cli/conversations/<id>.db` (SQLite, schema unknown) | `~/.omp/agent/sessions/<cwd>/*.jsonl` |
| Install | settings.json or plugin | hooks.json + trust hash in config.toml | `~/.gemini/config/hooks.json` | `extensions:` in `~/.omp/agent/config.yml` (TS) |

Already installed, to replace after RecallMem works: gentle-ai-engram plugin in Antigravity, agentmemory extension in omp.

## Design

```
session end hook ──► recallmem summarize --agent <a>   (reads hook JSON on stdin)
                       1 find the transcript
                       2 keep the tail, trim to a token budget (default 8k)
                       3 call the summarizer LLM (OpenAI-compatible)
                       4 upsert into engram by topic key (no duplicates)
session start hook ─► recallmem inject --agent <a>
                       1 sweep: summarize unsummarized sessions (needed for Antigravity)
                       2 GET engram context for the project, cap to ~1.5k tokens
                       3 print in the agent's inject format
```

- One binary, one adapter per agent: parse its stdin JSON, find its transcript, print its inject format.
- omp/pi get a thin TS extension (~30 lines) that calls the binary. omp and pi import different packages, so possibly two files.
- Summaries run detached from the session-end hook, so ending a session never waits on the LLM.
- Idempotent: a session id is summarized once; a state file records what is done.

### Summarizer LLM

Any OpenAI-compatible endpoint, set in one config file:

```toml
[llm]
base_url = "http://localhost:8080/v1"   # llama.cpp server, Ollama, LM Studio, or https://openrouter.ai/api/v1
model    = "qwen3-4b-instruct"
api_key_env = "OPENROUTER_API_KEY"      # empty for local
```

Local is the default. A remote endpoint sends transcripts off the machine, so the README states this plainly.

### Summary format (borrowed from gentle-ai/engram)

Goal, Instructions, Discoveries, Accomplished, Next steps, Relevant files. One memory per topic key: update it, do not add duplicates.

## Phases

1. **Summarize + inject** for Claude Code and Codex. Config, OpenAI-compatible client, engram writer, state file, `recallmem install <agent>`.
2. **Antigravity + omp.** Session-start sweep for Antigravity (read its SQLite), TS extension for omp. Remove the gentle-ai-engram and agentmemory hooks they replace.
3. **Code map** (the graphify part). A fast local index of symbols and references so agents search less. Inject only a short map of the files touched recently; answer the rest on demand through a CLI or MCP tool.
4. **Subscription-backed summarizer.** A `cli` provider that runs an installed agent headless with the user's own subscription: `claude -p --model haiku`, `codex exec`, and `agy` if it has a headless mode. Must set a guard env var (`RECALLMEM_INNER=1`) so the inner session's own hooks do not recurse, and must respect each tool's rate limits and terms.
5. **Optional graph** over memories and code, only if phase 3 shows the need.

### Phase 3 open question: parsing without breaking "one portable binary"

- go-tree-sitter needs cgo, which makes cross-platform release builds harder.
- Options to evaluate: a pure-Go tree-sitter port, Go's own `go/ast` plus per-language grammars, or a ctags-style fast symbol pass first, with full AST later.
- If pure Go falls short: ship a Rust helper binary (tree-sitter in Rust, or ast-grep, MIT) that the Go binary calls. Two static binaries, each built without cgo pain.
- Compare against tools already in use (graphify, code-review-graph) on speed and token cost before building.

## Open questions

- Antigravity conversation SQLite schema.
- Does `engram setup pi` install hooks or MCP only? Does it work for omp?
- Does engram's passive-capture endpoint already call an LLM? If so, reuse it.
- Exact engram HTTP endpoints for upsert by topic key and for compact context.
- Hook timeouts: Antigravity hooks are synchronous with a 30s default, so the sweep must run detached.
