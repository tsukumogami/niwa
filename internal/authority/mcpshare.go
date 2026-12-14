package authority

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// The tool servers a session may start are part of its share: the names from
// the workspace's [mcp.servers] its launch approves. A dispatch with no
// dispatcher holds every declared server unless --mcp-server narrows it, and
// a child holds no server its dispatcher lacks.

// MCPServerNamePattern is the alphabet a tool server name must use to enter a
// record. It is the one copy: the launch settings document's approval and
// disabled lists, and resume's check of a launch record, use it too.
var MCPServerNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// MaxMCPServers caps how many servers one record holds, the most one launch
// approves.
const MaxMCPServers = 64

// ValidMCPServerName reports whether name can be stored in a record.
func ValidMCPServerName(name string) bool { return MCPServerNamePattern.MatchString(name) }

// sortedServers returns the distinct names in name order, never nil.
func sortedServers(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, n := range in {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// HoldsAllMCPServers reports whether the record's share caps no tool server:
// a record written before the share recorded servers, when every session got
// every declared server.
func (r Record) HoldsAllMCPServers() bool { return r.MCPServersSource == LayerUnrecorded }

// resolveMCPServers is the share's servers before any cap: the --mcp-server
// names when given, each of which must be declared, else every declared
// server. A narrowed request has source flag; the dispatcher or the root
// share sets the source of an unnamed one (CapByDispatcher, CapByRootShare).
func resolveMCPServers(p Policy, r Request) ([]string, Layer, error) {
	declared := sortedServers(p.MCPServers)
	if !r.MCPServersSet {
		return declared, LayerWorkspace, nil
	}
	in := map[string]bool{}
	for _, n := range declared {
		in[n] = true
	}
	for _, n := range r.MCPServers {
		if !in[n] {
			return nil, "", &UnknownValueError{Key: "--mcp-server", Value: n, Accepted: declared,
				IfNone: "no tool servers are declared in the workspace's [mcp.servers]"}
		}
	}
	return sortedServers(r.MCPServers), LayerFlag, nil
}

// mcpServersField reads mcp_servers and mcp_servers_source. A record with no
// mcp_servers was written before the share recorded tool servers: it reads
// as holding every declared server, from unrecorded. With mcp_servers
// present its source is required, read like a level source.
func mcpServersField(m map[string]json.RawMessage) ([]string, Layer, error) {
	raw, ok := m["mcp_servers"]
	if !ok || string(raw) == "null" {
		return nil, LayerUnrecorded, nil
	}
	names, err := field(m, "mcp_servers", asStrings)
	if err != nil {
		return nil, "", err
	}
	if len(names) > MaxMCPServers {
		return nil, "", malformed("mcp_servers holds more than %d names", MaxMCPServers)
	}
	for _, n := range names {
		if !ValidMCPServerName(n) {
			return nil, "", malformed("mcp_servers entry %s does not match %s", quote(n), MCPServerNamePattern)
		}
	}
	if _, ok := m["mcp_servers_source"]; !ok {
		return nil, "", malformed("missing field mcp_servers_source")
	}
	source, err := sourceField(m, "mcp_servers_source", false)
	if err != nil {
		return nil, "", err
	}
	return sortedServers(names), source, nil
}

// RecordMCPServers fills the cap's tool servers from the dispatcher's
// record. A record written before the share recorded servers caps nothing; a
// later-version record, which this build reads as holding nothing, gives the
// child no server without refusing.
func (c *DispatcherCap) RecordMCPServers(rec Record) {
	if rec.HoldsAllMCPServers() {
		c.AllMCPServers = true
		c.MCPServers = nil
		return
	}
	c.AllMCPServers = false
	c.MCPServers = append([]string(nil), rec.MCPServers...)
}

// HeldMCPServers is what the cap lets a child hold: all reports a dispatcher
// whose share caps no server; otherwise names is the most the child may hold.
// A cap built without servers (nil), a missing record and a stripped caller
// hold none.
func (c DispatcherCap) HeldMCPServers() (names []string, all bool) {
	if c.Missing || c.Stripped != "" {
		return []string{}, false
	}
	if c.AllMCPServers {
		return nil, true
	}
	return append([]string{}, c.MCPServers...), false
}

// capMCPServers applies the cap's servers to a resolved child: every
// --mcp-server name the cap doesn't hold is an offender, and with no
// --mcp-server the child takes the cap's servers (every declared one when
// the cap holds all), with source dispatcher.
func capMCPServers(out *Record, req Request, cap DispatcherCap) []string {
	held, all := cap.HeldMCPServers()
	if req.MCPServersSet {
		if all {
			return nil
		}
		in := map[string]bool{}
		for _, n := range held {
			in[n] = true
		}
		var offenders []string
		for _, n := range out.MCPServers {
			if !in[n] {
				offenders = append(offenders, n)
			}
		}
		return offenders
	}
	if !all {
		// Only servers still declared: the resolved list is every declared
		// server here, so this keeps the dispatcher's that the workspace
		// still declares.
		in := map[string]bool{}
		for _, n := range held {
			in[n] = true
		}
		kept := []string{}
		for _, n := range out.MCPServers {
			if in[n] {
				kept = append(kept, n)
			}
		}
		out.MCPServers = kept
	}
	out.MCPServersSource = LayerDispatcher
	return nil
}

// mcpOffenderLine is the refusal's line for a tool server the dispatcher
// doesn't hold.
func mcpOffenderLine(name string, cap DispatcherCap) string {
	held, _ := cap.HeldMCPServers()
	holds := "none"
	if len(held) > 0 {
		holds = strings.Join(held, ", ")
	}
	where := fmt.Sprintf("the dispatcher's share holds the tool servers %s (dispatch %s)", holds, cap.DispatchID)
	switch {
	case cap.Stripped != "":
		where = "the dispatcher holds no tool server: " + cap.Stripped
	case cap.Missing:
		where = fmt.Sprintf("the dispatcher's record is missing or can't be used, so it holds no tool server (dispatch %s)", cap.DispatchID)
	}
	return fmt.Sprintf("tool server %s (requested by --mcp-server) is outside the dispatcher's share: %s", name, where)
}

// MCPServersText renders a record's servers for a reader: the names, none,
// or every declared server for a record that caps nothing.
func MCPServersText(r Record) string {
	if r.HoldsAllMCPServers() {
		return "every declared server"
	}
	if len(r.MCPServers) == 0 {
		return "none"
	}
	return strings.Join(r.MCPServers, ", ")
}
