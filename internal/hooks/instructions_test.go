package hooks

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const testBlock = "<!-- recallmem:begin v1 -->\n## RecallMem memory\n- rule\n<!-- recallmem:end -->\n"

func TestEditBlockAppendReplaceIdempotent(t *testing.T) {
	for _, orig := range []string{"", "# Mine\n\ntext\n", "no newline"} {
		got, changed, err := EditBlock(orig, testBlock, true)
		if err != nil || !changed {
			t.Fatalf("append %q: changed=%v err=%v", orig, changed, err)
		}
		if !strings.HasSuffix(got, testBlock) || !strings.HasPrefix(got, orig) {
			t.Fatalf("append %q gave %q", orig, got)
		}
		if orig != "" && !strings.Contains(got, "\n\n"+testBlock) {
			t.Errorf("no blank line before the block: %q", got)
		}
		again, changed, err := EditBlock(got, testBlock, true)
		if err != nil || changed || again != got {
			t.Errorf("second install changed the file: %q", again)
		}
		newer := strings.Replace(testBlock, "- rule", "- rule two", 1)
		repl, changed, err := EditBlock(got, newer, true)
		if err != nil || !changed || !strings.HasSuffix(repl, newer) || strings.Count(repl, "recallmem:begin") != 1 {
			t.Errorf("replace gave %q (%v)", repl, err)
		}
	}
}

func TestEditBlockUninstallRestoresOriginal(t *testing.T) {
	for _, orig := range []string{"", "# Mine\n\ntext\n", "\n\n"} {
		with, _, _ := EditBlock(orig, testBlock, true)
		back, changed, err := EditBlock(with, testBlock, false)
		if err != nil || !changed || back != orig {
			t.Errorf("uninstall of %q gave %q (%v)", orig, back, err)
		}
	}
	// Block at the top: the blank line after it goes.
	back, _, _ := EditBlock(testBlock+"\nrest\n", testBlock, false)
	if back != "rest\n" {
		t.Errorf("top block uninstall gave %q", back)
	}
	if out, changed, _ := EditBlock("plain\n", testBlock, false); changed || out != "plain\n" {
		t.Errorf("uninstall without a block changed the text")
	}
}

func TestEditBlockRefusesMalformedMarkers(t *testing.T) {
	cases := map[string]string{
		"duplicate":  "a\n" + testBlock + testBlock,
		"reversed":   "<!-- recallmem:end -->\nx\n<!-- recallmem:begin v1 -->\n",
		"only begin": "a\n<!-- recallmem:begin v1 -->\nb\n",
		"only end":   "a\n<!-- recallmem:end -->\n",
	}
	for name, orig := range cases {
		for _, add := range []bool{true, false} {
			if _, _, err := EditBlock(orig, testBlock, add); err == nil {
				t.Errorf("%s (add=%v): no error", name, add)
			}
		}
	}
}

func TestEditBlockKeepsCRLF(t *testing.T) {
	orig := "# Mine\r\n\r\ntext\r\n"
	got, _, err := EditBlock(orig, testBlock, true)
	if err != nil || strings.Count(got, "\n") != strings.Count(got, "\r\n") || !strings.HasPrefix(got, orig) {
		t.Fatalf("CRLF lost: %q (%v)", got, err)
	}
	if _, changed, _ := EditBlock(got, testBlock, true); changed {
		t.Error("CRLF file changed on a second install")
	}
	if back, _, _ := EditBlock(got, testBlock, false); back != orig {
		t.Errorf("CRLF uninstall gave %q", back)
	}
}

func TestEmbeddedBlockShape(t *testing.T) {
	lines := strings.Split(strings.TrimRight(instructionsBlock, "\n"), "\n")
	if !strings.HasPrefix(lines[0], blockBegin) || lines[len(lines)-1] != blockEnd {
		t.Fatalf("embedded block markers wrong: %q ... %q", lines[0], lines[len(lines)-1])
	}
	if n := len(lines) - 2; n > 12 {
		t.Errorf("block has %d lines between the markers, want at most 12", n)
	}
	s, err := skillContent()
	if err != nil || !strings.Contains(s, "---\n"+skillMarker+"\n") {
		t.Errorf("skill marker not after the frontmatter: %v", err)
	}
}

func TestEditBlockRefusesTextOnMarkerLine(t *testing.T) {
	orig := "a\n<!-- recallmem:begin v1 -->\nx\n<!-- recallmem:end --> my note\n"
	for _, add := range []bool{true, false} {
		if _, _, err := EditBlock(orig, testBlock, add); err == nil {
			t.Errorf("add=%v: no error", add)
		}
	}
	prose := "see <!-- recallmem:begin v1 --> in the docs\n"
	if _, changed, err := EditBlock(prose, testBlock, true); err != nil || !changed {
		t.Fatalf("prose mention: %v %v", changed, err)
	}
}

func TestBlockStatusIgnoresProse(t *testing.T) {
	p := filepath.Join(t.TempDir(), "R.md")
	os.WriteFile(p, []byte("see <!-- recallmem:begin v1 --> in the docs\n"), 0o600)
	if got := BlockStatus(p); got != "missing" {
		t.Fatal(got)
	}
}

func TestResolveRulesKeepsDanglingSymlink(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "dots"), 0o755)
	link := filepath.Join(d, "CLAUDE.md")
	os.Symlink("dots/CLAUDE.md", link)
	got, err := resolveRules(link)
	if err != nil || got != filepath.Join(d, "dots", "CLAUDE.md") {
		t.Fatalf("%q %v", got, err)
	}
	bad := filepath.Join(d, "B.md")
	os.Symlink("nodir/B.md", bad)
	if _, err := resolveRules(bad); err == nil {
		t.Fatal("no error for missing target folder")
	}
}

func TestBlockStatusUnreadableVsMissing(t *testing.T) {
	d := t.TempDir()
	if got := BlockStatus(filepath.Join(d, "missing.md")); got != "missing" {
		t.Fatalf("missing file gave %q, want missing", got)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 000 is not enforced on Windows or for root")
	}
	p := filepath.Join(d, "GEMINI.md")
	if err := os.WriteFile(p, []byte("# rules\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	if got := BlockStatus(p); got != UnreadableStatus {
		t.Fatalf("unreadable file gave %q, want %q", got, UnreadableStatus)
	}
}
