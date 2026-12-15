package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAllowed(t *testing.T) {
	root := t.TempDir()
	mk := func(p string, git bool) string {
		d := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if git {
			if err := os.Mkdir(filepath.Join(d, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	hq := mk("hq", false)
	sub := mk("hq/mckinsey", false)
	subsub := mk("hq/mckinsey/deck", false)
	repo := mk("hq/Upwork", true)
	inRepo := mk("hq/Upwork/src", false)
	other := mk("other/x", false)
	cfg := Config{RemoteProjects: []string{"hq", "listed"}}
	tests := []struct {
		name, project, cwd string
		want               bool
	}{
		{"listed project", "listed", other, true},
		{"allowed folder itself", "hq", hq, true},
		{"plain subfolder", "mckinsey", sub, true},
		{"plain sub-subfolder", "deck", subsub, true},
		{"nested repo", "upwork", repo, false},
		{"folder inside nested repo", "upwork", inRepo, false},
		{"unlisted ancestors", "x", other, false},
		{"empty cwd is exact match only", "mckinsey", "", false},
		{"empty cwd listed", "listed", "", true},
	}
	for _, tc := range tests {
		if got := Allowed(cfg, tc.project, tc.cwd); got != tc.want {
			t.Errorf("%s: Allowed(%q, %q) = %v, want %v", tc.name, tc.project, tc.cwd, got, tc.want)
		}
	}
}
