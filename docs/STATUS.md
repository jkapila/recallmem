# Status

Snapshot for any agent (Claude, Codex, Antigravity) picking up this repo. Updated 2026-12-15.

## Current state

- Go, standard library only, one binary (`cmd/recallmem` plus `internal/` packages; layout in AGENTS.md).
- Local commits on `main`; the user pushes. The current version is v0.1.7; the user pushes tags.
- Install after changes: `go build -o ~/.local/bin/recallmem ./cmd/recallmem` from the repo root. Never build `.`: the root is now a library package, so `go build -o ... .` exits 0 and writes an archive over the binary, which breaks every hook.
- The skill is installed with the skills.sh CLI (`npx skills add ... -s recallmem`); the rules block comes from `recallmem instructions`, which no longer copies the skill (uninstall removes old managed copies); doctor shows "unverified (sandboxed?)" when engram refuses the connection.
- Tests: 344 top-level `func Test`, all pass. Run `go test ./...` outside the Codex sandbox (httptest is blocked there).

Recent commits:
- `8237c69` docs: STATUS names v0.1.7 and the last pushed tag
- `ecd2054` feat: short doctor by default, --full for every check, terminal colours; recallmem sessions
- `2dde655` feat: brief --seed --force, and a clear error for each empty-seed case
- `d9b45f9` fix: a subfolder of an allowed folder inherits the allow
- `1c9d74d` fix: v0.1.6 review fixes, per-folder status, explicit facts win, shorter help
- `f1ff59e` test: clear an inherited RECALLMEM_INNER in tests that call Run directly
- `e395af1` feat: slice C wave 2: fact extraction, first-seen dates, recallmem mcp, memory --edit
- `f883f26` fix: skill comes only from the skills.sh CLI; doctor and show handle sandboxed shells

Phases (docs/SPEC.md):
- Phase 1 done: summarize, inject, brief, doctor, redaction, checkpoints, fading, init, Claude and Codex hooks.
- Phase 2 done: Antigravity sweep, omp, pi, retry, PostToolUse checkpoints, first-session ask/allow/deny with starter brief, "Repo now" git block, shrunk-transcript fix.
- Phase 3 planned: `recallmem view`, a read-only page on 127.0.0.1. Then code map, subscription summarizer, optional graph.

Live tests:
- Codex: inject works. Summary failed with 401 when the shell lacked OPENROUTER_API_KEY. The key is in ~/.zshrc; start agents from a fresh zsh.
- Antigravity: inject works. A mid-run checkpoint was saved. The sweep summarizes at the next session start (AGY has no SessionEnd).
- Claude Code: hooked up and used daily. The hook JSON session-start notice still needs live confirmation.
- omp: RecallMem has handled at least one real omp session. pi: built, never run live.

## Open items, in order

