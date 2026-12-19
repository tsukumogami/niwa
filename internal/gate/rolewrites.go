package gate

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

var (
	fSessions = foldKey("sessions")
	fAttach   = foldKey("attach.state")
	fAttachLk = foldKey("attach.lock")
)

// LiftPaths returns the instance-relative paths a role's writes entry must
// name for a write to p, a path ProtectedWrite protects, to be lifted: p as
// written and with every symlink resolved, each with a path in a niwa
// worktree mapped to the checkout of the repository niwa's worktree record
// names (env.WorktreeRepo). It returns nil when no role can lift the write:
// p can't be placed against the instance root; it has a .. after a name; an
// anchor covers it; it names
// a component on the never-list (any .claude, .mcp.json, .git, .niwa-launch,
// .niwa-lineage or .niwa-lineage-authority, or a .niwa's wake, sessions,
// attach.state or attach.lock); it is a hard link to a protected file; it is
// a directory holding a protected name, a symbolic link or such a hard link
// anywhere below it, or more entries than MaxGlobEntries; or its .niwa
// component is the instance's own, one no worktree record maps, or has
// nothing after it; or, mapped, as written or resolved, it has a second .niwa
// component.
// What is left is a write protected only by a .niwa directory below the
// instance root.
func LiftPaths(p string, env PathEnv) []string {
	if p == "" || env.Instance == "" || !filepath.IsAbs(env.Instance) || climbs(p) {
		return nil
	}
	if !filepath.IsAbs(p) {
		if env.Cwd == "" || !filepath.IsAbs(env.Cwd) {
			return nil
		}
		// Joined without cleaning, so a leading .. leaves the directory the
		// working directory really is, not the one its name ends with.
		p = env.Cwd + string(filepath.Separator) + p
	}
	resolved := resolvePath(p)
	p = filepath.Clean(p)
	a := newAnchors(env)
	var out []string
	for _, q := range []string{p, resolved} {
		if a.covers(q) || neverLift(splitFold(q)) {
			return nil
		}
		rel, ok := instanceRel(q, env.Instance)
		if !ok {
			return nil
		}
		if rel, ok = mapWorktree(rel, env); !ok || neverLift(foldAll(rel)) || !niwaBelow(foldAll(rel)) || nestedNiwa(foldAll(rel)) {
			return nil
		}
		out = append(out, strings.Join(rel, "/"))
	}
	if holdsProtected(resolved) || a.sameFile(resolved) || !cleanTree(resolved, a) {
		return nil
	}
	return out
}

const (
	stopOutside  = "a path outside the role's entries"
	stopDashName = "a file named like an option"
)

// lineLiftPaths returns the lift paths of every path in ts, the paths a
// line's command writes, or what stops the lift: one no role can lift, a
// glob that matches too much or a name the program would read as an option,
// or a directory niwa doesn't know. A copy into a directory gives the path
// of each file there too, where the line names it.
func lineLiftPaths(ts []shellops.LiftTarget, env PathEnv) ([]string, string) {
	var out []string
	add := func(p string, e PathEnv) bool {
		lp := LiftPaths(p, e)
		out = append(out, lp...)
		return lp != nil
	}
	for _, t := range ts {
		p, e, ok := liftEnv(t, env)
		if !ok {
			return nil, stopOutside
		}
		if t.Glob {
			matches, stop := liftMatches(p, t.Option, e)
			if stop != "" {
				return nil, stop
			}
			for _, m := range matches {
				if !add(m, e) {
					return nil, stopOutside
				}
			}
			continue
		}
		if !add(p, e) {
			return nil, stopOutside
		}
		if !t.Into && !isDir(p, e) {
			continue
		}
		for _, s := range t.Sources {
			names := []string{s.Path}
			if s.Glob {
				matches, stop := liftMatches(s.Path, s.Option, e)
				if stop != "" {
					return nil, stop
				}
				names = names[:0]
				for _, m := range matches {
					// A shell's * doesn't match a leading dot.
					if b := filepath.Base(m); !strings.HasPrefix(b, ".") || strings.HasPrefix(filepath.Base(s.Path), ".") {
						names = append(names, m)
					}
				}
			}
			for _, n := range names {
				if !add(strings.TrimSuffix(p, "/")+"/"+filepath.Base(n), e) {
					return nil, stopOutside
				}
			}
		}
	}
	return out, ""
}

