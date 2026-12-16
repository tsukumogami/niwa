package authority

import (
	"fmt"
	"strings"
)

// The root share is the share a session with no parent session starts with:
// the level and grant niwa watch gives every session it launches, and the
// most a parentless niwa dispatch may hold. A workspace declares it in its
// base config's [authority.root] table. With no table, a parentless dispatch
// gets the default root share, the effective level ceiling and grant
// ceiling, and niwa watch gets the watch default below. Either way it
// never reaches past the effective ceilings: a declared level wider than the
// level ceiling is narrowed to it, and a declared grant is intersected with
// the grant ceiling.
//
// niwa watch starts from a narrower default. A review it launches runs over
// a pull request's untrusted content, so with no [authority.root] declared it
// holds the watch default: level strict and an empty grant. A declared
// [authority.root] applies to watch as it does to a parentless dispatch.

// Where a root share came from: the root_share.source of a record and the
// name after "root-share:" in a grant source.
const (
	RootShareWorkspace = "workspace" // the workspace's [authority.root]
	RootShareDefault   = "default"   // no [authority.root]: the ceilings
	// no [authority.root], for a session niwa watch starts: strict, no grant
	RootShareWatchDefault = "watch-default"
)

// What applied a root share: the root_share.applied_by of a record.
const (
	RootAppliedWatch    = "watch"    // niwa watch started the session
	RootAppliedDispatch = "dispatch" // a dispatch with no dispatcher
)

// rootSharePrefix starts the grant source of an authority a root share
// gave: "root-share:workspace", "root-share:default" (a review recorded
// before the watch default existed) or "root-share:watch-default".
const rootSharePrefix = "root-share:"

// RootShareSource is the grant source of an authority the root share from
// origin gave.
func RootShareSource(origin string) Source { return Source(rootSharePrefix + origin) }

// RootShare is the root share as the policy resolves it now.
type RootShare struct {
	Source string // RootShareWorkspace, RootShareDefault or RootShareWatchDefault
	Level  Level
	Grant  []Authority // R3 order, never nil
}

// EffectiveRootShare resolves the root share from the policy. Each key the
// [authority.root] table leaves out takes its default: the level ceiling for
// level, the grant ceiling for grant.
func EffectiveRootShare(p Policy) RootShare {
	e := EffectivePolicy(p)
	share := RootShare{Source: RootShareDefault, Level: e.LevelCeiling, Grant: append([]Authority{}, e.GrantCeiling...)}
	if !p.RootDeclared {
		return share
	}
	share.Source = RootShareWorkspace
	if p.RootLevel != nil && *p.RootLevel > share.Level {
		share.Level = *p.RootLevel
	}
	if p.RootGrant != nil {
		share.Grant = intersect(e.GrantCeiling, *p.RootGrant)
	}
	return share
}

// WatchRootShare resolves the root share niwa watch gives a review: the
// declared [authority.root] when there is one, resolved as EffectiveRootShare
// resolves it, and otherwise the watch default, level strict and an empty
// grant. Strict is the narrowest level, so it never reaches past the level
// ceiling.
func WatchRootShare(p Policy) RootShare {
	if p.RootDeclared {
		return EffectiveRootShare(p)
	}
	return RootShare{Source: RootShareWatchDefault, Level: Strict, Grant: []Authority{}}
}

// RootShareDoc is a record's root_share: that the root share applied to the
// dispatch, what applied it, where it came from, and what it was at the
// time. A record with none was dispatched by another session (or written
// before root shares existed).
type RootShareDoc struct {
	AppliedBy string   `json:"applied_by"`
	Source    string   `json:"source"`
	Level     string   `json:"level"`
	Grant     []string `json:"grant"`
}

func (s RootShare) doc(appliedBy string) *RootShareDoc {
	d := &RootShareDoc{AppliedBy: appliedBy, Source: s.Source, Level: s.Level.String(), Grant: []string{}}
	for _, a := range s.Grant {
		d.Grant = append(d.Grant, string(a))
	}
	return d
}

