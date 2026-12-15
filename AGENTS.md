# RecallMem

RecallMem gives coding agents project memory by summarizing sessions into engram.
At session start it injects a project brief, last-session handoff, and recent titles.
It is one Go binary, built with the standard library only.

## Layout

The program is cmd/recallmem/main.go; the code is in internal/ packages. The root package
(embed.go) only embeds config.example.toml and extensions/, because go:embed cannot reach a parent directory.

- internal/cli: subcommand dispatch (cli.go); init.go, doctor.go, sessions.go, allow.go (allow and deny), redactcheck.go.
- internal/color: ANSI codes and the rule for when CLI output may use them.
- internal/summarize: summarize.go reads sessions and applies privacy; checkpoint.go handles rolling summaries; retry.go tracks failed runs; sweep.go finds finished Antigravity conversations using the sqlite3 CLI in read-only mode.
- internal/inject: inject.go builds session-start context, implements show, and writes last-inject snapshots; gitline.go adds the local "Repo now" git block; firstrun.go writes the new-project block.
- internal/brief: brief.go merges and seeds project briefs; fade.go ages memory; starter.go builds the first brief from repo docs.
- internal/llm: llm.go calls the model; sections.go validates reply headings.
- internal/redact: masks secrets and PII.
- internal/transcripts: reads Claude/Codex (transcript.go), Antigravity and omp/pi session files; strips private spans; history.go picks the exact-folder sessions sent to a remote LLM, sessions_all.go lists every session for `sessions` (never use it to pick text to send).
- internal/hooks: hooks.go, antigravity.go, extension.go install integrations.
- internal/agents: agent names and hook input decoding.
- internal/store: the Store interface and its only implementation, engram over HTTP.
- internal/config: parses settings; remote.go edits privacy.remote_projects; write.go writes files atomically.
- internal/state: done.json, projects.json, and detached runs (detach_*.go handles platforms).
- internal/textcut: string truncation.
- Assets: hooks/ contains hook examples; extensions/ contains embedded TypeScript adapters.
- Guidance: instructions/ contains the agent snippet; docs/ contains design and installation docs.
- Tests: tests that drive subcommands are in internal/cli; unit tests sit beside their package; testdata/ stays at the root.

Revert any machine change made around RecallMem: [docs/REVERT.md](docs/REVERT.md).
Read [docs/SPEC.md](docs/SPEC.md) for design decisions and implementation phases.
Read [docs/STATUS.md](docs/STATUS.md) for the current state, open items in order, and working rules.
Read [docs/INSTALL-codex.md](docs/INSTALL-codex.md) for the manual Codex setup test.
Use [skills/recallmem/SKILL.md](skills/recallmem/SKILL.md) for user-facing memory and setup questions.

## Commands

Run from the repository root; Go 1.26 is required by go.mod.

```sh
go test ./...
gofmt -l .
go vet ./...
GOOS=windows go vet ./...
```

Build to a disposable scratch directory, then remove it:

```sh
scratch_dir=$(mktemp -d "$PWD/.recallmem-build.XXXXXX")
go build -o "$scratch_dir/recallmem" ./cmd/recallmem
rm -r "$scratch_dir"
```

## Hard rules

- Use the Go standard library only; do not add module dependencies.
- Keep operation local only by default: local engram and a local LLM endpoint.
- Remote LLM use is explicit opt-in through privacy.remote_projects; never broaden it silently.
- Privacy fails closed: an unlisted project must never send text to a remote LLM.
- Force redaction for remote endpoints; an unterminated PEM key must skip the remote call.
- Strip <private> spans before processing; an unclosed tag hides the rest of that turn.
- Send only user and assistant text; exclude tool calls, tool results, and reasoning.
- Log redaction rule names and counts, never secret values.
- Hook entry points must never block or fail an agent: return exit 0 on errors.
- Keep hook timeouts short: inject registrations use 10 seconds; checkpoint and summarize use 5.
- Keep LLM work detached from hooks; the checkpoint fast path must not call the LLM or engram.
- Preserve RECALLMEM_INNER=1 as the recursion guard that exits immediately.
- Preserve unrelated hook/config entries; keep installer backups and idempotence.
- Refuse malformed installer inputs instead of overwriting user configuration.
- Tests that use home paths must set HOME and USERPROFILE to a temporary directory.
- Isolate XDG paths and RecallMem config/state overrides when tests use them.
- Never let tests touch the real ~/.codex, ~/.claude, ~/.gemini, ~/.omp, ~/.pi, or ~/.local/bin.
- Use fixture transcripts and fake HTTP servers; tests must not need live LLM or engram services.
- Never move or rename hooks/, extensions/, instructions/, testdata/, or config.example.toml.
- The test binary of a package that checks installed hooks must have "recallmem" in the hook command (see internal/cli/e2e_test.go).
- Preserve go:embed paths for config.example.toml and the TypeScript extensions.
- Preserve atomic state writes and session topic keys so retries do not duplicate memory.
- Never push. Do not stage or commit changes unless the user explicitly authorizes them.
