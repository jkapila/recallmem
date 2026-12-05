// Package transcripts reads the user and assistant text of each agent's sessions.
package transcripts

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jkapila/recallmem/internal/agents"
)

// Turn is one user or assistant text message from a transcript.
type Turn struct {
	Role string
	Text string
}

// ParseTranscript reads a JSONL transcript in the format of the given agent
// and keeps only the user and assistant text.
func ParseTranscript(agent string, r io.Reader) ([]Turn, error) {
	switch agent {
	case agents.AgentClaude:
		return parseClaude(r)
	case agents.AgentCodex:
		return parseCodex(r)
	case agents.AgentAntigravity:
		return parseAntigravity(r)
	case agents.AgentOMP, agents.AgentPi:
		return parsePiSession(r)
	}
	return nil, fmt.Errorf("unknown agent %q", agent)
}

// EachLine calls fn with every non-empty line. It has no line length limit.
func EachLine(r io.Reader, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		line, err := br.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			fn(line)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

type claudeLine struct {
	Type    string `json:"type"`
	IsMeta  bool   `json:"isMeta"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// parseClaude keeps plain user prompts and the text blocks of assistant
// messages. Tool calls, tool results, thinking and meta lines are dropped.
func parseClaude(r io.Reader) ([]Turn, error) {
	var turns []Turn
	err := EachLine(r, func(line []byte) {
		var m claudeLine
		if json.Unmarshal(line, &m) != nil || m.IsMeta {
			return
		}
		if m.Type != "user" && m.Type != "assistant" {
			return
		}
		var s string
		if json.Unmarshal(m.Message.Content, &s) == nil {
			turns = appendTurn(turns, m.Type, s)
			return
		}
		var blocks []textBlock
		if json.Unmarshal(m.Message.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			if b.Type == "text" {
				turns = appendTurn(turns, m.Type, b.Text)
			}
		}
	})
	return turns, err
}

type CodexLine struct {
	Type    string `json:"type"`
	Payload struct {
		Type    string      `json:"type"`
		Role    string      `json:"role"`
		Content []textBlock `json:"content"`
	} `json:"payload"`
}

// parseCodex keeps the message response items with the user or assistant role.
// Developer messages and event_msg duplicates are dropped.
func parseCodex(r io.Reader) ([]Turn, error) {
	var turns []Turn
	err := EachLine(r, func(line []byte) {
		var m CodexLine
		if json.Unmarshal(line, &m) != nil {
			return
		}
		if m.Type != "response_item" || m.Payload.Type != "message" {
			return
		}
		if m.Payload.Role != "user" && m.Payload.Role != "assistant" {
			return
		}
		for _, b := range m.Payload.Content {
			if b.Type == "input_text" || b.Type == "output_text" {
				turns = appendTurn(turns, m.Payload.Role, b.Text)
			}
		}
	})
	return turns, err
}

// PrivateRe matches a <private> span, case-insensitive and multi-line. An
// unclosed tag hides to the end of its turn.
var PrivateRe = regexp.MustCompile(`(?is)<private>.*?(?:</private>|\z)`)

// HidePrivate removes <private> spans from every turn before anything else sees
// the text. Turns left empty are dropped. It returns the number of spans removed.
func HidePrivate(turns []Turn) ([]Turn, int) {
	var kept []Turn
	n := 0
	for _, t := range turns {
		if !strings.Contains(strings.ToLower(t.Text), "<private>") {
			kept = append(kept, t)
			continue
		}
		n += len(PrivateRe.FindAllStringIndex(t.Text, -1))
		t.Text = strings.TrimSpace(PrivateRe.ReplaceAllString(t.Text, ""))
		if t.Text != "" {
			kept = append(kept, t)
		}
	}
	return kept, n
}

func appendTurn(turns []Turn, role, text string) []Turn {
	text = strings.TrimSpace(text)
	if text == "" {
		return turns
	}
	return append(turns, Turn{Role: role, Text: text})
}

// ErrNoTranscript means the agent never wrote a transcript for the session.
var ErrNoTranscript = errors.New("no transcript")

// TranscriptPath returns the hook's transcript_path when set, otherwise the
// default location for the agent.
func TranscriptPath(agent string, h agents.HookInput) (string, error) {
	if h.TranscriptPath != "" {
		return h.TranscriptPath, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch agent {
	case agents.AgentAntigravity:
		return AntigravityTranscript(h.SessionID)
	case agents.AgentOMP, agents.AgentPi:
		return PiSessionPath(agent, h.SessionID)
	case agents.AgentClaude:
		return filepath.Join(home, ".claude", "projects", claudeProjectDir(h.CWD), h.SessionID+".jsonl"), nil
	case agents.AgentCodex:
		matches, _ := filepath.Glob(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*"+h.SessionID+".jsonl"))
		if len(matches) > 0 {
			return matches[0], nil
		}
		return "", fmt.Errorf("no codex rollout for session %s: %w", h.SessionID, ErrNoTranscript)
	}
	return "", fmt.Errorf("unknown agent %q", agent)
}

// claudeProjectDir is Claude Code's folder name for a working directory:
// every character that is not a letter, digit or dash becomes a dash.
func claudeProjectDir(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		if r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// TrimTail keeps the newest turns that fit in maxTokens (4 characters per
// token). If the newest turn alone is too big, only its end is kept.
func TrimTail(turns []Turn, maxTokens int) []Turn {
	budget := maxTokens * 4
	if budget <= 0 {
		return nil
	}
	used := 0
	start := len(turns)
	for i := len(turns) - 1; i >= 0; i-- {
		n := utf8.RuneCountInString(turns[i].Text)
		if used+n > budget {
			if start == len(turns) {
				// shortcut: cuts one oversized turn mid-sentence, upgrade to sentence-aware cutting if summaries lose context
				turns[i].Text = string([]rune(turns[i].Text)[n-budget:])
				return turns[i : i+1]
			}
			break
		}
		used += n
		start = i
	}
	return turns[start:]
}

// RenderTurns turns the kept turns into the text sent to the summarizer.
func RenderTurns(turns []Turn) string {
	var b strings.Builder
	for _, t := range turns {
		label := "USER"
		if t.Role == "assistant" {
			label = "ASSISTANT"
		}
		b.WriteString(label + ": " + t.Text + "\n\n")
	}
	return b.String()
}
