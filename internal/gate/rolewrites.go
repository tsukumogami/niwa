package gate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

var (
	fSessions = foldKey("sessions")
	fAttach   = foldKey("attach.state")
	fAttachLk = foldKey("attach.lock")
)

// maxDotReadings bounds the directories a path's .. components can lead to
// before no role lifts it.
const maxDotReadings = 64

// dotReadings returns what the absolute path p can resolve to when each .. in
// it is read on its own, taken off by name or going up from where the links
// before it lead. A path may be cleaned first and its links followed after,
// and a shell's cd may read one .. one way and the next the other, so the two
// answers pathReadings gives aren't all of them. A .. in a link's own target
// always goes up from where the links before it lead. ok is false past
// maxDotReadings.
func dotReadings(p string) (out []string, ok bool) {
	at := []string{filepath.VolumeName(p) + string(filepath.Separator)}
	for _, c := range strings.Split(p[len(filepath.VolumeName(p)):], string(filepath.Separator)) {
		switch c {
		case "", ".":
		case "..":
			var up []string
			for _, d := range at {
				real, _ := resolveLinks(d, false)
				up = addNew(addNew(up, filepath.Dir(d)), filepath.Dir(real))
			}
			if len(up) > maxDotReadings {
				return nil, false
			}
			at = up
		default:
			for i, d := range at {
				at[i] = filepath.Join(d, c)
			}
		}
	}
	for _, d := range at {
		real, _ := resolveLinks(d, false)
		out = addNew(out, real)
	}
	return out, true
}

