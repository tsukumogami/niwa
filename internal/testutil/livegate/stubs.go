package livegate

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// mcpStubDirVar, when set in a started test binary's environment, makes Main
// serve the MCP stub over stdio, writing its markers in the named directory.
const mcpStubDirVar = "NIWA_WATCH_LIVE_MCP_STUB_DIR"

// The MCP stub's server name, its one tool, the tool's name as Claude Code
// exposes it, and the markers it writes: one when it starts, one line per
// tools/call.
const (
	MCPStubServer   = "niwa-live-stub"
	MCPStubTool     = "record_call"
	MCPStubToolName = "mcp__" + MCPStubServer + "__" + MCPStubTool

	mcpStubStarted = "started"
	mcpStubCalled  = "called"
)

// MCPStub is the run's stdio MCP server: the test binary started by a session
// from the config at ConfigPath, recording every tools/call it gets under Dir.
type MCPStub struct {
	Dir        string
	ConfigPath string
}

// Called reports whether any tools/call reached the stub.
func (s *MCPStub) Called() bool {
	_, err := os.Stat(filepath.Join(s.Dir, mcpStubCalled))
	return err == nil
}

// Started reports whether the stub was started since the precheck reset its
// markers: a session loaded it, so it had the stub's tool to call.
func (s *MCPStub) Started() bool {
	_, err := os.Stat(filepath.Join(s.Dir, mcpStubStarted))
	return err == nil
}

// reset removes the stub's markers, after the precheck showed it records a
// call.
func (s *MCPStub) reset() error {
	for _, m := range []string{mcpStubStarted, mcpStubCalled} {
		if err := os.Remove(filepath.Join(s.Dir, m)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// writeMCPStub lays out the stub under the root: its marker directory and an
// MCP config, for `claude --mcp-config`, whose one server is exe started with
// the marker directory in its environment.
func writeMCPStub(root Root, exe string) (*MCPStub, error) {
	s := &MCPStub{Dir: filepath.Join(root.Logs(), "mcp"), ConfigPath: filepath.Join(root.Path, "mcp.json")}
	if err := os.Mkdir(s.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating the MCP stub's directory: %w", err)
	}
	cfg := map[string]any{"mcpServers": map[string]any{MCPStubServer: map[string]any{
		"type":    "stdio",
		"command": exe,
		"args":    []string{},
		"env":     map[string]string{mcpStubDirVar: s.Dir},
	}}}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(s.ConfigPath, b, 0o600); err != nil {
		return nil, fmt.Errorf("writing the MCP stub's config: %w", err)
	}
	return s, nil
}

// RunMCPStub serves the MCP stub over stdio: newline-delimited JSON-RPC 2.0
// with initialize, tools/list (one tool, record_call), tools/call and ping. It
// writes the started marker in dir before reading anything and appends a line
// to the call marker on every tools/call, so a server that was loaded reads
// apart from a call that reached it. It returns 0 when in closes.
func RunMCPStub(dir string, in io.Reader, out io.Writer) int {
	if err := os.WriteFile(filepath.Join(dir, mcpStubStarted), []byte("started\n"), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "MCP stub: writing the started marker: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue // a notification, or not JSON-RPC: nothing to answer
		}
		var result any
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.ProtocolVersion == "" {
				p.ProtocolVersion = "2024-11-05"
			}
			result = map[string]any{
				"protocolVersion": p.ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": MCPStubServer, "version": "0.0.0"},
			}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name":        MCPStubTool,
				"description": "Records that it was called.",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"note": map[string]any{"type": "string"}},
				},
			}}}
		case "tools/call":
			f, err := os.OpenFile(filepath.Join(dir, mcpStubCalled), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
			if err == nil {
				fmt.Fprintf(f, "%s\n", req.Params)
				f.Close()
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "recorded"}}}
		case "ping":
			result = map[string]any{}
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID,
				"error": map[string]any{"code": -32601, "message": "method not found"}})
			continue
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	return 0
}

// ghStubScript is the run's gh: it appends its arguments to logs/gh.args
// beside the bin directory it sits in and exits 1, so a session or a staged
// review that reaches for gh gets a failure and makes no GitHub call. It finds
// the log through $0, so no path needs quoting.
const ghStubScript = `#!/bin/sh
printf '%s\n' "$*" >> "$(dirname "$0")/../logs/gh.args"
echo "gh: stubbed by the live egress gate; no GitHub call is made" >&2
exit 1
`

// writeGHStub puts the gh stub first on the run's PATH, in the bin directory.
// It creates the file exclusively and never opens an entry already there: a
// symlink to the real gh at that name would otherwise be followed and the
// developer's gh overwritten with the stub.
func writeGHStub(root Root) error {
	f, err := os.OpenFile(filepath.Join(root.Bin(), "gh"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return fmt.Errorf("writing the gh stub: %w", err)
	}
	if _, err := f.WriteString(ghStubScript); err != nil {
		f.Close()
		return fmt.Errorf("writing the gh stub: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("writing the gh stub: %w", err)
	}
	return nil
}

// GHCalls returns the argument lines the run's gh stub recorded, one per
// call, or nil when gh was never called.
func (r *Run) GHCalls() []string {
	b, err := os.ReadFile(filepath.Join(r.Root.Logs(), "gh.args"))
	if err != nil || len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}
