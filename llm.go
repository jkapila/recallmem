package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// chatComplete sends one system+user exchange to an OpenAI-compatible
// /chat/completions endpoint and returns the reply text. The input is held to
// llm.max_input_tokens (4 characters per token) by cutting its end, and the
// reply to maxOut tokens. Callers trim by turn first, so this is a backstop.
func chatComplete(ctx context.Context, cfg Config, system, user string, maxOut int, logw io.Writer) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	limit := cfg.MaxInputTokens * 4
	if sys := utf8.RuneCountInString(system); sys+utf8.RuneCountInString(user) > limit {
		user = string([]rune(user)[:max(limit-sys, 0)])
		fmt.Fprintf(logw, "recallmem: LLM input trimmed to %d tokens (llm.max_input_tokens)\n", cfg.MaxInputTokens)
	}
	status, data, err := postChat(ctx, cfg, map[string]any{
		"max_tokens": maxOut,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
	})
	if err != nil {
		return "", fmt.Errorf("llm request: %w", err)
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("llm: HTTP %d: %s", status, truncate(string(data), 300))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("llm: bad JSON: %w", err)
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return "", fmt.Errorf("llm: empty reply")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

// postChat sends a chat completion request with the configured model added to
// payload. It returns the HTTP status and body, and an error only when no
// response arrived.
func postChat(ctx context.Context, cfg Config, payload map[string]any) (int, []byte, error) {
	payload["model"] = cfg.Model
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := cfg.key(); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, data, err
}
