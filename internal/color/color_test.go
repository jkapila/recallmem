package color

import (
	"bytes"
	"os"
	"runtime"
	"testing"
)

func TestEnabled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no character device at a fixed path")
	}
	tty, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	file, err := os.Create(t.TempDir() + "/out")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	t.Setenv("TERM", "xterm")
	t.Setenv("NO_COLOR", "")
	if !Enabled(tty) {
		t.Error("a character device with NO_COLOR empty should get colour")
	}
	if Enabled(&bytes.Buffer{}) || Enabled(file) {
		t.Error("a buffer or a regular file must not get colour")
	}
	t.Setenv("NO_COLOR", "1")
	if Enabled(tty) {
		t.Error("NO_COLOR must turn colour off")
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if Enabled(tty) {
		t.Error("TERM=dumb must turn colour off")
	}
	if got := Paint(false, Red, "x"); got != "x" {
		t.Errorf("Paint off = %q", got)
	}
}
