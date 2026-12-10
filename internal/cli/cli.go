// Package cli dispatches the subcommands and holds init, doctor, allow and redact-check.
package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/hooks"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/summarize"
)

const usage = `usage:
  recallmem summarize --agent claude|codex|antigravity   (hook: SessionEnd; reads hook JSON on stdin)
  recallmem inject    --agent claude|codex|antigravity   (hook: SessionStart; prints context to stdout)
  recallmem show      [--cwd DIR]            (prints what inject would print, for humans)
  recallmem init [--agent claude|codex|antigravity ...] [--seed N] [--no-instructions] [--dry-run]  (config if missing, hooks, rules block and skill, doctor, optional seed)
  recallmem checkpoint --agent claude|codex|antigravity  (hook: Stop; starts a rolling summary when a threshold is reached)
  recallmem summarize-run ...                 (internal: run detached by summarize or checkpoint)
  recallmem status    [--cwd DIR]            (project, last summary age, brief size, unsaved sessions, last inject, catch-up)
  recallmem doctor    [--cwd DIR] [--no-llm]  (checks config, engram, key, LLM, privacy, hooks)
  recallmem brief     [--cwd DIR] [--seed]    (prints the project brief; --seed builds one from past summaries)
  recallmem redact-check [--cwd DIR] [--file PATH]  (shows what redaction would mask, never the values)
  recallmem retry [--project P] [--dry-run] [--clear [--waiting]]  (runs again failed sessions; --clear drops them for good)
  recallmem sweep --agent antigravity --cwd DIR  (internal: summarizes finished Antigravity conversations; started by inject)
  recallmem catchup [--session ID]        (internal: summarizes sessions that ended without their end event; started by inject)
  recallmem starter [--cwd DIR] [--yes]   (builds a first brief for this folder from its docs; asks before sending to a remote endpoint)
  recallmem starter-run --project P --cwd DIR   (internal: builds a first brief from the repo docs; started by inject)
  recallmem allow P [--dry-run]           (lists project P in privacy.remote_projects, so its summaries may go to a remote endpoint)
  recallmem deny P [--dry-run]            (records that P is refused; RecallMem does not ask again; the config is unchanged)
  recallmem version | --version           (prints the version)
  recallmem hooks install|uninstall|status --agent claude|codex|antigravity [--dry-run]  (registers the SessionStart/SessionEnd hooks)
  recallmem save fact|decision|user|handoff "key: value" [#tag ...] [--cwd DIR]  (saves a memory item; the same key replaces the old value)
  recallmem forget "key" [--cwd DIR]      (retires a memory item; it stays in the file as history)
  recallmem memory [--cwd DIR] [--user] [--edit]  (prints or edits the project memory file, or user.md with --user)
  recallmem mcp                           (stdio MCP server with rm_save, rm_forget, rm_status)
  recallmem instructions install|uninstall|status --agent claude|codex|antigravity|omp|pi [--dry-run]  (global rules block and recallmem skill)
`

func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Recursion guard: a summarizer session that runs recallmem hooks must not run them again.
	if os.Getenv("RECALLMEM_INNER") == "1" {
		return 0
	}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version", "--version":
		return cmdVersion(stdout)
	case "summarize":
		return summarize.CmdSummarize(args[1:], stdin, stderr)
	case "summarize-run":
		return summarize.CmdSummarizeRun(args[1:], stderr)
	case "init":
		return cmdInit(args[1:], stdout, stderr)
	case "checkpoint":
		return summarize.CmdCheckpoint(args[1:], stdin, stdout, stderr)
	case "inject":
		return inject.CmdInject(args[1:], stdin, stdout, stderr)
	case "show":
		return inject.CmdShow(args[1:], stdout, stderr)
	case "brief":
		return brief.CmdBrief(args[1:], stdout, stderr)
	case "status":
		return cmdStatus(args[1:], stdout, stderr)
	case "doctor":
		return cmdDoctor(args[1:], stdout, stderr)
	case "redact-check":
		return cmdRedactCheck(args[1:], stdout, stderr)
	case "retry":
		return summarize.CmdRetry(args[1:], stdout, stderr)
	case "sweep":
		return summarize.CmdSweep(args[1:], stderr)
	case "catchup":
		return summarize.CmdCatchUp(args[1:], stderr)
	case "starter":
		return cmdStarter(args[1:], stdin, stdout, stderr)
	case "starter-run":
		return brief.CmdStarterRun(args[1:], stderr)
	case "allow":
		return cmdAllow(args[1:], stdout, stderr)
	case "deny":
		return cmdDeny(args[1:], stdout, stderr)
	case "hooks":
		return hooks.CmdHooks(args[1:], stdout, stderr)
	case "save":
		return cmdSave(args[1:], stdout, stderr)
	case "forget":
		return cmdForget(args[1:], stdout, stderr)
	case "memory":
		return cmdMemory(args[1:], stdout, stderr)
	case "mcp":
		return cmdMCP(stdin, stdout, stderr)
	case "instructions":
		return hooks.CmdInstructions(args[1:], stdout, stderr)
	}
	fmt.Fprint(stderr, usage)
	return 2
}
