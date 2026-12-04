# Status

Snapshot for any agent (Claude, Codex, Antigravity) picking up this repo. Updated 2026-12-04.

## Current state

- Go, standard library only, one binary (`package main` at the repo root).
- Local commits on `main`. Nothing is pushed. The user pushes.
- Install after changes: `go build -o ~/.local/bin/recallmem .` from the repo root.
- Tests: 194 top-level, all pass. Run `go test ./...` outside the Codex sandbox (httptest is blocked there).

Phases (docs/SPEC.md):
- Phase 1 done: summarize, inject, brief, doctor, redaction, checkpoints, fading, init, Claude and Codex hooks.
- Phase 2 done: Antigravity sweep, omp, pi, retry, PostToolUse checkpoints, first-session ask/allow/deny with starter brief, "Repo now" git block, shrunk-transcript fix.
- Phase 3 planned: `recallmem view`, a read-only page on 127.0.0.1. Then code map, subscription summarizer, optional graph.

Live tests:
- Codex: inject works. Summary failed with 401 when the shell lacked OPENROUTER_API_KEY. The key is in ~/.zshrc; start agents from a fresh zsh.
- Antigravity: inject works. A mid-run checkpoint was saved. The sweep summarizes at the next session start (AGY has no SessionEnd).
- Claude Code: not hooked yet.
- omp and pi: built, never run live.

## Open items, in order

1. Retry resolves the project from the saved cwd. If that dir was deleted (removed worktree), engram falls back to the dir basename and the privacy gate skips it. Fix: record the engram project in session state at failure time and use it in retry.
2. Before the first push: rewrite history to drop the built binary committed once (untracked in f94810e, still in history).
3. Hook up Claude Code (`recallmem init --agent claude`) and live-test; then live-test omp and pi.
4. Decide inject.brief_bytes. Briefs keep stale facts when commits happen outside hooked sessions.
5. Phase 3 viewer.

Known caveats:
- The first-session ask repeats every session until decided (no once-a-day limit).
- A skipped starter is not counted.
- Antigravity sub-agent conversations are skipped by the sweep.
- projects.json writes have no lock.

## Working rules

- Never push. Commit locally only when asked or authorized.
- Do not touch agentmemory (hooks, GEMINI.md blocks) until RecallMem has proven itself. Keep engram MCP in Codex and Antigravity.
- Local only. Privacy fails closed: remote_projects, redaction, <private> tags. Never add a project to remote_projects without the user's yes (`recallmem allow <project>` makes a backup).
- Use cheap subagents (Haiku) for search and building; use Codex or Antigravity runs as live tests.
- Strict check budget: testing about equal to build time; full checks once at the end.
- Build before speculation: the user values real runs over speculative features.
- Engram's own session-start text ("Memory from Previous Sessions") is not RecallMem output.
