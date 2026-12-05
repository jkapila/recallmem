package transcripts

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jkapila/recallmem/internal/agents"
)

// parsePiSession reads an omp or pi session file (JSONL). Only "message" lines with a
// user or assistant role count; their text blocks are kept. Tool calls, tool results,
// thinking, custom messages and session metadata are dropped.
func parsePiSession(r io.Reader) ([]Turn, error) {
	var turns []Turn
	err := EachLine(r, func(line []byte) {
		var m struct {
			Type    string `json:"type"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &m) != nil || m.Type != "message" {
			return
		}
		if m.Message.Role != "user" && m.Message.Role != "assistant" {
			return
		}
		var s string
		if json.Unmarshal(m.Message.Content, &s) == nil {
			turns = appendTurn(turns, m.Message.Role, s)
			return
		}
		var blocks []textBlock
		if json.Unmarshal(m.Message.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			if b.Type == "text" {
				turns = appendTurn(turns, m.Message.Role, b.Text)
			}
		}
	})
	return turns, err
}

// PiSessionPath finds a session file by id: <sessions>/<cwd folder>/<timestamp>_<id>.jsonl.
// The folder name encodes the cwd, so the search uses only the id.
func PiSessionPath(agent, id string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	sub := ".omp"
	if agent == agents.AgentPi {
		sub = ".pi"
	}
	matches, _ := filepath.Glob(filepath.Join(home, sub, "agent", "sessions", "*", "*_"+id+".jsonl"))
	if len(matches) == 0 {
		return "", fmt.Errorf("no %s session file for %s: %w", agent, id, ErrNoTranscript)
	}
	return matches[0], nil
}
