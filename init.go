package main

import (
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// exampleConfig is config.example.toml. Its keys are all commented, so writing it is
// the same as writing the defaults.
//
//go:embed config.example.toml
var exampleConfig string

// multiFlag is a flag that can be given more than once.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// cmdInit sets RecallMem up in one step: the config (created only when missing),
// the hooks for each agent, a doctor run without the LLM, and optionally a brief
// seeded for the current folder. --dry-run prints what each step would do.
func cmdInit(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var agents multiFlag
	flags.Var(&agents, "agent", "install the hooks for this agent: claude, codex or antigravity (repeat the flag for each)")
	seed := flags.Int("seed", 0, "build the brief for this folder's project from the last N session summaries")
	dry := flags.Bool("dry-run", false, "print what each step would do and write nothing")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	for _, a := range agents {
		if err := validAgent(a); err != nil {
			fmt.Fprintln(stderr, "recallmem init:", err)
			return 2
		}
	}
	if *seed < 0 {
		fmt.Fprintln(stderr, "recallmem init: --seed must be positive")
		return 2
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem init:", err)
		return 1
	}

	// 1. The config file. An existing one is never touched.
	path, err := configPath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem init:", err)
		return 1
	}
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(stdout, "config: %s exists, left unchanged\n", path)
	} else if errors.Is(err, fs.ErrNotExist) {
		if *dry {
			fmt.Fprintf(stdout, "config: would create %s from the defaults\n", path)
		} else {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				fmt.Fprintln(stderr, "recallmem init:", err)
				return 1
			}
			if err := os.WriteFile(path, []byte(exampleConfig), 0o600); err != nil {
				fmt.Fprintln(stderr, "recallmem init:", err)
				return 1
			}
			fmt.Fprintf(stdout, "config: created %s from the defaults\n", path)
		}
	} else {
		fmt.Fprintln(stderr, "recallmem init:", err)
		return 1
	}

	// 2. Hooks, through the same installer as `hooks install`: backups and idempotence apply.
	for _, a := range agents {
		hargs := []string{"install", "--agent", a}
		if *dry {
			hargs = append(hargs, "--dry-run")
			fmt.Fprintf(stdout, "hooks %s: would install (JSON below, nothing written)\n", a)
		} else {
			fmt.Fprintf(stdout, "hooks %s:\n", a)
		}
		if code := cmdHooks(hargs, stdout, stderr); code != 0 {
			return code
		}
	}

	// 3. Doctor, without the LLM request. Its status is the status of init.
	fmt.Fprintln(stdout, "doctor (--no-llm):")
	code := cmdDoctor([]string{"--cwd", cwd, "--no-llm"}, stdout, stderr)

	// 4. Optional seed of the brief for this folder's project.
	if *seed > 0 {
		if *dry {
			fmt.Fprintf(stdout, "brief: would seed the brief for %s from the last %d summaries (one LLM call)\n", cwd, *seed)
		} else if c := cmdBrief([]string{"--cwd", cwd, "--seed", "--count", strconv.Itoa(*seed)}, stdout, stderr); c != 0 {
			return c
		}
	}
	return code
}
