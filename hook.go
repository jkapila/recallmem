package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

const (
	agentClaude      = "claude"
	agentCodex       = "codex"
	agentAntigravity = "antigravity"
)

// hookInput is the JSON hook commands get on stdin. Claude Code and Codex send the
// snake_case fields; Antigravity sends camelCase (protojson) fields for the same data.
type hookInput struct {
	SessionID      string `json:"session_id"`
	CWD            string `json:"cwd"`
	TranscriptPath string `json:"transcript_path"`

	ConversationID string   `json:"conversationId"`
	AGTranscript   string   `json:"transcriptPath"`
	WorkspacePaths []string `json:"workspacePaths"`
}

// readHook decodes the hook input and fills the fields that differ by agent. The
// session id comes from session_id or conversationId; the directory from cwd or the
// first workspace path.
func readHook(r io.Reader) (hookInput, error) {
	var h hookInput
	if err := json.NewDecoder(r).Decode(&h); err != nil {
		return h, fmt.Errorf("hook input: %w", err)
	}
	if h.SessionID == "" {
		h.SessionID = h.ConversationID
	}
	if h.TranscriptPath == "" {
		h.TranscriptPath = h.AGTranscript
	}
	if h.CWD == "" && len(h.WorkspacePaths) > 0 {
		h.CWD = h.WorkspacePaths[0]
	}
	if h.SessionID == "" {
		return h, fmt.Errorf("hook input: session_id is empty")
	}
	return h, nil
}

// agentNames are the values --agent accepts.
var agentNames = []string{agentClaude, agentCodex, agentAntigravity, agentOMP, agentPi}

func validAgent(a string) error {
	if slices.Contains(agentNames, a) {
		return nil
	}
	return fmt.Errorf("--agent must be one of %s, got %q", strings.Join(agentNames, ", "), a)
}
