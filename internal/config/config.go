// Package config reads and edits ~/.config/recallmem/config.toml.
package config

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
	BaseURL string // OpenAI-compatible base URL, e.g. http://localhost:8080/v1
	Model   string
	// FallbackModels are tried in order, with the same base_url and key, when Model fails.
	FallbackModels []string
	APIKeyEnv      string // name of the env var holding the key; empty for no key
	APIKey         string // Key written in config.toml; used only when APIKeyEnv is unset
	// Hard ceilings per LLM call. Input is cut at the end; output is sent as max_tokens.
	// MaxInputTokens also budgets the transcript for a summary.
	MaxInputTokens       int
	MaxOutputTokens      int    // session summary reply
	BriefMaxOutputTokens int    // project brief reply
	Reasoning            string // "default" sends nothing; "off" or "low" for OpenRouter only

	RemoteProjects []string // engram projects allowed to send transcripts to a remote base_url
	Redact         bool     // mask secrets and PII; always on for a remote base_url
	AutoAllowNew   bool     // allow a new project without asking; weakens the privacy gate

	BriefSeedCount int // session summaries that brief --seed reads
	// StarterHistory is how many past sessions of the folder the starter brief reads; 0 turns it off.
	StarterHistory int
	// StarterMaxInputBytes caps starter docs and history before prompt/wrapper bytes.
	StarterMaxInputBytes int

	// OldMaxTokens is set when the deprecated [summarize] max_tokens key is used.
	OldMaxTokens bool

	Checkpoint CheckpointConfig
	Inject     InjectConfig
	Fade       FadeConfig
}

// CheckpointConfig controls the rolling per-turn checkpoints ([checkpoint]).
type CheckpointConfig struct {
	EveryTools   int  // tool calls since the last checkpoint that trigger one
	EveryMinutes int  // minutes since the last checkpoint that trigger one
	MinNewTokens int  // new conversation text (estimated) needed before a checkpoint runs
	Enabled      bool // false turns the checkpoint hook into a no-op
}

// InjectConfig sets the size of the session-start text ([inject]).
type InjectConfig struct {
	MaxBytes     int // total cap for inject
	BriefBytes   int // cap for the project brief
	MemoryBytes  int // ceiling for the Memory block; it is never cut by max_bytes
	RecentTitles int // observation titles under Recent memory
}

// FadeConfig sets how old memory stops being injected ([fade]).
type FadeConfig struct {
	RecentMaxAgeDays int      // recent memory older than this (by created_at) is left out
	BriefFadeDays    int      // brief bullets not seen for this long are dropped
	BriefKeep        []string // brief sections whose bullets never fade
}

