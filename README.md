# RecallMem

RecallMem gives coding agents a short record of what happened in a project and what to do next. It summarizes finished sessions in the background, stores the results in engram, and adds the project brief and recent context to the next session. The agent does not spend its own conversation tokens writing memory.

## What appears at session start

The full injected block is available to the agent. A shortened example:

```text
## Project brief
## Repo now
## Last session
### Handoff
Resume with: Continue the parser change.
Check first: Run the focused parser tests and inspect the current diff.
### Goal
...
## Recent memory
```

In Claude Code, a one-line notice on screen reports the brief size, last session and “Resume with”; the full context goes to Claude. “Last session” means the session that ended most recently, not the summary written most recently. A catch-up pass handles sessions that ended without their end event.

## Quick start

Install RecallMem and make sure an engram server and an OpenAI-compatible LLM endpoint are available. The default endpoint is local at `http://localhost:8080/v1`.

```sh
go install github.com/jkapila/recallmem/cmd/recallmem@latest
recallmem init --agent codex
recallmem doctor
```

Use `--agent claude` for Claude Code; repeat `--agent` to set up more than one supported agent. `init` creates the config only if absent, installs the requested hooks, and runs doctor without its LLM probe. See [Codex installation notes](docs/INSTALL-codex.md).

The skill is only installed by the skills.sh CLI (add `-a claude-code`, `codex`, `antigravity` or `pi` to pick agents; omp has no target, copy `skills/recallmem/SKILL.md` to `~/.omp/agent/skills/recallmem/`). The rules block comes from `recallmem instructions install --agent X`; `init` writes it unless `--no-instructions` is given.

```sh
npx -y skills add jkapila/recallmem -g -s recallmem      # skill, from GitHub
npx -y skills add /path/to/RecallMem -g -s recallmem     # skill, from a local checkout (re-run after the skill changes)
recallmem instructions install --agent claude            # rules block (also: codex, antigravity)
```

## Everyday use

- `recallmem show` previews the context for the current directory; `recallmem show --cwd DIR` previews another directory.
- `recallmem status` shows the project, its last summary, unsaved sessions and the last inject (`--cwd DIR` for another folder).
- `recallmem sessions` lists this folder's agent sessions and whether RecallMem saved each one; `--cwd DIR` picks another folder and `--all` gives one row per folder. It reads metadata only and sends nothing.
- `recallmem brief --seed [--force]` builds and saves the project brief from the last session summaries. `--force` (which needs `--seed`) also uses low-value summaries. Both `brief --seed` and `starter` make an LLM call.
- `recallmem starter` creates a brief from project docs and recent history. It merges an existing brief and explains that before asking for confirmation. `[starter] max_input_bytes` caps its input; the history used is named in the saved line and logged to `summarize.log`.
- `recallmem retry --dry-run` lists failed summaries; `recallmem retry` retries them. `recallmem retry --clear` removes failed sessions from the queue; `--waiting` includes sessions waiting for privacy approval.
- For a remote endpoint, `recallmem allow PROJECT` permits that project's redacted transcripts to be sent. `recallmem deny PROJECT` records a refusal. An agent must ask you before running `allow`.
- To save memory through MCP instead of the shell, register the server yourself. Claude Code: `claude mcp add -s user recallmem -- recallmem mcp`. Codex, in `~/.codex/config.toml`:

  ```toml
  [mcp_servers.recallmem]
  command = "recallmem"
  args = ["mcp"]
  ```

  It offers `rm_save`, `rm_forget` and `rm_status`, the same as `recallmem save`, `forget` and `status`.
- Wrap sensitive text in `<private>…</private>` in a session. RecallMem removes it before summarizing; an unclosed tag hides the rest of that turn.

## Privacy

RecallMem uses a local endpoint by default. A remote endpoint sends transcript text off this machine, so only allowed projects may use it. A project is allowed if it is listed in `privacy.remote_projects`, or if it is a subfolder of a listed folder. A subfolder that is its own git repository is not included and must be listed itself. `recallmem deny PROJECT` blocks a subfolder you do not want to send. Folders are matched by name, not full path, so subfolders of another folder with the same name are allowed too. Secrets and personal data are redacted before a model call; redaction is always on for remote endpoints. This is best effort, not a guarantee. If a project is not allowed, or an unterminated PEM private key is detected, RecallMem skips the remote call. It fails closed rather than sending uncertain content. Tool calls and tool output are not sent.

## Configuration

The config is `~/.config/recallmem/config.toml` (or `$XDG_CONFIG_HOME/recallmem/config.toml`). `RECALLMEM_CONFIG` selects another file and `ENGRAM_URL` selects another engram server. Common settings:

- `[llm] base_url`, `model`, `api_key_env`, and input/output token limits select the model and its limits.
- `[privacy] remote_projects` lists the projects, and folders, allowed to use a remote endpoint (see Privacy); `redact` controls local redaction (remote redaction cannot be disabled).
- `[inject] max_bytes` and `brief_bytes` control injected context size.
- `[starter] history_sessions` and `max_input_bytes` control starter history and total input; the input cap defaults to 131072 bytes.

See [config.example.toml](config.example.toml) for the available settings and defaults.

## Supported agents

| Agent | Setup name | Notes |
|---|---|---|
| Claude Code | `claude` | Session-start notice plus full context in Claude's context. |
| Codex CLI | `codex` | Approve the hooks when Codex asks. |
| Antigravity | `antigravity` | A start-time sweep covers sessions without an end hook. |
| oh-my-pi | `omp` | Uses a RecallMem extension. |
| pi | `pi` | Uses a RecallMem extension. |

## Troubleshooting

- Run `recallmem doctor`. `✓` means the check passed, `!` is a warning, and `✗` is a failure. `recallmem doctor` prints a short summary by default, `recallmem doctor --no-llm` skips the model request, and `recallmem doctor --full` shows every check. `recallmem sessions` lists the agent sessions for a folder and whether RecallMem saved them.
- Check `~/.local/state/recallmem/summarize.log` (or the XDG state directory) for summary, privacy-skip, starter and retry details. Secret values are not logged.
- If a summary failed, use `recallmem retry --dry-run`, then `recallmem retry`. A remote privacy skip is not a failed session; allow the project only after your approval.
- `recallmem show` previews current memory; it may differ from what was injected earlier. Doctor checks engram, project, config, key, model, privacy, hooks and recent runs (`--full` for every check).

## Uninstall and revert

Remove hooks with `recallmem hooks uninstall --agent NAME`. For other machine changes and backups, follow [docs/REVERT.md](docs/REVERT.md).

Full reference (every command, config key, hook matrix, checkpoints): [docs/REFERENCE.md](docs/REFERENCE.md). Design: [docs/SPEC.md](docs/SPEC.md).
