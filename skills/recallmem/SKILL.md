---
name: recallmem
description: Inspect and troubleshoot RecallMem when the user asks what the agent remembers, why context at session start is missing or wrong, or how to set RecallMem up for a project or an agent.
---

# RecallMem

RecallMem summarizes agent sessions into engram and injects project context at
session start: the project brief, the latest summary's Goal and Next steps,
and recent observation titles. Context is trimmed and old memory can fade.

## Inspect memory and missing context

Read the context already supplied to this session first. To inspect what a
new session would receive for this directory, run:

```sh
recallmem show
recallmem show --cwd /path/to/project
recallmem doctor
```

Show is read-only and reports its byte/token budget and dropped titles on stderr.
Compare it with ~/.local/state/recallmem/last-inject-<agent>.md, the last hook's
snapshot. These state paths use $XDG_STATE_HOME instead of ~/.local/state when set.
An empty snapshot can mean engram was unavailable or the project had no memory.
Doctor reports project resolution, config, engram, the LLM, privacy, and hooks;
use `recallmem doctor --no-llm` to skip its model probe.

Check ~/.local/state/recallmem/summarize.log for summary failures, privacy skips,
short sessions, trimming, and brief-update errors. A brief-update failure can
leave the session summary saved. Show reflects current memory, not necessarily
the memory available when this session began.

## Set up the requested project or agent

Run setup in the project's directory. Use the agent the user requests;
accepted names are claude, codex, antigravity, omp, and pi.
For Codex, these commands create missing config, manage hooks, and inspect them:

```sh
recallmem init --agent codex
recallmem hooks status --agent codex
recallmem hooks install --agent codex --dry-run
recallmem hooks install --agent codex
recallmem hooks uninstall --agent codex
```

Init preserves existing config. Hook installation preserves unrelated entries
and backs up changed config; Codex requires interactive trust for new hooks.
Install or uninstall only when the user requests that setup change.

To build a project brief from stored summaries, or inspect and retry failures:

```sh
recallmem brief --seed
recallmem retry --dry-run
recallmem retry
```

Seeding calls the configured LLM and saves a brief. Retry runs recorded failed,
unfinished sessions in their failed mode; privacy skips are not recorded failures.

## Privacy

Keep local endpoints by default. A remote LLM receives redacted transcript text
only for projects explicitly listed in [privacy] remote_projects in the config.
Redaction is mandatory remotely; an unterminated PEM key skips the remote call.
Never enable a remote project to bypass a privacy skip without the user's intent.
Text inside <private>...</private> is removed before summarization; an unclosed
<private> tag hides the rest of its turn. Redaction is best effort: avoid secrets.
