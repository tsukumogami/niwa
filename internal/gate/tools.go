package gate

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// ViaToolPrefix starts the Via of an operation ClassifyTool found: the rest
// is the matched [gate.tools] entry, which Decide reports as the rule
// (tool:<entry>). Since Via is set, the merge exemption never applies to a
// tool-server call.
const ViaToolPrefix = RuleToolPrefix

// toolPrefix starts every tool-server tool name.
const toolPrefix = "mcp__"

// maxToolDepth bounds the walk of a tool input's nested values.
const maxToolDepth = 32

// ClassifyTool names the gated operations a tool-server call would run. name
// is the payload's tool_name, mcp__<server>__<tool>; a name without the
// prefix gives nil. Server names are the configurer's choice and may hold
// "__" themselves, so every split after the prefix is tried and the
// operations of all of them are returned: the union is at least as strict
// as the strictest split.
//
// A [gate.tools] entry matches when its tool pattern (path.Match, case
// folded) matches the tool part and, for a <tool>:<field>=<value> entry,
// some field of that name at any depth of input equals the value without
// case (for @release: names a release workflow); for a read entry every
// field of that name must equal the value, and one must exist. On a server listed in
// forge_servers, a tool matching no gated and no read entry is unresolved.
func ClassifyTool(name string, input map[string]any, p Policy) []shellops.Operation {
	rest, ok := strings.CutPrefix(name, toolPrefix)
	if !ok {
		return nil
	}
	var out []shellops.Operation
	seen := map[string]bool{}
	add := func(op shellops.Operation) {
		key := string(op.Kind) + "|" + op.Via + "|" + op.Reason
		if !seen[key] {
			seen[key] = true
			out = append(out, op)
		}
	}
	splits := 0
	for i := 0; i+2 <= len(rest); i++ {
		if rest[i:i+2] != "__" || i == 0 {
			continue
		}
		splits++
		for _, op := range classifyToolSplit(name, rest[:i], rest[i+2:], input, p) {
			add(op)
		}
	}
	if splits == 0 {
		// No tool part: the whole rest names the server.
		for _, op := range classifyToolSplit(name, rest, "", input, p) {
			add(op)
		}
	}
	return out
}

// classifyToolSplit classifies one reading of the name.
func classifyToolSplit(name, server, tool string, input map[string]any, p Policy) []shellops.Operation {
	var out []shellops.Operation
	kinds := make([]shellops.Kind, 0, len(p.Tools.Operations))
	for k := range p.Tools.Operations {
		kinds = append(kinds, k)
	}
	sort.Slice(kinds, func(i, j int) bool { return kinds[i] < kinds[j] })
	for _, k := range kinds {
		for _, e := range p.Tools.Operations[k] {
			if toolEntryMatches(e, tool, input, p, true) {
				out = append(out, shellops.Operation{Kind: k, Via: ViaToolPrefix + e.Text, Argv: []string{name}})
				break
			}
		}
	}
	if len(out) > 0 || !foldIn(server, p.Tools.ForgeServers) {
		return out
	}
	for _, e := range p.Tools.Read {
		if toolEntryMatches(e, tool, input, p, false) {
			return nil
		}
	}
	return []shellops.Operation{{
		Kind:    shellops.Unresolved,
		CouldBe: toolCouldBe(p),
		Reason:  ReasonForgeTool,
		Argv:    []string{name},
	}}
}

// toolCouldBe is what an unlisted tool on a forge server could be: every
// operation [gate.tools] keys, plus release-create, tag-push and
// forge-settings, which a forge server's tools can reach with no entry.
func toolCouldBe(p Policy) []shellops.Kind {
	set := map[shellops.Kind]bool{
		shellops.ReleaseCreate: true, shellops.TagPush: true, shellops.ForgeSettings: true,
	}
	for k, es := range p.Tools.Operations {
		if len(es) > 0 {
			set[k] = true
		}
	}
	out := make([]shellops.Kind, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func foldIn(s string, list []string) bool {
	for _, x := range list {
		if strings.EqualFold(s, x) {
			return true
		}
	}
	return false
}

// toolEntryMatches applies one entry to a tool part and its input. gated
// says what an input nested past maxToolDepth reads as: a match for a gated
// entry and none for a read entry, so the bound only ever tightens.
func toolEntryMatches(e ToolEntry, tool string, input map[string]any, p Policy, gated bool) bool {
	ok, err := path.Match(strings.ToLower(e.Tool), strings.ToLower(tool))
	if err != nil || !ok {
		return false
	}
	if e.Field == "" {
		return true
	}
	match := func(v any) bool {
		s, isScalar := scalarText(v)
		if !isScalar {
			return false
		}
		if e.IsRelease() {
			return foldIn(s, p.ReleaseWorkflows)
		}
		return strings.EqualFold(s, e.Value)
	}
	if gated {
		return fieldMatches(input, e.Field, match, true, 0)
	}
	// A read entry lets the call through, so every field of that name must
	// match, and one must exist: a decoy copy matching the value can't stand
	// in for the copy the server acts on.
	found, all := fieldMatchesAll(input, e.Field, match, 0)
	return found && all
}

// fieldMatchesAll reports whether some field named field (case folded)
// exists at any depth of v, and whether every one has a value match accepts.
// A walk deeper than maxToolDepth gives all false, so a copy hidden below the
// bound can't be skipped.
func fieldMatchesAll(v any, field string, match func(any) bool, depth int) (found, all bool) {
	if depth > maxToolDepth {
		return false, false
	}
	all = true
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if strings.EqualFold(k, field) {
				found = true
				if !match(val) {
					return found, false
				}
			}
			f, a := fieldMatchesAll(val, field, match, depth+1)
			found = found || f
			if !a {
				return found, false
			}
		}
	case []any:
		for _, val := range x {
			f, a := fieldMatchesAll(val, field, match, depth+1)
			found = found || f
			if !a {
				return found, false
			}
		}
	}
	return found, all
}

// fieldMatches reports whether some field named field (case folded), at any
// depth of v, has a value match accepts. A walk deeper than maxToolDepth
// gives overflow, so an input built to hide a field below the bound can't
// choose the answer.
func fieldMatches(v any, field string, match func(any) bool, overflow bool, depth int) bool {
	if depth > maxToolDepth {
		return overflow
	}
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if strings.EqualFold(k, field) && match(val) {
				return true
			}
			if fieldMatches(val, field, match, overflow, depth+1) {
				return true
			}
		}
	case []any:
		for _, val := range x {
			if fieldMatches(val, field, match, overflow, depth+1) {
				return true
			}
		}
	}
	return false
}

// scalarText renders a JSON scalar for comparison.
func scalarText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool, float64, int, int64:
		return fmt.Sprint(x), true
	}
	return "", false
}
