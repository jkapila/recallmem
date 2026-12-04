package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/state"
)

// setConfigFile replaces the isolated config.toml with src and returns its path.
func setConfigFile(t *testing.T, src string) string {
	t.Helper()
	path, err := config.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEditRemoteProjects(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		want    string // expected output; ignored when wantErr or unchanged
		changed bool
		wantErr bool
	}{
		{
			name:    "appends to an existing list",
			src:     "[privacy]\nremote_projects = [\"a\"]\n",
			want:    "[privacy]\nremote_projects = [\"a\", \"p\"]\n",
			changed: true,
		},
		{
			name:    "empty list",
			src:     "[privacy]\nremote_projects = []\n",
			want:    "[privacy]\nremote_projects = [\"p\"]\n",
			changed: true,
		},
		{
			name:    "trailing comma in the list",
			src:     "[privacy]\nremote_projects = [\"a\",]\n",
			want:    "[privacy]\nremote_projects = [\"a\", \"p\"]\n",
			changed: true,
		},
		{
			name:    "trailing comment stays on the line",
			src:     "[privacy]\nremote_projects = [\"a\"] # keep me\n",
			want:    "[privacy]\nremote_projects = [\"a\", \"p\"] # keep me\n",
			changed: true,
		},
		{
			name:    "comments and other lines are unchanged",
			src:     "# top comment\n[llm]\nmodel = \"x\"\n\n# privacy notes\n[privacy]\n# redact is on\nredact = true\nremote_projects = [\"a\"]\n\n[inject]\nmax_bytes = 6000\n",
			want:    "# top comment\n[llm]\nmodel = \"x\"\n\n# privacy notes\n[privacy]\n# redact is on\nredact = true\nremote_projects = [\"a\", \"p\"]\n\n[inject]\nmax_bytes = 6000\n",
			changed: true,
		},
		{
			name:    "key added under an existing table",
			src:     "[privacy]\nredact = true\n",
			want:    "[privacy]\nremote_projects = [\"p\"]\nredact = true\n",
			changed: true,
		},
		{
			name:    "table added at the end",
			src:     "[llm]\nmodel = \"x\"\n",
			want:    "[llm]\nmodel = \"x\"\n\n[privacy]\nremote_projects = [\"p\"]\n",
			changed: true,
		},
		{
			name:    "commented example is not a list",
			src:     "# [privacy]\n# remote_projects = [\"mltreelib\"]\n",
			want:    "# [privacy]\n# remote_projects = [\"mltreelib\"]\n\n[privacy]\nremote_projects = [\"p\"]\n",
			changed: true,
		},
		{
			name:    "empty file",
			src:     "",
			want:    "[privacy]\nremote_projects = [\"p\"]\n",
			changed: true,
		},
		{
			name:    "already listed is a no-op",
			src:     "[privacy]\nremote_projects = [\"a\", \"p\"]\n",
			changed: false,
		},
		{
			name:    "multi-line list is refused",
			src:     "[privacy]\nremote_projects = [\n  \"a\",\n]\n",
			wantErr: true,
		},
		{
			name:    "a list that is not a list is refused",
			src:     "[privacy]\nremote_projects = \"a\"\n",
			wantErr: true,
		},
		{
			name:    "an unquoted item is refused",
			src:     "[privacy]\nremote_projects = [a]\n",
			wantErr: true,
		},
		{
			name:    "a repeated key is refused",
			src:     "[privacy]\nremote_projects = [\"a\"]\nremote_projects = [\"b\"]\n",
			wantErr: true,
		},
		{
			name:    "a repeated table is refused",
			src:     "[privacy]\nredact = true\n[privacy]\nredact = false\n",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, changed, err := config.EditRemoteProjects(tt.src, "p")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if changed != tt.changed {
				t.Fatalf("changed = %v, want %v", changed, tt.changed)
			}
			if !changed {
				if out != tt.src {
					t.Fatalf("unchanged input was rewritten: %q", out)
				}
				return
			}
			if out != tt.want {
				t.Fatalf("out = %q\nwant  %q", out, tt.want)
			}
		})
	}
}

