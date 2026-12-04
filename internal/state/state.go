// Package state keeps what RecallMem records between runs, and starts detached runs.
package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/jkapila/recallmem/internal/config"
)

// doneState maps session id to the time it was summarized.
type doneState map[string]string

func StatePath() (string, error) {
	if p := os.Getenv("RECALLMEM_STATE"); p != "" {
		return p, nil
	}
	return config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "done.json")
}

func LoadState(path string) (doneState, error) {
	s := doneState{}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return s, nil
}

// MarkDone records a session as summarized. It writes to a temp file and renames
// it, so a crash never leaves a half-written state file.
// shortcut: no file lock, two summaries finishing at the same moment can lose one entry; the topic-key upsert keeps a repeat harmless. Add flock if that shows up.
func MarkDone(path, sessionID string) error {
	s, err := LoadState(path)
	if err != nil {
		return err
	}
	s[sessionID] = time.Now().UTC().Format(time.RFC3339)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Now is the clock. Tests replace it to move time.
var Now = time.Now
