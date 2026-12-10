# Slice C plan (2026-12-10)

Input: field feedback from an Antigravity session that used the recallmem skill (hq), plus the slice B leftovers.
Key finding: inside Antigravity's run_command sandbox, localhost:7437 (engram) and ~/.gemini are unreachable.
So `recallmem show` / `brief` exit 1 and doctor reports false "not installed" / "block missing" (both files exist and are correct).

## Wave C1 (bugs from the feedback)
- P1 offline fallback (Sonnet): show, brief and inject work when engram is unreachable. Project from the local walk-up
  (.engram/config.json, stop at .git), else git root or folder name; brief from brief-<p>.md; memory file; latest local
  session summary from sessions/*.json (Project/CWD match). Print one line "(offline: engram unreachable; local copy from <time>)".
  Exit 0. Files: internal/store (local project fallback), internal/inject, internal/cli/brief.go.
- P2 doctor sandbox-aware (Antigravity): a file that exists but can't be read (permission denied / sandbox) reports
  "can't check from here (no read access; sandboxed agent?)", not "not installed"/"missing"; engram connection refused
  adds the same hint. Files: internal/hooks/antigravity.go, internal/hooks/instructions.go (status only), internal/cli/doctor.go.
- P3 brief size (Sonnet): hq brief is 9.1 KB, 27 Current state bullets dropped at session start. Brief prompt caps
  Current state at 10 bullets and asks to fold older state into Decisions/history; default inject.brief_bytes 1500 -> 3000.
  Files: internal/brief/brief.go (prompt), internal/config (default), config.example.toml.
- P4 skill + summary prompt (Haiku): SKILL.md: bare /recallmem = Resume workflow (verify Check first on disk, summarize
  Handoff + Next steps, ask what to work on); repo state step tolerates non-git folders; offline note. Summary prompt:
  Check first / Resume with use exact workspace-relative paths, not labels. Files: skills/recallmem/SKILL.md,
  internal/summarize/summarize.go (prompt text only).

## Wave C2 (features, from the slice B plan)
- LLM `## Facts` extraction with KNOWN KEYS -> memory.Update.
- `recallmem memory --edit` with sha256 re-merge; first-seen `(seen ...)` markers kept in the brief.
- Files store behind store.Store (engram fully optional; extends P1 to writes).
- `recallmem mcp` thin wrapper (rm_save, rm_handoff, rm_status).