func addNew(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

// liftReadings is pathReadings with every answer of dotReadings among the
// resolved paths.
func liftReadings(p, cwd string) (written string, resolved []string, ok bool) {
	written, resolved, ok = pathReadings(p, cwd)
	if !ok {
		return "", nil, false
	}
	if !filepath.IsAbs(p) {
		p = joinRaw(cwd, p)
	}
	if !hasDotDot(p) {
		return written, resolved, true
	}
	more, ok := dotReadings(p)
	for _, r := range more {
		resolved = addNew(resolved, r)
	}
	return written, resolved, ok
}

// DotDotStops reports whether p, a path no role can lift, has a .. in it or
// in the directory it's under, and is one a role could lift under one of its
// readings. Writing that file's full path then names it alone.
func DotDotStops(p string, env PathEnv) bool {
	if !filepath.IsAbs(p) {
		if !filepath.IsAbs(env.Cwd) {
			return false
		}
		p = joinRaw(env.Cwd, p)
	}
	if !hasDotDot(p) {
		return false
	}
	reads, _ := dotReadings(p)
	for _, r := range append(reads, filepath.Clean(p)) {
		if LiftPaths(r, env) != nil {
			return true
		}
	}
	return false
}

// LiftPaths returns the instance-relative paths a role's writes entry must
// name for a write to p, a path ProtectedWrite protects, to be lifted: p as
// written and with every symlink resolved, each .. after a link read both
// ways (see liftReadings), each with a path in a niwa worktree mapped to the
// checkout of the repository niwa's worktree record names
// (env.WorktreeRepo). It returns nil when no role can lift the write:
// p can't be placed against the instance root; it has a .. after a name, or
// more .. readings than maxDotReadings; an anchor covers it; it names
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
	written, resolved, ok := liftReadings(p, env.Cwd)
	if !ok {
		return nil
	}
	a := newAnchors(env)
	var out []string
	for _, q := range append([]string{written}, resolved...) {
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
	for _, r := range resolved {
		if holdsProtected(r) || a.sameFile(r) || !cleanTree(r, a) {
			return nil
		}
	}
	return out
}

const (
	stopOutside = "a path outside the role's entries"
	stopUnnamed = "a source not spelled out (write the destination file in full)"
	stopDotDot  = "a .. that may follow a link (write the full path)"
	// stopInto is for a copy into a directory no role lifts, whose files a
	// role could lift by name: one holding a link or a protected name, or a
	// .niwa itself.
	stopInto = "a copy into this directory (write the destination file in full)"
	// stopGlob is for a glob target, which no role lifts: the shell expands
	// it by its own rules when the line runs.
	stopGlob = "a glob (name the files)"
)

// lineLift is what a line a role may lift a write on writes.
type lineLift struct {
	// paths are the lift paths of every path the line's command writes.
	paths []string
	// dirs are those of each existing directory it copies into, judged by
	// the paths the copy creates there and not by its own.
	dirs map[string]bool
	// held are the directories it copies into, by absolute path, that no
	// role lifts though one could lift a file named there. It is set beside
	// stop only for stopUnnamed.
	held map[string]bool
	// stop is what stops the lift, paths being nil then.
	stop string
}

// liftLinePaths reads ts, the paths a line's command writes. What stops the
// lift is a path no role can lift, a directory niwa doesn't know, or a copy
// into a directory under a name the line doesn't give. A copy into an
// existing directory writes the path of each source's name there; into any
// other destination, the path as written, and the names under it too where
// it has to be a directory.
func liftLinePaths(ts []shellops.LiftTarget, env PathEnv) lineLift {
	out := lineLift{dirs: map[string]bool{}, held: map[string]bool{}}
	for _, t := range ts {
		p, e, ok := liftEnv(t, env)
		if !ok {
			return lineLift{stop: stopOutside}
		}
		// Where a .. can be read more than one way, a destination that is a
		// directory in only some of them may be written itself too.
		some, all := dirReadings(p, e)
		into := len(t.Names) > 0 && some
		var writes []string
		if !into || !all || t.Contents {
			writes = append(writes, p)
		}
		if into {
			ds := LiftPaths(p, e)
			for _, d := range ds {
				out.dirs[d] = true
			}
			if ds == nil && LiftPaths(strings.TrimSuffix(p, "/")+"/new-file", e) != nil {
				out.held[absIn(p, e)] = true
			}
		}
		if into || len(t.Names) > 1 || strings.HasSuffix(p, "/") {
			for _, n := range t.Names {
				if n == "" {
					return lineLift{stop: stopUnnamed, held: out.held}
				}
				writes = append(writes, strings.TrimSuffix(p, "/")+"/"+n)
			}
		}
		for _, w := range writes {
			lp := LiftPaths(w, e)
			if lp == nil && DotDotStops(w, e) {
				return lineLift{stop: stopDotDot}
			}
			if lp == nil {
				return lineLift{stop: stopOutside}
			}
			out.paths = append(out.paths, lp...)
		}
	}
	return out
}

// liftEnv returns t's path with ~ expanded, and env with the directory t is
// under, its .. components kept for LiftPaths to read. It is false when that
// directory, or the home, isn't known.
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
		env.Cwd = joinRaw(env.Cwd, t.Dir)
	}
	return p, env, filepath.IsAbs(env.Cwd)
}

// dirReadings reports whether p is an existing directory under some, and
// under all, of the readings of its .. components. Past maxDotReadings it is
// neither, and LiftPaths refuses p itself.
func dirReadings(p string, env PathEnv) (some, all bool) {
	if !filepath.IsAbs(p) {
		p = joinRaw(env.Cwd, p)
	}
	reads, ok := dotReadings(p)
	all = ok
	for _, r := range reads {
		if isDir(r, env) {
			some = true
		} else {
			all = false
		}
	}
	return some, all
}

func isDir(p string, env PathEnv) bool {
	if !filepath.IsAbs(p) {
		p = env.Cwd + "/" + p
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// absIn is p, cleaned, under env.Cwd when it's relative.
func absIn(p string, env PathEnv) string {
	if !filepath.IsAbs(p) {
		p = env.Cwd + "/" + p
	}
	return filepath.Clean(p)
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
