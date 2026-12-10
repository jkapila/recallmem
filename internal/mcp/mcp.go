// Package mcp is a minimal stdio MCP server (JSON-RPC 2.0, one JSON message per line).
// It only routes; the tools themselves are callbacks supplied by the cli package.
package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
)

// Tools are the actions behind the server. A returned error becomes an isError tool result.
type Tools struct {
	Version string
	Save    func(cwd, kind, key, value string, tags []string) (string, error)
	Forget  func(cwd, key string) (string, error)
	Status  func(cwd string) (string, error)
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type obj = map[string]any

func schema(props obj, required ...string) obj {
	s := obj{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var cwdProp = obj{"type": "string", "description": "Project directory (default: the server's working directory)"}

var toolList = []obj{
	{"name": "rm_save", "description": "Save one memory item (same as `recallmem save`). The same key replaces the old value.",
		"inputSchema": schema(obj{
			"kind":  obj{"type": "string", "enum": []string{"fact", "decision", "user", "handoff"}},
			"key":   obj{"type": "string", "description": "Short key; a later save with the same key replaces the value"},
			"value": obj{"type": "string", "description": "One line of text"},
			"tags":  obj{"type": "array", "items": obj{"type": "string"}},
			"cwd":   cwdProp,
		}, "kind", "value")},
	{"name": "rm_forget", "description": "Retire a memory item by key (it stays in the file as history).",
		"inputSchema": schema(obj{"key": obj{"type": "string"}, "cwd": cwdProp}, "key")},
	{"name": "rm_status", "description": "Show RecallMem status for the project (same as `recallmem status`).",
		"inputSchema": schema(obj{"cwd": cwdProp})},
}

// Serve reads requests from in until EOF and writes replies to out. Notifications get no reply.
func Serve(in io.Reader, out io.Writer, t Tools) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 8<<20)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			if err := enc.Encode(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}}); err != nil {
				return err
			}
			continue
		}
		if len(req.ID) == 0 { // notification (initialized, cancelled, ...): never answered
			continue
		}
		res := response{JSONRPC: "2.0", ID: req.ID}
		res.Result, res.Error = handle(req, t)
		if err := enc.Encode(res); err != nil {
			return err
		}
	}
	return sc.Err()
}

func handle(req request, t Tools) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		return obj{"protocolVersion": p.ProtocolVersion, "capabilities": obj{"tools": obj{}},
			"serverInfo": obj{"name": "recallmem", "version": t.Version}}, nil
	case "ping":
		return obj{}, nil
	case "tools/list":
		return obj{"tools": toolList}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		text, err := call(p.Name, p.Arguments, t)
		if err != nil && err.Error() == errUnknownTool(p.Name).Error() {
			return nil, &rpcError{-32602, err.Error()}
		}
		if err != nil {
			text = err.Error()
		}
		return obj{"content": []obj{{"type": "text", "text": text}}, "isError": err != nil}, nil
	}
	return nil, &rpcError{-32601, "method not found: " + req.Method}
}

func errUnknownTool(n string) error { return fmt.Errorf("unknown tool %q", n) }

func call(name string, raw json.RawMessage, t Tools) (string, error) {
	var a struct {
		Kind, Key, Value, Cwd string
		Tags                  []string
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", fmt.Errorf("bad arguments: %v", err)
		}
	}
	switch name {
	case "rm_save":
		return t.Save(a.Cwd, a.Kind, a.Key, a.Value, a.Tags)
	case "rm_forget":
		return t.Forget(a.Cwd, a.Key)
	case "rm_status":
		return t.Status(a.Cwd)
	}
	return "", errUnknownTool(name)
}
