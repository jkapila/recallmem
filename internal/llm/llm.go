// Package llm calls the model and checks the sections of its reply.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/textcut"
)

// ReasoningNoted makes the llm.reasoning note print once per process.
var ReasoningNoted atomic.Bool

// chatReply is the part of a chat completion the callers read. Reasoning text is
// never read: it is the model's scratch work, not the answer.
type chatReply struct {
	Text             string
	FinishReason     string
	CompletionTokens *int
	ReasoningTokens  *int
}

// ParseReply reads the text, finish_reason and token counts of a chat completion.
// content may be a string or null; null means no text.
func ParseReply(data []byte) (chatReply, error) {
	var out struct {
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
			Message      struct {
				Content *string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			CompletionTokens *int `json:"completion_tokens"`
			ReasoningTokens  *int `json:"reasoning_tokens"`
			Details          struct {
				ReasoningTokens *int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return chatReply{}, err
	}
	var r chatReply
	if len(out.Choices) > 0 {
		c := out.Choices[0]
		if c.Message.Content != nil {
			r.Text = strings.TrimSpace(*c.Message.Content)
		}
		if c.FinishReason != nil {
			r.FinishReason = *c.FinishReason
		}
	}
	r.CompletionTokens = out.Usage.CompletionTokens
	r.ReasoningTokens = out.Usage.ReasoningTokens
	if out.Usage.Details.ReasoningTokens != nil {
		r.ReasoningTokens = out.Usage.Details.ReasoningTokens
	}
	return r, nil
}

// emptyReplyError names what the model returned instead of text. A reasoning model
// that ran out of tokens shows finish_reason=length with reasoning tokens.
func emptyReplyError(r chatReply) error {
	fr := r.FinishReason
	if fr == "" {
		fr = "unknown"
	}
	parts := []string{"finish_reason=" + fr}
	if r.CompletionTokens != nil {
		parts = append(parts, fmt.Sprintf("%d completion tokens", *r.CompletionTokens))
	}
	if r.ReasoningTokens != nil {
		parts = append(parts, fmt.Sprintf("%d reasoning", *r.ReasoningTokens))
	}
	msg := "llm: model returned no text (" + strings.Join(parts, ", ") + ")"
	if (r.ReasoningTokens != nil && *r.ReasoningTokens > 0) || fr == "length" {
		msg += `: likely a reasoning model; set llm.reasoning = "off" or raise the reply limit (llm.max_output_tokens or llm.brief_max_output_tokens)`
	}
	return errors.New(msg)
}

// ChatComplete sends one system+user exchange to an OpenAI-compatible
// /chat/completions endpoint and returns the reply text. The input is held to
// llm.max_input_tokens (4 characters per token) by cutting its end, and the
// reply to maxOut tokens. Callers trim by turn first, so this is a backstop.
func ChatComplete(ctx context.Context, cfg config.Config, system, user string, maxOut int, logw io.Writer) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	limit := cfg.MaxInputTokens * 4
	if sys := utf8.RuneCountInString(system); sys+utf8.RuneCountInString(user) > limit {
		user = string([]rune(user)[:max(limit-sys, 0)])
		fmt.Fprintf(logw, "recallmem: LLM input trimmed to %d tokens (llm.max_input_tokens)\n", cfg.MaxInputTokens)
	}
	status, data, err := PostChat(ctx, cfg, map[string]any{
		"max_tokens": maxOut,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
	}, logw)
	if err != nil {
		return "", fmt.Errorf("llm request: %w", err)
	}
	if status != http.StatusOK {
		return "", HttpStatusError(cfg, status, data)
	}
	r, err := ParseReply(data)
	if err != nil {
		return "", fmt.Errorf("llm: bad JSON: %w", err)
	}
	if r.Text == "" {
		return "", emptyReplyError(r)
	}
	return r.Text, nil
}

// HttpStatusError is the error for a non-200 reply. A 401 sent with no key is
// named as such, because the server's text then says nothing about the cause.
func HttpStatusError(cfg config.Config, status int, data []byte) error {
	if status == http.StatusUnauthorized && cfg.Key() == "" {
		if cfg.APIKeyEnv != "" {
			return &statusError{status, fmt.Sprintf("llm: HTTP 401: no API key reached RecallMem (env %s not set and no api_key in config)", cfg.APIKeyEnv)}
		}
		return &statusError{status, "llm: HTTP 401: no API key reached RecallMem (no api_key_env or api_key in config)"}
	}
	return &statusError{status, fmt.Sprintf("llm: HTTP %d: %s", status, textcut.Truncate(string(data), 300))}
}

// statusError keeps the HTTP status so SectionReply can decide on a fallback.
type statusError struct {
	status int
	msg    string
}

func (e *statusError) Error() string { return e.msg }

// isOpenRouter reports whether base_url is an OpenRouter endpoint.
func isOpenRouter(cfg config.Config) bool {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai")
}

// reasoningParam returns the OpenRouter "reasoning" field for llm.reasoning, or nil
// when nothing should be sent.
func reasoningParam(cfg config.Config) map[string]any {
	if !isOpenRouter(cfg) {
		return nil
	}
	switch cfg.Reasoning {
	case "off":
		return map[string]any{"enabled": false}
	case "low":
		return map[string]any{"effort": "low"}
	}
	return nil
}

// PostChat sends a chat completion request with the configured model added to
// payload. It returns the HTTP status and body, and an error only when no
// response arrived.
func PostChat(ctx context.Context, cfg config.Config, payload map[string]any, logw io.Writer) (int, []byte, error) {
	payload["model"] = cfg.Model
	if rp := reasoningParam(cfg); rp != nil {
		payload["reasoning"] = rp
	}
	if cfg.Reasoning != "default" && !isOpenRouter(cfg) && !ReasoningNoted.Swap(true) {
		fmt.Fprintf(logw, "recallmem: note: llm.reasoning = %q is ignored for %s (only openrouter.ai is supported)\n", cfg.Reasoning, cfg.BaseURL)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := cfg.Key(); key != "" {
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
