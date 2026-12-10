package memory

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyEditKeepsDeletionsOnConcurrentChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.md")
	orig := "## Facts\n- [fact] a: 1\n- [fact] b: 2\n"
	os.WriteFile(path, []byte(orig), 0o600)
	h := sha256.Sum256([]byte(orig))
	os.WriteFile(path, []byte(orig+"- [fact] c: 3\n"), 0o600) // another process adds c
	edited := "## Facts\n- [fact] a: 11\n"
	cleaned, items, red, reasons := ValidateDoc(edited)
	if len(reasons) > 0 {
		t.Fatal(reasons)
	}
	out, err := ApplyEdit(path, h, orig, cleaned, items, red)
	if err != nil || !out.Merged || len(out.Deleted) != 1 || out.Deleted[0] != "b" {
		t.Fatalf("%+v %v", out, err)
	}
	data, _ := os.ReadFile(path)
	got := string(data)
	if !strings.Contains(got, "- [fact] a: 11") || !strings.Contains(got, "- [fact] c: 3") || strings.Contains(got, "- [fact] b:") {
		t.Fatalf("file:\n%s", got)
	}
}
