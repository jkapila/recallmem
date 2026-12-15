# RecallMem: spec

Status: phase 1 built, phase 2 in progress (2026-12-04).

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

## Agents

Claude Code, Codex CLI, Antigravity CLI (`agy`), oh-my-pi (`omp`), pi (phase 2). Later: OpenCode.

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
                       5 merge the summary into the project brief (second LLM call, one per project)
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

Optional `fallback_models = ["a", "b"]` lists models tried in order, with the same `base_url` and key, when `model` fails with a network error, HTTP 404, 408, 429 or 5xx, or no usable reply (after the skeleton retry). HTTP 400, 401 and 403 do not fall back. The privacy gate runs once before any call and is unchanged. Each fallback is logged by model name and reason.

Local is the default. A remote endpoint sends transcripts off the machine, so the README states this plainly.

### Privacy

Transcript text is redacted before trimming and before the LLM call (layers: env values, pattern rules, high-entropy tokens; rule names are logged, never values). Config `[privacy]`: `remote_projects` is the allow-list for a non-local `base_url`; `redact` is on by default and forced on for a remote endpoint. A remote endpoint skips a session (not marked done) when the project is not allowed (listed, or under a listed folder; see REFERENCE, Privacy), or when an unterminated PEM private key (BEGIN with no END) is found after redaction. A complete PEM block or an entropy token is masked and sent like any other match. Local means `localhost`, `127.0.0.1` or `::1`.

A session skipped only because its project is not allowed is recorded in its session state file as `waiting_allow` (the project name; no conversation text). `retry` summarizes it once the project is allowed or the endpoint is local, and until then leaves it waiting without counting it as a failure. `recallmem allow P` starts that retry detached; `deny` leaves the sessions waiting, never sent.

Config `[privacy]` and the `<private>` tags: text between `<private>` and `</private>` is removed from the transcript before
redaction and is never sent or stored. An unclosed tag hides to the end of its turn.

### Limits

Every LLM call has a hard input ceiling (`llm.max_input_tokens`, default 8000) and a reply ceiling sent as `max_tokens`
(`llm.max_output_tokens`, default 2000 for a session summary; `llm.brief_max_output_tokens`, default 1000, for the brief).
Input over the ceiling is cut and logged. Every size and window is a config key with a default; the full list is in README.md.

### Checkpoints

A Stop hook runs `recallmem checkpoint --agent <a>` after each turn. Fast path, no LLM: read the transcript lines since the
per-session offset (`<state>/recallmem/sessions/<id>.json`), count tool calls (Claude `tool_use` blocks; Codex `function_call`
and `custom_tool_call` items), and estimate the new user and assistant text after private-tag stripping (4 characters per token).
When `checkpoint.every_tools` or `checkpoint.every_minutes` is reached and the text is at least `checkpoint.min_new_tokens`,
re-exec `summarize-run --mode checkpoint` detached. The checkpoint sends the current session summary and the new slice only,
and upserts the updated summary under `recallmem/session/<id>`. The offset and time move only after success. A per-session lock
file blocks a second run; a lock older than 10 minutes is ignored. SessionEnd sends only the slice after the last checkpoint.

A session that ends without its end event (terminal closed, process killed, crash) keeps its checkpoints. At session start,
`inject` starts `recallmem catchup` detached, at most once per 10 minutes (`<state>/catchup.json`, one lock). It runs the normal
end summary (`runRecorded`, mode end; at most 5 sessions, oldest first) for session state files that are not done, have no
`last_error` (retry's) or `waiting_allow` (allow's), are not the starting session, and whose transcript was last written 30 or
more minutes ago. Antigravity is left to the sweep. Only sessions with a state file are found; old privacy-skipped Codex sessions
with no marker are not rediscovered (no folder scanning).

### Fading

Recent memory leaves out rows older than `fade.recent_max_age_days`. Each brief bullet carries `(seen YYYY-MM-DD)`. The model
refreshes the date for items the new input mentions again; code adds today's date where it is missing and drops bullets outside
`fade.brief_keep` whose date is older than `fade.brief_fade_days`. Inject strips the markers.

### Summary format

Goal, Investigated, Learned, Accomplished, Next steps, Relevant files. The model tags notable items inline as `[decision]`,
`[gotcha]`, `[bugfix]` or `[discovery]`, and the brief maps them to its sections. One memory per topic key: update it, do not add duplicates.

## Lessons from claude-mem and agentmemory

What we took:

- One LLM call per finished session, not per tool use. The main agent pays nothing for memory.
- Memory is written at session end and read once at session start.
- Injected text has a fixed budget, and every cut is visible (`(trimmed)`, the budget line).
- One memory per topic key, so a retry updates it instead of adding a duplicate.
- Local by default, with a remote endpoint behind an explicit allow-list.

What we avoid:

- Per-tool-use LLM calls.
- Per-turn work or per-turn injection.
- No spend cap: every call has a hard input and output ceiling.
- Silent drops: anything cut from the output or the input is marked and logged.

## Phases

1. **Phase 1 (done).** Summarize and inject for Claude Code and Codex: engram writer, state files, project brief, fading,
   checkpoints, redaction and privacy, `init`, `doctor`, `brief`, `show`, and hooks for claude and codex.
2. **Phase 2 (in progress).** Antigravity (session-start sweep over its conversation list, reading transcript.jsonl), omp and pi
   (TypeScript extensions that call the binary), `retry`, PostToolUse checkpoints, and the first session in a new project: a block when engram has no memory, the allow and deny questions for a remote endpoint, `privacy.auto_allow_new`, and a starter brief from the repo docs.