// RootRecord is the record of a session niwa watch starts: it holds the
// watch root share (WatchRootShare), the level with source root-share and
// every authority of the grant with source root-share:<origin>, under the
// effective ceilings. The caller stamps the dispatch id.
func RootRecord(p Policy) Record {
	e := EffectivePolicy(p)
	share := WatchRootShare(p)
	grant := []GrantEntry{}
	for _, a := range share.Grant {
		grant = append(grant, GrantEntry{Authority: a, Sources: []Source{RootShareSource(share.Source)}})
	}
	return Record{
		Schema:               SchemaV1,
		Present:              true,
		ParentDispatchSource: ParentSourceNone,
		Level:                share.Level,
		LevelSource:          LayerRootShare,
		LevelCeiling:         e.LevelCeiling,
		LevelCeilingSource:   e.LevelCeilingSource,
		GrantCeiling:         e.GrantCeiling,
		GrantCeilingSource:   e.GrantCeilingSource,
		Roles:                []string{},
		Grant:                grant,
		UnknownGrant:         []RawGrantEntry{},
		MayDispatch:          true,
		DispatchSource:       LayerRootShare,
		MCPServers:           sortedServers(p.MCPServers),
		MCPServersSource:     LayerRootShare,
		RootShare:            share.doc(RootAppliedWatch),
	}
}

// WiderThanRootShareError refuses a parentless dispatch asking for more than
// the root share: a --level wider than its level, or an authority outside its
// grant.
type WiderThanRootShareError struct {
	Level     *Level // the --level asked for, when it was wider
	Offenders []Offender
	Share     RootShare
}

func (e *WiderThanRootShareError) Error() string {
	where := "the workspace's root share ([authority.root])"
	if e.Share.Source == RootShareDefault {
		where = "the default root share (no [authority.root] is declared, so the ceilings)"
	}
	var lines []string
	if e.Level != nil {
		lines = append(lines, fmt.Sprintf("--level %s is wider than %s level %s; a dispatch with no dispatcher starts from the root share",
			*e.Level, where, e.Share.Level))
	}
	for _, o := range e.Offenders {
		lines = append(lines, fmt.Sprintf("authority %s (requested by %s) is outside %s grant: %s; a dispatch with no dispatcher starts from the root share",
			o.Authority, strings.Join(o.Routes, ", "), where, listText(e.Share.Grant)))
	}
	return strings.Join(lines, "\n")
}

// CapByRootShare applies the root share to a dispatch with no dispatcher,
// the way CapByDispatcher applies a dispatcher's grant to a child. Every
// requested authority must be inside the root share's grant and a requested
// level no wider than its level, or it refuses with *WiderThanRootShareError.
// With no --level, a root share narrower than the level ceiling sets the
// level, with source root-share. The record gains root_share, applied by
// dispatch, so a reader can tell a root dispatch from a capped child.
// share is EffectiveRootShare's; the refusal's wording knows only the
// workspace and default sources, not the watch default.
func CapByRootShare(resolved Record, req Request, share RootShare) (Record, error) {
	var refusal WiderThanRootShareError
	if req.Level != nil && *req.Level < share.Level {
		l := *req.Level
		refusal.Level = &l
	}
	in := map[Authority]bool{}
	for _, a := range share.Grant {
		in[a] = true
	}
	for _, g := range resolved.Grant {
		if in[g.Authority] {
			continue
		}
		routes := make([]string, len(g.Sources))
		for i, s := range g.Sources {
			routes[i] = sourceRoute(s)
		}
		refusal.Offenders = append(refusal.Offenders, Offender{Authority: g.Authority, Routes: routes})
	}
	if refusal.Level != nil || len(refusal.Offenders) > 0 {
		refusal.Share = share
		return Record{}, &refusal
	}
	out := resolved
	if req.Level == nil && share.Level > out.Level {
		out.Level, out.LevelSource = share.Level, LayerRootShare
	}
	// The root share includes dispatching: a session with no parent has
	// always been able to dispatch.
	if !req.NoDispatch {
		out.MayDispatch, out.DispatchSource = true, LayerRootShare
	}
	// It holds every declared tool server too, unless --mcp-server named
	// fewer: the resolved list is already every declared one.
	if !req.MCPServersSet {
		out.MCPServersSource = LayerRootShare
	}
	out.RootShare = share.doc(RootAppliedDispatch)
	return out, nil
}

// isRootShareSource reports whether s is a root share's grant source.
func isRootShareSource(s string) bool {
	origin, ok := strings.CutPrefix(s, rootSharePrefix)
	return ok && (origin == RootShareWorkspace || origin == RootShareDefault || origin == RootShareWatchDefault)
}
