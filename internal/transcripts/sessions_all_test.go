package transcripts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// sessionFixture writes claude, codex (live and archived), omp and pi sessions started in
// the folder and in related folders, and returns the folder and its parent (the git root).
func sessionFixture(t *testing.T) (folder, root string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root = filepath.Join(t.TempDir(), "repo")
	folder = filepath.Join(root, "pkg")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	cwds := map[string]string{
		"exact": folder, "sub": filepath.Join(folder, "deep"), "parent": root,
		"variant": strings.ToUpper(folder), "other": filepath.Join(filepath.Dir(root), "elsewhere"),
	}
	for name, cwd := range cwds {
		// claude: the project folder name is lossy, so the cwd inside the file decides
		writeFile(t, filepath.Join(home, ".claude", "projects", claudeProjectDir(cwd), "claude-"+name+".jsonl"),
			`{"type":"file-history-snapshot"}`+"\n"+`{"type":"user","cwd":"`+cwd+`"}`+"\n")
		writeFile(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-2026-12-01T10-00-00-codex-"+name+".jsonl"),
			`{"type":"session_meta","payload":{"id":"codex-`+name+`","cwd":"`+cwd+`"}}`+"\n")
		writeFile(t, filepath.Join(home, ".codex", "archived_sessions", "rollout-2026-11-01T10-00-00-arch-"+name+".jsonl"),
			`{"type":"session_meta","payload":{"id":"arch-`+name+`","cwd":"`+cwd+`"}}`+"\n")
		writeFile(t, filepath.Join(home, ".omp", "agent", "sessions", piDirName(cwd), "2026-12-01T10-00-00-000Z_omp-"+name+".jsonl"),
			`{"type":"title","title":""}`+"\n"+`{"type":"session","cwd":"`+cwd+`"}`+"\n")
		writeFile(t, filepath.Join(home, ".pi", "agent", "sessions", piDirName(cwd), "2026-12-01T10-00-00-000Z_pi-"+name+".jsonl"),
			`{"type":"session","cwd":"`+cwd+`"}`+"\n")
	}
	// a Claude subagent transcript is not a session
	writeFile(t, filepath.Join(home, ".claude", "projects", claudeProjectDir(folder), "claude-exact", "subagents", "agent-1.jsonl"),
		`{"type":"user","cwd":"`+folder+`"}`+"\n")
	return folder, root
}

func TestListAllMatchKinds(t *testing.T) {
	folder, root := sessionFixture(t)
	got := map[string]bool{} // "agent kind id"
	for _, f := range ListAll() {
		got[f.Agent+" "+MatchKind(f.CWD, folder, root)+" "+f.ID] = true
	}
	want := []string{
		"claude exact claude-exact", "claude variant claude-variant", "claude sub claude-sub", "claude parent claude-parent",
		"codex exact codex-exact", "codex exact arch-exact", "codex variant codex-variant", "codex sub codex-sub", "codex parent codex-parent",
		"codex variant arch-variant", "codex sub arch-sub", "codex parent arch-parent",
		"omp exact omp-exact", "omp variant omp-variant", "omp sub omp-sub", "omp parent omp-parent",
		"pi exact pi-exact", "pi variant pi-variant", "pi sub pi-sub", "pi parent pi-parent",
		// listed, but related to nothing
		"claude  claude-other", "codex  codex-other", "codex  arch-other", "omp  omp-other", "pi  pi-other",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing %q", w)
		}
		delete(got, w)
	}
	// nothing else: in particular the Claude subagent file is not a session
	if len(got) != 0 {
		t.Errorf("unexpected sessions: %v", got)
	}
}

func TestMatchKindWindowsAndCase(t *testing.T) {
	for cwd, want := range map[string]string{
		`D:\Work\App`:      "variant",
		"/MNT/d/work/app":  "variant",
		"/mnt/d/work/app":  "exact",
		"/mnt/d/work/appx": "",
	} {
		if got := MatchKind(cwd, "/mnt/d/work/app", ""); got != want {
			t.Errorf("MatchKind(%q) = %q, want %q", cwd, got, want)
		}
	}
}

// SessionsFor picks what is sent to a remote LLM: it must stay exact-folder, live sessions only.
func TestSessionsForStaysExact(t *testing.T) {
	folder, _ := sessionFixture(t)
	home := os.Getenv("HOME")
	// an Antigravity conversation for the folder must not appear either
	writeFile(t, filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db"), "x")
	var got []string
	for _, s := range SessionsFor(folder, 100) {
		got = append(got, s.Agent+":"+strings.TrimSuffix(filepath.Base(s.Path), ".jsonl"))
	}
	want := map[string]bool{
		"claude:claude-exact": true, "codex:rollout-2026-12-01T10-00-00-codex-exact": true,
		"omp:2026-12-01T10-00-00-000Z_omp-exact": true, "pi:2026-12-01T10-00-00-000Z_pi-exact": true,
	}
	if len(got) != len(want) {
		t.Fatalf("SessionsFor = %v, want exactly %v", got, want)
	}
	for _, g := range got {
		if !want[g] {
			t.Errorf("SessionsFor returned %q", g)
		}
	}
}
