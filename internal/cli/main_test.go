package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestRecursionGuard(t *testing.T) {
	t.Setenv("RECALLMEM_INNER", "1")
	cases := [][]string{
		{"summarize", "--agent", "claude"},
		{"inject", "--agent", "codex"},
		{"summarize-run"}, // would be a usage error without the guard
		{"unknown-command"},
		{},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		in := strings.NewReader(`{"session_id":"s1","cwd":"/tmp"}`)
		if code := Run(args, in, &out, &errOut); code != 0 {
			t.Errorf("run(%v) = %d with guard set, want 0", args, code)
		}
		if out.Len() != 0 || errOut.Len() != 0 {
			t.Errorf("run(%v) wrote output with guard set: stdout=%q stderr=%q", args, out.String(), errOut.String())
		}
	}
}

func TestUsageErrors(t *testing.T) {
	t.Setenv("RECALLMEM_INNER", "") // an inherited guard value would make Run exit 0
	var out, errOut bytes.Buffer
	if code := Run([]string{"bogus"}, strings.NewReader(""), &out, &errOut); code != 2 {
		t.Fatalf("unknown command = %d, want 2", code)
	}
	if code := Run([]string{"summarize-run", "--agent", "claude"}, strings.NewReader(""), &out, &errOut); code != 2 {
		t.Fatalf("summarize-run without --session = %d, want 2", code)
	}
}