// IsLocal reports whether base_url points at this machine. A URL that does not
// parse counts as remote, so the fail-closed rules apply.
func (c Config) IsLocal() bool {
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

// Key returns the API key to send: the env var named by APIKeyEnv when it is
// set, otherwise the api_key from config.toml.
func (c Config) Key() string {
	if c.APIKeyEnv != "" {
		if k := os.Getenv(c.APIKeyEnv); k != "" {
			return k
		}
	}
	return c.APIKey
}

// KeyFileWarning returns a warning when config.toml holds an api_key and other
// users can read the file, or "" otherwise. Windows file modes do not carry this
// information, so it is skipped there.
func KeyFileWarning(cfg Config) string {
	if cfg.APIKey == "" || runtime.GOOS == "windows" {
		return ""
	}
	path, err := ConfigPath()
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

// WarnKeyPerms writes keyFileWarning to stderr. It does not refuse to run.
func WarnKeyPerms(cfg Config, stderr io.Writer) {
	if msg := KeyFileWarning(cfg); msg != "" {
		fmt.Fprintln(stderr, "recallmem: warning:", msg)
	}
}

func DefaultConfig() Config {
	return Config{
		BaseURL:              "http://localhost:8080/v1",
		Model:                "local",
		MaxInputTokens:       8000,
		MaxOutputTokens:      2000,
		BriefMaxOutputTokens: 1000,
		Reasoning:            "default",
		Redact:               true,
		BriefSeedCount:       20,
		StarterHistory:       5,
		StarterMaxInputBytes: 131072,
		Checkpoint:           CheckpointConfig{EveryTools: 40, EveryMinutes: 20, MinNewTokens: 1500, Enabled: true},
		Inject:               InjectConfig{MaxBytes: 6000, BriefBytes: 3000, MemoryBytes: 2500, RecentTitles: 15},
		Fade:                 FadeConfig{RecentMaxAgeDays: 30, BriefFadeDays: 45, BriefKeep: []string{"Overall goal", "Decisions"}},
	}
}

// positiveInts maps each positive-integer config key to the field it sets. The
// key is "section.name".
func positiveInts(cfg *Config) map[string]*int {
	return map[string]*int{
		"llm.max_input_tokens":        &cfg.MaxInputTokens,
		"llm.max_output_tokens":       &cfg.MaxOutputTokens,
		"llm.brief_max_output_tokens": &cfg.BriefMaxOutputTokens,
		"checkpoint.every_tools":      &cfg.Checkpoint.EveryTools,
		"checkpoint.every_minutes":    &cfg.Checkpoint.EveryMinutes,
		"checkpoint.min_new_tokens":   &cfg.Checkpoint.MinNewTokens,
		"inject.max_bytes":            &cfg.Inject.MaxBytes,
		"inject.brief_bytes":          &cfg.Inject.BriefBytes,
		"inject.memory_bytes":         &cfg.Inject.MemoryBytes,
		"inject.recent_titles":        &cfg.Inject.RecentTitles,
		"fade.recent_max_age_days":    &cfg.Fade.RecentMaxAgeDays,
		"fade.brief_fade_days":        &cfg.Fade.BriefFadeDays,
		"brief.seed_count":            &cfg.BriefSeedCount,
	}
}

// ConfigWarnings returns the warnings about a valid config that do not stop a run.
func ConfigWarnings(cfg Config) []string {
	var w []string
	if cfg.OldMaxTokens {
		w = append(w, "summarize.max_tokens is deprecated, use llm.max_input_tokens (the old key is still read when the new one is not set)")
	}
	if cfg.Inject.MaxBytes < cfg.Inject.BriefBytes {
		w = append(w, fmt.Sprintf("inject.max_bytes (%d) is smaller than inject.brief_bytes (%d), so the brief alone fills the inject budget", cfg.Inject.MaxBytes, cfg.Inject.BriefBytes))
	}
	return w
}

// WarnConfig writes configWarnings to stderr. It does not stop the run.
func WarnConfig(cfg Config, stderr io.Writer) {
	for _, msg := range ConfigWarnings(cfg) {
		fmt.Fprintln(stderr, "recallmem: warning:", msg)
	}
}

func ConfigPath() (string, error) {
	if p := os.Getenv("RECALLMEM_CONFIG"); p != "" {
		return p, nil
	}
	return UserDir("XDG_CONFIG_HOME", ".config", "recallmem", "config.toml")
}

// UserDir joins $xdgVar (or ~/<fallback>) with the rest of the path.
func UserDir(xdgVar string, fallback string, rest ...string) (string, error) {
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

func LoadConfig() (Config, error) {
	cfg := DefaultConfig()
	path, err := ConfigPath()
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
	if v, ok := tbl["llm"]["fallback_models"]; ok {
		list, err := parseStringArray(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: llm.fallback_models %w", path, err)
		}
		cfg.FallbackModels = list
	}
	if v, ok := tbl["llm"]["api_key_env"]; ok {
		cfg.APIKeyEnv = v
	} else if strings.Contains(cfg.BaseURL, "openrouter.ai") {
		cfg.APIKeyEnv = "OPENROUTER_API_KEY"
	}
	cfg.APIKey = tbl["llm"]["api_key"]
	if v, ok := tbl["llm"]["reasoning"]; ok {
		switch v {
		case "default", "off", "low":
			cfg.Reasoning = v
		default:
			return cfg, fmt.Errorf("%s: llm.reasoning must be default, off or low", path)
		}
	}
	for key, dst := range positiveInts(&cfg) {
		section, name, _ := strings.Cut(key, ".")
		v, ok := tbl[section][name]
		if !ok {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s: %s must be a positive integer", path, key)
		}
		*dst = n
	}
	if v, ok := tbl["starter"]["history_sessions"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return cfg, fmt.Errorf("%s: starter.history_sessions must be zero or a positive integer", path)
		}
		cfg.StarterHistory = n
	}
	if v, ok := tbl["starter"]["max_input_bytes"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: starter.max_input_bytes must be an integer", path)
		}
		if n > 0 {
			cfg.StarterMaxInputBytes = n
		}
	}
	// summarize.max_tokens is the old name of llm.max_input_tokens. It is read only
	// when the new key is not set.
	if v, ok := tbl["summarize"]["max_tokens"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s: summarize.max_tokens must be a positive integer", path)
		}
		cfg.OldMaxTokens = true
		if _, set := tbl["llm"]["max_input_tokens"]; !set {
			cfg.MaxInputTokens = n
		}
	}
	if v, ok := tbl["checkpoint"]["enabled"]; ok {
		b, err := parseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: checkpoint.enabled must be true or false", path)
		}
		cfg.Checkpoint.Enabled = b
	}
	if v, ok := tbl["fade"]["brief_keep"]; ok {
		list, err := parseList(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: fade.brief_keep: %w", path, err)
		}
		cfg.Fade.BriefKeep = list
	}
	if v, ok := tbl["privacy"]["remote_projects"]; ok {
		list, err := parseList(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: privacy.remote_projects: %w", path, err)
		}
		cfg.RemoteProjects = list
	}
	if v, ok := tbl["privacy"]["auto_allow_new"]; ok {
		b, err := parseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: privacy.auto_allow_new must be true or false", path)
		}
		cfg.AutoAllowNew = b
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

func parseBool(s string) (bool, error) {
	switch s {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errors.New("not a boolean")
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

// parseStringArray reads a one-line TOML array of non-empty quoted strings.
func parseStringArray(v string) ([]string, error) {
	bad := errors.New(`must be an array of non-empty strings, like ["a/b", "c/d"]`)
	if !strings.HasPrefix(v, "[") || !strings.HasSuffix(v, "]") {
		return nil, bad
	}
	inner := strings.TrimSpace(v[1 : len(v)-1])
	var out []string
	for inner != "" {
		if inner[0] != '"' {
			return nil, bad
		}
		end := strings.Index(inner[1:], `"`)
		if end < 1 {
			return nil, bad
		}
		out = append(out, inner[1:end+1])
		inner = strings.TrimSpace(inner[end+2:])
		if inner == "" {
			break
		}
		if inner[0] != ',' {
			return nil, bad
		}
		inner = strings.TrimSpace(inner[1:])
	}
	return out, nil
}