1. Find out why many sessions show "not seen" in `recallmem sessions` (28 of 65 in mltreelib).
2. Record a saved marker at save time. The "saved" state reads engram's newest 200 rows, so an older saved session can show as "processed" or "unknown".
3. Retry must use the project recorded at failure time (Kanzo #112). Not fixed: a failure records the cwd only (internal/summarize/retry.go), and only a checkpoint pins the project (checkpoint.go), so retry still resolves it from the cwd. If that dir was deleted, the privacy gate can skip the session.
4. Inject off switch and canary line (Kanzo #113).
5. Starter briefs use little session history.
6. Phase 3 viewer.

Known caveats:
- The first-session ask repeats every session until decided (no once-a-day limit).
- A skipped starter is not counted.
- Antigravity sub-agent conversations are skipped by the sweep.
- projects.json writes have no lock.
- Decide inject.brief_bytes. Briefs keep stale facts when commits happen outside hooked sessions.

## Working rules

- Never push. Commit locally only when asked or authorized.
- Do not touch agentmemory (hooks, GEMINI.md blocks) until RecallMem has proven itself. Keep engram MCP in Codex and Antigravity.
- Local only. Privacy fails closed: remote_projects, redaction, <private> tags. Never add a project to remote_projects without the user's yes (`recallmem allow <project>` makes a backup).
- Use cheap subagents (Haiku) for search and building; use Codex or Antigravity runs as live tests.
- Strict check budget: testing about equal to build time; full checks once at the end.
- Build before speculation: the user values real runs over speculative features.
- Engram's own session-start text ("Memory from Previous Sessions") is not RecallMem output.

## Measuring whether it helps (planned, small)

- Version stamp: record RecallMem version and model in session state and summarize.log for every inject and summary, so a good or bad brief maps to exact code. Tag RecallMem releases in git (v0.1.0, ...).
- `recallmem rate good|bad ["note"]`: appends one line (agent, project, session, last inject, note) to a local ratings.log. Never writes to memory. The bad notes become the improvement list; the viewer shows them later.
- Signals per session, from transcripts RecallMem already reads: tool calls before the first real edit or answer, re-reads of files the summary already covers, stale claims at start, inject size and trims.
- Weekly probe: in a fresh session per project ask "what do you know about this project, and what's next?" and compare with docs/STATUS.md and git log.
- Attribution (other layers also inject: engram's own hook, agentmemory in Claude and Antigravity, the ponytail map in Codex): give inject a switch (`RECALLMEM_OFF=1` or `inject.enabled = false`) and run the probe with RecallMem on and off while the other layers stay as they are. Add a canary line to the injected text (for example `recallmem-id: <short id>`), so "did RecallMem's text reach the agent" is a yes/no question, not a guess.

## Phase idea: memory backends other than engram

The engram coupling is small and sits in internal/store. Plan:
1. Done: `store.Store` interface (ProjectFor, ProjectInfo, RecentObservations, RegisterSession, SaveSummary, SaveBrief); engram is the only implementation. `doctor` still uses `*store.Engram` for its health check, and callers still construct it with `store.NewEngram`.
2. Add a `files` store first: plain markdown under ~/.local/share/recallmem/<project>/ (no server, no dependency). It proves the interface, and it lets someone without engram use RecallMem.
3. Add other stores (Cognee, Qdrant, mem0, ...) only when someone asks, each as a small adapter.
Validation: the same test suite runs against every store (fake engram server, files store in a temp dir); one week of live use on the files store must give the same probe answers as engram.
The GitHub repository is public. Announce it more widely once the files store exists and the ratings show it helps.

## Planned next: canary and off switch (do these before the viewer)

- Canary: inject adds one last line, `recallmem-id: <6 chars>`, a short id that changes per inject and is saved in last-inject-<agent>.md and the session state. Test: ask the agent "what is the recallmem-id?". The right id means RecallMem's text reached it; a wrong or missing one means it did not (hook not run, trimmed, or ignored). Cost: one line.
- Off switch: `RECALLMEM_OFF=1` in the environment, or `[inject] enabled = false` in config, makes inject print nothing (summaries and checkpoints keep running, so memory still grows). Log "inject off" so the test is visible in summarize.log.
- A/B run: same probe prompt, same project, RecallMem on vs off, other layers (engram hook, agentmemory, ponytail map) unchanged; record the answers with `recallmem rate`.

## Roadmap note: hooks vs MCP

Hooks stay the core: memory must arrive without the agent asking, and writing memory must cost the agent nothing. Do not build a memory-search MCP: engram (and any future store) already has one. Add a small MCP server only with the code map (phase 4), for on-demand lookups an agent asks for (where is X defined, what changed in file Y); offer the same queries as CLI commands first, since every target agent can run shell commands.

## Gaps before RecallMem is usable beyond this machine (roadmap)

Order to follow: use it daily, add canary and off switch, pause agentmemory for the on/off test (paused 2026-12-04; restore notes in ~/.agentmemory-pause-2026-12-04.md), then close these gaps and go public.

| Gap | Why it matters to someone else |
|---|---|
| Files store (no engram needed), behind `store.Store` | Biggest barrier: people will not adopt engram to try it |
| Prebuilt binaries (Linux, macOS, Windows) plus `go install` | No Go toolchain needed |
| Three-command quickstart: install, `recallmem init --agent X`, start a session | The README is thorough but long |
| Easy no-remote setup (local llama.cpp is already the default) | Privacy-minded users send nothing anywhere |
| Clean uninstall and `recallmem export` | Easy to leave; the data is theirs |
| Tested on macOS and native Windows | Only Linux and WSL have been run |
| Measuring plan shipped (canary, off switch, `rate`, version stamp) | Shows it helps; that is what makes people try it |
| Doctor: show the Antigravity sweep line only for folders AGY has used | Today it warns "has not run" in folders AGY never opened |

## Lesson for phase 4 (code map / AST graph), from the user
Agents do not use a capability unless they are told about it at the start: graphify and code-review-graph were installed for mltreelib, but agents rarely used them, and the mltreelib .codegraph index was deleted on 2026-12-04 for that reason (graphify-out was kept). So the code map must be announced in inject: one or two lines saying it exists and the exact command to call (for example `recallmem map where <symbol>`), plus the few files touched recently. A tool nobody mentions at session start is a tool nobody uses.

## Slice B6/B7: rules block and skill (2026-12-10)
`recallmem instructions install|uninstall|status --agent X` (internal/hooks/instructions.go), run by `init` unless `--no-instructions`, reported by `doctor`. SKILL.md has a trigger description and a "Save memory" section. Tests: internal/hooks/instructions_test.go, internal/cli/instructions_test.go.
