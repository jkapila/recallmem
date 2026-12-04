package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Config is ~/.config/recallmem/config.toml. Missing keys keep their defaults.
type Config struct {
	BaseURL   string // OpenAI-compatible base URL, e.g. http://localhost:8080/v1
	Model     string
	APIKeyEnv string // name of the env var holding the key; empty for no key
	APIKey    string // key written in config.toml; used only when APIKeyEnv is unset
	MaxTokens int    // transcript budget for the summarizer, in tokens
	// Hard ceilings per LLM call. Input is cut at the end; output is sent as max_tokens.
	MaxInputTokens  int
	MaxOutputTokens int

	RemoteProjects []string // engram projects allowed to send transcripts to a remote base_url
	Redact         bool     // mask secrets and PII; always on for a remote base_url
}

// isLocal reports whether base_url points at this machine. A URL that does not
// parse counts as remote, so the fail-closed rules apply.
func (c Config) isLocal() bool {
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// key returns the API key to send: the env var named by APIKeyEnv when it is
// set, otherwise the api_key from config.toml.
func (c Config) key() string {
	if c.APIKeyEnv != "" {
		if k := os.Getenv(c.APIKeyEnv); k != "" {
			return k
		}
	}
	return c.APIKey
}

// keyFileWarning returns a warning when config.toml holds an api_key and other
// users can read the file, or "" otherwise. Windows file modes do not carry this
// information, so it is skipped there.
func keyFileWarning(cfg Config) string {
	if cfg.APIKey == "" || runtime.GOOS == "windows" {
		return ""
	}
	path, err := configPath()
	if err != nil {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if fi.Mode().Perm()&0o044 != 0 {
		return fmt.Sprintf("%s holds api_key and is readable by other users; run: chmod 600 %s", path, path)
	}
	return ""
}

// warnKeyPerms writes keyFileWarning to stderr. It does not refuse to run.
func warnKeyPerms(cfg Config, stderr io.Writer) {
	if msg := keyFileWarning(cfg); msg != "" {
		fmt.Fprintln(stderr, "recallmem: warning:", msg)
	}
}

func defaultConfig() Config {
	return Config{
		BaseURL:         "http://localhost:8080/v1",
		Model:           "local",
		MaxTokens:       8000,
		MaxInputTokens:  8000,
		MaxOutputTokens: 600,
		Redact:          true,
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
	} else if strings.Contains(cfg.BaseURL, "openrouter.ai") {
		cfg.APIKeyEnv = "OPENROUTER_API_KEY"
	}
	cfg.APIKey = tbl["llm"]["api_key"]
	if v, ok := tbl["summarize"]["max_tokens"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s: summarize.max_tokens must be a positive integer", path)
		}
		cfg.MaxTokens = n
	}
	for key, dst := range map[string]*int{"max_input_tokens": &cfg.MaxInputTokens, "max_output_tokens": &cfg.MaxOutputTokens} {
		v, ok := tbl["llm"][key]
		if !ok {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s: llm.%s must be a positive integer", path, key)
		}
		*dst = n
	}
	if v, ok := tbl["privacy"]["remote_projects"]; ok {
		list, err := parseList(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: privacy.remote_projects: %w", path, err)
		}
		cfg.RemoteProjects = list
	}
	if v, ok := tbl["privacy"]["redact"]; ok {
		switch v {
		case "true":
			cfg.Redact = true
		case "false":
			cfg.Redact = false
		default:
			return cfg, fmt.Errorf("%s: privacy.redact must be true or false", path)
		}
	}
	return cfg, nil
}

// parseList reads a TOML array of strings such as ["a", "b"]. Commas inside
// quoted names are not supported.
func parseList(s string) ([]string, error) {
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, errors.New("expected a list like [\"name\"]")
	}
	var out []string
	for _, item := range strings.Split(s[1:len(s)-1], ",") {
		if item = strings.Trim(strings.TrimSpace(item), `"'`); item != "" {
			out = append(out, item)
		}
	}
	return out, nil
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
