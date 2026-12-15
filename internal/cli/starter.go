package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
)

// isTerminal tells whether stdin is a person at a keyboard. A variable so tests can stub it.
var isTerminal = func() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func existingBriefBytes(eng store.Store, project string) int {
	obs, err := eng.RecentObservations(project, store.RecentFetchLimit)
	if err == nil {
		if current := brief.NewestBrief(obs); current != "" {
			return len(current)
		}
	}
	current, _ := brief.ReadLocalBrief(project)
	return len(current)
}

// cmdStarter builds the starter brief for the folder now. It is never run by a hook, so it
// may ask one question when the project is not yet allowed for a remote endpoint.
func cmdStarter(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("starter", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwd := fs.String("cwd", "", "folder to brief (default: the current folder)")
	yes := fs.Bool("yes", false, "answer yes to the allow question")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *cwd == "" || *cwd == "." {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(stderr, "recallmem starter:", err)
			return 1
		}
		*cwd = wd
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem starter:", err)
		return 1
	}
	config.WarnKeyPerms(cfg, stderr)
	config.WarnConfig(cfg, stderr)
	eng := store.NewEngram(10 * time.Second)
	project, err := brief.ResolveProject(eng, *cwd)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem starter:", err)
		return 1
	}
	if !cfg.IsLocal() && !state.RemoteAllowed(cfg, project, *cwd) {
		allowCmd := "recallmem allow " + project
		host := cfg.BaseURL
		if u, err := url.Parse(cfg.BaseURL); err == nil && u.Host != "" {
			host = u.Host
		}
		switch {
		case *yes:
		case isTerminal():
			if size := existingBriefBytes(eng, project); size > 0 {
				fmt.Fprintf(stdout, "A brief already exists (%d KB); the starter will merge into it.\n", (size+1023)/1024)
			}
			fmt.Fprintf(stdout, "Send redacted summaries of %s to %s? [y/N] ", project, host)
			ans, _ := bufio.NewReader(stdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
				fmt.Fprintf(stdout, "nothing was sent; to allow it later run: %s\n", allowCmd)
				return 0
			}
		default:
			fmt.Fprintf(stdout, "nothing was sent; %s is not allowed for %s. To allow it run: %s\n", project, host, allowCmd)
			return 0
		}
		if code := cmdAllow([]string{project}, stdout, stderr); code != 0 {
			return code
		}
		if cfg, err = config.LoadConfig(); err != nil {
			fmt.Fprintln(stderr, "recallmem starter:", err)
			return 1
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := brief.RunStarter(ctx, cfg, eng, project, *cwd, stdout); err != nil {
		fmt.Fprintln(stderr, "recallmem starter:", err)
		return 1
	}
	return 0
}
