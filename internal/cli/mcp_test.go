package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// mcpRun feeds one JSON message per line to the server and returns the decoded replies.
func mcpRun(t *testing.T, msgs ...string) []map[string]any {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := Run([]string{"mcp"}, strings.NewReader(strings.Join(msgs, "\n")+"\n"), &out, &errOut); code != 0 {
		t.Fatalf("mcp = %d %s", code, errOut.String())
	}
	var rs []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("stdout line %q: %v", l, err)
		}
		rs = append(rs, m)
	}
	return rs
}

func callMsg(id int, name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
}

func toolText(m map[string]any) (string, bool) {
	r := m["result"].(map[string]any)
	return r["content"].([]any)[0].(map[string]any)["text"].(string), r["isError"].(bool)
}

func TestMCPServer(t *testing.T) {
	saveEnv(t)
	cwd := t.TempDir()
	rs := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		callMsg(3, "rm_save", fmt.Sprintf(`{"kind":"decision","key":"price","value":"1499","tags":["pricing"],"cwd":%q}`, cwd)),
		callMsg(4, "rm_save", fmt.Sprintf(`{"kind":"bogus","value":"x","cwd":%q}`, cwd)),
		`{"jsonrpc":"2.0","id":5,"method":"nope"}`,
		callMsg(6, "rm_forget", fmt.Sprintf(`{"key":"price","cwd":%q}`, cwd)),
		callMsg(7, "rm_forget", fmt.Sprintf(`{"key":"missing","cwd":%q}`, cwd)),
	)
	if len(rs) != 7 { // the notification gets no reply
		t.Fatalf("got %d replies: %v", len(rs), rs)
	}
	if rs[0]["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize: %v", rs[0])
	}
	tools := rs[1]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("tools: %v", tools)
	}
	for _, x := range tools {
		if x.(map[string]any)["inputSchema"].(map[string]any)["type"] != "object" {
			t.Fatalf("no schema: %v", x)
		}
	}
	if txt, bad := toolText(rs[2]); bad || !strings.HasPrefix(txt, "saved: - [decision] price: 1499 #pricing") {
		t.Fatalf("save: %q %v", txt, bad)
	}
	if txt, bad := toolText(rs[3]); !bad || txt == "" {
		t.Fatalf("bad kind: %q %v", txt, bad)
	}
	if code := rs[4]["error"].(map[string]any)["code"]; code != float64(-32601) {
		t.Fatalf("unknown method: %v", rs[4])
	}
	if txt, bad := toolText(rs[5]); bad || !strings.HasPrefix(txt, "forgot:") {
		t.Fatalf("forget: %q %v", txt, bad)
	}
	if _, bad := toolText(rs[6]); !bad {
		t.Fatalf("forget missing should be isError: %v", rs[6])
	}
}

func TestMCPStatusEngramDown(t *testing.T) {
	isolateEnv(t, closedURL(t), closedURL(t))
	rs := mcpRun(t, callMsg(1, "rm_status", `{"cwd":"/work/demo"}`))
	if txt, bad := toolText(rs[0]); bad || !strings.Contains(txt, "engram:        down") {
		t.Fatalf("status: %q %v", txt, bad)
	}
}

func TestMCPRejectsBadTags(t *testing.T) {
	saveEnv(t)
	cwd := t.TempDir()
	rs := mcpRun(t,
		callMsg(1, "rm_save", fmt.Sprintf(`{"kind":"fact","key":"k","value":"v","tags":["a<private>"],"cwd":%q}`, cwd)),
		callMsg(2, "rm_save", fmt.Sprintf(`{"kind":"fact","key":"k","value":"v","tags":["a\nb"],"cwd":%q}`, cwd)),
		callMsg(3, "rm_status", fmt.Sprintf(`{"cwd":%q}`, cwd)),
	)
	for _, r := range rs[:2] {
		if txt, bad := toolText(r); !bad || !strings.Contains(txt, "bad tag") {
			t.Fatalf("tag: %q %v", txt, bad)
		}
	}
	if txt, bad := toolText(rs[2]); bad || txt == "" { // cmdStatus never exits non-zero today; the error path is plumbing only
		t.Fatalf("status: %q %v", txt, bad)
	}
}
