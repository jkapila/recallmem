package main

import (
	"encoding/json"
	"fmt"
	"io"
)

const (
	agentClaude = "claude"
	agentCodex  = "codex"
)

// hookInput is the JSON both Claude Code and Codex send to hook commands on stdin.
type hookInput struct {
	SessionID      string `json:"session_id"`
	CWD            string `json:"cwd"`
	TranscriptPath string `json:"transcript_path"`
}

func readHook(r io.Reader) (hookInput, error) {
	var h hookInput
	if err := json.NewDecoder(r).Decode(&h); err != nil {
		return h, fmt.Errorf("hook input: %w", err)
	}
	if h.SessionID == "" {
		return h, fmt.Errorf("hook input: session_id is empty")
	}
	return h, nil
}

func validAgent(a string) error {
	if a == agentClaude || a == agentCodex {
		return nil
	}
	return fmt.Errorf("--agent must be %q or %q, got %q", agentClaude, agentCodex, a)
}
