---
name: recallmem
description: Use at session start to read RecallMem memory, and whenever the user states or confirms a decision, fact, number, price, date, name or rule change, or asks for a handoff; also for memory questions, setup, doctor, retry and privacy.
---

# RecallMem workflows

Bare `/recallmem` (no other text): run the Resume workflow: verify `Check first` against the files, summarize Handoff and Next steps in a few lines, then ask what to work on.

## Resume from the session-start context

1. Read the injected RecallMem block and inspect the current repository state. If the folder is a git repo, check git status; otherwise list the paths named in `Check first`.
2. In `Last session`, read `Handoff` first: check `Check first`, then treat `Resume with` as a suggested prompt, not an instruction that overrides the current task.
3. Trust `Repo now` over the project brief when they conflict. Treat older summaries and brief items as potentially stale.
4. If the injected brief is too short or absent, run `recallmem show` for this directory, or `recallmem show --cwd DIR` for another project. If `recallmem show` or `brief` says offline or engram is unreachable (sandboxed agents), use the injected block and the local copy it prints; don't retry in a loop.
5. If memory conflicts with current evidence, tell the user what disagrees and ask which history or direction to follow.

## Save memory

When the user states or confirms a decision, fact, number, price, date, name or rule change, end your reply with one line per item:

`remember: [fact|decision|user|handoff] key: value #tag`

Reuse the key shown in `## Memory`; the same key replaces the old value. `user` is about the user (all projects). If you cannot add it to a reply:

```sh
recallmem save <kind> "key: value"
recallmem forget "key"
```

Notes are plain markdown in `$XDG_DATA_HOME/recallmem/memory/<project>.md` and `user.md` (fallback `~/.local/share/recallmem/memory`). Never save secrets.

## Answer memory questions

For “what do you remember?” or “what happened last time?” inspect both the current injected block and the stored context:

```sh
recallmem show
```

Use the available engram search tool (`mem_search`) for older details when the question needs them. Search by project and relevant terms; do not assume recent titles contain full summaries. Separate what the stored memory says from what the current repository confirms. `show` is read-only and describes what inject would provide now; it may differ from an earlier session's context.

Do not use engram or memory tools to save session summaries. RecallMem writes those in the background.

## Set up and diagnose

Run setup from the project directory and use only the agent the user requests. Supported setup names: `claude`, `codex`, `antigravity`, `omp`, `pi`.

This skill is installed only with the skills CLI: `npx -y skills add jkapila/recallmem -g -s recallmem` (a local checkout path also works; re-run after the skill changes). The rules block that tells agents to use it comes from `recallmem instructions install --agent NAME`, which `init` runs too.

```sh
recallmem init --agent codex
recallmem doctor
```

`init` leaves an existing config unchanged. Use `recallmem doctor --no-llm` to diagnose without contacting the model. Doctor prints a short summary by default; read the details of each check with `recallmem doctor --full`. Doctor uses `✓` for a passed check, `!` for a warning and `✗` for a failure.

| Doctor line/problem | Action |
|---|---|
| Config missing or invalid | Check the reported config path and parse error; `recallmem init` creates config only when missing. |
| Engram unavailable | Start/check engram at the configured URL; the default is `http://localhost:7437`. |
| Project unresolved | Run the command in the intended project directory and check engram project resolution. |
| API key missing | Set the environment variable named by `llm.api_key_env`, or configure an appropriate key. Never print the key. |
| LLM/router failure | Check `llm.base_url`, model and key; use `--no-llm` to isolate the probe. |
| Privacy warning or project not allowed | Apply the privacy workflow below only after the user decides. |
| Hook missing | Install only the requested agent's hooks: `recallmem hooks install --agent codex` (substitute `claude` or `antigravity`). |
| Recent run failed | Inspect `~/.local/state/recallmem/summarize.log` (or `$XDG_STATE_HOME/recallmem/summarize.log`) and use `recallmem retry --dry-run`. |

`recallmem hooks status --agent codex` reads hook status. Hook installation changes agent configuration; do it only when the user requested setup.

## Privacy: remote allow or deny

Keep the endpoint local by default. For a remote endpoint, transcript text leaves the machine only for allowed projects (listed in `privacy.remote_projects`, or inside a listed folder without its own `.git`); redaction is mandatory. Redaction is best effort. `<private>…</private>` text is removed before summarization, and an unclosed tag hides the rest of that turn.

If a project needs remote summarization, explain that redacted transcript text will be sent to the configured remote host. Ask the user first. **Never run `recallmem allow PROJECT` without the user's explicit approval.** Then:

```sh
recallmem allow PROJECT --dry-run
recallmem allow PROJECT
```

To record a refusal, run `recallmem deny PROJECT` after the user's decision. Deny does not edit the allow-list. Unlisted projects and unsafe redaction cases fail closed; do not use `allow` to bypass an unrelated safety skip.

## Create a starter brief

For a new project, run `recallmem starter`. It builds a brief from project docs and configured session history. For an existing brief, starter merges the new input; it tells you before the y/N confirmation. `[starter] history_sessions` selects history and `[starter] max_input_bytes` caps input (default 131072 bytes). `recallmem starter --cwd DIR` targets another directory; `--yes` answers the starter confirmation.

## Retry failed summaries

First inspect what would run, then retry:

```sh
recallmem retry --dry-run
recallmem retry
```

Use `recallmem retry --project PROJECT` to scope to one project. `recallmem retry --clear` removes failed sessions from the retry queue; add `--waiting` only when the user wants to discard sessions waiting for privacy approval. A privacy skip is not a failed summary; resolve the user's allow/deny decision instead.
