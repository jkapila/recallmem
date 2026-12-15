package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/summarize"
)

func runSessions(t *testing.T, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := Run(append([]string{"sessions"}, args...), strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("sessions = %d: %s", code, errOut.String())
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Fatalf("escape bytes in output to a buffer:\n%s", out.String())
	}
	return out.String()
}

func writeSessionFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sessionsHome(t *testing.T) (home, folder, root string) {
	_, home, folder, root = sessionsHomeFake(t)
	return
}

func sessionsHomeFake(t *testing.T) (fake *fakeServers, home, folder, root string) {
	t.Helper()
	fake, srv := newFakeServers(t, "")
	isolateEnv(t, srv.URL, srv.URL)
	home = os.Getenv("HOME")
	t.Setenv("USERPROFILE", home)
	root = filepath.Join(t.TempDir(), "repo")
	folder = filepath.Join(root, "pkg")
	for _, d := range []string{filepath.Join(root, ".git"), folder} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return fake, home, folder, root
}

func claudeFile(home, id, cwd string) (string, string) {
	return filepath.Join(home, ".claude", "projects", "p-"+id, id+".jsonl"), `{"type":"user","cwd":"` + cwd + `"}` + "\n"
}

func TestSessionsEachAgentAndMatchKind(t *testing.T) {
	home, folder, root := sessionsHome(t)
	for id, cwd := range map[string]string{"c-exact": folder, "c-sub": filepath.Join(folder, "deep"), "c-parent": root, "c-variant": strings.ToUpper(folder), "c-other": root + "-x"} {
		p, body := claudeFile(home, id, cwd)
		writeSessionFile(t, p, body)
	}
	writeSessionFile(t, filepath.Join(home, ".claude", "projects", "p-c-exact", "c-exact", "subagents", "a.jsonl"), `{"cwd":"`+folder+`"}`+"\n")
	meta := `{"type":"session_meta","payload":{"id":"%s","cwd":"` + folder + `"}}` + "\n"
	writeSessionFile(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-x-cx1.jsonl"), strings.Replace(meta, "%s", "cx1", 1))
	writeSessionFile(t, filepath.Join(home, ".codex", "archived_sessions", "rollout-x-cx2.jsonl"), strings.Replace(meta, "%s", "cx2", 1))
	writeSessionFile(t, filepath.Join(home, ".omp", "agent", "sessions", "d", "2026-12-01T10-00-00-000Z_omp1.jsonl"), `{"type":"title"}`+"\n"+`{"cwd":"`+folder+`"}`+"\n")
	writeSessionFile(t, filepath.Join(home, ".pi", "agent", "sessions", "d", "2026-12-01T10-00-00-000Z_pi1.jsonl"), `{"cwd":"`+folder+`"}`+"\n")

	out := runSessions(t, "--cwd", folder)
	for _, want := range []string{
		"claude          4  (exact 1, variant 1, sub 1, parent 1)",
		"codex           2  (exact 2)",
		"omp             1  (exact 1)",
		"pi              1  (exact 1)",
		"sub: " + filepath.Join(folder, "deep"),
		"parent: " + root,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"c-other", "a.jsonl"} {
		if strings.Contains(out, bad) {
			t.Errorf("output has %q:\n%s", bad, out)
		}
	}
	if strings.Contains(out, "No Claude sessions here") {
		t.Errorf("claude has sessions, no hint expected:\n%s", out)
	}
	if !strings.Contains(out, "omp1") || !strings.Contains(out, "cx2") { // ids as hooks report them
		t.Errorf("ids missing:\n%s", out)
	}
	// a folder with no Claude session gets the hint
	if o := runSessions(t, "--cwd", t.TempDir()); !strings.Contains(o, "No Claude sessions here") {
		t.Errorf("no hint:\n%s", o)
	}
}

func TestSessionsMemoryStates(t *testing.T) {
	home, folder, _ := sessionsHome(t)
	statePath, _ := state.StatePath()
	ids := []string{"s-saved", "s-processed", "s-waiting", "s-failed", "s-checkpointed", "s-new"}
	for _, id := range ids {
		p, body := claudeFile(home, id, folder)
		writeSessionFile(t, p, body)
	}
	for _, id := range []string{"s-saved", "s-processed"} {
		if err := state.MarkDone(statePath, id); err != nil {
			t.Fatal(err)
		}
	}
	saveSessions(t, statePath,
		summarize.SessionState{Session: "s-saved", Summary: "x"},
		summarize.SessionState{Session: "s-waiting", WaitingAllow: "demo"},
		summarize.SessionState{Session: "s-failed", LastError: "boom"},
		summarize.SessionState{Session: "s-checkpointed", Summary: "x"},
	)
	out := runSessions(t, "--cwd", folder)
	for id, want := range map[string]string{
		"s-saved": "saved", "s-processed": "processed", "s-waiting": "waiting for allow",
		"s-failed": "failed (recallmem retry)", "s-checkpointed": "checkpointed", "s-new": "not seen",
	} {
		var line string
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, id) {
				line = l
			}
		}
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(want)).MatchString(line) {
			t.Errorf("%s: line %q lacks %q", id, line, want)
		}
	}
	// read-only: the run wrote nothing new beside done.json
	if _, err := os.Stat(summarize.SessionsDirFrom(statePath) + "/s-new.json"); err == nil {
		t.Error("sessions wrote a state file for s-new")
	}
}