// liftEnv returns t's path with ~ expanded, and env with the directory t is
// under. It is false when that directory, or the home, isn't known.
func liftEnv(t shellops.LiftTarget, env PathEnv) (string, PathEnv, bool) {
	p := t.Path
	if t.Home {
		if !filepath.IsAbs(env.Home) {
			return "", env, false
		}
		p = env.Home + "/" + p
	}
	if filepath.IsAbs(t.Dir) {
		env.Cwd = t.Dir
	} else if filepath.IsAbs(env.Cwd) {
		env.Cwd = filepath.Join(env.Cwd, t.Dir)
	}
	return p, env, filepath.IsAbs(env.Cwd)
}

// liftMatches expands a glob. With option set, a match starting with - stops
// the lift, since the program would read it as an option.
func liftMatches(p string, option bool, env PathEnv) ([]string, string) {
	matches, over := expandGlob(p, env.Cwd)
	if over {
		return nil, "a glob that matches too much"
	}
	for _, m := range matches {
		if option && !strings.Contains(p, "/") && strings.HasPrefix(filepath.Base(m), "-") {
			return nil, stopDashName
		}
	}
	return matches, ""
}

func isDir(p string, env PathEnv) bool {
	if !filepath.IsAbs(p) {
		p = env.Cwd + "/" + p
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// climbs reports whether p has a .. after a name. What that names depends on
// whether the name is a link, which cleaning the path can't tell.
func climbs(p string) bool {
	named := false
	for _, c := range strings.Split(filepath.ToSlash(p), "/") {
		switch c {
		case "", ".":
		case "..":
			if named {
				return true
			}
		default:
			named = true
		}
	}
	return false
}

// neverLift reports whether the folded path cs names a component no role
// lifts a write through.
func neverLift(cs []string) bool {
	for i, c := range cs {
		switch c {
		case fClaude, fMCP, fGit, fNiwaLaunch, fRecordCopies, fLineage:
			return true
		case fNiwa:
			if i+1 < len(cs) && (cs[i+1] == fWake || cs[i+1] == fSessions || cs[i+1] == fAttach || cs[i+1] == fAttachLk) {
				return true
			}
		}
	}
	return false
}

// niwaBelow reports whether the folded instance-relative path cs has a .niwa
// component below the instance root with at least one component after it.
func niwaBelow(cs []string) bool {
	for i, c := range cs {
		if c == fNiwa {
			return i > 0 && i < len(cs)-1
		}
	}
	return false
}

// nestedNiwa reports whether the folded instance-relative path cs has a .niwa
// component after its first. A .niwa inside a lifted one may be a copy of the
// instance's own, or reached through a link the same command line creates,
// copies or moves in, which the gate can't inspect before the line runs, so
// no role lifts a write there.
func nestedNiwa(cs []string) bool {
	n := 0
	for _, c := range cs {
		if c == fNiwa {
			n++
		}
	}
	return n > 1
}

// instanceRel returns q's components below the instance root, as written,
// with the root compared as given and with its symlinks resolved, case
// folded.
func instanceRel(q, instance string) ([]string, bool) {
	qs := components(q)
	for _, base := range []string{filepath.Clean(instance), resolvePath(filepath.Clean(instance))} {
		bs := components(base)
		if len(qs) > len(bs) && within(foldAll(qs), foldAll(bs)) {
			return qs[len(bs):], true
		}
	}
	return nil, false
}

// mapWorktree maps a path under the instance's .niwa/worktrees/<name>/ to
// the same path in the checkout of the repository the worktree record names
// for name. A path under the instance's own .niwa directory with no record
// gives false, so a directory dropped there by hand maps to nothing; any
// other path is returned as it is.
func mapWorktree(rel []string, env PathEnv) ([]string, bool) {
	if len(rel) == 0 || foldKey(rel[0]) != fNiwa {
		return rel, true
	}
	if len(rel) < 4 || foldKey(rel[1]) != fWorktrees || env.WorktreeRepo == nil {
		return nil, false
	}
	repo, ok := env.WorktreeRepo(rel[2])
	if !ok || repo == "" || filepath.IsAbs(repo) {
		return nil, false
	}
	rs := components(filepath.Clean(repo))
	for _, c := range rs {
		if c == ".." {
			return nil, false
		}
	}
	if len(rs) == 0 || foldKey(rs[0]) == fNiwa {
		return nil, false
	}
	return append(rs, rel[3:]...), true
}

// cleanTree reports whether the existing directory dir holds, anywhere
// below it, no protected name, no symbolic link and no hard link to a
// protected file, reading at most MaxGlobEntries entries. A dir that isn't
// an existing directory is clean.
func cleanTree(dir string, a *anchors) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return true
	}
	clean, n := true, 0
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			clean = false
			return filepath.SkipAll
		}
		if p == dir {
			return nil
		}
		n++
		if n > MaxGlobEntries || d.Type()&os.ModeSymlink != 0 || holdsName(d.Name()) || d.Type().IsRegular() && a.sameFile(p) {
			clean = false
			return filepath.SkipAll
		}
		return nil
	})
	return clean
}

