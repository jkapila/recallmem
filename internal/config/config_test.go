package config

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestParseTOML(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		want    map[string]map[string]string
		wantErr bool
	}{
		{
			name: "quoted, bare and comments",
			src: `# recallmem config
[llm]
base_url = "https://openrouter.ai/api/v1" # remote
model    = "qwen3-4b"
api_key_env = ""

[summarize]
max_tokens = 4000
`,
			want: map[string]map[string]string{
				"":          {},
				"llm":       {"base_url": "https://openrouter.ai/api/v1", "model": "qwen3-4b", "api_key_env": ""},
				"summarize": {"max_tokens": "4000"},
			},
		},
		{name: "missing equals", src: "[llm]\nmodel\n", wantErr: true},
		{name: "unterminated string", src: "[llm]\nmodel = \"abc\n", wantErr: true},
		{name: "bad header", src: "[llm\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTOML(tt.src)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RECALLMEM_CONFIG", filepath.Join(dir, "missing.toml"))
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, DefaultConfig()) {
		t.Fatalf("missing file should give defaults, got %+v", cfg)
	}

	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[llm]\nbase_url = \"http://x/v1\"\n[summarize]\nmax_tokens = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECALLMEM_CONFIG", path)
	if _, err := LoadConfig(); err == nil {
		t.Fatal("max_tokens = 0 should be rejected")
	}
	if err := os.WriteFile(path, []byte("[llm]\nbase_url = \"http://x/v1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != "http://x/v1" || cfg.Model != "local" || cfg.MaxInputTokens != 8000 {
		t.Fatalf("partial file should keep other defaults, got %+v", cfg)
	}
}