func TestSessionsAllAndLimit(t *testing.T) {
	home, folder, root := sessionsHome(t)
	for i, cwd := range []string{folder, folder, root} {
		p, body := claudeFile(home, "a"+string(rune('0'+i)), cwd)
		writeSessionFile(t, p, body)
	}
	out := runSessions(t, "--all")
	if !regexp.MustCompile(regexp.QuoteMeta(folder) + `\s+2\s+0\s+0\s+0\s+0`).MatchString(out) {
		t.Errorf("--all lacks the folder row:\n%s", out)
	}
	if o := runSessions(t, "--cwd", folder, "--limit", "1"); !strings.Contains(o, "+2 more") {
		t.Errorf("limit not applied:\n%s", o)
	}
}

// A conversation list that cannot be read is reported, never shown as zero.
func TestSessionsUnreadableAntigravity(t *testing.T) {
	home, folder, _ := sessionsHome(t)
	writeSessionFile(t, filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db"), "this is not a database")
	for _, args := range [][]string{{"--cwd", folder}, {"--all"}} {
		out := runSessions(t, args...)
		if !strings.Contains(out, "could not be read") {
			t.Errorf("%v: unreadable antigravity not reported:\n%s", args, out)
		}
	}
}

func lineWith(out, id string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, id) {
			return l
		}
	}
	return ""
}

// Engram's summary rows decide "saved", whatever done.json says; ":resume:N" ids count too.
func TestSessionsSavedFromEngram(t *testing.T) {
	fake, home, folder, _ := sessionsHomeFake(t)
	for _, id := range []string{"aaaa1111-x", "aaaa2222-x", "bbbb3333-x"} {
		p, body := claudeFile(home, id, folder)
		writeSessionFile(t, p, body)
	}
	fake.recent = []map[string]any{
		{"type": "session_summary", "session_id": "aaaa1111-x", "created_at": "2026-12-04 07:00:09"},
		{"type": "session_summary", "session_id": "aaaa2222-x:resume:2", "created_at": "2026-12-04 07:00:09"},
		{"type": "decision", "session_id": "bbbb3333-x", "created_at": "2026-12-04 07:00:09"}, // not a summary
	}
	out := runSessions(t, "--cwd", folder)
	for id, want := range map[string]string{"aaaa1111-x": "saved", "aaaa2222-x": "saved", "bbbb3333-x": "not seen"} {
		if l := lineWith(out, id); !strings.HasSuffix(strings.TrimSpace(l), want) {
			t.Errorf("%s: %q, want %s", id, l, want)
		}
	}
}

func TestSessionsEngramDownIsUnknown(t *testing.T) {
	_, home, folder, _ := sessionsHomeFake(t)
	t.Setenv("ENGRAM_URL", closedURL(t))
	p, body := claudeFile(home, "s-1", folder)
	writeSessionFile(t, p, body)
	out := runSessions(t, "--cwd", folder)
	if !strings.HasSuffix(strings.TrimSpace(lineWith(out, "s-1")), "unknown") || !strings.Contains(out, "Engram could not be asked") {
		t.Errorf("engram down:\n%s", out)
	}
}

func TestSessionsOlderThanEngramWindowIsUnknown(t *testing.T) {
	fake, home, folder, _ := sessionsHomeFake(t)
	for _, id := range []string{"old-1", "new-1"} {
		p, body := claudeFile(home, id, folder)
		writeSessionFile(t, p, body)
		if id == "old-1" {
			if err := os.Chtimes(p, time.Now(), time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i < 200; i++ {
		fake.recent = append(fake.recent, map[string]any{"type": "decision", "session_id": fmt.Sprint("x", i), "created_at": "2026-12-01 10:00:00"})
	}
	out := runSessions(t, "--cwd", folder)
	if !strings.HasSuffix(strings.TrimSpace(lineWith(out, "old-1")), "unknown") || !strings.HasSuffix(strings.TrimSpace(lineWith(out, "new-1")), "not seen") ||
		!strings.Contains(out, "unknown: older than the newest 200 rows") {
		t.Errorf("window cap:\n%s", out)
	}
}

func TestSessionsCodexSubagentsAreCountedApart(t *testing.T) {
	_, home, folder, _ := sessionsHomeFake(t)
	meta := func(id, source string) string {
		return `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"` + folder + `","source":` + source + `}}` + "\n"
	}
	writeSessionFile(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-x-real1.jsonl"), meta("real1", `"exec"`))
	writeSessionFile(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-x-sub1.jsonl"), meta("sub1", `{"subagent":{"thread_spawn":{}}}`))
	out := runSessions(t, "--cwd", folder)
	if !strings.Contains(out, "codex           1  (exact 1) +1 subagent") || strings.Contains(out, "sub1") {
		t.Errorf("subagent handling:\n%s", out)
	}
}

func TestSessionsRelativeCwd(t *testing.T) {
	home, folder, _ := sessionsHome(t)
	p, body := claudeFile(home, "rel-1", folder)
	writeSessionFile(t, p, body)
	t.Chdir(folder)
	for _, arg := range []string{".", ""} {
		args := []string{}
		if arg != "" {
			args = []string{"--cwd", arg}
		}
		if out := runSessions(t, args...); !strings.Contains(out, "rel-1") {
			t.Errorf("--cwd %q found nothing:\n%s", arg, out)
		}
	}
}
