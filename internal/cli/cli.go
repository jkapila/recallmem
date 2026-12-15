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

const usage = `RecallMem: project memory for coding agents, summarized from your sessions.

Daily
  status       project, last summary, unsaved sessions
  sessions     agent sessions for a folder, saved or not
  show         print what an agent gets at session start
  save         save a fact, decision, user or handoff item
  forget       retire a memory item (kept as history)
  memory       print or edit the memory file (--edit, --user)
Setup
  init         config, hooks, rules block, doctor
  doctor       check config, engram, LLM, privacy, hooks (--full: all)
  instructions rules block and skill per agent
  hooks        install or remove agent hooks
  allow, deny  let a project use a remote LLM, or refuse it
Repair
  retry        run failed sessions again
  catchup      summarize sessions that never got an end event
  brief        print or seed the project brief
  starter      build a first brief from the repo docs
  redact-check show what redaction would mask
Called by agents (not by hand)
  inject, summarize, checkpoint, sweep, summarize-run, starter-run, mcp
  version      print the version

recallmem <command> -h for details.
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
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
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
	case "sessions":
		return cmdSessions(args[1:], stdout, stderr)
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
