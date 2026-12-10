package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionFallback(t *testing.T) {
	old := version
	version = ""
	t.Cleanup(func() { version = old })
	t.Setenv("RECALLMEM_INNER", "") // an inherited guard value would make Run exit 0 with no output
	for _, arg := range []string{"version", "--version"} {
		var out bytes.Buffer
		if code := Run([]string{arg}, strings.NewReader(""), &out, &bytes.Buffer{}); code != 0 {
			t.Fatalf("%s: exit %d", arg, code)
		}
		got := out.String()
		if !strings.HasPrefix(got, "recallmem ") || strings.Count(got, "\n") != 1 {
			t.Errorf("%s: unexpected output %q", arg, got)
		}
	}
	version = "v1.2.3"
	var out bytes.Buffer
	Run([]string{"version"}, strings.NewReader(""), &out, &bytes.Buffer{})
	if out.String() != "recallmem v1.2.3\n" {
		t.Errorf("got %q", out.String())
	}
}
