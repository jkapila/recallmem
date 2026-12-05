package cli

import (
	"fmt"
	"io"
	"runtime/debug"
)

// version is set by release builds: -ldflags "-X github.com/jkapila/recallmem/internal/cli.version=v0.1.0".
var version = ""

func versionString() string {
	if version != "" {
		return version
	}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "(devel)"
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	s := "(devel)"
	var dirty bool
	for _, kv := range bi.Settings {
		switch kv.Key {
		case "vcs.revision":
			if len(kv.Value) > 7 {
				kv.Value = kv.Value[:7]
			}
			s += " " + kv.Value
		case "vcs.modified":
			dirty = kv.Value == "true"
		}
	}
	if dirty {
		s += "+dirty"
	}
	return s
}

func cmdVersion(stdout io.Writer) int {
	fmt.Fprintln(stdout, "recallmem", versionString())
	return 0
}
