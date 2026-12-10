package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
)

// cmdStatus prints what RecallMem knows about a folder's project and its local state.
// It always exits 0; with engram down it prints the local parts.
func cmdStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwd := fs.String("cwd", "", "directory to report on (default: current directory)")
	if fs.Parse(args) != nil {
		return 0
	}
	if *cwd == "" {
		*cwd, _ = os.Getwd()
	}
	eng := store.NewEngram(3 * time.Second)
	project, source, err := eng.ProjectInfo(*cwd)
	injProject := project
	if err == nil && source == store.SourceLocal { // engram unreachable: status reports it as down
		err = errors.New("engram unreachable")
		project = ""
	}
	if err != nil {
		fmt.Fprintf(stdout, "engram:        down (%v)\n", err)
	} else {
		fmt.Fprintf(stdout, "project:       %s (source: %s)\n", project, source)
		if obs, err := eng.RecentObservations(project, store.RecentFetchLimit); err != nil {
			fmt.Fprintf(stdout, "last summary:  unknown (%v)\n", err)
		} else if age, ok := inject.LatestSummaryAge(obs); ok {
			fmt.Fprintf(stdout, "last summary:  %s\n", age)
		} else {
			fmt.Fprintln(stdout, "last summary:  none")
		}
		b, _ := brief.ReadLocalBrief(project)
		fmt.Fprintf(stdout, "brief:         %d bytes (local)\n", len(b))
	}

	sp, err := state.StatePath()
	if err != nil {
		fmt.Fprintln(stdout, "state:         unknown:", err)
		return 0
	}
	ws, _ := summarize.WaitingSessions(sp)
	tw, tf := inject.UnsavedCounts(ws, "")
	if project != "" {
		w, f := inject.UnsavedCounts(ws, project)
		fmt.Fprintf(stdout, "not saved:     %d waiting for consent, %d failed (all projects: %d, %d)\n", w, f, tw, tf)
	} else {
		fmt.Fprintf(stdout, "not saved:     all projects: %d waiting for consent, %d failed\n", tw, tf)
	}
	for _, a := range agents.AgentNames {
		at, other, unknown, ok := inject.LastInject(a, injProject)
		switch {
		case !ok:
		case other != "":
			fmt.Fprintf(stdout, "last inject:   %s none here (last %s in %s)\n", a, at.Format(time.DateTime), other)
		case unknown:
			fmt.Fprintf(stdout, "last inject:   %s %s (project unknown)\n", a, at.Format(time.DateTime))
		default:
			fmt.Fprintf(stdout, "last inject:   %s %s\n", a, at.Format(time.DateTime))
		}
	}
	if c, err := summarize.LoadCatchUp(summarize.CatchUpPath(sp)); err == nil && c.Last != "" {
		fmt.Fprintf(stdout, "catch-up:      last run %s, %d sessions caught in all\n", c.Last, c.Caught)
	} else {
		fmt.Fprintln(stdout, "catch-up:      never run")
	}
	return 0
}
