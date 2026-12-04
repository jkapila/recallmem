package transcripts

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

// AntigravityDir is Antigravity's data folder, ~/.gemini/antigravity-cli.
func AntigravityDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity-cli"), nil
}

// AntigravityTranscript is the transcript of one conversation.
func AntigravityTranscript(id string) (string, error) {
	dir, err := AntigravityDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "brain", id, ".system_generated", "logs", "transcript.jsonl"), nil
}

// parseAntigravity keeps the user and assistant text of a transcript.jsonl. USER_INPUT
// steps are user text; PLANNER_RESPONSE steps carry the assistant text in content, and
// their tool calls are dropped. Tool results, system messages and checkpoints are skipped.
func parseAntigravity(r io.Reader) ([]Turn, error) {
	var turns []Turn
	err := EachLine(r, func(line []byte) {
		var s struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		if json.Unmarshal(line, &s) != nil {
			return
		}
		switch s.Type {
		case "USER_INPUT":
			turns = appendTurn(turns, "user", s.Content)
		case "PLANNER_RESPONSE":
			turns = appendTurn(turns, "assistant", s.Content)
		}
	})
	return turns, err
}
