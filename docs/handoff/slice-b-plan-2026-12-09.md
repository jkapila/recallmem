# Slice B / C plan (2026-12-09, proposal, not built)

Inputs: Plan subagent (repo read), Antigravity research on basic-memory (markdown canonical, typed bullets, derived index, checksum guard; no fact history there).

## Memory files (source of truth)
- `$XDG_DATA_HOME/recallmem/memory/<project>.md` (fallback ~/.local/share/recallmem/memory/), plus `user.md` (user facts, all projects, never sent to the LLM). Not in-repo (user facts would be committed).
- Sections `## Facts`, `## Decisions`, `## Handoff`; parser keys off line tags.
- Grammar: `- [fact|decision|user|handoff] key: value #tag (since YYYY-MM-DD)`; history `  - was: value (D1 to D2)`. Key required to supersede; no key = append + exact dedup.
- Merge: same key, same value -> no-op (first-seen kept); new value, not older -> push `was:`; older date -> ignored; handoff replaces one line; nothing deleted; bad lines kept verbatim. Lock + atomic write; file re-read on every merge so hand edits win.
- Engram sync best effort: whole file as type project_facts, topic_key recallmem/memory/<project>, session recallmem-memory-<project> registered then ended.

## Slice B (~2-3 days, deterministic, no new LLM calls)
- B1 internal/memory: Parse, Merge, Render, Update (M).
- B2 `recallmem save fact|decision|user|handoff "key: value" [#tag] [--cwd]` (S).
- B3 transcript markers `remember: [kind] key: value #tag`, parsed after HidePrivate and before the privacy gate in RunSummary / RunCheckpointSummary; skips fences/quotes; local only (S-M).
- B4 inject: `## Memory` block first (never cut; ceiling inject.memory_bytes=2500 lists hidden keys), agent handoff first in Last session if newer, one save-rule line; UpdateBrief gets CURRENT MEMORY (project items only) (S).
- B5 cutBrief by priority: Goal + Decisions whole; then Current state, Pitfalls, Open ideas; `(dropped: ...)` list (S).
- B6 `recallmem instructions install|uninstall|status --agent X`, run by init: marked block `<!-- recallmem:begin v1 --> ... <!-- recallmem:end -->` in ~/.claude/CLAUDE.md, ~/.codex/AGENTS.md, ~/.gemini/GEMINI.md (keep engram + agentmemory blocks byte-for-byte); refuses malformed markers; backup; CRLF kept. Copies skills/recallmem/SKILL.md into ~/.claude/skills, ~/.agents/skills (or ~/.codex/skills), ~/.gemini/antigravity/skills, ~/.omp/agent/skills, ~/.pi/agent/skills; never overwrites a foreign skill (M).
  - Decision (2026-12-10): skill copies for Claude, Codex and omp/pi move to the skills.sh CLI; the installer still copies the skill wherever no skills-CLI install exists (always for Antigravity, which the CLI has no target for).
- B7 docs: SKILL.md trigger description (task-observer pattern), SPEC, STATUS, REVERT.

Rules block (instructions/recallmem.block.md):
```
<!-- recallmem:begin v1 (managed by `recallmem init`; edit outside these lines) -->
## RecallMem memory
- Session start: read the injected RecallMem block. Trust `## Memory` over the brief, and the repo over both. No block? Run `recallmem show`.
- When the user states or confirms a durable fact, decision, number, price, date, name or rule change, end your reply with one line per item:
  `remember: [fact|decision|user] <key>: <value> #tag`   (same key replaces the old value; `user` = about the user, all projects)
- When the user wraps up or asks for a handoff: `remember: [handoff] Resume with: <prompt> | Check first: <what>`
- If you cannot add it to a reply, run `recallmem save <kind> "<key>: <value>"`.
- Never put secrets in these lines. Do not save session summaries with engram/memory tools; RecallMem does that.
- For memory questions, setup, doctor or privacy, use the `recallmem` skill.
<!-- recallmem:end -->
```

## Slice C
- C1 LLM `## Facts` extraction with KNOWN KEYS -> memory.Update; decisions leave the brief.
- C2 `recallmem mcp` thin wrapper (rm_save, rm_handoff, rm_status).
- C3 `recallmem memory --edit`, `forget <key>`.
- C4 first-seen `(seen ...)` markers kept in the brief.
- C5 opt-in project-level rules; optional allow rule `Bash(recallmem save:*)`.
- C6 files store behind store.Store; memory vs CLAUDE.md conflict line.

## Dev workflow: agy -p
- Second reviewer per slice: `git diff | RECALLMEM_INNER=1 agy --mode plan -p "review vs AGENTS.md hard rules"`; flags before -p.
- Real Antigravity fixtures for B3 tests from a scratch dir.
- Always RECALLMEM_INNER=1 + scratch cwd so its own hooks don't write project memory. Headless needs --dangerously-skip-permissions or an allow rule.

## Open questions
1. Local memory: keep the user's own email/phone unredacted in local files, redact only at LLM egress? (secrets always masked)
2. Sync user.md to engram, or file-only?
3. Global-only rules files OK? Touch ~/.gemini/GEMINI.md?
4. Live checks: Codex skill dir, agy skill dir, omp/pi global AGENTS.md, engram accepts project_facts, auto mode on `recallmem save`.
5. LLM facts extraction in C (markers + save cover B)?
6. memory_bytes 2500 ceiling with hidden keys listed?

## Addendum (after the basic-memory research)
- File header is minimal YAML frontmatter (title, type: recallmem-memory, project); unknown keys kept. Item lines are already valid basic-memory observations, so the file opens in basic-memory / Obsidian.
- Parser skips and keeps byte-for-byte: task checkboxes, `[text](url)`, `[[Target]]`, timestamps, unknown `[category]`. Test: such a fixture round-trips unchanged after a merge.
- No checksum machinery for writes (lock + re-read + atomic already protect saved human edits); the sha256 re-merge guard goes into `recallmem memory --edit` (C3) for open editor buffers.
- Agent contract: reuse keys shown in ## Memory; `save` prints `saved: ... (replaced X; undo: recallmem forget "key")`.
- `recallmem forget <key>` moves into B2: current line becomes `  - was: value (since to today, retired)`.
- Marker saves logged as `memory: saved N, replaced M (session id)`; `status` shows the last one.
- Project always from cwd (walk-up); `--cwd` is the only override.
- Skipped: watcher/sync service, relations, permalinks, vector index.
