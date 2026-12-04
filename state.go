package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// doneState maps session id to the time it was summarized.
type doneState map[string]string

func statePath() (string, error) {
	if p := os.Getenv("RECALLMEM_STATE"); p != "" {
		return p, nil
	}
	return userDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "done.json")
}

func loadState(path string) (doneState, error) {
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

// writeFileAtomic writes data to a temp file in the same folder and renames it over
// path, so a crash never leaves a half-written file. The mode is applied to the new file.
func writeFileAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// markDone records a session as summarized. It writes to a temp file and renames
// it, so a crash never leaves a half-written state file.
// shortcut: no file lock, two summaries finishing at the same moment can lose one entry; the topic-key upsert keeps a repeat harmless. Add flock if that shows up.
func markDone(path, sessionID string) error {
	s, err := loadState(path)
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
