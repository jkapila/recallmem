package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/memory"
)

func saveEnv(t *testing.T) *fakeServers {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	return fake
}

func runCLI(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(args, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestSaveWritesFileAndSyncs(t *testing.T) {
	fake := saveEnv(t)
	code, out, errOut := runCLI("save", "decision", "early bird price: ₹1,499", "#pricing", "--cwd", t.TempDir())
	if code != 0 || !strings.HasPrefix(out, "saved: - [decision] early bird price: ₹1,499 #pricing") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	path, _ := memory.File("demo")
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "- [decision] early bird price: ₹1,499 #pricing (since ") {
		t.Fatalf("%v\n%s", err, data)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.observations) != 1 || fake.observations[0]["type"] != "project_facts" ||
		fake.observations[0]["topic_key"] != "recallmem/memory/demo" || len(fake.ended) != 1 || fake.ended[0] != "recallmem-memory-demo" {
		t.Fatalf("%v %v", fake.observations, fake.ended)
	}
}

func TestSaveReplaceMessageAndForget(t *testing.T) {
	saveEnv(t)
	cwd := t.TempDir()
	runCLI("save", "decision", "early bird price: ₹1,499", "--cwd", cwd)
	code, out, _ := runCLI("save", "decision", "early bird price: ₹1,999", "--cwd", cwd)
	want := `saved: - [decision] early bird price: ₹1,999 (replaced ₹1,499; undo: recallmem forget "early bird price")`
	if code != 0 || strings.TrimSpace(out) != want {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := runCLI("forget", "Early Bird Price", "--cwd", cwd); code != 0 || !strings.HasPrefix(out, "forgot:") {
		t.Fatalf("%d %q", code, out)
	}
	path, _ := memory.File("demo")
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), ", retired)") {
		t.Fatal(string(data))
	}
	if code, _, _ := runCLI("forget", "nothing here", "--cwd", cwd); code == 0 {
		t.Fatal("unknown key accepted")
	}
}

func TestSaveBadInputExits2(t *testing.T) {
	saveEnv(t)
	for _, args := range [][]string{
		{"save", "idea", "x: y"},
		{"save", "fact"},
		{"save", "fact", "k: " + strings.Repeat("x", 301)},
		{"save", "fact", "k: <private>no</private>"},
		{"save", "fact", "k: v", "tag"},
		{"save", "fact", "k: -----BEGIN PRIVATE KEY----- abc"},
	} {
		if code, _, _ := runCLI(args...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestSaveRedactsAndReportsRules(t *testing.T) {
	saveEnv(t)
	code, out, _ := runCLI("save", "fact", "key: sk-ant-abcdefghijklmnopqrstuvwxyz0123", "--cwd", t.TempDir())
	if code != 0 || !strings.Contains(out, "redacted: anthropic-key=1") || strings.Contains(out, "sk-ant-abc") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestSaveEngramSyncFailureWarns(t *testing.T) {
	saveEnv(t)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/project/current" {
			w.Write([]byte(`{"project":"demo","project_source":"config"}`))
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer down.Close()
	t.Setenv("ENGRAM_URL", down.URL)
	code, out, errOut := runCLI("save", "fact", "k: v", "--cwd", t.TempDir())
	if code != 0 || !strings.HasPrefix(out, "saved:") || !strings.Contains(errOut, "warning: engram sync failed") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	path, _ := memory.File("demo")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestSaveKeepsHashInValue(t *testing.T) {
	saveEnv(t)
	cwd := t.TempDir()
	for _, text := range []string{"color: #ff0000", "issue: see #42"} {
		if code, out, errOut := runCLI("save", "fact", text, "--cwd", cwd); code != 0 || !strings.Contains(out, "- [fact] "+text) {
			t.Fatalf("%q: %d %q %q", text, code, out, errOut)
		}
	}
	if code, _, _ := runCLI("save", "fact", "a:b: v", "--cwd", cwd); code != 2 {
		t.Fatalf("invalid key exit %d", code)
	}
}