func TestKeyFallback(t *testing.T) {
	t.Setenv("RECALLMEM_TEST_KEY_SET", "from-env")
	t.Setenv("RECALLMEM_TEST_KEY_UNSET", "")
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"env var set wins over api_key", Config{APIKeyEnv: "RECALLMEM_TEST_KEY_SET", APIKey: "from-file"}, "from-env"},
		{"env var unset falls back to api_key", Config{APIKeyEnv: "RECALLMEM_TEST_KEY_UNSET", APIKey: "from-file"}, "from-file"},
		{"env var empty falls back to api_key", Config{APIKeyEnv: "RECALLMEM_TEST_KEY_UNSET", APIKey: "from-file"}, "from-file"},
		{"no env name, api_key used", Config{APIKey: "from-file"}, "from-file"},
		{"no key anywhere", Config{APIKeyEnv: "RECALLMEM_TEST_KEY_UNSET"}, ""},
		{"local, nothing set", Config{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.Key(); got != tt.want {
				t.Fatalf("key() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOpenRouterDefaultKeyEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	t.Setenv("RECALLMEM_CONFIG", path)
	tests := []struct {
		name, file, wantEnv string
	}{
		{"openrouter without api_key_env", "[llm]\nbase_url = \"https://openrouter.ai/api/v1\"\n", "OPENROUTER_API_KEY"},
		{"openrouter with explicit empty", "[llm]\nbase_url = \"https://openrouter.ai/api/v1\"\napi_key_env = \"\"\n", ""},
		{"openrouter with other env name", "[llm]\nbase_url = \"https://openrouter.ai/api/v1\"\napi_key_env = \"MY_KEY\"\n", "MY_KEY"},
		{"local endpoint", "[llm]\nbase_url = \"http://localhost:8080/v1\"\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.APIKeyEnv != tt.wantEnv {
				t.Fatalf("APIKeyEnv = %q, want %q", cfg.APIKeyEnv, tt.wantEnv)
			}
		})
	}
}

func TestWarnKeyPerms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not carry group or other read bits on Windows")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("RECALLMEM_CONFIG", path)
	if err := os.WriteFile(path, []byte("[llm]\napi_key = \"k\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{APIKey: "k"}

	var errOut bytes.Buffer
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	WarnKeyPerms(cfg, &errOut)
	if !strings.Contains(errOut.String(), "warning") || strings.Contains(errOut.String(), "k\"") {
		t.Fatalf("0644 with api_key should warn without printing the key: %q", errOut.String())
	}

	errOut.Reset()
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	WarnKeyPerms(cfg, &errOut)
	if errOut.Len() != 0 {
		t.Fatalf("0600 should not warn: %q", errOut.String())
	}

	errOut.Reset()
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	WarnKeyPerms(Config{}, &errOut)
	if errOut.Len() != 0 {
		t.Fatalf("no api_key in the file should not warn: %q", errOut.String())
	}
}

func TestExampleConfigParses(t *testing.T) {
	data, err := os.ReadFile("../../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseTOML(string(data)); err != nil {
		t.Fatalf("config.example.toml: %v", err)
	}
}

func writeConfigFile(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECALLMEM_CONFIG", path)
}

func TestLimitDefaults(t *testing.T) {
	cfg := DefaultConfig()
	want := Config{
		Checkpoint: CheckpointConfig{EveryTools: 40, EveryMinutes: 20, MinNewTokens: 1500, Enabled: true},
		Inject:     InjectConfig{MaxBytes: 6000, BriefBytes: 1500, MemoryBytes: 2500, RecentTitles: 15},
		Fade:       FadeConfig{RecentMaxAgeDays: 30, BriefFadeDays: 45, BriefKeep: []string{"Overall goal", "Decisions"}},
	}
	if cfg.MaxOutputTokens != 2000 || cfg.BriefMaxOutputTokens != 1000 || cfg.MaxInputTokens != 8000 {
		t.Fatalf("llm defaults = %d/%d/%d", cfg.MaxInputTokens, cfg.MaxOutputTokens, cfg.BriefMaxOutputTokens)
	}
	if !reflect.DeepEqual(cfg.Checkpoint, want.Checkpoint) || !reflect.DeepEqual(cfg.Inject, want.Inject) || !reflect.DeepEqual(cfg.Fade, want.Fade) {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestLimitOverrides(t *testing.T) {
	writeConfigFile(t, `[llm]
brief_max_output_tokens = 700
[checkpoint]
every_tools = 5
every_minutes = 3
min_new_tokens = 100
enabled = false
[inject]
max_bytes = 9000
brief_bytes = 2000
recent_titles = 4
[fade]
recent_max_age_days = 7
brief_fade_days = 10
brief_keep = ["Overall goal"]
`)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BriefMaxOutputTokens != 700 || cfg.Checkpoint.EveryTools != 5 || cfg.Checkpoint.EveryMinutes != 3 ||
		cfg.Checkpoint.MinNewTokens != 100 || cfg.Checkpoint.Enabled || cfg.Inject.MaxBytes != 9000 ||
		cfg.Inject.BriefBytes != 2000 || cfg.Inject.RecentTitles != 4 || cfg.Fade.RecentMaxAgeDays != 7 ||
		cfg.Fade.BriefFadeDays != 10 || !reflect.DeepEqual(cfg.Fade.BriefKeep, []string{"Overall goal"}) {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

func TestLimitValidation(t *testing.T) {
	for _, key := range []string{
		"[summarize]\nmax_tokens = 0\n",
		"[llm]\nbrief_max_output_tokens = -1\n",
		"[checkpoint]\nevery_tools = 0\n",
		"[checkpoint]\nevery_minutes = x\n",
		"[checkpoint]\nmin_new_tokens = 0\n",
		"[inject]\nmax_bytes = 0\n",
		"[inject]\nbrief_bytes = 0\n",
		"[inject]\nrecent_titles = -2\n",
		"[fade]\nrecent_max_age_days = 0\n",
		"[fade]\nbrief_fade_days = 0\n",
		"[checkpoint]\nenabled = yes\n",
	} {
		writeConfigFile(t, key)
		if _, err := LoadConfig(); err == nil {
			t.Errorf("%q should be rejected", key)
		}
	}
}

func TestLimitInjectWarning(t *testing.T) {
	writeConfigFile(t, "[inject]\nmax_bytes = 1000\nbrief_bytes = 1500\n")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	WarnConfig(cfg, &errOut)
	if !strings.Contains(errOut.String(), "inject.max_bytes (1000)") {
		t.Fatalf("no warning on stderr: %q", errOut.String())
	}
	writeConfigFile(t, "")
	cfg, _ = LoadConfig()
	errOut.Reset()
	WarnConfig(cfg, &errOut)
	if errOut.Len() != 0 {
		t.Fatalf("defaults must not warn: %q", errOut.String())
	}
}

func TestDeprecatedSummarizeMaxTokensFallback(t *testing.T) {
	tests := []struct {
		name, src string
		want      int
	}{
		{name: "old key alone is read", src: "[summarize]\nmax_tokens = 4000\n", want: 4000},
		{name: "new key wins over old", src: "[llm]\nmax_input_tokens = 6000\n[summarize]\nmax_tokens = 4000\n", want: 6000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeConfigFile(t, tt.src)
			cfg, err := LoadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.MaxInputTokens != tt.want {
				t.Fatalf("MaxInputTokens = %d, want %d", cfg.MaxInputTokens, tt.want)
			}
			var errOut bytes.Buffer
			WarnConfig(cfg, &errOut)
			if !strings.Contains(errOut.String(), "summarize.max_tokens is deprecated") {
				t.Fatalf("no deprecation note: %q", errOut.String())
			}
		})
	}
}

func TestFallbackModelsParse(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	path := filepath.Join(dir, "config.toml")
	t.Setenv("RECALLMEM_CONFIG", path)
	load := func(v string) (Config, error) {
		if err := os.WriteFile(path, []byte("[llm]\nfallback_models = "+v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadConfig()
	}
	cfg, err := load(`["a/b", "c/d"]  # note`)
	if err != nil || !reflect.DeepEqual(cfg.FallbackModels, []string{"a/b", "c/d"}) {
		t.Fatalf("got %v, %v", cfg.FallbackModels, err)
	}
	for _, bad := range []string{`5`, `"a/b"`, `["a", 3]`, `["a" "b"]`, `["a",]x`, `[""]`, `["a"`} {
		if _, err := load(bad); err == nil {
			t.Errorf("%s should be rejected", bad)
		}
	}
}
