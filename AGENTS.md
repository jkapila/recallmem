# RecallMem

RecallMem gives coding agents project memory by summarizing sessions into engram.
At session start it injects a project brief, last-session handoff, and recent titles.
It is one Go binary, built with the standard library only.

## Layout

Keep all Go files as package main at the repository root.
There is no second package requiring cmd/ or internal/.

- Hook entry points: main.go dispatches; hook.go decodes input; checkpoint.go handles rolling summaries.
- Summarize: summarize.go reads sessions, applies privacy, and launches detached workers; detach_*.go handles platforms.
- Inject: inject.go builds session-start context, implements show, and writes last-inject snapshots; gitline.go adds the local "Repo now" git block.
- Brief: brief.go merges and seeds project briefs; fade.go ages memory; sections.go validates reply headings.
- First session: firstrun.go writes the new-project block and projects.json; starter.go builds the brief from repo docs; allow.go runs allow and deny and edits config.toml.
- Redaction: redact.go masks secrets and PII; redactcheck.go inspects hits; transcript.go strips private spans.
- Installer: init.go creates config and coordinates setup; hooks.go, antigravity.go, extension.go install integrations.
- Agents' transcript readers: transcript.go reads Claude/Codex; antigravity.go reads Antigravity; extension.go reads omp/pi.
- Sweep: sweep.go finds finished Antigravity conversations using the sqlite3 CLI in read-only mode.
- Support: config.go parses settings; engram.go calls HTTP; llm.go calls the model; state.go and retry.go track runs.
- Diagnostics: doctor.go checks config, services, privacy, hooks, and recent runs.
- Assets: hooks/ contains hook examples; extensions/ contains embedded TypeScript adapters.
- Guidance: instructions/ contains the agent snippet; docs/ contains design and installation docs.
- Tests: *_test.go sits beside code; testdata/ holds transcript fixtures.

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
go build -o "$scratch_dir/recallmem" .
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
- Never move or rename Go files, hooks/, extensions/, instructions/, or testdata/.
- Preserve go:embed paths for config.example.toml and the TypeScript extensions.
- Preserve atomic state writes and session topic keys so retries do not duplicate memory.
- Never push. Do not stage or commit changes unless the user explicitly authorizes them.
