// Package agents names the supported agents and decodes their hook input.
package agents

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

const (
	AgentClaude      = "claude"
	AgentCodex       = "codex"
	AgentAntigravity = "antigravity"
	AgentOMP         = "omp"
	AgentPi          = "pi"
)

// HookInput is the JSON hook commands get on stdin. Claude Code and Codex send the
// snake_case fields; Antigravity sends camelCase (protojson) fields for the same data.
type HookInput struct {
	SessionID      string `json:"session_id"`
	CWD            string `json:"cwd"`
	TranscriptPath string `json:"transcript_path"`
	HookEventName  string `json:"hook_event_name"` // PreCompact skips the checkpoint thresholds

	ConversationID string   `json:"conversationId"`
	AGTranscript   string   `json:"transcriptPath"`
	WorkspacePaths []string `json:"workspacePaths"`
}

// ReadHook decodes the hook input and fills the fields that differ by agent. The
// session id comes from session_id or conversationId; the directory from cwd or the
// first workspace path.
func ReadHook(r io.Reader) (HookInput, error) {
	var h HookInput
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

// AgentNames are the values --agent accepts.
var AgentNames = []string{AgentClaude, AgentCodex, AgentAntigravity, AgentOMP, AgentPi}

func ValidAgent(a string) error {
	if slices.Contains(AgentNames, a) {
		return nil
	}
	return fmt.Errorf("--agent must be one of %s, got %q", strings.Join(AgentNames, ", "), a)
}
