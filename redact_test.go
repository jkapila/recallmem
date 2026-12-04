package main

import (
	"strings"
	"testing"
)

// fake builds a placeholder secret from parts so no full key literal sits in this file.
func fake(parts ...string) string { return strings.Join(parts, "") }

const fakeBody = "Ab3dE6fG9hJ2kL5mN8pQ1rS4tU7vW0xY"

func TestRedactPatternRules(t *testing.T) {
	pem := strings.Join([]string{
		"-----BEGIN RSA " + "PRIVATE KEY-----",
		"MIIBOgIBAAJBAKj34GkxFhD90vcNLYLInFEX6Ppy1tPf9Cnzj4p4WGeKLs1Pt8Qu",
		"-----END RSA " + "PRIVATE KEY-----",
	}, "\n")
	tests := []struct {
		name   string
		input  string
		rule   string // expected hit
		want   string // expected output substring
		secret string // must not survive
	}{
		{"openrouter", "key " + fake("sk", "-or-v1-", fakeBody), "openrouter-key", "[REDACTED:openrouter-key]", fakeBody},
		{"anthropic", fake("sk", "-ant-api03-", fakeBody), "anthropic-key", "[REDACTED:anthropic-key]", fakeBody},
		{"openai", fake("sk", "-proj-", fakeBody), "openai-key", "[REDACTED:openai-key]", fakeBody},
		{"github classic", fake("gh", "p_", fakeBody, "Zz12"), "github-token", "[REDACTED:github-token]", fakeBody},
		{"github fine-grained", fake("github", "_pat_", fakeBody, "Zz12"), "github-token", "[REDACTED:github-token]", fakeBody},
		{"aws access key", fake("AK", "IA", "IOSFODNN7EXAMPLE"), "aws-access-key", "[REDACTED:aws-access-key]", "IOSFODNN7EXAMPLE"},
		{"google", fake("AI", "za", "SyD-", "Ab1_Cd2Ef3Gh4Ij5Kl6Mn7Op8Qr9St0Uv1"), "google-api-key", "[REDACTED:google-api-key]", "SyD-"},
		{"slack", fake("xo", "xb-", "123456789012-abcdefghijkl"), "slack-token", "[REDACTED:slack-token]", "abcdefghijkl"},
		{"stripe", fake("sk", "_live_", "4eC39HqLyjWDarjtT1zdp7dc"), "stripe-key", "[REDACTED:stripe-key]", "4eC39HqLyjWD"},
		{"jwt", fake("eyJ", "hbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.", "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"), "jwt", "[REDACTED:jwt]", "eyJzdWIi"},
		{"bearer", "send Bearer " + fakeBody, "bearer", "Bearer [REDACTED:bearer]", fakeBody},
		{"authorization", "Authorization: Basic dXNlcjpwYXNzd29yZA==", "authorization", "Authorization: [REDACTED:authorization]", "dXNlcjpwYXNz"},
		{"pem block", pem, "pem-private-key", "[REDACTED:pem-private-key]", "MIIBOgIBAAJB"},
		{"pem truncated", "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA", "pem-private-key", "[REDACTED:pem-private-key]", "b3BlbnNzaC"},
		{"url credentials", "postgres://admin:hunter2pass@db.internal/app", "url-credentials", "postgres://[REDACTED:url-credentials]@db.internal/app", "hunter2pass"},
		{"toml assignment", `api_key = "` + fakeBody + `"`, "assignment", `api_key = "[REDACTED:assignment]"`, fakeBody},
		{"json assignment", `{"password": "` + fakeBody + `"}`, "assignment", `"password": "[REDACTED:assignment]"`, fakeBody},
		{"yaml assignment", `client_secret: "` + fakeBody + `"`, "assignment", `client_secret: "[REDACTED:assignment]"`, fakeBody},
		{"email", "mail jane.doe@example.org today", "email", "mail [REDACTED:email] today", "jane.doe"},
		{"phone international", "call +14155550123 later", "phone", "call [REDACTED:phone] later", "14155550123"},
		{"phone spaced", "call +91 98765 43210 later", "phone", "call [REDACTED:phone] later", "98765"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, hits := redact(tt.input)
			if !strings.Contains(out, tt.want) {
				t.Errorf("output %q lacks %q", out, tt.want)
			}
			if strings.Contains(out, tt.secret) {
				t.Errorf("secret %q survived: %q", tt.secret, out)
			}
			if !contains(hits, tt.rule) {
				t.Errorf("hits = %v, want %q", hits, tt.rule)
			}
			for _, h := range hits {
				if strings.Contains(h, tt.secret) {
					t.Errorf("hit %q contains the secret", h)
				}
			}
		})
	}
}

func TestRedactEntropyAndSurvivors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		hit   string // "" means the text must survive unchanged
	}{
		{"random 40 char token", "token-ish Tq8mV2zR9kL4pX7wN1bH6cY3sJ0dF5gA8eU2iOwx end", "entropy"},
		{"git sha 40 hex", "commit 3f9c2a1b8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a fixed", ""},
		{"uuid", "session 123e4567-e89b-12d3-a456-426614174000 ended", ""},
		{"file path", "edit /mnt/d/Programs/RecallMem/transcript_parse_v2/summarize.go now", ""},
		{"relative path", "see internal/handler_v2/store_module_name/config_values.go", ""},
		{"plain words", "internationalization_configuration_manager_factory_builder", ""},
		{"short words and numbers", "version 2.3.1 released on 2026-12-04 with 42 files", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, hits := redact(tt.input)
			if tt.hit == "" {
				if out != tt.input || len(hits) != 0 {
					t.Fatalf("should survive: out=%q hits=%v", out, hits)
				}
				return
			}
			if !strings.Contains(out, "[REDACTED:"+tt.hit+"]") || !contains(hits, tt.hit) {
				t.Fatalf("out=%q hits=%v, want %s", out, hits, tt.hit)
			}
		})
	}
}

func TestRedactEnvValues(t *testing.T) {
	t.Setenv("RECALLMEM_TEST_DB_PASSWORD", "hunter2-long-value")
	t.Setenv("RECALLMEM_TEST_SHORT_TOKEN", "short")
	t.Setenv("RECALLMEM_TEST_COLOR", "bluegreenish")
	resetEnvSecrets()
	t.Cleanup(resetEnvSecrets)

	out, hits := redact("db is hunter2-long-value; short and bluegreenish stay")
	if !strings.Contains(out, "db is [REDACTED:RECALLMEM_TEST_DB_PASSWORD];") {
		t.Fatalf("env value not masked: %q", out)
	}
	if !strings.Contains(out, "short and bluegreenish stay") {
		t.Fatalf("short or unrelated env values were masked: %q", out)
	}
	if !contains(hits, "env:RECALLMEM_TEST_DB_PASSWORD") {
		t.Fatalf("hits = %v", hits)
	}
	for _, h := range hits {
		if strings.Contains(h, "hunter2") {
			t.Fatalf("hit %q contains the secret", h)
		}
	}
}

func TestHitSummaryHasNoValues(t *testing.T) {
	got := hitSummary([]string{"email", "entropy", "email"})
	if got != "email=2 entropy=1" {
		t.Fatalf("hitSummary = %q", got)
	}
	if hitSummary(nil) != "none" {
		t.Fatal("no hits should say none")
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