// holdsName reports whether name, compared without case, is one of the
// names holdsProtected looks for.
func holdsName(name string) bool {
	switch foldKey(name) {
	case fClaude, fNiwa, fNiwaLaunch, fRecordCopies, fLineage, fMCP, fGit:
		return true
	}
	return false
}

func components(p string) []string {
	var out []string
	for _, c := range strings.Split(filepath.ToSlash(p), "/") {
		if c != "" && c != "." {
			out = append(out, c)
		}
	}
	return out
}

func foldAll(cs []string) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = foldKey(c)
	}
	return out
}

// roleWriteFor returns the entry that names the first of paths, when every
// path is named by some entry of entries.
func roleWriteFor(paths []string, entries []authority.RoleWrite) (authority.RoleWrite, bool) {
	var first authority.RoleWrite
	for i, p := range paths {
		rel := strings.Split(p, "/")
		found := false
		for _, e := range entries {
			if authority.MatchWrite(e.Pattern, rel) {
				if i == 0 {
					first = e
				}
				found = true
				break
			}
		}
		if !found {
			return authority.RoleWrite{}, false
		}
	}
	return first, len(paths) > 0
}

// roleWriteReason is the reason a write a role's writes entry let through
// carries.
func roleWriteReason(e authority.RoleWrite) string {
	return "role " + e.Role + " writes entry " + e.Pattern + " (" + e.Source + ")"
}

// liftedByReason is a refused gate-write's reason when a declared role's
// writes entry names the target.
func liftedByReason(e authority.RoleWrite) string {
	return reasonGateWriteNiwa + "; role " + e.Role + "'s writes entry \"" + e.Pattern + "\" lifts it for a session holding role " + e.Role
}

// gateWriteDecide decides a gate-write a role could lift: a session not
// judged record-unusable whose held roles' writes entries name every one of
// op's lift paths gets it through, named by the role and entry; any other
// is denied with a reason naming the declared entry that would lift it, or
// the key that could.
func gateWriteDecide(it *item, op *shellops.Operation) func(Binding, session, bool) (severity, string, string) {
	return func(b Binding, s session, _ bool) (severity, string, string) {
		if s != sessUnusable {
			if e, ok := roleWriteFor(op.LiftPaths, b.RoleWrites); ok {
				it.grant = true
				return sevNone, RuleRolePrefix + e.Role, roleWriteReason(e)
			}
		}
		if e, ok := roleWriteFor(op.LiftPaths, b.DeclaredWrites); ok {
			return sevDeny, RuleGateWrite, liftedByReason(e)
		}
		return sevDeny, RuleGateWrite, reasonGateWriteLiftable
	}
}
