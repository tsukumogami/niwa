package gate

import (
	"errors"
	"io/fs"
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

// place is the one place in the instance a path a role may lift can mean.
type place struct {
	// at is the path, real the same path with the links above the instance
	// root followed, and rel its components below the root.
	at, real string
	rel      []string
}

// placeOf returns where p writes, when p can mean one place only: neither p
// nor the session's directory nor env.Cwd has a .. in it; p, made absolute
// from env.Cwd, is below the instance root, as env.Instance names it or with
// the root's links followed; and no component below the root, the last
// included, is a symbolic link or one niwa can't look at. Past a component
// that doesn't exist there can be no link. niwa gate gives env.Instance with
// its links followed, so there a path through a link above the root isn't
// below it.
func placeOf(p string, env PathEnv) (place, bool) {
	if p == "" || !filepath.IsAbs(env.Instance) || env.CwdUp || HasDotDot(p) || HasDotDot(env.Cwd) {
		return place{}, false
	}
	if !filepath.IsAbs(p) {
		if !filepath.IsAbs(env.Cwd) {
			return place{}, false
		}
		p = joinRaw(env.Cwd, p)
	}
	// With no .. in it, only a . and a repeated or last slash come off.
	p = filepath.Clean(p)
	root := filepath.Clean(env.Instance)
	real, _ := resolveLinks(root, false)
	sep := string(filepath.Separator)
	for _, base := range []string{root, real} {
		below, ok := strings.CutPrefix(p, strings.TrimSuffix(base, sep)+sep)
		if !ok {
			continue
		}
		rel := strings.Split(below, sep)
		if !noLinkBelow(base, rel) {
			return place{}, false
		}
		return place{at: p, real: filepath.Join(real, below), rel: rel}, true
	}
	return place{}, false
}

// noLinkBelow reports whether niwa can look at each component of rel below
// base, up to the first that doesn't exist, and none is a symbolic link.
func noLinkBelow(base string, rel []string) bool {
	at := base
	for _, c := range rel {
		at = filepath.Join(at, c)
		info, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return true
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

// LiftPath returns the instance-relative path a role's writes entry must name
// for a write to p, a path ProtectedWrite protects, to be lifted, a path in a
// niwa worktree mapped to the checkout of the repository niwa's worktree
// record names (env.WorktreeRepo). It returns "" when no role can lift the
// write: p has a .. in it or a link on its way, or isn't below the instance
// root (see placeOf); an anchor covers it; it names a component on the
// never-list (any .claude, .mcp.json, .git, .niwa-launch, .niwa-lineage or
// .niwa-lineage-authority, or a .niwa's wake, sessions, attach.state or
// attach.lock); it is a hard link to a protected file; it is a directory
// holding a protected name, a symbolic link or such a hard link anywhere
// below it, or more entries than MaxGlobEntries; its .niwa component is the
// instance's own, one no worktree record maps, or has nothing after it; or,
// mapped, it has a second .niwa component.
// What is left is a write protected only by a .niwa directory below the
// instance root. A p below no instance root may instead be a listed tool's
// configuration under the hook's home: homeLiftPath gives "~/" and its path
// below the home directory then.
func LiftPath(p string, env PathEnv) string {
	if _, ok := placeOf(p, env); ok {
		return instanceLiftPath(p, env)
	}
	return homeLiftPath(p, env)
}

// instanceLiftPath is LiftPath for a path below the instance root. A first
// component named ~ is refused, so a directory of that name is never read as
// the home directory a ~/ entry means.
func instanceLiftPath(p string, env PathEnv) string {
	pl, ok := placeOf(p, env)
	if !ok || pl.rel[0] == "~" {
		return ""
	}
	a := newAnchors(env)
	for _, q := range []string{pl.at, pl.real} {
		if a.covers(q) || neverLift(splitFold(q)) {
			return ""
		}
	}
	rel, ok := mapWorktree(pl.rel, env)
	if !ok {
		return ""
	}
	if cs := foldAll(rel); neverLift(cs) || !niwaBelow(cs) || nestedNiwa(cs) {
		return ""
	}
	if holdsProtected(pl.at) || a.sameFile(pl.at) || !cleanTree(pl.at, a) {
		return ""
	}
	return strings.Join(rel, "/")
}

// homeLiftPath returns "~/" and the path below the home directory a role's
// ~/ writes entry must name for a write to p to be lifted, or "". p must be
// one of a listed tool's configuration paths under the hook's home
// (authority.HomeConfigTools) that ProtectedWrite protects for that reason
// alone (ParallelConfigWrite). p, made absolute from env.Cwd, has no .. in
// it, nor has the session's directory; it lies below env.Home as given or
// with its links followed; and no component below the home directory is a
// symbolic link, so the path as written and with its links followed name the
// same file under the entry. The account's own configuration, when its home
// isn't the hook's, is never lifted. A directory must hold no protected
// name, no symbolic link and no hard link to another protected file.
func homeLiftPath(p string, env PathEnv) string {
	home := filepath.Clean(env.Home)
	sep := string(filepath.Separator)
	if p == "" || !filepath.IsAbs(env.Home) || home == sep || env.CwdUp || HasDotDot(p) || HasDotDot(env.Cwd) {
		return ""
	}
	if !filepath.IsAbs(p) {
		if !filepath.IsAbs(env.Cwd) {
			return ""
		}
		p = joinRaw(env.Cwd, p)
	}
	p = filepath.Clean(p)
	realHome, _ := resolveLinks(home, false)
	for _, base := range []string{home, realHome} {
		below, ok := strings.CutPrefix(p, strings.TrimSuffix(base, sep)+sep)
		if !ok {
			continue
		}
		rel := strings.Split(below, sep)
		if !authority.HomeConfigPath(rel) || !noLinkBelow(base, rel) || accountConfig(filepath.Join(realHome, below), realHome, env) {
			return ""
		}
		if !ParallelConfigWrite(p, env) {
			return ""
		}
		e := env
		e.noParallel = true
		if !cleanTree(p, newAnchors(e)) {
			return ""
		}
		return "~/" + strings.Join(rel, "/")
	}
	return ""
}

// accountConfig reports whether real, a path with its links followed, is a
// listed tool's configuration under the account's home when that home isn't
// the hook's.
func accountConfig(real, realHome string, env PathEnv) bool {
	if !filepath.IsAbs(env.AccountHome) {
		return false
	}
	acct, _ := resolveLinks(filepath.Clean(env.AccountHome), false)
	if acct == realHome {
		return false
	}
	below, ok := strings.CutPrefix(real, strings.TrimSuffix(acct, string(filepath.Separator))+string(filepath.Separator))
	return ok && authority.HomeConfigPath(strings.Split(below, string(filepath.Separator)))
}

// FullLiftPath is LiftPath for p written in full, with each link on its way
// followed and each .. taken as the system takes it. With entry the last name
// is kept, for a command that changes the name and doesn't follow a link
// there. It is only for a refusal's wording: it names a path the role could
// write, and lifts nothing.
func FullLiftPath(p string, env PathEnv, entry bool) string {
	full := fullPath(p, env, entry)
	env.Cwd, env.CwdUp = "", false
	return LiftPath(full, env)
}

// fullPath is the path FullLiftPath reads, "" when p can't be placed.
func fullPath(p string, env PathEnv, entry bool) string {
	if !filepath.IsAbs(p) {
		if p == "" || !filepath.IsAbs(env.Cwd) {
			return ""
		}
		p = joinRaw(env.Cwd, p)
	}
	if entry {
		dir, name := filepath.Split(strings.TrimRight(p, string(filepath.Separator)))
		if name != "" && name != "." && name != ".." {
			real, _ := resolveLinks(dir, false)
			return filepath.Join(real, name)
		}
	}
	real, _ := resolveLinks(p, false)
	return real
}

func isLink(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

const (
	stopOutside = "a path outside the role's entries"
	stopUnnamed = "a source not spelled out (write the file in full)"
	// stopLink is for a command that would remove or replace a link, where
	// writing the path in full would name the file it leads to instead.
	stopLink = "a symbolic link, which no role changes,"
	// stopInto is for a copy into a directory no role lifts, whose files a
	// role could lift by name: one holding a link or a protected name, or a
	// .niwa itself.
	stopInto = "a copy into this directory (write the file in full)"
	// stopGlob is for a glob target, which no role lifts: the shell expands
	// it by its own rules when the line runs.
	stopGlob = "a glob (name the files)"
)

// StopTilde is the lift stop for an edit tool's path starting with ~, which
// the tool may take literally: the same path written in full can be lifted.
const StopTilde = "a path starting with ~ (write it in full)"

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
	// full: a .. or a link on the way stops the lift, paths being what they
	// would be with each path written in full.
	full bool
	// stop is what else stops the lift, paths being nil then.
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
		into := len(t.Names) > 0 && isDir(p, e)
		var writes []string
		if !into || t.Contents {
			writes = append(writes, p)
		}
		if into {
			d := LiftPath(p, e)
			if d == "" {
				d = FullLiftPath(p, e, false)
			}
			if d != "" {
				out.dirs[d] = true
			} else if n := strings.TrimSuffix(p, "/") + "/new-file"; LiftPath(n, e) != "" || FullLiftPath(n, e, false) != "" {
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
			lp := LiftPath(w, e)
			if lp == "" || t.Up {
				out.full = true
				lp = FullLiftPath(w, e, t.Entry)
			}
			if lp == "" && t.Entry && isLink(fullPath(w, e, true)) {
				return lineLift{stop: stopLink}
			}
			if lp == "" {
				return lineLift{stop: stopOutside}
			}
			out.paths = append(out.paths, lp)
		}
	}
	return out
}

// liftEnv returns t's path with ~ expanded, and env with the directory t is
// under, its .. components kept for LiftPath to refuse. It is false when that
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

// globLiftRoot returns the instance-relative directory a role's glob_writes
// entry must name, at or above it, for w, a write through a glob past the
// expansion bounds, to be lifted, a worktree's directory mapped to its
// repository's checkout (mapWorktree). It returns "" when no entry can lift
// it: w isn't a removal (rm, rmdir or unlink) or names its files through a
// directory parallel gives; the directory its first glob character is in
// can't mean one place below the instance root (placeOf), is the instance
// root or a component named ~, is covered by an anchor or above one, is
// protected by its pattern or names a protected component; the pattern
// could name a protected path below it (globMayProtect); or the part of the
// tree the expansion read before going over holds a protected name or a
// link to a protected path. Nor is a pattern liftShape refuses: past the
// directory it starts in, only whole ** components may come before the last
// name, so nothing the removal goes through on the way can be a link the
// gate didn't read. What it didn't read the gate never sees: that is what an
// entry vouches for, and it vouches only for real directories below that
// directory.
func globLiftRoot(w shellops.WriteTarget, env PathEnv) string {
	if !w.Removes || w.Name != "" || w.NameIn != "" || HasDotDot(w.Path) {
		return ""
	}
	shaped, starBefore := liftShape(w.Path)
	if !shaped {
		return ""
	}
	root := globBase(w.Path)
	pl, ok := placeOf(root, env)
	if !ok || pl.rel[0] == "~" {
		return ""
	}
	a := newAnchors(env)
	for _, q := range []string{pl.at, pl.real} {
		if a.covers(q) || a.holdsBelow(q) || patternProtected(splitFold(q)) || neverLift(splitFold(q)) {
			return ""
		}
	}
	rel, ok := mapWorktree(pl.rel, env)
	if !ok {
		return ""
	}
	for _, c := range rel {
		if holdsName(c) {
			return ""
		}
	}
	pattern := w.Path
	if !filepath.IsAbs(pattern) {
		pattern = joinRaw(escapeGlob(env.Cwd), pattern)
	}
	pattern = filepath.Clean(pattern)
	if globMayProtect(splitFold(pattern)) || !readPartClean(pattern, pl.at, starBefore, env) {
		return ""
	}
	return strings.Join(rel, "/")
}

// liftShape reports whether the glob pattern p, as written, has a shape a
// glob_writes entry may lift: the literal directory it starts in and one
// last name, glob or literal, or a ** that is the pattern's first component
// and then one last name (**/cache from the directory the entry names),
// with no trailing / or /. (which make rm follow a link at the last name).
// A ** before the last name anywhere else isn't lifted: bash's globstar
// adds a linked directory to what it matches, without going into it, and
// then opens every match to find the last name, which follows the link.
// bash leaves linked directories out only where every directory component
// is **, and the line is read as either shell may run it. Only an exact **
// counts: zsh's *** follows links, and a ** inside a longer word is a * (or,
// under zsh's GLOB_STAR_SHORT, a ** that may be a ***). A * or a literal
// name before the last name may stand for a link, and so may a second **,
// which is a * where bash's globstar is off. A ** as the last name matches
// a link without opening it, and rm removes the link by its name (POSIX rm
// removes a link, never what it leads to). No glob qualifier or extended
// glob, whose ( ) may choose by what a link leads to, is lifted. before
// reports a ** before the last name.
func liftShape(p string) (ok, before bool) {
	if strings.HasSuffix(p, "/") || strings.HasSuffix(p, "/.") || strings.ContainsAny(p, "()") {
		return false, false
	}
	cs := strings.Split(p, "/")
	first := -1
	for i, c := range cs {
		if hasGlob(c) {
			first = i
			break
		}
	}
	last := len(cs) - 1
	if first < 0 {
		return false, false
	}
	for _, c := range cs[first:last] {
		if c != "**" || before || first != 0 {
			return false, false
		}
		before = true
	}
	if l := cs[last]; l == "" || l == "." || l == ".." || l != "**" && strings.Contains(l, "**") {
		return false, false
	}
	return true, before
}

// readPartClean expands pattern, which starts in the directory root, again,
// keeping what it reads, and reports whether no entry read is a protected name
// (holdsName) or a symbolic link to a path ProtectedWrite protects. A link
// elsewhere, such as an npm .bin entry, is no hit: rm takes a link off by its
// name. With a ** before the last name (starBefore), which is a * where bash's
// globstar is off and the gate can't tell whether it is, a link directly in
// root is gone through, so each must lead to a directory below root. A folder on
// the way to root with a pattern character in its name is looked up in the
// folder above it, whose entries then count too.
func readPartClean(pattern, root string, starBefore bool, env PathEnv) bool {
	g := newGlobReader()
	expandGlobWith(pattern, g)
	for d, r := range g.read {
		atRoot := starBefore && filepath.Clean(d) == root
		for _, e := range r.list {
			if holdsName(e.Name()) {
				return false
			}
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			if ProtectedWrite(joinRaw(d, e.Name()), env) || atRoot && !leadsBelow(joinRaw(d, e.Name()), root) {
				return false
			}
		}
	}
	return true
}

// leadsBelow reports whether the link at p resolves to a path below the
// directory root, as the file system has them now.
func leadsBelow(p, root string) bool {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	top, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	return strings.HasPrefix(real, top+string(filepath.Separator))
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

// liftReasons are the reasons a refused gate-write a role could lift
// carries: what the target is; that with the key that would lift it when no
// declared entry names it; and the text around what stopped the lift.
type liftReasons struct{ what, liftable, stopBefore, stopAfter string }

var (
	niwaLift     = liftReasons{reasonGateWriteNiwa, reasonGateWriteLiftable, "gate-write: no lift for {path}: ", reasonGateWriteStopped}
	parallelLift = liftReasons{reasonParallelHome, reasonParallelLiftable, "gate-write: {path} is GNU parallel's configuration; ", reasonParallelStopped}
)

// stopped is the reason for a lift op.LiftStop stopped.
func (r liftReasons) stopped(stop string) string {
	return r.stopBefore + stop + r.stopAfter
}

// liftedByReason is a refused gate-write's reason when a declared role's
// writes entry names the target.
func liftedByReason(what string, e authority.RoleWrite) string {
	return what + "; role " + e.Role + "'s writes entry \"" + e.Pattern + "\" lifts it for a session holding role " + e.Role
}

// gateWriteDecide decides a gate-write a role could lift: a session not
// judged record-unusable whose held roles' writes entries name every one of
// op's lift paths gets it through, named by the role and entry; any other
// is denied with a reason naming the declared entry that would lift it, or
// the key that could.
func gateWriteDecide(it *item, op *shellops.Operation, r liftReasons) func(Binding, session, bool) (severity, string, string) {
	return func(b Binding, s session, _ bool) (severity, string, string) {
		if s != sessUnusable {
			if e, ok := roleWriteFor(op.LiftPaths, b.RoleWrites); ok {
				it.grant = true
				return sevNone, RuleRolePrefix + e.Role, roleWriteReason(e)
			}
		}
		if e, ok := roleWriteFor(op.LiftPaths, b.DeclaredWrites); ok {
			return sevDeny, RuleGateWrite, liftedByReason(r.what, e)
		}
		return sevDeny, RuleGateWrite, r.missing(it, op.LiftPaths, b.DeclaredWrites)
	}
}

// missing returns the reason for a write of paths that entries don't all name,
// and has it show the first path none of them names, when there are several.
func (r liftReasons) missing(it *item, paths []string, entries []authority.RoleWrite) string {
	if len(paths) < 2 {
		return r.liftable
	}
	for _, p := range paths {
		if _, ok := roleWriteFor([]string{p}, entries); ok {
			continue
		}
		it.shown = ShownPath(p, PathEnv{})
		if strings.HasPrefix(p, "~/") {
			return parallelLift.liftable
		}
		return niwaLift.liftable
	}
	return r.liftable
}

// globWriteFor returns the first of entries that names the directory root,
// an instance-relative path, or one above it.
func globWriteFor(root string, entries []authority.RoleWrite) (authority.RoleWrite, bool) {
	rel := strings.Split(root, "/")
	for _, e := range entries {
		if authority.MatchGlobWrite(e.Pattern, rel) {
			return e, true
		}
	}
	return authority.RoleWrite{}, false
}

// globWriteDecide decides a removal through a glob past the expansion
// bounds that a glob_writes entry could lift (Operation.GlobRoot): a session
// not judged record-unusable holding a role whose entry names the directory
// the glob starts in, or one above it, gets it through, named by the role
// and entry; any other is denied with a reason naming the declared entry
// that would lift it, or the key that could. A writes entry never lifts it.
func globWriteDecide(it *item, op *shellops.Operation) func(Binding, session, bool) (severity, string, string) {
	return func(b Binding, s session, _ bool) (severity, string, string) {
		if s != sessUnusable {
			if e, ok := globWriteFor(op.GlobRoot, b.RoleGlobWrites); ok {
				it.grant = true
				return sevNone, RuleRolePrefix + e.Role, "role " + e.Role + " glob_writes entry " + e.Pattern + " (" + e.Source + ")"
			}
		}
		if e, ok := globWriteFor(op.GlobRoot, b.DeclaredGlobWrites); ok {
			return sevDeny, RuleGateWrite, reasonGlobOverRemoval + "; role " + e.Role + "'s glob_writes entry \"" + e.Pattern + "\" lifts it for a session holding role " + e.Role
		}
		return sevDeny, RuleGateWrite, reasonGlobOverLiftable
	}
}

// fullPathDecide denies a gate-write a role could lift with each path written
// in full. The reason says to write it so when an entry names every file;
// otherwise the missing entry is the reason, as for a full path.
func fullPathDecide(it *item, op *shellops.Operation, r liftReasons) func(Binding, session, bool) (severity, string, string) {
	return func(b Binding, _ session, _ bool) (severity, string, string) {
		for _, entries := range [][]authority.RoleWrite{b.RoleWrites, b.DeclaredWrites} {
			if _, ok := roleWriteFor(op.LiftFull, entries); ok {
				return sevDeny, RuleGateWrite, reasonGateWriteFullPath
			}
		}
		return sevDeny, RuleGateWrite, r.missing(it, op.LiftFull, b.DeclaredWrites)
	}
}
