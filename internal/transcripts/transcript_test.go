package transcripts

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/agents"
)

func TestParseTranscript(t *testing.T) {
	tests := []struct {
		name    string
		agent   string
		fixture string
		want    []Turn
	}{
		{
			name:    "claude keeps prompts and text blocks only",
			agent:   agents.AgentClaude,
			fixture: "../../testdata/claude-session.jsonl",
			want: []Turn{
				{"user", "Add a retry to the upload client."},
				{"assistant", "I will look at the upload client first."},
				{"assistant", "Added exponential backoff with three attempts."},
				{"user", "Thanks, now run the tests."},
			},
		},
		{
			name:    "codex keeps user and assistant messages, not developer or event_msg",
			agent:   agents.AgentCodex,
			fixture: "../../testdata/codex-rollout.jsonl",
			want: []Turn{
				{"user", "Fix the flaky login test."},
				{"assistant", "The test races on a shared port; it now uses a free port."},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := os.Open(tt.fixture)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := ParseTranscript(tt.agent, f)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("turns mismatch\n got: %#v\nwant: %#v", got, tt.want)
			}
		})
	}
}

func TestParseTranscriptUnknownAgent(t *testing.T) {
	if _, err := ParseTranscript("nope", strings.NewReader("")); err == nil {
		t.Fatal("want error for unknown agent")
	}
}

func TestClaudeProjectDir(t *testing.T) {
	tests := []struct{ cwd, want string }{
		{"/mnt/d/Programs/mltreelib", "-mnt-d-Programs-mltreelib"},
		{"/home/u/my.repo_x", "-home-u-my-repo-x"},
	}
	for _, tt := range tests {
		if got := claudeProjectDir(tt.cwd); got != tt.want {
			t.Errorf("claudeProjectDir(%q) = %q, want %q", tt.cwd, got, tt.want)
		}
	}
}

func TestTrimTail(t *testing.T) {
	long := strings.Repeat("x", 40) // 10 tokens at 4 chars each
	tests := []struct {
		name   string
		turns  []Turn
		budget int
		want   []string
	}{
		{
			name:   "all fit",
			turns:  []Turn{{"user", "aaaa"}, {"assistant", "bbbb"}},
			budget: 10,
			want:   []string{"aaaa", "bbbb"},
		},
		{
			name:   "oldest dropped first",
			turns:  []Turn{{"user", "aaaa"}, {"assistant", "bbbb"}, {"user", "cccc"}},
			budget: 2, // 8 chars: keeps the last two turns
			want:   []string{"bbbb", "cccc"},
		},
		{
			name:   "newest turn cut to its end when it alone is too big",
			turns:  []Turn{{"user", "old"}, {"assistant", "0123456789" + "abcdefghij"}},
			budget: 1, // 4 chars
			want:   []string{"ghij"},
		},
		{
			name:   "zero budget keeps nothing",
			turns:  []Turn{{"user", "aaaa"}},
			budget: 0,
			want:   nil,
		},
		{
			name:   "long single turn is cut to budget",
			turns:  []Turn{{"user", long}},
			budget: 5, // 20 chars
			want:   []string{strings.Repeat("x", 20)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TrimTail(tt.turns, tt.budget)
			var texts []string
			for _, g := range got {
				texts = append(texts, g.Text)
			}
			if !reflect.DeepEqual(texts, tt.want) {
				t.Fatalf("got %q, want %q", texts, tt.want)
			}
		})
	}
}

func TestRenderTurns(t *testing.T) {
	got := RenderTurns([]Turn{{"user", "hi"}, {"assistant", "hello"}})
	want := "USER: hi\n\nASSISTANT: hello\n\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
