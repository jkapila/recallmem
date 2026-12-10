## RecallMem project memory

- Read the injected RecallMem context before starting. It contains a project brief, `Repo now` when available, the last session and recent memory.
- In `Last session`, start with `Handoff` → `Check first`, then use `Resume with` as the suggested next prompt. Check that advice against the current repository.
- Treat `Repo now` as more current than the brief when they conflict. Briefs and summaries can be stale.
- Run `recallmem show` when you need the full context for this directory; use `recallmem show --cwd DIR` for another directory.
- Use `<private>…</private>` around sensitive text the user has placed in the conversation; RecallMem removes it before summarization.
- Do not call engram or memory tools to save session summaries. RecallMem summarizes sessions in the background.
- If memory appears wrong or stale, explain the conflict and ask the user what to trust. `recallmem show` prints what inject would give now; `recallmem brief` prints the stored project brief.

For deeper memory searches or RecallMem setup and privacy workflows, follow `skills/recallmem/SKILL.md`.

The rules block `instructions/recallmem.block.md` (save-memory lines, skill pointer) is installed into each agent's global rules file by `recallmem init` or `recallmem instructions install --agent X`; copy it here only for agents with no global rules file (omp, pi).
