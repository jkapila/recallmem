package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config is ~/.config/recallmem/config.toml. Missing keys keep their defaults.
type Config struct {
	BaseURL   string // OpenAI-compatible base URL, e.g. http://localhost:8080/v1
	Model     string
	APIKeyEnv string // name of the env var holding the key; empty for no key
	MaxTokens int    // transcript budget for the summarizer
}

func defaultConfig() Config {
	return Config{
		BaseURL:   "http://localhost:8080/v1",
		Model:     "local",
		MaxTokens: 8000,
	}
}

func configPath() (string, error) {
	if p := os.Getenv("RECALLMEM_CONFIG"); p != "" {
		return p, nil
	}
	return userDir("XDG_CONFIG_HOME", ".config", "recallmem", "config.toml")
}

// userDir joins $xdgVar (or ~/<fallback>) with the rest of the path.
func userDir(xdgVar string, fallback string, rest ...string) (string, error) {
	base := os.Getenv(xdgVar)
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, fallback)
	}
	return filepath.Join(append([]string{base}, rest...)...), nil
}

func loadConfig() (Config, error) {
	cfg := defaultConfig()
	path, err := configPath()
	if err != nil {
		return cfg, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	tbl, err := parseTOML(string(data))
	if err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if v, ok := tbl["llm"]["base_url"]; ok {
		cfg.BaseURL = v
	}
	if v, ok := tbl["llm"]["model"]; ok {
		cfg.Model = v
	}
	if v, ok := tbl["llm"]["api_key_env"]; ok {
		cfg.APIKeyEnv = v
	}
	if v, ok := tbl["summarize"]["max_tokens"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s: summarize.max_tokens must be a positive integer", path)
		}
		cfg.MaxTokens = n
	}
	return cfg, nil
}

// parseTOML reads the small subset the config uses: [table] headers and
// key = value lines, where value is a quoted string or a bare word or number.
// shortcut: no arrays, nested tables or multi-line strings, switch to a TOML library if the config grows
func parseTOML(src string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{"": {}}
	section := ""
	for i, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: bad table header", i+1)
			}
			section = strings.TrimSpace(line[1 : len(line)-1])
			if out[section] == nil {
				out[section] = map[string]string{}
			}
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected key = value", i+1)
		}
		v, err := parseValue(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		out[section][strings.TrimSpace(key)] = v
	}
	return out, nil
}

func parseValue(s string) (string, error) {
	if strings.HasPrefix(s, `"`) {
		end := strings.Index(s[1:], `"`)
		if end < 0 {
			return "", errors.New("unterminated string")
		}
		return s[1 : end+1], nil
	}
	if i := strings.Index(s, "#"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s), nil
}
