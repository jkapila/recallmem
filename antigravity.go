package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Antigravity (agy) keeps each conversation's readable steps in
// <antigravity-cli>/brain/<id>/.system_generated/logs/transcript.jsonl. Its SQLite
// store (conversations/<id>.db) holds protobuf blobs and is not read. Its hooks live in
// ~/.gemini/config/hooks.json, in a top-level group named "recallmem". Other groups
// in that file belong to other tools and are never touched.

// agGroup is the top-level hooks.json key that RecallMem owns.
const agGroup = "recallmem"

// agFlatEvents are the events whose handlers sit directly in a list. Any other
// event, such as PostToolUse, takes matcher groups: {"matcher", "hooks": [...]}.
var agFlatEvents = map[string]bool{"SessionStart": true, "Stop": true}

// antigravityDir is Antigravity's data folder, ~/.gemini/antigravity-cli.
func antigravityDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity-cli"), nil
}

// antigravityTranscript is the transcript of one conversation.
func antigravityTranscript(id string) (string, error) {
	dir, err := antigravityDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "brain", id, ".system_generated", "logs", "transcript.jsonl"), nil
}

// antigravityHookFile is the hooks file that Antigravity reads.
func antigravityHookFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "config", "hooks.json"), nil
}

// parseAntigravity keeps the user and assistant text of a transcript.jsonl. USER_INPUT
// steps are user text; PLANNER_RESPONSE steps carry the assistant text in content, and
// their tool calls are dropped. Tool results, system messages and checkpoints are skipped.
func parseAntigravity(r io.Reader) ([]Turn, error) {
	var turns []Turn
	err := eachLine(r, func(line []byte) {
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

// agGroupOf returns the recallmem group of a hooks file, or a new one. It is an error
// when the key holds something other than an object.
func agGroupOf(root map[string]any) (map[string]any, error) {
	v, ok := root[agGroup]
	if !ok {
		return map[string]any{}, nil
	}
	g, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%q is not an object, nothing changed", agGroup)
	}
	return g, nil
}

// agEntries returns the handler objects of one event of the group: the list items for
// a flat event, or the hooks inside each matcher group. An event that is not a list is
// an error, so the caller changes nothing.
func agEntries(group map[string]any, event string) ([]map[string]any, error) {
	v, ok := group[event]
	if !ok {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s.%s is not an array, nothing changed", agGroup, event)
	}
	var out []map[string]any
	for _, el := range arr {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		if agFlatEvents[event] {
			out = append(out, m)
			continue
		}
		inner, _ := m["hooks"].([]any)
		for _, h := range inner {
			if hm, ok := h.(map[string]any); ok {
				out = append(out, hm)
			}
		}
	}
	return out, nil
}

// installAntigravity adds RecallMem's handlers to the recallmem group, updates a stale
// command path, and leaves every other group alone. It reports whether root changed.
func installAntigravity(root map[string]any) (bool, error) {
	group, err := agGroupOf(root)
	if err != nil {
		return false, err
	}
	changed := false
	for _, spec := range hookSpecs[agentAntigravity] {
		cmd, err := hookCommand(spec.sub, agentAntigravity)
		if err != nil {
			return false, err
		}
		handlers, err := agEntries(group, spec.event)
		if err != nil {
			return false, err
		}
		found := false
		for _, h := range handlers {
			if c, _ := h["command"].(string); isOurs(c, spec.sub, agentAntigravity) {
				found = true
				if c != cmd {
					h["command"] = cmd
					changed = true
				}
			}
		}
		if found {
			continue
		}
		entry := map[string]any{"type": "command", "command": cmd, "timeout": spec.timeout}
		var item any = entry
		if !agFlatEvents[spec.event] {
			item = map[string]any{"matcher": spec.matcher, "hooks": []any{entry}}
		}
		arr, _ := group[spec.event].([]any)
		group[spec.event] = append(arr, item)
		changed = true
	}
	root[agGroup] = group
	return changed, nil
}

// uninstallAntigravity removes RecallMem's handlers from the recallmem group. A matcher
// group left empty is dropped, an event left empty is dropped, and the group goes when
// nothing is left in it. It reports whether root changed.
func uninstallAntigravity(root map[string]any) (bool, error) {
	if _, ok := root[agGroup]; !ok {
		return false, nil
	}
	group, err := agGroupOf(root)
	if err != nil {
		return false, err
	}
	changed := false
	for _, spec := range hookSpecs[agentAntigravity] {
		if _, err := agEntries(group, spec.event); err != nil {
			return false, err
		}
		arr, ok := group[spec.event].([]any)
		if !ok {
			continue
		}
		kept := []any{}
		for _, el := range arr {
			m, ok := el.(map[string]any)
			if !ok {
				kept = append(kept, el)
				continue
			}
			if agFlatEvents[spec.event] {
				if c, _ := m["command"].(string); isOurs(c, spec.sub, agentAntigravity) {
					changed = true
					continue
				}
				kept = append(kept, m)
				continue
			}
			inner, _ := m["hooks"].([]any)
			var rest []any
			for _, h := range inner {
				if hm, ok := h.(map[string]any); ok {
					if c, _ := hm["command"].(string); isOurs(c, spec.sub, agentAntigravity) {
						changed = true
						continue
					}
				}
				rest = append(rest, h)
			}
			if len(rest) == len(inner) {
				kept = append(kept, m)
				continue
			}
			if len(rest) > 0 {
				m["hooks"] = rest
				kept = append(kept, m)
			}
		}
		if len(kept) == 0 {
			delete(group, spec.event)
		} else {
			group[spec.event] = kept
		}
	}
	if len(group) == 0 {
		delete(root, agGroup)
	} else {
		root[agGroup] = group
	}
	return changed, nil
}

// installedAntigravity reports, for each spec, whether its RecallMem handler is in the group.
func installedAntigravity(root map[string]any) []bool {
	group, _ := root[agGroup].(map[string]any)
	specs := hookSpecs[agentAntigravity]
	out := make([]bool, len(specs))
	for i, spec := range specs {
		handlers, _ := agEntries(group, spec.event)
		for _, h := range handlers {
			if c, _ := h["command"].(string); isOurs(c, spec.sub, agentAntigravity) {
				out[i] = true
			}
		}
	}
	return out
}

// injectJSON wraps the session-start text in Antigravity's SessionStart reply:
// {"injectSteps":[{"systemMessage":{"systemMessage":"<text>"}}]}. Empty text gives {}.
func injectJSON(text string) string {
	if text == "" {
		return "{}"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(map[string]any{
		"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": text}}},
	})
	if err != nil {
		return "{}"
	}
	return buf.String()
}
