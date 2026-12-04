package main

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
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, defaultConfig()) {
		t.Fatalf("missing file should give defaults, got %+v", cfg)
	}

	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[llm]\nbase_url = \"http://x/v1\"\n[summarize]\nmax_tokens = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECALLMEM_CONFIG", path)
	if _, err := loadConfig(); err == nil {
		t.Fatal("max_tokens = 0 should be rejected")
	}
	if err := os.WriteFile(path, []byte("[llm]\nbase_url = \"http://x/v1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != "http://x/v1" || cfg.Model != "local" || cfg.MaxTokens != 8000 {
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
			if got := tt.cfg.key(); got != tt.want {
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
			cfg, err := loadConfig()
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
	warnKeyPerms(cfg, &errOut)
	if !strings.Contains(errOut.String(), "warning") || strings.Contains(errOut.String(), "k\"") {
		t.Fatalf("0644 with api_key should warn without printing the key: %q", errOut.String())
	}

	errOut.Reset()
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	warnKeyPerms(cfg, &errOut)
	if errOut.Len() != 0 {
		t.Fatalf("0600 should not warn: %q", errOut.String())
	}

	errOut.Reset()
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	warnKeyPerms(Config{}, &errOut)
	if errOut.Len() != 0 {
		t.Fatalf("no api_key in the file should not warn: %q", errOut.String())
	}
}

func TestExampleConfigParses(t *testing.T) {
	data, err := os.ReadFile("config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseTOML(string(data)); err != nil {
		t.Fatalf("config.example.toml: %v", err)
	}
}