func TestValidProjectName(t *testing.T) {
	for _, name := range []string{"demo", "my-app", "app_2.0", "with space"} {
		if err := config.ValidProjectName(name); err != nil {
			t.Errorf("%q refused: %v", name, err)
		}
	}
	for _, name := range []string{"", " lead", "a\"b", "a,b", "a]b", "a#b", "a\nb", "a'b", `a\b`} {
		if err := config.ValidProjectName(name); err == nil {
			t.Errorf("%q accepted, want refused", name)
		}
	}
}

func TestProjectArgAcceptsFlagInAnyOrder(t *testing.T) {
	for _, args := range [][]string{{"demo", "--dry-run"}, {"--dry-run", "demo"}} {
		p, dry, err := projectArg(args)
		if err != nil || p != "demo" || !dry {
			t.Fatalf("projectArg(%v) = %q %v %v", args, p, dry, err)
		}
	}
	if _, _, err := projectArg([]string{"a", "b"}); err == nil {
		t.Fatal("two projects accepted")
	}
	if _, _, err := projectArg([]string{"demo", "--force"}); err == nil {
		t.Fatal("unknown flag accepted")
	}
}

// allow writes a backup first, keeps the example's comments, and the result loads as a list.
func TestAllowWritesBackupAndKeepsComments(t *testing.T) {
	isolateEnv(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	path := setConfigFile(t, exampleConfig)

	var out, errOut bytes.Buffer
	if code := Run([]string{"allow", "demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("allow = %d, stderr=%s", code, errOut.String())
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil || string(bak) != exampleConfig {
		t.Fatalf("backup = %q (%v), want the original file", bak, err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "# RecallMem config. Copy to") || !strings.Contains(string(got), "[privacy]\nremote_projects = [\"demo\"]\n") {
		t.Fatalf("config after allow:\n%s", got)
	}
	cfg, err := config.LoadConfig()
	if err != nil || len(cfg.RemoteProjects) != 1 || cfg.RemoteProjects[0] != "demo" {
		t.Fatalf("loaded RemoteProjects = %v (%v)", cfg.RemoteProjects, err)
	}
	m, err := state.LoadProjects(projectsFile(t))
	if err != nil || m["demo"].Decision != state.DecisionAllowed {
		t.Fatalf("decision not recorded: %+v %v", m, err)
	}
}

func TestAllowDryRunWritesNothing(t *testing.T) {
	isolateEnv(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	path := setConfigFile(t, "[privacy]\nremote_projects = [\"a\"]\n")
	var out, errOut bytes.Buffer
	if code := Run([]string{"allow", "demo", "--dry-run"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("allow --dry-run = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `+ remote_projects = ["a", "demo"]`) || !strings.Contains(out.String(), "nothing written") {
		t.Fatalf("dry run output = %q", out.String())
	}
	if got, _ := os.ReadFile(path); string(got) != "[privacy]\nremote_projects = [\"a\"]\n" {
		t.Fatalf("dry run changed the config: %q", got)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote a backup: %v", err)
	}
}

func TestAllowAlreadyListedIsNoOp(t *testing.T) {
	isolateEnv(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	src := "[privacy]\nremote_projects = [\"demo\"]\n"
	path := setConfigFile(t, src)
	var out, errOut bytes.Buffer
	if code := Run([]string{"allow", "demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("allow = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "already in privacy.remote_projects") {
		t.Fatalf("message = %q", out.String())
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("no-op wrote a backup: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Fatalf("no-op changed the config: %q", got)
	}
}

func TestAllowRefusesMultiLineListAndChangesNothing(t *testing.T) {
	isolateEnv(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	src := "[privacy]\nremote_projects = [\n  \"a\",\n]\n"
	path := setConfigFile(t, src)
	var out, errOut bytes.Buffer
	if code := Run([]string{"allow", "demo"}, strings.NewReader(""), &out, &errOut); code == 0 {
		t.Fatalf("allow succeeded on a multi-line list")
	}
	if !strings.Contains(errOut.String(), "spans several lines") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Fatalf("refused edit changed the config: %q", got)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("refused edit wrote a backup: %v", err)
	}
}

// deny records the answer and leaves the config alone; allow after deny clears it.
func TestDenyRecordsStateOnlyAndAllowClearsIt(t *testing.T) {
	isolateEnv(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	src := "[privacy]\nremote_projects = [\"demo\"]\n"
	path := setConfigFile(t, src)
	var out, errOut bytes.Buffer
	if code := Run([]string{"deny", "demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("deny = %d, stderr=%s", code, errOut.String())
	}
	m, _ := state.LoadProjects(projectsFile(t))
	if m["demo"].Decision != state.DecisionDenied {
		t.Fatalf("decision = %+v, want denied", m["demo"])
	}
	if !strings.Contains(out.String(), "still in privacy.remote_projects") {
		t.Fatalf("deny did not say the project is still listed: %q", out.String())
	}
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Fatalf("deny changed the config: %q", got)
	}

	out.Reset()
	if code := Run([]string{"deny", "demo"}, strings.NewReader(""), &out, &errOut); code != 0 || !strings.Contains(out.String(), "already denied") {
		t.Fatalf("second deny = %d %q", code, out.String())
	}
	if code := Run([]string{"allow", "demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("allow = %d", code)
	}
	m, _ = state.LoadProjects(projectsFile(t))
	if m["demo"].Decision != state.DecisionAllowed {
		t.Fatalf("allow did not clear the denial: %+v", m["demo"])
	}
}

func TestDenyDryRunWritesNothing(t *testing.T) {
	isolateEnv(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	var out, errOut bytes.Buffer
	if code := Run([]string{"deny", "demo", "--dry-run"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("deny --dry-run = %d", code)
	}
	if _, err := os.Stat(projectsFile(t)); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote projects.json: %v", err)
	}
}

// auto_allow_new lists a new project without asking; the block says so and how to undo it.
func TestAutoAllowNewListsNewProject(t *testing.T) {
	firstRunDay(t)
	_, srv := newFakeServers(t, validSummary)
	isolateEnv(t, remoteHost, srv.URL)
	setConfigFile(t, "[llm]\nbase_url = \""+remoteHost+"/v1\"\n[privacy]\nauto_allow_new = true\n")

	out, _ := injectOut(t, "/work/demo")
	if want := inject.FirstRunAuto("demo", "llm.remote.example"); out != want {
		t.Fatalf("stdout = %q\nwant   %q", out, want)
	}
	cfg, err := config.LoadConfig()
	if err != nil || len(cfg.RemoteProjects) != 1 || cfg.RemoteProjects[0] != "demo" {
		t.Fatalf("config after auto-allow: %v (%v)", cfg.RemoteProjects, err)
	}
	if !cfg.AutoAllowNew {
		t.Fatal("auto_allow_new not read")
	}
	if len(inject.FirstRunAuto("demo", "llm.remote.example")) >= inject.FirstRunBytes {
		t.Fatalf("auto-allow block is too long")
	}
	// The project is listed now, so the next session gets the plain allowed block.
	if out2, _ := injectOut(t, "/work/demo"); out2 != inject.FirstRunAllowed("demo", "llm.remote.example") {
		t.Fatalf("second session = %q", out2)
	}
}

// A denied project stays skipped, even with auto_allow_new on.
func TestAutoAllowNewRespectsDenial(t *testing.T) {
	firstRunDay(t)
	_, srv := newFakeServers(t, validSummary)
	isolateEnv(t, remoteHost, srv.URL)
	src := "[llm]\nbase_url = \"" + remoteHost + "/v1\"\n[privacy]\nauto_allow_new = true\n"
	path := setConfigFile(t, src)
	if err := state.UpdateProject("demo", func(r *state.ProjectRecord) { r.Decision = state.DecisionDenied }); err != nil {
		t.Fatal(err)
	}
	out, _ := injectOut(t, "/work/demo")
	if out != "" {
		t.Fatalf("denied project printed %q", out)
	}
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Fatalf("auto-allow edited a denied project's config: %q", got)
	}
}

func TestAutoAllowNewConfigValue(t *testing.T) {
	isolateEnv(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	for src, want := range map[string]struct {
		on  bool
		err bool
	}{
		"[privacy]\nauto_allow_new = true\n":  {on: true},
		"[privacy]\nauto_allow_new = false\n": {on: false},
		"[privacy]\nauto_allow_new = maybe\n": {err: true},
	} {
		setConfigFile(t, src)
		cfg, err := config.LoadConfig()
		if (err != nil) != want.err || (!want.err && cfg.AutoAllowNew != want.on) {
			t.Fatalf("%q: AutoAllowNew=%v err=%v", src, cfg.AutoAllowNew, err)
		}
	}
}
