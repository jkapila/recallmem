# Reverting machine changes made around RecallMem (2026-12-04)

Any agent can follow this file. Each step is independent. Restart the agents after restoring a file.
Never delete a backup until the two-week RecallMem trial is over.

## 1. agentmemory pause (main revert path if RecallMem does not work out)
Full notes: ~/.agentmemory-pause-2026-12-04.md. agentmemory's server, data (~/.agentmemory, 510 sessions, 67,757 observations) and MCP servers were never touched.
```sh
cp -p ~/.claude/settings.json.bak-agentmemory-2026-12-04 ~/.claude/settings.json
cp -p ~/.codex/config.toml.bak-agentmemory-2026-12-04     ~/.codex/config.toml
cp -p ~/.gemini/config/hooks.json.bak-agentmemory-2026-12-04 ~/.gemini/config/hooks.json
agentmemory status    # should report healthy with the same counts
```
Note: restoring ~/.claude/settings.json this way also restores the RecallMem hooks it had on 2026-12-04, so both run side by side.

## 2. RecallMem hooks (remove RecallMem from an agent)
```sh
recallmem hooks uninstall --agent claude        # also: codex, antigravity, omp, pi
recallmem hooks status --agent claude
```
The installer also left `*.recallmem.bak` copies (~/.claude/settings.json.recallmem.bak, ~/.codex/hooks.json.recallmem.bak, ~/.gemini/config/hooks.json.recallmem.bak): the file as it was before RecallMem's first install.
RecallMem's own data: ~/.config/recallmem/ (config, config.toml.bak) and ~/.local/state/recallmem/ (logs, session state). Its memories are ordinary engram observations (projects mltreelib, recallmem); `engram` can list or delete them.

## 3. Gentle AI leftovers removed (the user uninstalled Gentle AI)
- ~/.codex/AGENTS.md was emptied (575 lines of Gentle AI rules): `cp -p ~/.codex/AGENTS.md.bak ~/.codex/AGENTS.md`
- ~/.gemini/config rules and guidance deleted: all of ~/.gemini/config as it was is in ~/.gemini/config-backup-20261204.tgz (`tar -tzf` to list, extract single files only).

## 4. engram MCP added to Antigravity
`"engram"` entry added to ~/.gemini/config/mcp_config.json. Before: ~/.gemini/config/mcp_config.json.bak.

## 5. Codex config
~/.codex/config.toml.bak: before the engram MCP duplicate was removed (a duplicate [mcp_servers.engram] caused a parse error). Prefer restore 1 above, which is newer.

## 6. mltreelib build folder
Local, git-excluded `.cargo/config.toml` in /mnt/d/Programs/mltreelib points cargo at /home/jkapila/.cache/cargo-target/mltreelib. To undo: delete that file (it is listed in .git/info/exclude).

## 7. Rules block and skills (recallmem instructions)
```sh
npx skills remove recallmem -g                           # the skill (skills.sh CLI)
recallmem instructions uninstall --agent claude          # rules block, and any skill copy an older RecallMem wrote; also: codex, antigravity, omp, pi
```
The uninstall deletes only lines between `recallmem:begin` and `recallmem:end` (plus one blank line) and only a `recallmem/SKILL.md` that carries the managed marker (older versions copied it; foreign files and symlinks stay). Backup of the rules file before each change: `<file>.recallmem.bak`.
