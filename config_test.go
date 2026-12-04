package main

import (
	"os"
	"path/filepath"
	"reflect"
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
	if cfg != defaultConfig() {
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
