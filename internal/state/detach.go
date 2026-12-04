package state

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/jkapila/recallmem/internal/config"
)

// StartDetached re-runs this binary in a new session and returns without waiting.
// Its output goes to logPath. RECALLMEM_INNER is not set here: summarize-run must run.
func StartDetached(args []string, logPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close() // the child keeps its own copy of the descriptor
	cmd := exec.Command(exe, args...)
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.SysProcAttr = detachAttr()
	return cmd.Start()
}

// SummarizeLogPath is the log that detached runs write to.
func SummarizeLogPath() (string, error) {
	return config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "summarize.log")
}