3. **Phase 3: viewer.** `recallmem view`, a read-only web page on 127.0.0.1 only, no auth, served by the binary (net/http and one
   embedded HTML file). Per project: brief, session summaries over time, recent memory, last-inject files, log, retry queue.
   Not built yet. A TUI is the alternative to judge once the viewer exists.
4. **Phase 4: code map** (the graphify part). A fast local index of symbols and references, so agents search less. Inject a
   short map of recently touched files; answer the rest on demand through a CLI or MCP tool.
5. **Phase 5: subscription-backed summarizer.** A `cli` provider that runs an installed agent headless with the user's own
   subscription (`claude -p --model haiku`, `codex exec`, and `agy` if it has a headless mode). Must set `RECALLMEM_INNER=1`
   and respect each tool's rate limits and terms.
6. **Phase 6: optional graph** over memories and code, only if phase 4 shows the need.

### Code map open question (phase 4): parsing without breaking "one portable binary"

- go-tree-sitter needs cgo, which makes cross-platform release builds harder.
- Options to evaluate: a pure-Go tree-sitter port, Go's own `go/ast` plus per-language grammars, or a ctags-style fast symbol pass first, with full AST later.
- If pure Go falls short: ship a Rust helper binary (tree-sitter in Rust, or ast-grep, MIT) that the Go binary calls. Two static binaries, each built without cgo pain.
- Compare against tools already in use (graphify, code-review-graph) on speed and token cost before building.

## Open questions

Answered in phase 1 research (2026-12-04). Sources: engram 3.7.2 binary (`engram mcp --tools=all` tools/list, read-only), the plugin scripts in `~/.claude/plugins/cache/engram/engram/0.1.28/scripts/`, and the upstream DOCS.md and README fetched from GitHub. "Verified" means checked against the live server on :7437 with GET only. Nothing here was checked by writing to the user's engram.

- **Antigravity conversation SQLite schema.** Not checked (phase 2).
- **`engram setup pi`: hooks or MCP only? Works for omp?** Not checked (phase 2).
- **Does `/observations/passive` call an LLM?** No. DOCS.md: "Scan submitted text and persist only structured learnings recognized by the parser. General or raw text is not saved." The MCP description says it looks for `## Key Learnings:` sections and saves numbered or bulleted items. The binary has no LLM provider strings (no openai, anthropic or ollama). The only LLM use is `conflicts scan --semantic` and `/conflicts/scan`, which need `ENGRAM_AGENT_CLI`. So passive cannot write a summary for us; RecallMem must call the summarizer itself.
- **Endpoints for compact context.** Verified: `GET /context?project=P&compact=1&pinned=20&max_bytes=6000` returns HTTP 200 with JSON `{"context": "..."}`. For an unknown project it returns a JSON body that lists `available_projects` (checked), so inject must treat a non-200 or a missing `context` key as "print nothing".
- **Endpoint for saving an observation.** `POST /observations`, body `{session_id, type, title, content, project?, scope?, topic_key?}` (DOCS.md, Observations). Not verified by a write. Empty title or content returns 400.
- **Upsert by topic key.** The MCP `mem_save` doc says: with `topic_key`, it "upserts the latest observation in the same project + scope + topic_key" and increments `revision_count`. The HTTP body accepts `topic_key`. Not verified by a write.
- **Session summary over HTTP.** There is no dedicated HTTP route. `mem_session_summary` is MCP only. Options: `POST /observations` with `type: "session_summary"` (unverified whether the type is accepted over HTTP), or `POST /sessions/{id}/end` with `{summary}` (documented, but it closes the session, which we do not want for a session that may be resumed). **Decision:** use `POST /observations` with `type: "session_summary"` and `topic_key: "recallmem/session/<session_id>"`, so a retry upserts the same memory. Unverified until the first real write.
- **Session registration.** `POST /sessions` with `{id, project, directory, ownership_mode, resume}` (documented). Unverified. Probably required before an observation with that `session_id` is accepted. We pass `resume: true` so an already-ended session does not return 409.
- **Project name from cwd.** The scripts call the server: `GET /project/current?cwd=<cwd>` (`_helpers.sh`). Verified: `/mnt/d/Programs/mltreelib` gives `mltreelib` with source `config`. `/mnt/d/Programs/RecallMem` gives `recallmem` with source `git_root`. The documented order is: (1) nearest `.engram/config.json` `project_name`, (2) git `origin` remote repo name, (3) git root basename when there is no origin, (4) the single git child, (5) several git children is an error, (6) basename of cwd. Git detection stores a binding in the repo's git metadata so the name survives remote renames. **Decision:** RecallMem asks engram for the project and does not re-implement the rule. If engram is down, inject prints nothing and summarize-run does not mark the session done, so a later run can retry.
- **Hook timeouts.** Not checked this step. The plugin's default engram HTTP timeout is 3 s (`ENGRAM_HOOK_MAX_TIME`). The Claude SessionEnd hook is also synchronous in the plugin, so `summarize` must return at once by re-execing a detached `summarize-run`.

## Rules block and skill (slice B6/B7)
Agents ignore a memory tool nobody tells them about, so `recallmem instructions install` puts a short marked block (`instructions/recallmem.block.md`) in each agent's global rules file (the `recallmem` skill comes from the skills.sh CLI, not from this command). Global files only; marker rules: none -> append, one begin before one end -> replace, anything else -> refuse and write nothing. A skill RecallMem did not write (foreign file or symlink) is left alone. The skill description is the trigger: it fires at session start and whenever the user states a decision, fact or rule change.
