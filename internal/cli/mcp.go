package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jkapila/recallmem/internal/mcp"
	"github.com/jkapila/recallmem/internal/memory"
)

// cmdMCP serves the memory tools over stdio MCP. Only protocol messages go to stdout.
func cmdMCP(stdin io.Reader, stdout, stderr io.Writer) int {
	if err := mcp.Serve(stdin, stdout, mcpTools(stderr)); err != nil {
		fmt.Fprintf(stderr, "recallmem: mcp: %v\n", err)
		return 1
	}
	return 0
}

func mcpTools(stderr io.Writer) mcp.Tools {
	return mcp.Tools{
		Version: versionString(),
		Save: func(cwd, kind, key, value string, tags []string) (string, error) {
			if strings.Contains(strings.ToLower(key+value), "<private>") {
				return "", errors.New("refusing text that contains <private>; nothing was saved")
			}
			if strings.ContainsAny(key+value, "\r\n") {
				return "", errors.New("bad item (key and value must be on one line)")
			}
			for _, tg := range tags {
				if strings.ContainsAny(tg, "<\r\n") {
					return "", errors.New("bad tag (no '<' or line breaks)")
				}
			}
			it := memory.Item{Kind: kind, Key: key, Value: value, Tags: tags}
			project, cwd, eng, err := memoryProject(cwd)
			if err != nil {
				return "", err
			}
			res, err := memory.Update(project, []memory.Item{it})
			if err != nil {
				return "", err
			}
			if len(res.Added)+len(res.Replaced) > 0 && kind != "user" {
				syncWarn(eng, project, cwd, stderr)
			}
			return saveLine(res, it), nil
		},
		Forget: func(cwd, key string) (string, error) {
			project, cwd, eng, err := memoryProject(cwd)
			if err != nil {
				return "", err
			}
			it, err := memory.Forget(project, key)
			if err != nil {
				return "", err
			}
			if it.Kind != "user" {
				syncWarn(eng, project, cwd, stderr)
			}
			return fmt.Sprintf("forgot: %s (kept as history, retired)", memory.Format(noSince(it))), nil
		},
		Status: func(cwd string) (string, error) {
			if cwd == "" {
				cwd, _ = os.Getwd()
			}
			var b, e bytes.Buffer
			code := cmdStatus([]string{"--cwd", cwd}, &b, &e)
			out := strings.TrimRight(b.String()+e.String(), "\n")
			if code != 0 {
				return "", fmt.Errorf("status failed (exit %d): %s", code, out)
			}
			return out, nil
		},
	}
}
