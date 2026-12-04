package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestHeadingVariantsParse(t *testing.T) {
	reply := "Here is the brief:\n" +
		"### Overall goal\nLevel three.\n" +
		"**Current State:**\n- bold with colon\n" +
		"  **DECISIONS**  \n- case and spaces\n" +
		"Open Ideas:\n- plain colon\n" +
		"## **Pitfalls**\n- bold heading\n"
	text, missing := normalizeSections(reply, briefSet)
	if len(missing) != 0 {
		t.Fatalf("missing = %v", missing)
	}
	for _, want := range []string{"## Overall goal\nLevel three.", "## Current state\n- bold with colon",
		"## Decisions\n- case and spaces", "## Open ideas\n- plain colon", "## Pitfalls\n- bold heading"} {
		if !strings.Contains(text, want) {
			t.Errorf("normalized text lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Here is the brief") {
		t.Errorf("preamble kept:\n%s", text)
	}
}

func TestHeadingVariantNamesMapToCanonical(t *testing.T) {
	reply := "## Goal\nG\n## Project goal\nP\n## Next Steps\nN\n"
	text, missing := normalizeSections(reply, briefSet)
	if len(missing) != 0 || !strings.Contains(text, "## Overall goal\nG\nP\n") {
		t.Fatalf("brief: missing %v, text %q", missing, text)
	}
	text, missing = normalizeSections(reply, summarySet)
	if len(missing) != 0 || !strings.Contains(text, "## Next steps\nN") || !strings.Contains(text, "## Goal\nG") {
		t.Fatalf("summary: missing %v, text %q", missing, text)
	}
}

func TestOptionalSectionsMayBeMissing(t *testing.T) {
	text, missing := normalizeSections("## Overall goal\nShip it.\n", briefSet)
	if len(missing) != 0 {
		t.Fatalf("only Overall goal is required, missing %v", missing)
	}
	for _, want := range []string{"## Current state\n", "## Decisions\n", "## Open ideas\n", "## Pitfalls"} {
		if !strings.Contains(text, want) {
			t.Errorf("optional section %q not written empty:\n%s", want, text)
		}
	}
	_, missing = normalizeSections("## Goal\nG\n", summarySet)
	if len(missing) != 1 || missing[0] != "Next steps" {
		t.Fatalf("summary missing = %v, want [Next steps]", missing)
	}
}

// seqServer answers chat requests with replies in order and records the request bodies.
type seqServer struct {
	mu      sync.Mutex
	replies []string
	bodies  []string
}

func newSeqServer(t *testing.T, replies ...string) (*seqServer, Config) {
	t.Helper()
	s := &seqServer{replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		reply := "## Goal\nx\n"
		if len(s.replies) > 0 {
			reply = s.replies[0]
			s.replies = s.replies[1:]
		}
		s.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	t.Cleanup(srv.Close)
	cfg := defaultConfig()
	cfg.BaseURL = srv.URL + "/v1"
	cfg.Model = "test"
	isolateEnv(t, srv.URL, srv.URL)
	return s, cfg
}

func TestSectionReplyRetriesOnceWithSkeleton(t *testing.T) {
	s, cfg := newSeqServer(t, "## Goal\nNo next steps here.\n", "## Goal\nG\n## Next steps\nN\n")
	var logw bytes.Buffer
	text, err := sectionReply(t.Context(), cfg, summarySet, summaryPrompt, "USER: hi\n", 100, &logw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "## Next steps\nN") {
		t.Fatalf("text = %q", text)
	}
	if len(s.bodies) != 2 {
		t.Fatalf("llm calls = %d, want 2 (one retry)", len(s.bodies))
	}
	if strings.Contains(s.bodies[0], "Reply with exactly this skeleton") {
		t.Fatal("first call must use the normal prompt")
	}
	if !strings.Contains(s.bodies[1], "Reply with exactly this skeleton") || !strings.Contains(s.bodies[1], "## Next steps\\n(text, or empty)") {
		t.Fatalf("retry lacks the skeleton: %s", s.bodies[1])
	}
}

func TestSectionReplyTwoBadRepliesSavesNothingAndWritesFile(t *testing.T) {
	s, cfg := newSeqServer(t, "just prose", "still prose")
	var logw bytes.Buffer
	_, err := sectionReply(t.Context(), cfg, briefSet, briefPrompt(cfg, "demo"), "CURRENT BRIEF:\n(none)\n", 100, &logw)
	if err == nil {
		t.Fatal("two bad replies must fail")
	}
	if len(s.bodies) != 2 {
		t.Fatalf("llm calls = %d, want exactly 2", len(s.bodies))
	}
	path := filepath.Join(os.Getenv("XDG_STATE_HOME"), "recallmem", "last-bad-reply-brief.md")
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not name %s", err, path)
	}
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(data), "just prose") || !strings.Contains(string(data), "still prose") {
		t.Fatalf("bad-reply file lacks the raw replies: %q", data)
	}
}

func TestBriefNotSavedAfterBadReplies(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	fake.briefReply = "no sections at all"
	runSummarize(t, "s-bad-brief", claudeTranscript(t, "prompt"))
	if n := len(observationsOfType(fake, briefType)); n != 0 {
		t.Fatalf("brief observations = %d, want 0", n)
	}
	if len(fake.briefBodies) != 2 {
		t.Fatalf("brief calls = %d, want 2 (one retry)", len(fake.briefBodies))
	}
}

// mistralShape is a reply in the shape the user's model produced: a bold title,
// bold headings without #, nested bullets, and count lines at the end.
const mistralShape = "**PROJECT BRIEF**\n\n" +
	"**Overall goal**\nShip the sample feature.\n\n" +
	"**Current state**\n- Parser works\n  - nested detail\n\n" +
	"**Decisions**\n- Use fakes (why: no network)\n\n" +
	"**Open ideas**\n- none yet\n\n" +
	"**Pitfalls**\n- watch the timeout\n\n" +
	"**Word count:** 42\n**Byte count:** 300\n"

func TestMistralShapeNormalizes(t *testing.T) {
	text, missing := normalizeSections(mistralShape, briefSet)
	if len(missing) != 0 {
		t.Fatalf("missing = %v", missing)
	}
	want := "## Overall goal\nShip the sample feature.\n\n" +
		"## Current state\n- Parser works\n  - nested detail\n\n" +
		"## Decisions\n- Use fakes (why: no network)\n\n" +
		"## Open ideas\n- none yet\n\n" +
		"## Pitfalls\n- watch the timeout"
	if text != want {
		t.Fatalf("normalized =\n%s\nwant\n%s", text, want)
	}
	for _, junk := range []string{"PROJECT BRIEF", "Word count", "Byte count", "249", "300"} {
		if strings.Contains(text, junk) {
			t.Errorf("%q should not be saved", junk)
		}
	}
}
