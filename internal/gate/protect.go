package gate

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unicode"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// PathEnv is what the protected-path resolver needs to know about the host:
// where the workspace, the instance, the home directory and Claude Code's
// user directory are, the hook's PATH, the niwa binary the shim resolved,
// and the payload's working directory. Empty fields are skipped.
type PathEnv struct {
	WorkspaceRoot   string
	Instance        string
	Home            string
	ClaudeConfigDir string
	PATH            []string
	NiwaBin         string
	Cwd             string
	// CwdUp: the session's directory was given with a .. in it, which Cwd may
	// no longer show. Past a link, Cwd may then be another directory than the
	// session's, so no role lifts a write, one to an absolute path included.
	CwdUp bool
	// NiwaConfigDir is the directory niwa reads its machine config from,
	// $XDG_CONFIG_HOME/niwa when that variable is set. It is protected as a
	// tree beside ~/.config/niwa, which stays protected either way.
	NiwaConfigDir string
	// AccountHome is the current account's home from the system's user
	// database, which dispatch reads the machine config and Claude Code's
	// session records from whatever HOME says. Its .config/niwa and
	// .claude/sessions are protected beside Home's.
	AccountHome string
	// SessionID is the calling session's id, as the hook's input gives it. It
	// names the session's own scratch folder (sessionTemp).
	SessionID string
	// ParallelConfigDirs are the config directories GNU parallel takes from
	// the hook's environment: $PARALLEL_HOME, $XDG_CONFIG_HOME/parallel and
	// each $XDG_CONFIG_DIRS entry's parallel.
	ParallelConfigDirs []string
	// noParallel leaves GNU parallel's configuration out of the protected
	// paths, so ParallelConfigWrite can tell what else protects one.
	noParallel bool
	// WorktreeRepo maps the name of a directory under the instance's
	// .niwa/worktrees/ to the instance-relative checkout of the repository
	// niwa's worktree record says it is a worktree of. Nil, or false for a
	// name no record names, maps nothing.
	WorktreeRepo func(name string) (string, bool)
	// built is this host's anchors when they're built already: they don't
	// depend on Cwd, so ResolveWrites builds them once for all its targets.
	// They hold parallel's configuration, so noParallel builds its own.
	built *anchors
	// globs, when set, reads every write glob's directories, so that writes
	// judged from many directories (LineDirWrites) read each once and share
	// its bounds.
	globs *globReader
}

// maxRecordCopies bounds the entries read from a launch record copy
// directory for the hard-link check, apart from maxAnchorFiles. Only a copy
// with more than one link is compared. A variable so a test can lower it.
var maxRecordCopies = 100000

// maxAnchorFiles bounds the files and folders read for the hard-link check
// (treeFiles). A variable so a test can lower it.
var maxAnchorFiles = 2000

// Work bounds, counted so a verdict doesn't depend on the host's speed.
const (
	// MaxGlobMatches and MaxGlobEntries bound a literal glob's expansion;
	// past either the write is a gate-write for every session.
	MaxGlobMatches = 1000
	MaxGlobEntries = 10000
	// maxLinkHops bounds symlink resolution, as the kernel's ELOOP does.
	maxLinkHops = 40
)

// startupFiles are the shell startup files under the home directory.
var startupFiles = []string{".zshrc", ".zshenv", ".zprofile", ".zlogin", ".bashrc", ".bash_profile", ".bash_login", ".profile"}

// claudeDirs are the directories under a .claude directory, or Claude Code's
// user directory, whose contents Claude Code loads or runs.
var claudeDirs = []string{"hooks", "skills", "commands", "agents"}

// ProtectedWrite reports whether a write to p would touch the gate's own
// surface: a settings document, a hook, an authority record or niwa's
// configuration and state, git's and gh's configuration, the niwa binary,
// what Claude Code loads on the session's behalf, the shell startup files,
// or a directory holding any of these. A relative p resolves against
// env.Cwd; with no Cwd it is matched by pattern only. The path is compared
// as written and with every symlink resolved (the final component
// included), a .. after a link read both ways (see pathReadings), with case
// folded, and an existing file is also compared by identity against the
// concrete protected files, so a hard link doesn't hide one.
func ProtectedWrite(p string, env PathEnv) bool {
	if p == "" {
		return false
	}
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		cs := splitFold(filepath.Clean(p))
		return patternProtected(cs) || !env.noParallel && parallelNamed(cs)
	}
	a := newAnchors(env)
	if patternProtected(splitFold(written)) || a.covers(written) {
		return true
	}
	for _, r := range resolved {
		if patternProtected(splitFold(r)) || a.covers(r) || holdsProtected(r) || a.sameFile(r) {
			return true
		}
	}
	return false
}

// removalNamed reports whether w is a removal (WriteTarget.Removes) that
// takes away the name it ends in: its path doesn't end in a slash or /.,
// which makes rm follow a link there, and every component before the last
// is literal or **, since a * or other pattern there may stand for a link
// and a ** walk never goes down one.
func removalNamed(w shellops.WriteTarget) bool {
	if !w.Removes || strings.HasSuffix(w.Path, "/") || strings.HasSuffix(w.Path, "/.") {
		return false
	}
	cs := strings.Split(w.Path, "/")
	for _, c := range cs[:len(cs)-1] {
		if c != "**" && hasGlob(c) {
			return false
		}
	}
	return true
}

// protectedRemoval is ProtectedWrite for a removal of p that takes away
// the name p ends in (removalNamed): rm, rmdir and unlink remove that name,
// and a directory's own contents below it, but never what a link of that
// name leads to or another name of the same file. So the directory p is in
// is resolved as ProtectedWrite resolves it, and the name is compared as it
// is, with no link of that name followed and no hard link compared. A p
// with a .., the name . alone, or no absolute place is judged as
// ProtectedWrite judges it.
func protectedRemoval(p string, env PathEnv) bool {
	if p == "" || p == "." || HasDotDot(p) || HasDotDot(env.Cwd) {
		return ProtectedWrite(p, env)
	}
	if !filepath.IsAbs(p) {
		if !filepath.IsAbs(env.Cwd) {
			return ProtectedWrite(p, env)
		}
		p = joinRaw(env.Cwd, p)
	}
	written := filepath.Clean(p)
	dir, name := filepath.Split(written)
	if name == "" {
		return ProtectedWrite(p, env)
	}
	a := newAnchors(env)
	if patternProtected(splitFold(written)) || a.covers(written) {
		return true
	}
	byName, exact := resolveReadings(dir)
	for _, r := range []string{byName, exact} {
		q := filepath.Join(r, name)
		if patternProtected(splitFold(q)) || a.covers(q) {
			return true
		}
		// A directory's contents go with it; a link of that name is no
		// directory, whatever it leads to.
		if info, err := os.Lstat(q); err == nil && info.IsDir() && holdsProtected(q) {
			return true
		}
	}
	return false
}

// pathReadings returns the paths a write to p can mean: p made absolute from
// cwd and cleaned, and that with its symlinks resolved. A shell's cd and a
// tool that cleans its paths take a .. off by name; the system goes up from
// where a link before it leads. So resolved holds the cleaned path's answer
// and, when it differs, the answer for p as given. ok is false for a
// relative p with no absolute cwd.
func pathReadings(p, cwd string) (written string, resolved []string, ok bool) {
	if !filepath.IsAbs(p) {
		if !filepath.IsAbs(cwd) {
			return "", nil, false
		}
		p = joinRaw(cwd, p)
	}
	written = filepath.Clean(p)
	byName, exact := resolveReadings(p)
	resolved = []string{byName}
	if exact != byName {
		resolved = append(resolved, exact)
	}
	return written, resolved, true
}

// joinRaw joins dir and p without cleaning, so a .. in p still comes after
// the link it follows.
func joinRaw(dir, p string) string {
	return strings.TrimSuffix(dir, string(filepath.Separator)) + string(filepath.Separator) + p
}

// ParallelConfigWrite reports whether p is a path ProtectedWrite protects
// only because it is, holds or is a hard link to GNU parallel's
// configuration. One protected for another reason too isn't, nor is one that
// only may be such a link (LinkUnread).
func ParallelConfigWrite(p string, env PathEnv) bool {
	if !ProtectedWrite(p, env) || LinkUnread(p, env) != "" {
		return false
	}
	env.noParallel = true
	return !ProtectedWrite(p, env)
}

// HomeUnreadParallel reports whether p is named like GNU parallel's
// configuration under a home directory (a .parallel or .config/parallel
// directory or what is in one, or a .parallelrc) while neither env.Home nor
// env.AccountHome is an absolute path. ProtectedWrite builds that protection
// from those homes, so with neither it can't place parallel's own: such a
// write is unresolved rather than let through. p is matched as written and
// with its links resolved; a relative p with no Cwd is matched as given.
func HomeUnreadParallel(p string, env PathEnv) bool {
	if p == "" || filepath.IsAbs(env.Home) || filepath.IsAbs(env.AccountHome) {
		return false
	}
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		return parallelNamed(splitFold(filepath.Clean(p)))
	}
	for _, q := range append(resolved, written) {
		if parallelNamed(splitFold(q)) {
			return true
		}
	}
	return false
}

// WakeWrite reports whether p, a path ProtectedWrite protects, lies in the
// wake pass's tree under a .niwa directory: .niwa/wake itself, its switch
// marker (on), its needed stamp, its records under sessions/ or its log. It
// is matched as written and with every symlink resolved, through the same
// readings as ProtectedWrite. A relative p resolves against env.Cwd, as
// ProtectedWrite does.
func WakeWrite(p string, env PathEnv) bool {
	if p == "" {
		return false
	}
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		return inWakeTree(splitFold(filepath.Clean(p)))
	}
	for _, q := range append(resolved, written) {
		if inWakeTree(splitFold(q)) {
			return true
		}
	}
	return false
}

var fWake = foldKey("wake")

// ClaudeSessionWrite returns ReasonSessionEnv when p lies in Claude Code's
// session-env directory, ReasonSessionRecords when it lies in its sessions
// directory, either one under home's .claude, the account home's or
// CLAUDE_CONFIG_DIR, ReasonSettingsUnread when nothing but its settings
// file's name protects it (anchors.settingsUnread), and "" otherwise. It is
// matched as written and with every symlink resolved, as WakeWrite is; a
// relative p whose directory isn't known matches none. It only picks the
// reason: whether p is protected is ProtectedWrite's to say.
func ClaudeSessionWrite(p string, env PathEnv) string {
	if p == "" {
		return ""
	}
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		return ""
	}
	a := newAnchors(env)
	for _, q := range append(resolved, written) {
		t := splitFold(q)
		for _, tr := range a.sessionEnvTrees {
			if within(t, splitFold(tr)) {
				return ReasonSessionEnv
			}
		}
		for _, tr := range a.sessionTrees {
			if within(t, splitFold(tr)) {
				return ReasonSessionRecords
			}
		}
	}
	if a.settingsUnread {
		read := *a
		read.settingsUnread = false
		env.built = &read
		if !ProtectedWrite(p, env) {
			return ReasonSettingsUnread
		}
	}
	return ""
}

// sameSessionReason returns ClaudeSessionWrite's reason when every one of a
// glob's matches gets that same reason, and "" when there are none or they
// differ.
func sameSessionReason(matches []string, env PathEnv) string {
	if len(matches) == 0 {
		return ""
	}
	r := ClaudeSessionWrite(matches[0], env)
	for _, m := range matches[1:] {
		if r == "" || ClaudeSessionWrite(m, env) != r {
			return ""
		}
	}
	return r
}

// SecretFileWrite returns ReasonSettingsFile when p is one of Claude Code's
// settings files (settings*.json or remote-settings.json in a .claude
// directory or CLAUDE_CONFIG_DIR) or the launch settings in a .niwa directory,
// ReasonServersFile when it is an .mcp.json, and ReasonSecretsFile when it is
// another protected file that can hold a secret: the machine config and
// provider credentials in niwa's config directory, Claude Code's .claude.json,
// or gh's configuration directory and what is in it. It returns "" otherwise.
// It is matched as written and with every symlink resolved; a relative p whose
// directory isn't known is matched by its names alone, as ProtectedWrite
// matches it. It only picks the reason: whether p is protected is
// ProtectedWrite's to say.
func SecretFileWrite(p string, env PathEnv) string {
	if p == "" {
		return ""
	}
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		return secretFile(splitFold(filepath.Clean(p)), nil)
	}
	a := newAnchors(env)
	for _, q := range append(resolved, written) {
		if r := secretFile(splitFold(q), a); r != "" {
			return r
		}
	}
	return ""
}

// secretFile is SecretFileWrite for one folded path. a is nil for a path
// nobody can place.
func secretFile(cs []string, a *anchors) string {
	last := len(cs) - 1
	if last < 0 {
		return ""
	}
	in := func(dirs []string) bool {
		return slices.ContainsFunc(dirs, func(d string) bool { return slices.Equal(cs[:last], splitFold(d)) })
	}
	name, parent := cs[last], ""
	if last > 0 {
		parent = cs[last-1]
	}
	switch {
	case isSettings(name) && (parent == fClaude || a != nil && in(a.settingsDirs)),
		name == fLaunchSettings && parent == fNiwa:
		return ReasonSettingsFile
	case name == fMCP:
		return ReasonServersFile
	case (name == fMachineConfig || name == fProviderAuth) && a != nil && in(a.configDirs):
		return ReasonSecretsFile
	case a != nil && slices.ContainsFunc(a.secretPaths, func(p string) bool { return within(cs, splitFold(p)) }):
		return ReasonSecretsFile
	}
	return ""
}

// inWakeTree reports whether cs, a folded path, names .niwa/wake or a path
// under it.
func inWakeTree(cs []string) bool {
	for i := 0; i+1 < len(cs); i++ {
		if cs[i] == fNiwa && cs[i+1] == fWake {
			return true
		}
	}
	return false
}

// ResolveWrites returns a gate-write operation for each write target that is
// a protected path, and for each glob target whose expansion reaches one or
// runs past the expansion bounds. One only $HOME gave (WriteTarget.HomeVar)
// counts past the bounds only where the directory it is in is a protected
// path, is under one, directly holds one, or is above one of the gate's own
// fixed paths (ProtectedWrite on globBase). A protected name after the glob
// doesn't count there, since expandGlobPath returns no matches once it is
// over. A target's relative path resolves against
// its own Dir (itself relative to env.Cwd when not absolute); a target whose
// Dir is unknown is matched by pattern only. line reads the line ws came from
// for a role's lift (shellops.LiftLine); it is asked at most once, and only
// when a role could lift one of ws, as given or written in full, or one is an
// existing directory, whose refusal may say to name the file instead. An
// operation a role can lift then carries the lift paths of every path the
// line's command writes, not only its own, and one only a .. or a link on the
// way keeps from a lift carries them as LiftFull. No role's writes entry
// lifts a glob. A glob past the bounds is marked GlobOver, and a removal
// through one that a glob_writes entry could lift carries the directory it
// starts in as GlobRoot (globLiftRoot). A
// target with a NameIn counts only where a write to that directory would touch
// a protected path, or the directory's place isn't known.
func ResolveWrites(ws []shellops.WriteTarget, line func() ([]shellops.LiftTarget, string), env PathEnv) []shellops.Operation {
	var out []shellops.Operation
	ws, named := countedNames(ws, &env)
	all := sync.OnceValue(func() lineLift {
		if line == nil {
			// No line to read: nothing is lifted.
			return lineLift{stop: stopOutside}
		}
		ts, stop := line()
		if stop != "" {
			return lineLift{stop: stop}
		}
		return liftLinePaths(ts, env)
	})
	for _, w := range ws {
		if w.Path == "" || w.Path == shellops.NonLiteral {
			continue
		}
		if env.built == nil {
			env.built = newAnchors(env)
		}
		e := env
		switch {
		case w.Dir == "":
			e.Cwd = ""
		case filepath.IsAbs(w.Dir):
			e.Cwd = w.Dir
		case env.Cwd != "":
			e.Cwd = joinRaw(env.Cwd, w.Dir)
		default:
			e.Cwd = ""
		}
		if w.Via == shellops.ViaInterpreterCode && !interpreterWordCounts(w.Path, e) {
			continue
		}
		hit, wakeHit, parallelHit, encloses := false, false, false, false
		// A removal that takes away the name it ends in writes nothing a
		// link or a hard link of that name leads to.
		protects := ProtectedWrite
		if removalNamed(w) {
			protects = protectedRemoval
		}
		var lifts, full []string
		stop, sessionReason, globRoot := "", "", ""
		// target is the path the refusal shows: of a glob, the match that is
		// refused.
		target := w.Path
		globOver := false
		if hasGlob(w.Path) && (filepath.IsAbs(w.Path) || e.Cwd != "") {
			matches, over := e.expandGlob(w.Path, e.Cwd)
			// Past the bounds a glob $HOME places counts when its literal
			// part is protected, or a component after the glob could be a
			// protected name.
			hit = over && (!w.HomeVar || ProtectedWrite(globBase(w.Path), e) || globMayProtect(splitFold(filepath.Clean(w.Path))))
			if globOver = hit; globOver {
				globRoot = globLiftRoot(w, e)
			}
			// Nor is it read more narrowly than with each ** as a single *,
			// which may stay inside the bounds where the walk didn't.
			if starred := starsOnly(w.Path); over && !hit && starred != w.Path {
				if sm, sover := e.expandGlob(starred, e.Cwd); !sover {
					matches = sm
					if len(sm) == 0 && w.Name == "" {
						matches = []string{unescapeGlob(starred)}
					}
				}
			}
			// With no match the shell leaves the pattern as written, its
			// quotes removed, and a write through it makes a file of that
			// name.
			if !over && len(matches) == 0 && w.Name == "" {
				matches = []string{unescapeGlob(w.Path)}
			}
			if w.Name != "" || w.NameRel {
				matches, e.Cwd = namesIn(w, matches, e.Cwd), env.Cwd
			}
			for _, m := range matches {
				if hit {
					break
				}
				hit = protects(m, e)
				if hit {
					target = m
				}
				wakeHit = hit && WakeWrite(m, e)
				parallelHit = hit && ParallelConfigWrite(m, e)
				if hit && !wakeHit && (LiftPath(m, e) != "" || FullLiftPath(m, e, false) != "") {
					stop = stopGlob
				}
			}
			if hit && !over {
				sessionReason = sameSessionReason(matches, e)
			}
		} else {
			hit = protects(w.Path, e)
			wakeHit = hit && WakeWrite(w.Path, e)
			parallelHit = hit && ParallelConfigWrite(w.Path, e)
			encloses = hit && !wakeHit && !parallelHit && enclosesProtected(w.Path, e)
			// A parallel hit lifts only under the hook's home (homeLiftPath).
			if hit && !wakeHit && !encloses {
				own := LiftPath(w.Path, e)
				asGiven := own != ""
				if !asGiven && isDir(w.Path, e) {
					if l := all(); l.held[absIn(w.Path, e)] {
						if stop = l.stop; stop == "" {
							stop = stopInto
						}
					}
				}
				if !asGiven && stop == "" {
					own = FullLiftPath(w.Path, e, false)
				}
				if own != "" {
					l := all()
					if stop = l.stop; stop == "" {
						var paths []string
						if !l.dirs[own] {
							paths = append(paths, own)
						}
						paths = append(paths, l.paths...)
						// own as given must lift too, not only the line's
						// own reading of it.
						if asGiven && !l.full {
							lifts = paths
						} else {
							full = paths
						}
					}
				}
			}
		}
		if hit {
			nameDir, byName := named[w]
			if byName = byName && lifts == nil && full == nil; byName {
				target = filepath.Clean(nameDir)
			}
			// A relative glob's match, and the directory of an input's name,
			// is shown relative too, as the line would name it.
			shown := target
			if filepath.IsAbs(target) && (byName || !filepath.IsAbs(w.Path)) && !strings.HasPrefix(w.Path, "~") && e.Cwd != "" {
				if rel, ok := strings.CutPrefix(target, filepath.Clean(e.Cwd)+"/"); ok {
					shown = rel
				}
			}
			op := shellops.Operation{Kind: shellops.GateWrite, Dir: w.Dir, Via: w.Via, Shown: ShownPath(shown, env), Encloses: encloses, FindWord: w.FindWord, FindQuote: w.FindQuote, FindChar: w.FindChar, LiftStop: stop, LiftPaths: lifts, LiftFull: full, GlobOver: globOver, GlobRoot: globRoot}
			switch {
			case wakeHit:
				op.Reason = ReasonWakeFiles
			case parallelHit:
				op.Reason = ReasonParallelConfig
				op.Unplaced = !filepath.IsAbs(w.Path) && !filepath.IsAbs(e.Cwd)
			case byName:
				op.Reason = ReasonParallelName
			case !hasGlob(w.Path):
				op.Reason = ClaudeSessionWrite(w.Path, e)
			default:
				// A glob's matches may lie in several places: it gets a
				// session directory's reason only when all of them lie in
				// that one, and keeps the general reason otherwise.
				op.Reason = sessionReason
			}
			// No role lifts interpreter code, so what one could lift another
			// way doesn't change that reason.
			noLift := stop == "" && lifts == nil && full == nil
			if op.Reason == "" && !encloses && !globOver && (noLift || shellops.IsInterpreterVia(w.Via)) {
				// Of a glob, target is the one match the reason shows.
				if op.Reason = SecretFileWrite(target, e); op.Reason == "" && noLift {
					op.Reason = LinkUnread(target, e)
				}
			}
			if encloses || hasGlob(w.Path) && !globOver && enclosesProtected(target, e) {
				op.Holds, op.HoldsRepo = heldName(target, e)
				op.Removes = w.Removes
			}
			out = append(out, op)
		} else if HomeUnreadParallel(w.Path, e) {
			out = append(out, shellops.Operation{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.GateWrite}, Reason: ReasonHomeUnread, Dir: w.Dir, Via: w.Via})
		}
	}
	return out
}

// countedNames returns ws without the targets whose name in NameIn is
// harmless. The directory has to be: its place is known and a write to it
// touches nothing protected. So does the name, which is where the command
// copies the input itself there under its own name (NameOwn), as cp <file>
// out/ does. Otherwise a glob's target is kept, and ResolveWrites judges
// each name it gives, which are known. A name a find prints is also harmless
// where it ends in a suffix (NameSuffix) no name protected at any depth ends
// in; otherwise it may make a .git or a .claude there, and the target is
// kept as the input. find's filters aren't read. Each directory is asked
// about once, and a target without a Name, which is the same input whatever
// the directory, is kept once. named holds the targets kept for their name
// alone, each with the harmless directory it is written in, so a refusal can
// show that directory and say how to write the name instead.
func countedNames(ws []shellops.WriteTarget, env *PathEnv) (out []shellops.WriteTarget, named map[shellops.WriteTarget]string) {
	if !slices.ContainsFunc(ws, func(w shellops.WriteTarget) bool { return w.NameIn != "" }) {
		return ws, nil
	}
	if env.built == nil {
		env.built = newAnchors(*env)
	}
	harmless, kept := map[string]bool{}, map[shellops.WriteTarget]bool{}
	named = map[shellops.WriteTarget]string{}
	for _, w := range ws {
		if w.NameRel {
			// Its names may reach below NameIn (**/x), so the directory
			// alone can't make it harmless: each name is judged.
			out = append(out, w)
			continue
		}
		if dir := w.NameIn; dir != "" {
			dirOK, asked := harmless[dir]
			if !asked {
				dirOK = (filepath.IsAbs(dir) || filepath.IsAbs(env.Cwd)) && !ProtectedWrite(dir, *env)
				harmless[dir] = dirOK
			}
			ok := dirOK
			if w.Name != "" {
				ok = ok && w.NameOwn
			} else {
				ok = ok && (w.NameOwn || safeSuffix(w.NameSuffix))
				w.NameIn, w.NameOwn, w.NameSuffix = "", false, ""
			}
			if ok {
				continue
			}
			if _, ok := named[w]; dirOK && !ok {
				named[w] = dir
			}
			if kept[w] {
				continue
			}
			kept[w] = true
		}
		out = append(out, w)
	}
	return out, named
}

// namesIn returns what w, a target with a Name or NameRel, writes in its
// NameIn for each of the paths its glob gives, expanded in cwd.
func namesIn(w shellops.WriteTarget, paths []string, cwd string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if w.NameRel {
			rel := p
			if filepath.IsAbs(p) {
				r, err := filepath.Rel(cwd, p)
				if err != nil {
					// Not below cwd: the name is unknown, so the directory
					// itself stands for it.
					r = "."
				}
				rel = r
			}
			out = append(out, joinRaw(w.NameIn, rel))
			continue
		}
		name := filepath.Base(p)
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		out = append(out, joinRaw(w.NameIn, strings.NewReplacer("{/.}", stem, "{/}", name).Replace(w.Name)))
	}
	return out
}

// enclosesProtected reports whether p, a path ProtectedWrite protects, is
// protected only because it holds a protected path: an existing directory
// that no pattern protects, inside no protected tree, holding a protected
// directory or file below it (. at an instance or workspace root). It
// decides only the reason's wording, never whether the write is denied.
func enclosesProtected(p string, env PathEnv) bool {
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		return false
	}
	a := newAnchors(env)
	for _, q := range append([]string{written}, resolved...) {
		if patternProtected(splitFold(q)) || a.inside(q) {
			return false
		}
	}
	for i, r := range resolved {
		if info, err := os.Stat(r); err != nil || !info.IsDir() {
			continue
		}
		// The first is the written path's own answer.
		if holdsProtected(r) || a.holdsBelow(r) || i == 0 && a.holdsBelow(written) {
			return true
		}
	}
	return false
}

// childMark is a path component no protected name matches, put after a
// directory to ask whether what it holds is protected.
const childMark = "\x00"

// protectedDirNames are the directories the patterns protect as themselves,
// whatever they hold.
var protectedDirNames = []string{fClaude, fGit, fNiwa, fNiwaLaunch, fRecordCopies, fLineage}

// interpreterWordCounts reports whether p, a path word from interpreter code
// that names no removal or rename call, counts as a write the gate checks:
// one that names a protected file or a path inside a protected directory
// (.claude/settings.json, .git/hooks/x, ~/.claude/...). A bare directory
// word doesn't: one ending in a slash, naming an existing directory, naming
// a directory the gate protects (.git, .claude, ~/.niwa) or holding
// protected paths (tests/, a repository, the instance). Code passes such
// words to listings, chdir, sys.path and git -C far more often than it
// writes them, and it can't change a protected file inside one without
// naming the file, or removing or renaming the directory, which
// ViaInterpreterRemoval covers. A word ProtectedWrite doesn't protect is
// left to the usual reading.
func interpreterWordCounts(p string, env PathEnv) bool {
	if !ProtectedWrite(p, env) {
		return true
	}
	slash := strings.HasSuffix(p, "/") || strings.HasSuffix(p, "/.")
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		cs := splitFold(filepath.Clean(p))
		if holdsProtectedChild(cs) {
			return true
		}
		return !slash && !namesProtectedDir(cs)
	}
	a := newAnchors(env)
	readings := append([]string{written}, resolved...)
	for _, q := range readings {
		cs := splitFold(q)
		if holdsProtectedChild(cs) || a.covers(filepath.Join(filepath.Dir(q), childMark)) {
			return true
		}
	}
	if slash {
		return false
	}
	for _, q := range readings {
		if namesProtectedDir(splitFold(q)) || a.covers(filepath.Join(q, childMark)) || a.holdsBelow(q) {
			return false
		}
		if info, err := os.Stat(q); err == nil && info.IsDir() {
			return false
		}
	}
	return true
}

// holdsProtectedChild reports whether the folded path cs lies inside a
// directory whose contents the patterns protect (.claude/hooks, .niwa,
// .git/hooks, .niwa-launch, ...), read from its parent.
func holdsProtectedChild(cs []string) bool {
	if len(cs) == 0 {
		return false
	}
	parent := append(append([]string{}, cs[:len(cs)-1]...), childMark)
	return patternProtected(parent)
}

// namesProtectedDir reports whether the folded path cs names a directory
// the patterns protect: one protected as itself (.claude, .git, .niwa) or
// one whose contents are (.claude/hooks, .git/hooks).
func namesProtectedDir(cs []string) bool {
	if len(cs) == 0 {
		return false
	}
	if slices.Contains(protectedDirNames, cs[len(cs)-1]) {
		return true
	}
	return patternProtected(append(append([]string{}, cs...), childMark))
}

// inside reports whether q lies in a protected tree or is a protected file
// or niwa directory itself.
func (a *anchors) inside(q string) bool {
	t := splitFold(q)
	for _, tr := range a.trees {
		if within(t, splitFold(tr)) {
			return true
		}
	}
	for _, f := range append(append([]string{}, a.files...), a.niwaDirs...) {
		if ft := splitFold(f); len(ft) == len(t) && within(t, ft) {
			return true
		}
	}
	return false
}

// holdsBelow reports whether a protected tree, file or niwa directory lies
// strictly below q.
func (a *anchors) holdsBelow(q string) bool {
	t := splitFold(q)
	for _, group := range [][]string{a.trees, a.files, a.niwaDirs} {
		for _, f := range group {
			if ft := splitFold(f); len(ft) > len(t) && within(ft, t) {
				return true
			}
		}
	}
	return false
}

// globWriters are the write-capable commands whose operands GlobWrites
// reads; lastOnly marks the ones that write only their last operand: the last
// word, or Command.Dest where options follow it. writesWord in
// internal/shellops has the same programs and the same rule
// (TestGlobWritersAreTheClassifiersWriters).
var globWriters = map[string]bool{
	"rm": false, "rmdir": false, "mv": false, "unlink": false, "ln": false, "tee": false,
	"truncate": false, "chmod": false, "chown": false, "chgrp": false,
	"cp": true, "install": true,
	"link": false, "gln": false, "gcp": true, "touch": false, "shred": false,
}

// GlobWrites returns write targets for the glob operands of write-capable
// commands, which the classifier leaves out of Result.Writes because their
// value is only known once the shell expands them (rm -rf .claude/*).
// ResolveWrites expands them against the filesystem.
func GlobWrites(cmds []shellops.Command) []shellops.WriteTarget {
	var out []shellops.WriteTarget
	for _, c := range cmds {
		if len(c.Argv) == 0 || c.Argv[0] == shellops.NonLiteral {
			continue
		}
		base := strings.ToLower(path.Base(c.Argv[0]))
		lastOnly, ok := globWriters[base]
		if !ok {
			continue
		}
		removes := base == "rm" || base == "rmdir" || base == "unlink"
		for i := 1; i < len(c.Argv) && i < len(c.Patterns); i++ {
			if c.Patterns[i] == "" || lastOnly && i != len(c.Argv)-1 && i != c.Dest {
				continue
			}
			fate := shellops.FateOf(c.Argv, c.Patterns, i)
			out = append(out, shellops.WriteTarget{Path: c.Patterns[i], Dir: c.Dir, Via: c.Via, Removes: removes, Fate: fate})
			if c.NamesIn != "" && !filepath.IsAbs(c.Patterns[i]) {
				// The command runs elsewhere: the names the pattern gives
				// in Dir are written there too.
				out = append(out, shellops.WriteTarget{Path: c.Patterns[i], Dir: c.Dir, Via: c.Via, Removes: removes, Fate: fate, NameIn: c.NamesIn, NameRel: true})
			}
		}
	}
	return out
}

// LineGlobWrites returns every glob write target of a classified line: the
// glob operands GlobWrites reads, then its redirect glob targets. On a line
// whose rm may not be the system's or which may make a link, none is marked
// as a removal (shellops.Result.RemovalByName).
func LineGlobWrites(r shellops.Result) []shellops.WriteTarget {
	out := append(GlobWrites(r.Commands), r.RedirectGlobs...)
	if !r.RemovalByName {
		for i := range out {
			out[i].Removes = false
		}
	}
	return out
}

// foldKey maps every rune to the smallest rune of its case-folding orbit, so
// two strings get the same key exactly when strings.EqualFold holds for each
// rune pair; the Kelvin sign and k share a key.
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		low := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < low {
				low = f
			}
		}
		b.WriteRune(low)
	}
	return b.String()
}

// splitFold splits a cleaned path into folded components.
func splitFold(p string) []string {
	var out []string
	for _, c := range strings.Split(filepath.ToSlash(p), "/") {
		if c != "" && c != "." {
			out = append(out, foldKey(c))
		}
	}
	return out
}

var (
	fClaude     = foldKey(".claude")
	fNiwa       = foldKey(".niwa")
	fWorktrees  = foldKey("worktrees")
	fBriefs     = foldKey("dispatch-briefs")
	fNiwaLaunch = foldKey(".niwa-launch")
	// fRecordCopies is the workspace root's directory of launch record
	// copies (workspace.AuthorityCopyDirName), which niwa resume and niwa
	// reset restore into an instance, and which the gate's binding and the
	// grant resolver read.
	fRecordCopies = foldKey(".niwa-lineage-authority")
	// fLineage is the workspace root's lineage store
	// (workspace.LineageDirName). niwa stop, cleanup and retire walk the
	// dispatch subtree from every entry in it, ended dispatches included,
	// and the grant resolver reads it to find a session's dispatcher, so a
	// rewritten entry could move another dispatch's sessions into a caller's
	// subtree or hand a session another dispatcher. niwa writes the entries
	// itself.
	fLineage  = foldKey(".niwa-lineage")
	fMCP      = foldKey(".mcp.json")
	fGit      = foldKey(".git")
	fHooks    = foldKey("hooks")
	fConfig   = foldKey("config")
	fSettings = foldKey("settings")
	// fRemoteSettings is the settings file Claude Code keeps an account's
	// settings in.
	fRemoteSettings = foldKey(remoteSettings)
	// fLaunchSettings is the launch settings document in an instance's
	// .niwa; fMachineConfig and fProviderAuth are niwa's files in its config
	// directory.
	fLaunchSettings = foldKey("launch-settings.json")
	fMachineConfig  = foldKey("config.toml")
	fProviderAuth   = foldKey("provider-auth.toml")
	fJSON           = foldKey(".json")
	fNiwaBin        = foldKey("niwa")
	// GNU parallel's config names: it reads options from config and
	// profiles in ~/.parallel and $XDG_CONFIG_HOME/parallel, and from
	// ~/.parallelrc.
	fParallel    = foldKey(".parallel")
	fParallelRC  = foldKey(".parallelrc")
	fDotConfig   = foldKey(".config")
	fParallelDir = foldKey("parallel")
	fWillCite    = foldKey("will-cite")
)

// parallelWorkDirs are the directories under ~/.parallel where parallel
// keeps its own working files. They hold no configuration, and people clean
// them up.
var parallelWorkDirs = []string{"tmp", "semaphores"}

func isParallelWorkDir(c string) bool {
	for _, d := range parallelWorkDirs {
		if c == foldKey(d) {
			return true
		}
	}
	return false
}

func isClaudeDir(c string) bool {
	for _, d := range claudeDirs {
		if c == foldKey(d) {
			return true
		}
	}
	return false
}

// remoteSettings is one of Claude Code's settings files, beside settings*.json.
const remoteSettings = "remote-settings.json"

func isSettings(c string) bool {
	return strings.HasPrefix(c, fSettings) && strings.HasSuffix(c, fJSON) || c == fRemoteSettings
}

// parallelNamed matches the names of GNU parallel's configuration: a
// .parallel directory, a .parallelrc file and a .config/parallel directory.
// It is only for a relative path whose directory niwa doesn't know, which
// could be home; a path that can be placed is judged by the anchors, since
// parallel reads nothing from a repo's own directory of that name.
func parallelNamed(cs []string) bool {
	last := len(cs) - 1
	for i, c := range cs {
		switch {
		case c == fParallel && i < last && isParallelWorkDir(cs[i+1]):
			return false
		case c == fParallel, c == fDotConfig && i < last && cs[i+1] == fParallelDir:
			dir := i
			if c == fDotConfig {
				dir++
			}
			return !parallelMarker(cs, dir+1)
		case c == fParallelRC && i == last:
			return true
		}
	}
	return false
}

// parallelMarker reports whether cs names will-cite directly inside a config
// directory of n components: the marker parallel --citation leaves, which is
// no configuration.
func parallelMarker(cs []string, n int) bool {
	return len(cs) == n+1 && cs[n] == fWillCite
}

// patternProtected matches the protected patterns that hold anywhere: a
// .claude directory, its settings*.json, and its hooks, skills, commands and
// agents; every .niwa directory except the checkouts under
// .niwa/worktrees/ and the briefs under .niwa/dispatch-briefs/; every .niwa-launch directory; every
// .niwa-lineage-authority directory, where the workspace root keeps the
// launch record copies a resume or reset restores and the gate binds from;
// every .niwa-lineage directory, the lineage store the dispatch subtree is
// walked from; every .mcp.json; and a
// .git directory, its config and its hooks.
func patternProtected(cs []string) bool {
	last := len(cs) - 1
	for i, c := range cs {
		switch c {
		case fClaude:
			if i == last || isClaudeDir(cs[i+1]) || i+1 == last && isSettings(cs[i+1]) {
				return true
			}
		case fNiwa:
			// .niwa/worktrees/<checkout>/... is a repo checkout like any
			// other, and .niwa/dispatch-briefs/... holds task briefs, which
			// nothing the gate trusts reads; the directories themselves
			// and the rest of .niwa are niwa's.
			if i == last || !openNiwaDir(cs[i+1]) || i+1 == last {
				return true
			}
		case fNiwaLaunch, fRecordCopies, fLineage:
			return true
		case fMCP:
			if i == last {
				return true
			}
		case fGit:
			if i == last || cs[i+1] == fHooks || i+1 == last && cs[i+1] == fConfig {
				return true
			}
		}
	}
	return false
}

// globMayProtect reports whether some reading of cs, folded components that
// may hold glob patterns, is a path patternProtected holds: each glob
// component read as a name it could match, and a ** as one name or none (a
// longer run adds nothing, since patternProtected looks at a component and
// the one after it, and only a dot name starts a protected pair). As the
// shells read a pattern by default, only a component that starts with a dot
// matches a name that does, so * and ** never stand for .niwa or .git.
func globMayProtect(cs []string) bool { return globMayBe(cs, patternMayBeProtected) }

// globMayBe reports whether test holds for some reading of cs, read as
// globMayProtect says. Past eight ** it says yes without asking.
func globMayBe(cs []string, test func(cs []string) bool) bool {
	var squeezed []string
	stars := 0
	for _, c := range cs {
		if c == "**" {
			if len(squeezed) > 0 && squeezed[len(squeezed)-1] == "**" {
				continue
			}
			stars++
		}
		squeezed = append(squeezed, c)
	}
	if stars > 8 {
		return true
	}
	return mayBe(squeezed, 0, test)
}

// mayBe tries each ** in cs from i on as none and as one name.
func mayBe(cs []string, i int, test func(cs []string) bool) bool {
	for ; i < len(cs); i++ {
		if cs[i] == "**" {
			none := append(append([]string{}, cs[:i]...), cs[i+1:]...)
			return mayBe(none, i, test) || mayBe(cs, i+1, test)
		}
	}
	return test(cs)
}

// patternMayBeProtected is patternProtected with each component one that
// could be the name each rule asks for.
func patternMayBeProtected(cs []string) bool {
	last := len(cs) - 1
	for i, c := range cs {
		if couldBe(c, fClaude) && (i == last || couldBeClaudeDir(cs[i+1]) || i+1 == last && couldBeSettings(cs[i+1])) {
			return true
		}
		if couldBe(c, fNiwa) && (i == last || hasGlob(cs[i+1]) || !openNiwaDir(cs[i+1]) || i+1 == last) {
			return true
		}
		if couldBe(c, fNiwaLaunch) || couldBe(c, fRecordCopies) || couldBe(c, fLineage) {
			return true
		}
		if couldBe(c, fMCP) && i == last {
			return true
		}
		if couldBe(c, fGit) && (i == last || couldBe(cs[i+1], fHooks) || i+1 == last && couldBe(cs[i+1], fConfig)) {
			return true
		}
	}
	return false
}

// couldBe reports whether the folded component c, a name or a glob
// pattern, could be the folded name. A name starting with a dot is matched
// only by a component that starts with one.
func couldBe(c, name string) bool {
	if c == name {
		return true
	}
	if !hasGlob(c) || strings.HasPrefix(name, ".") && !strings.HasPrefix(c, ".") {
		return false
	}
	if c == "**" {
		return true
	}
	ok, err := filepath.Match(shellops.GoPattern(c), name)
	return ok || err != nil
}

func couldBeClaudeDir(c string) bool {
	for _, d := range claudeDirs {
		if couldBe(c, foldKey(d)) {
			return true
		}
	}
	return false
}

// couldBeSettings reports whether c could be a name isSettings knows: it is
// one, or it is a pattern whose part before its first glob character and
// "settings", or remoteSettings, could start the same name.
func couldBeSettings(c string) bool {
	if isSettings(c) {
		return true
	}
	if !hasGlob(c) {
		return false
	}
	lit := c[:strings.IndexAny(c, "*?[")]
	return strings.HasPrefix(fSettings, lit) || strings.HasPrefix(lit, fSettings) || strings.HasPrefix(fRemoteSettings, lit)
}

// openNiwaDir reports whether c, a folded component directly under a .niwa
// directory, names one whose contents aren't the gate's: worktrees/ (repo
// checkouts) and dispatch-briefs/ (the briefs /dispatch writes and standing
// sessions keep current).
func openNiwaDir(c string) bool {
	return c == fWorktrees || c == fBriefs
}

// anchors are the concrete protected paths for one host.
type anchors struct {
	env PathEnv
	// trees are directories whose whole contents are protected.
	trees []string
	// sessionEnvTrees and sessionTrees are Claude Code's session-env and
	// sessions directories among trees, kept apart so a write there gets a
	// reason naming them (ClaudeSessionWrite).
	sessionEnvTrees, sessionTrees []string
	// parallelTrees are GNU parallel's config directories: protected like
	// trees, except for the will-cite marker directly inside one and what
	// parallelWork opens. The hard-link check reads them on their own
	// budget, so a large one doesn't crowd the trees out.
	parallelTrees []string
	// parallelWork are parallel's working directories under ~/.parallel
	// (parallelWorkDirs), open with all they hold, unless a config
	// directory lies inside one.
	parallelWork []string
	// niwaDirs are the workspace root's and the instance's .niwa
	// directories: protected like trees, except the checkouts under their
	// worktrees/ directory, whose contents are repo files, and the briefs
	// under their dispatch-briefs/ directory.
	niwaDirs []string
	// files are single protected files.
	files []string
	// copyDirs are the workspace root's launch record copy directory and
	// its lineage store, flat directories nothing prunes.
	// Their names protect them (patternProtected); for the hard-link check
	// they're read on their own budget (maxRecordCopies), not the trees',
	// since nothing removes copies and they would crowd the trees out.
	copyDirs []string
	// settingsDirs are directories whose settings*.json are protected
	// (Claude Code's user directory when it isn't named .claude).
	settingsDirs []string
	// configDirs are the directories niwa's machine config and provider
	// credentials are in. They're among trees too; this list only picks the
	// reason for a file there (SecretFileWrite).
	configDirs []string
	// secretPaths are the .claude.json files and gh's configuration
	// directory. They're among files and trees too; this list, as
	// configDirs, only picks the reason.
	secretPaths []string
	// pathDirs are the PATH directories, where a file named niwa is
	// protected.
	pathDirs []string
	// settingsUnread: a .claude folder whose links are followed can't be
	// listed, so a file anywhere with a settings file's name may be where one
	// of them leads, and is protected.
	settingsUnread bool
	// secrets lists the existing files a read is refused for, by identity
	// (anchors.readSecrets), once however many reads ask.
	secrets func() []secretIdentity
}

func newAnchors(env PathEnv) *anchors {
	if env.built != nil && !env.noParallel {
		return env.built
	}
	a := &anchors{env: env}
	a.secrets = sync.OnceValue(a.readSecrets)
	addTree := func(base string, parts ...string) {
		if base != "" && filepath.IsAbs(base) {
			a.trees = append(a.trees, filepath.Join(append([]string{base}, parts...)...))
		}
	}
	addFile := func(base string, parts ...string) {
		if base != "" && filepath.IsAbs(base) {
			a.files = append(a.files, filepath.Join(append([]string{base}, parts...)...))
		}
	}
	// addSessionDirs guards Claude Code's session-env and sessions
	// directories under claudeDir, as trees and on their own lists.
	addSessionDirs := func(claudeDir string) {
		if claudeDir != "" && filepath.IsAbs(claudeDir) {
			a.sessionEnvTrees = append(a.sessionEnvTrees, filepath.Join(claudeDir, "session-env"))
			a.sessionTrees = append(a.sessionTrees, filepath.Join(claudeDir, "sessions"))
		}
		addTree(claudeDir, "session-env")
		addTree(claudeDir, "sessions")
	}
	if r := env.WorkspaceRoot; r != "" && filepath.IsAbs(r) {
		a.copyDirs = withResolved([]string{filepath.Join(r, ".niwa-lineage-authority"), filepath.Join(r, ".niwa-lineage")})
	}
	h := env.Home
	addTree(h, ".niwa")
	addTree(h, ".config", "niwa")
	// The machine config niwa actually reads, which XDG_CONFIG_HOME can put
	// outside home: its [[instance_roles]] give roles, so it is guarded
	// wherever it is, and home's stays guarded too.
	addTree(env.NiwaConfigDir)
	for _, d := range []string{filepath.Join(h, ".config", "niwa"), filepath.Join(env.AccountHome, ".config", "niwa"), env.NiwaConfigDir} {
		if filepath.IsAbs(d) {
			a.configDirs = append(a.configDirs, d)
		}
	}
	for _, p := range []string{filepath.Join(h, ".config", "gh"), filepath.Join(h, ".claude.json"), filepath.Join(env.ClaudeConfigDir, ".claude.json")} {
		if filepath.IsAbs(p) {
			a.secretPaths = append(a.secretPaths, p)
		}
	}
	addTree(h, ".config", "git")
	addTree(h, ".config", "gh")
	// home's .claude is guarded whether or not CLAUDE_CONFIG_DIR is set, and
	// the config directory is guarded below as well: a guard covers both
	// places rather than only the one claudeconfig.Dir would pick.
	addTree(h, ".claude", "plugins")
	addTree(h, ".claude", "shell-snapshots")
	// Claude Code sources the *.sh files under session-env/<session>/ before
	// each Bash command, so a write there would change how a later command
	// runs after the gate has decided it. sessions/ holds Claude Code's
	// per-process session records, which niwa places a caller by: a planted
	// record would name another session.
	if h != "" {
		addSessionDirs(filepath.Join(h, ".claude"))
	}
	// The account's home from the user database, which dispatch reads the
	// machine config and the session records from whatever the hook's HOME
	// says: both are guarded there too.
	addTree(env.AccountHome, ".config", "niwa")
	if env.AccountHome != "" && filepath.IsAbs(env.AccountHome) {
		ac := filepath.Join(env.AccountHome, ".claude")
		a.sessionEnvTrees = append(a.sessionEnvTrees, filepath.Join(ac, "session-env"))
		a.sessionTrees = append(a.sessionTrees, filepath.Join(ac, "sessions"))
	}
	addTree(env.AccountHome, ".claude", "sessions")
	addTree(env.AccountHome, ".claude", "session-env")
	// GNU parallel prepends the options in /etc/parallel/config, in config
	// in each of its config directories and in ~/.parallelrc to every run,
	// and -J reads a profile from those directories: words there that
	// aren't options are put before the command's words, and an -I or
	// --rpl there rewrites them. Its config directories
	// are $PARALLEL_HOME, $XDG_CONFIG_HOME/parallel, each $XDG_CONFIG_DIRS
	// entry's parallel (the hook's environment gives ParallelConfigDirs) and
	// ~/.parallel; with XDG_CONFIG_HOME unset it looks in /parallel.
	if !env.noParallel {
		addParallel := func(base string, parts ...string) {
			if base != "" && filepath.IsAbs(base) {
				a.parallelTrees = append(a.parallelTrees, filepath.Join(append([]string{base}, parts...)...))
			}
		}
		addParallel("/etc", "parallel")
		addParallel("/parallel")
		for _, home := range []string{h, env.AccountHome} {
			addParallel(home, ".parallel")
			addParallel(home, ".config", "parallel")
			addFile(home, ".parallelrc")
		}
		if d := env.NiwaConfigDir; d != "" {
			addParallel(filepath.Dir(d), "parallel")
		}
		for _, d := range env.ParallelConfigDirs {
			addParallel(d)
		}
		// Only ~/.parallel is followed through a link here: a working
		// directory that is itself a link opens its own name and not the
		// place it leads to.
		for _, home := range []string{h, env.AccountHome} {
			if home == "" || !filepath.IsAbs(home) {
				continue
			}
			for _, pd := range withResolved([]string{filepath.Join(home, ".parallel")}) {
				for _, d := range parallelWorkDirs {
					a.parallelWork = append(a.parallelWork, filepath.Join(pd, d))
				}
			}
		}
	}
	addFile(h, ".gitconfig")
	addFile(h, ".claude.json")
	for _, f := range startupFiles {
		addFile(h, f)
	}
	if c := env.ClaudeConfigDir; c != "" {
		addTree(c, "plugins")
		addTree(c, "shell-snapshots")
		addSessionDirs(c)
		for _, d := range claudeDirs {
			addTree(c, d)
		}
		addFile(c, ".claude.json")
		if filepath.IsAbs(c) {
			a.settingsDirs = append(a.settingsDirs, filepath.Clean(c))
		}
	}
	for _, base := range []string{env.WorkspaceRoot, env.Instance} {
		if base != "" && filepath.IsAbs(base) {
			a.niwaDirs = append(a.niwaDirs, filepath.Join(base, ".niwa"))
		}
	}
	addFile(env.NiwaBin)
	for _, d := range env.PATH {
		if d != "" && filepath.IsAbs(d) {
			a.pathDirs = append(a.pathDirs, filepath.Clean(d))
		}
	}
	a.addLinkTargets(env.WorkspaceRoot)
	a.addLinkTargets(env.Instance)
	// Each anchor is also kept with its symlinks resolved, so a home or
	// temporary directory reached through a link still matches.
	a.trees = withResolved(a.trees)
	a.sessionEnvTrees = withResolved(a.sessionEnvTrees)
	a.sessionTrees = withResolved(a.sessionTrees)
	a.parallelTrees = withResolved(a.parallelTrees)
	a.niwaDirs = withResolved(a.niwaDirs)
	a.files = withResolved(a.files)
	a.settingsDirs = withResolved(a.settingsDirs)
	a.configDirs = withResolved(a.configDirs)
	a.secretPaths = withResolved(a.secretPaths)
	a.pathDirs = withResolved(a.pathDirs)
	return a
}

// addLinkTargets adds, for each protected name directly in base that is a
// symbolic link, the place it leads to, protected as the name is: writing
// there writes the protected name, which the patterns, matching names, don't
// see. The names read are the ones the patterns protect at base, the
// settings documents and the directories Claude Code loads in its .claude,
// and the authority record and workspace config in its .niwa. A link that leads
// nowhere yet protects the path it names, which a write through it creates.
func (a *anchors) addLinkTargets(base string) {
	if base == "" || !filepath.IsAbs(base) {
		return
	}
	target := func(p string) (string, bool) {
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return "", false
		}
		return resolvePath(p), true
	}
	claude := filepath.Join(base, ".claude")
	if t, ok := target(claude); ok {
		// .claude itself, its settings documents and what Claude Code loads.
		a.files = append(a.files, t)
		a.settingsDirs = append(a.settingsDirs, t)
		for _, d := range claudeDirs {
			a.trees = append(a.trees, filepath.Join(t, d))
		}
	}
	settings, unread := settingsFiles(claude)
	a.settingsUnread = a.settingsUnread || unread
	for _, p := range settings {
		if t, ok := target(p); ok {
			a.files = append(a.files, t)
		}
	}
	for _, d := range claudeDirs {
		if t, ok := target(filepath.Join(claude, d)); ok {
			a.trees = append(a.trees, t)
		}
	}
	// .niwa itself is among niwaDirs, which are kept resolved; a file in it
	// may still be a link out of it.
	niwa := filepath.Join(base, ".niwa")
	for _, f := range []string{"authority.json", "workspace.toml"} {
		if t, ok := target(filepath.Join(niwa, f)); ok {
			a.files = append(a.files, t)
		}
	}
	if t, ok := target(filepath.Join(base, ".git")); ok {
		a.files = append(a.files, t, filepath.Join(t, "config"))
		a.trees = append(a.trees, filepath.Join(t, "hooks"))
	}
	if t, ok := target(filepath.Join(base, ".mcp.json")); ok {
		a.files = append(a.files, t)
	}
	for _, n := range []string{".niwa-launch", ".niwa-lineage-authority", ".niwa-lineage"} {
		if t, ok := target(filepath.Join(base, n)); ok {
			a.trees = append(a.trees, t)
		}
	}
}

// settingsFiles lists the settings files directly in dir, by the names
// isSettings knows. A dir that doesn't exist or isn't a directory has none.
// unread is set when dir can't be listed for any other reason; found then has
// the ones read before that and the usual names, which may not exist.
func settingsFiles(dir string) (found []string, unread bool) {
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || err == nil && !info.IsDir() {
		return nil, false
	}
	var names []string
	if err == nil {
		var entries []os.DirEntry
		entries, err = os.ReadDir(dir)
		for _, e := range entries {
			if isSettings(foldKey(e.Name())) {
				names = append(names, e.Name())
			}
		}
	}
	if unread = err != nil && !errors.Is(err, fs.ErrNotExist); unread {
		names = append(names, "settings.json", "settings.local.json", remoteSettings)
	}
	for _, n := range names {
		found = append(found, filepath.Join(dir, n))
	}
	return found, unread
}

func withResolved(ps []string) []string {
	out := append([]string(nil), ps...)
	for _, p := range ps {
		r, e := resolveReadings(p)
		if r != p {
			out = append(out, r)
		}
		if e != r && e != p {
			out = append(out, e)
		}
	}
	return out
}

// within reports whether folded path t equals or lies under folded path a.
func within(t, a []string) bool {
	if len(t) < len(a) {
		return false
	}
	for i := range a {
		if t[i] != a[i] {
			return false
		}
	}
	return true
}

// covers reports whether the absolute path q is protected by an anchor: it
// lies in a protected tree, is a protected file, is a settings document in
// Claude Code's user directory, is a file named niwa in a PATH directory, or
// is a directory holding any anchor.
func (a *anchors) covers(q string) bool {
	t := splitFold(q)
	for _, tr := range a.trees {
		at := splitFold(tr)
		if within(t, at) || within(at, t) {
			return true
		}
	}
	for _, tr := range a.parallelTrees {
		at := splitFold(tr)
		if within(at, t) || within(t, at) && !parallelMarker(t, len(at)) && !a.inParallelWork(t, at) {
			return true
		}
	}
	for _, nd := range a.niwaDirs {
		at := splitFold(nd)
		if within(at, t) {
			return true
		}
		// .niwa/worktrees/<checkout>/... is a repo checkout and
		// .niwa/dispatch-briefs/... holds briefs; the patterns still match
		// a .claude or .git under either.
		if within(t, at) && !(len(t) > len(at)+1 && openNiwaDir(t[len(at)])) {
			return true
		}
	}
	for _, f := range a.files {
		if within(splitFold(f), t) {
			return true
		}
	}
	if len(t) > 0 {
		parent, base := t[:len(t)-1], t[len(t)-1]
		if a.settingsUnread && isSettings(base) {
			return true
		}
		for _, d := range a.settingsDirs {
			dt := splitFold(d)
			if isSettings(base) && len(parent) == len(dt) && within(parent, dt) {
				return true
			}
		}
		for _, d := range a.pathDirs {
			dt := splitFold(d)
			if base == fNiwaBin && len(parent) == len(dt) && within(parent, dt) {
				return true
			}
			// A directory holding an existing niwa on PATH holds the
			// binary the shim may run.
			if within(dt, t) && exists(filepath.Join(d, "niwa")) {
				return true
			}
		}
	}
	return false
}

// inParallelWork reports whether the folded path t is one of parallel's
// working directories or lies in one, seen from the config directory at. A
// config directory inside a working directory (PARALLEL_HOME set there) stays
// protected.
func (a *anchors) inParallelWork(t, at []string) bool {
	for _, d := range a.parallelWork {
		if w := splitFold(d); within(t, w) && !within(at, w) {
			return true
		}
	}
	return false
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// anyDepthNames are the names patternProtected protects in any directory,
// alone or with what it protects below them.
var anyDepthNames = []string{".claude", ".niwa", ".niwa-launch", ".niwa-lineage-authority", ".niwa-lineage", ".mcp.json", ".git"}

// safeSuffix reports whether a name that ends in suffix
// (WriteTarget.NameSuffix) can't be one of anyDepthNames: the suffix is
// printable ASCII, so no case folding a file system does can change it, and
// none of those names ends in it, case ignored as patternProtected ignores
// it. An empty suffix is never safe.
func safeSuffix(suffix string) bool {
	if suffix == "" {
		return false
	}
	for _, r := range suffix {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	for _, n := range anyDepthNames {
		if len(n) >= len(suffix) && strings.EqualFold(n[len(n)-len(suffix):], suffix) {
			return false
		}
	}
	return true
}

// holdsProtected reports whether the existing directory dir directly holds a
// directory or file the patterns protect, so removing, renaming or
// replacing dir would take it along.
func holdsProtected(dir string) bool { return protectedIn(dir) != "" }

// protectedIn returns the first of anyDepthNames the existing directory dir
// directly holds, or "".
func protectedIn(dir string) string {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return ""
	}
	for _, n := range anyDepthNames {
		if exists(filepath.Join(dir, n)) {
			return n
		}
	}
	return ""
}

// sameFile reports whether the existing file at p is one of the concrete
// protected files under another name (a hard link), or may be one that niwa
// can't list or that is past what concreteFiles lists. The last leaves out
// another user's file that the gate's user can't write to (othersReadOnly).
func (a *anchors) sameFile(p string) bool {
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	// A file with one link has no other name; only a hard-linked file
	// needs the comparison, which reads the protected trees.
	if n, ok := linkCount(info); ok && n < 2 {
		return false
	}
	files, unread, over := a.concreteFiles()
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && os.SameFile(info, fi) {
			return true
		}
	}
	linked, _ := a.linkedCopy(info)
	return linked || unread || over && !othersReadOnly(p, info)
}

// LinkUnread returns a reason when a write to p, a path ProtectedWrite
// protects, is refused only because p has another name and niwa can't tell
// whose, and "" otherwise. ReasonLinkUnread says it may be one of the launch
// record copies, of which there are too many, or a settings file, in a folder
// niwa can't list; ReasonLinkMany that either set of protected trees holds
// maxAnchorFiles files and folders or more. It decides only the reason's
// wording, which then doesn't say p is protected.
func LinkUnread(p string, env PathEnv) string {
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		return ""
	}
	a := newAnchors(env)
	unread, many := false, false
	for i, r := range append([]string{written}, resolved...) {
		if patternProtected(splitFold(r)) || a.covers(r) || i > 0 && holdsProtected(r) {
			return ""
		}
		info, err := os.Stat(r)
		if i == 0 || err != nil || !info.Mode().IsRegular() {
			continue
		}
		files, unlisted, over := a.concreteFiles()
		for _, f := range files {
			if fi, err := os.Stat(f); err == nil && os.SameFile(info, fi) {
				return ""
			}
		}
		linked, sure := a.linkedCopy(info)
		if linked && sure {
			return ""
		}
		n, ok := linkCount(info)
		unread = unread || linked || unlisted && (!ok || n > 1)
		many = many || over && (!ok || n > 1) && !othersReadOnly(r, info)
	}
	switch {
	case unread:
		return ReasonLinkUnread
	case many:
		return ReasonLinkMany
	}
	return ""
}

// linkedCopy reports whether info is one of the launch record copies under
// another name, and whether it could tell. Each copy directory is flat: its entries are read on their
// own budget, and only a regular file with more than one link is compared.
// Past the budget niwa can't tell which copy a multiply-linked target
// shares its inode with, so such a target counts as one (fails closed); a
// target with one link is no copy's other name.
func (a *anchors) linkedCopy(info os.FileInfo) (linked, sure bool) {
	for _, d := range a.copyDirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		if len(entries) > maxRecordCopies {
			if n, ok := linkCount(info); !ok || n > 1 {
				return true, false
			}
			continue
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			if n, ok := linkCount(fi); ok && n < 2 {
				continue
			}
			if os.SameFile(info, fi) {
				return true, true
			}
		}
	}
	return false, true
}

// concreteFiles lists the protected files that exist, bounded by
// maxAnchorFiles: the file anchors, the instance's and workspace root's
// settings and authority record, the niwa binaries on PATH, and the files
// in the protected trees and the instance's .claude directory. unread is set
// when one of the folders with settings files can't be listed, and over when
// either set of protected trees (trees and parallelTrees) holds
// maxAnchorFiles files and folders or more.
func (a *anchors) concreteFiles() (out []string, unread, over bool) {
	out = append(out, a.files...)
	// Both Claude Code config directories are listed, CLAUDE_CONFIG_DIR's
	// and home's .claude, for the reason given where the trees are added.
	// The instance's and workspace root's .claude below are project
	// directories, which CLAUDE_CONFIG_DIR doesn't move.
	for _, base := range []string{a.env.Instance, a.env.WorkspaceRoot, a.env.ClaudeConfigDir, joinIf(a.env.Home, ".claude")} {
		if base == "" || !filepath.IsAbs(base) {
			continue
		}
		dir := base
		if base == a.env.Instance || base == a.env.WorkspaceRoot {
			dir = filepath.Join(base, ".claude")
			out = append(out, filepath.Join(base, ".niwa", "authority.json"), filepath.Join(base, ".niwa", "workspace.toml"))
		}
		settings, un := settingsFiles(dir)
		out, unread = append(out, settings...), unread || un
	}
	for _, d := range a.pathDirs {
		out = append(out, filepath.Join(d, "niwa"))
	}
	files, over := treeFiles(a.trees, nil)
	out = append(out, files...)
	work := func(tree, dir string) bool { return a.inParallelWork(splitFold(dir), splitFold(tree)) }
	files, more := treeFiles(a.parallelTrees, work)
	for _, f := range files {
		if splitFold(filepath.Base(f))[0] != fWillCite {
			out = append(out, f)
		}
	}
	return out, unread, over || more
}

// treeFiles lists the regular files under trees, in order, stopping after
// maxAnchorFiles entries in all, which over reports. A directory skip reports
// true for, given the tree and the directory, isn't read; nil skips none.
func treeFiles(trees []string, skip func(tree, dir string) bool) (out []string, over bool) {
	budget := maxAnchorFiles
	for _, tr := range trees {
		_ = filepath.WalkDir(tr, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if skip != nil && d.IsDir() && skip(tr, p) {
				return filepath.SkipDir
			}
			budget--
			if budget <= 0 {
				return filepath.SkipAll
			}
			if d.Type().IsRegular() {
				out = append(out, p)
			}
			return nil
		})
		if budget <= 0 {
			return out, true
		}
	}
	return out, false
}

func joinIf(base string, parts ...string) string {
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, parts...)...)
}

// resolvePath resolves every symlink in the absolute, cleaned path p, the
// final component included, without requiring the path to exist: the part
// past the first missing component is appended as written. A link loop or a
// path past maxLinkHops stops resolution where it got to. A .. inside a
// link's own target is taken off by name.
func resolvePath(p string) string {
	r, _ := resolveLinks(p, true)
	return r
}

// resolveReadings returns what the absolute path p resolves to with every ..
// taken off by name, as resolvePath reads the cleaned p, and with each .. in
// p or in a link's target going up from where the links before it lead, as
// the system's own lookup does. The two can only differ where there is a ..,
// so without one p is resolved once.
func resolveReadings(p string) (byName, exact string) {
	byName, dots := resolveLinks(filepath.Clean(p), true)
	if !dots && !HasDotDot(p) {
		return byName, byName
	}
	exact, _ = resolveLinks(p, false)
	return byName, exact
}

// lstatLink is how resolveLinks looks at a path; a test counts its calls.
var lstatLink = os.Lstat

// resolveLinks resolves p's symlinks, taking a .. in a link's target off by
// name with cleanTargets. dots reports that a target it followed holds one.
func resolveLinks(p string, cleanTargets bool) (resolved string, dots bool) {
	vol := filepath.VolumeName(p)
	rest := strings.Split(strings.TrimPrefix(p[len(vol):], string(filepath.Separator)), string(filepath.Separator))
	cur := vol + string(filepath.Separator)
	hops := 0
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c == "" || c == "." {
			continue
		}
		if c == ".." {
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, c)
		info, err := lstatLink(next)
		if err != nil {
			return filepath.Join(append([]string{next}, rest[i+1:]...)...), dots
		}
		if info.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		hops++
		target, err := os.Readlink(next)
		if err != nil || hops > maxLinkHops {
			return filepath.Join(append([]string{next}, rest[i+1:]...)...), dots
		}
		dots = dots || HasDotDot(target)
		if !filepath.IsAbs(target) {
			target = joinRaw(cur, target)
		}
		if cleanTargets {
			target = filepath.Clean(target)
		}
		tv := filepath.VolumeName(target)
		parts := strings.Split(strings.TrimPrefix(target[len(tv):], string(filepath.Separator)), string(filepath.Separator))
		rest = append(parts, rest[i+1:]...)
		cur = tv + string(filepath.Separator)
		i = -1
	}
	return cur, dots
}

func hasGlob(p string) bool { return strings.ContainsAny(p, "*?[") }

// starsOnly returns p with each component that is ** alone written as *.
func starsOnly(p string) string {
	cs := strings.Split(p, string(filepath.Separator))
	for i, c := range cs {
		if c == "**" {
			cs[i] = "*"
		}
	}
	return strings.Join(cs, string(filepath.Separator))
}

// globBase is the directory the pattern p's first glob character is in, not
// cleaned and with its escapes removed: . when it is in p's first component.
// An escaped glob character counts as one, which can only give a directory
// higher up.
func globBase(p string) string {
	i := strings.LastIndexByte(p[:strings.IndexAny(p, "*?[")], filepath.Separator)
	switch {
	case i < 0:
		return "."
	case i == 0:
		return p[:1]
	}
	return unescapeGlob(p[:i])
}

// unescapeGlob removes the backslash before each character a pattern
// escapes, giving the name the shell reads for a part with no glob in it.
// shellops escapes a glob word's quoted glob characters this way.
func unescapeGlob(p string) string {
	if !strings.Contains(p, `\`) {
		return p
	}
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] == '\\' && i+1 < len(p) {
			i++
		}
		b.WriteByte(p[i])
	}
	return b.String()
}

// expandGlob is expandGlob, reading through env.globs when it is set.
func (env PathEnv) expandGlob(pattern, cwd string) (matches []string, over bool) {
	if env.globs != nil {
		return expandGlobShared(pattern, cwd, env.globs)
	}
	return expandGlob(pattern, cwd)
}

// expandGlob expands a glob path against the filesystem the way a shell
// would, with case folded and leading dots matched (both only widen the
// set). A relative pattern is expanded in cwd, whose own name is no pattern.
// over is set when it reads more than MaxGlobEntries directory entries or
// finds more than MaxGlobMatches matches. A pattern holding a .. is expanded
// as written, the .. going up from where a link leads, and cleaned, with the
// bounds applied to each.
func expandGlob(pattern, cwd string) (matches []string, over bool) {
	if !filepath.IsAbs(pattern) {
		pattern = joinRaw(escapeGlob(cwd), pattern)
	}
	clean := filepath.Clean(pattern)
	matches, over = expandGlobPath(clean)
	if over || !HasDotDot(pattern) {
		return matches, over
	}
	raw, over := expandGlobPath(pattern)
	return append(matches, raw...), over
}

// HasDotDot reports a .. component in p.
func HasDotDot(p string) bool {
	for _, c := range strings.Split(p, string(filepath.Separator)) {
		if c == ".." {
			return true
		}
	}
	return false
}

// expandGlobPath expands one absolute pattern, its .. components kept in the
// matches. A component that is ** alone is expanded by globstar. A component
// with no glob in it, after one that has, keeps only the paths that exist,
// as the shells match it. Only the whole pattern's matches count against
// MaxGlobMatches; the paths a component passes on are bounded by the entries
// read.
func expandGlobPath(pattern string) (matches []string, over bool) {
	return expandGlobWith(pattern, newGlobReader())
}

// expandGlobShared is expandGlob reading through g, which a caller shares
// across patterns so that their directories are read once and their work
// counts against one budget (globReader.maxCost).
func expandGlobShared(pattern, cwd string, g *globReader) (matches []string, over bool) {
	if !filepath.IsAbs(pattern) {
		pattern = joinRaw(escapeGlob(cwd), pattern)
	}
	matches, over = expandGlobWith(filepath.Clean(pattern), g)
	if over || !HasDotDot(pattern) {
		return matches, over
	}
	raw, over := expandGlobWith(pattern, g)
	return append(matches, raw...), over
}

// expandGlobWith is expandGlobPath reading through g, which keeps every
// directory it read, the one it went over on included.
func expandGlobWith(pattern string, g *globReader) (matches []string, over bool) {
	vol := filepath.VolumeName(pattern)
	parts := strings.Split(strings.TrimPrefix(pattern[len(vol):], string(filepath.Separator)), string(filepath.Separator))
	cur := []string{vol + string(filepath.Separator)}
	globbed := false
	for i, c := range parts {
		if c == "" || c == "." {
			continue
		}
		var next []string
		if c == "**" || c == "***" {
			if cur, over = globstar(cur, g, i == len(parts)-1, c == "***"); over {
				return nil, true
			}
			globbed = true
			continue
		}
		if !hasGlob(c) {
			c = unescapeGlob(c)
			for _, d := range cur {
				p := joinRaw(d, c)
				if globbed {
					if g.charge(0) {
						return nil, true
					}
					if _, err := os.Lstat(p); err != nil {
						continue
					}
				}
				next = append(next, p)
			}
			cur = next
			continue
		}
		fc := shellops.GoPattern(foldKey(c))
		for _, d := range cur {
			list, ok, over := g.readDir(d)
			if over {
				return nil, true
			}
			if !ok {
				continue
			}
			folded := g.foldedNames(d)
			for j, e := range list {
				if g.chargeMatch(len(fc), len(folded[j])) {
					return nil, true
				}
				ok, err := filepath.Match(fc, folded[j])
				if err != nil || ok {
					next = append(next, joinRaw(d, e.Name()))
				}
			}
		}
		cur = next
		globbed = true
	}
	if len(cur) > MaxGlobMatches {
		return nil, true
	}
	return cur, false
}

// globReader reads the directories one pattern's expansion reaches, each
// once, so a directory two components read counts its entries against
// MaxGlobEntries once.
//
// With maxCost set, one reader is shared by every pattern a line expands
// (expandGlobShared), and cost is the work they have done between them:
// each scan of a directory, a cached one included, costs one and one more
// for each entry it holds, a name test whose pattern and name are long
// costs its matching work as well (chargeMatch), each name checked for
// existence costs one, and
// opening a directory, which takes far longer than testing a name, costs
// globOpenCost more. The expansion is over once cost passes maxCost, so the
// work a line does is bounded whatever its patterns are and however many
// repeat a directory: an empty directory opened costs as much as the names
// in a large one. Without it, as for a write, only the entries bound
// applies.
type globReader struct {
	entries       int
	read          map[string]*dirRead
	cost, maxCost int
}

type dirRead struct {
	list   []os.DirEntry
	ok     bool
	folded []string
}

// globOpenCost is what a directory's first read adds to globReader.cost,
// on top of its scan.
const globOpenCost = 100

// globMatchUnit is the matching work one unit of globReader.cost stands for
// (chargeMatch): a name test's work is at most the pattern's length times
// the name's, since filepath.Match tries each piece after a star at every
// place in the name and never goes back to an earlier star. A short pattern
// over a short name costs nothing past its scan; a 250-byte piece over a
// 253-byte name costs about 250.
const globMatchUnit = 256

// chargeMatch adds to g's cost the matching work of testing a name of
// nameLen bytes against a pattern component of patLen bytes, past the one
// unit the scan charged for it, and reports whether it is past maxCost. It
// is charged before the test runs, so the work past the budget is never
// done.
func (g *globReader) chargeMatch(patLen, nameLen int) bool {
	if g.maxCost == 0 {
		return false
	}
	g.cost += patLen * nameLen / globMatchUnit
	return g.cost > g.maxCost
}

func newGlobReader() *globReader {
	return &globReader{read: map[string]*dirRead{}}
}

// charge adds a scan of n entries, or a name's existence check for n 0, to
// g's cost, and reports whether it is past maxCost.
func (g *globReader) charge(n int) bool {
	if g.maxCost == 0 {
		return false
	}
	g.cost += n + 1
	return g.cost > g.maxCost
}

// readDir returns d's entries, ok false when d can't be read, and over once
// the expansion has read more than MaxGlobEntries entries or is past its
// cost (charge).
func (g *globReader) readDir(d string) (list []os.DirEntry, ok, over bool) {
	if r, seen := g.read[d]; seen {
		return r.list, r.ok, g.charge(len(r.list))
	}
	list, err := os.ReadDir(d)
	g.read[d] = &dirRead{list: list, ok: err == nil}
	if g.maxCost != 0 {
		g.cost += globOpenCost
	}
	if err != nil {
		return nil, false, g.charge(0)
	}
	g.entries += len(list)
	over = g.entries > MaxGlobEntries
	return list, true, g.charge(len(list)) || over
}

// foldedNames returns the case-folded names (foldKey) of a directory
// readDir has read, in its order, folding them once.
func (g *globReader) foldedNames(d string) []string {
	r := g.read[d]
	if r.folded == nil {
		r.folded = make([]string, len(r.list))
		for i, e := range r.list {
			r.folded[i] = foldKey(e.Name())
		}
	}
	return r.folded
}

// globstar expands a component that is ** alone, for each directory in cur,
// to that directory and the run of directories below it, none included:
// what zsh's **/ reaches, and bash's with globstar set. The gate can't tell
// whether globstar is set, and this reading is never narrower than * is.
// Every entry directly in the directory counts, as * matches it, so a link
// there is read as * reads it; below that real directories count, and so
// does a link, which is never walked. That is zsh's **/, which follows no
// link, widened to bash's: bash's globstar also counts a linked directory
// as a match and then opens it for the next component, except where every
// directory component is **. The walk reads none of what such a link leads
// to, so a glob_writes lift takes a ** before the last name only as the
// pattern's first component (liftShape). A trailing ** also
// reaches every file below, as bash's globstar does (zsh reads it as *).
//
// follow is zsh's ***/, which goes down a link to a directory as into a
// directory, at every level. bash reads *** as *, which this reading also
// covers.
//
// A path is gone down once, however many in cur it is under, and under
// follow each link is followed once, keyed by where it leads. A real
// directory below a followed link is keyed by its path through that link,
// so one reached through several followed links is read again under each
// path. The walk shares the pattern's entry count, over past
// MaxGlobEntries, which bounds that.
func globstar(cur []string, g *globReader, last, follow bool) (next []string, over bool) {
	seen, walked := map[string]bool{}, map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			next = append(next, p)
		}
	}
	for _, d := range cur {
		if !last {
			add(d)
		}
		level := []string{d}
		for depth := 0; len(level) > 0; depth++ {
			var below []string
			for _, q := range level {
				list, ok, over := g.readDir(q)
				if over {
					return nil, true
				}
				if !ok {
					continue
				}
				// A trailing ** matches its directory only when it is one.
				if depth == 0 && last {
					add(q)
				}
				for _, e := range list {
					p := joinRaw(q, e.Name())
					dir, link := e.IsDir(), e.Type()&os.ModeSymlink != 0
					if depth == 0 || last || dir || link {
						add(p)
					}
					key := p
					if follow && link {
						if g.charge(0) {
							return nil, true
						}
						if info, err := os.Stat(p); err == nil && info.IsDir() {
							dir = true
							if r, err := filepath.EvalSymlinks(p); err == nil {
								key = r
							}
						}
					}
					if dir && !walked[key] {
						walked[key] = true
						below = append(below, p)
					}
				}
			}
			level = below
		}
	}
	return next, false
}

// linkCount returns a file's hard-link count from its platform stat record
// (the Nlink field of syscall.Stat_t on every unix), read by name so this
// file needs no build tags. ok is false where the record has none.
func linkCount(info os.FileInfo) (uint64, bool) {
	return statNumber(info, "Nlink")
}

// fileOwner returns the user id a file belongs to, read as linkCount reads
// its count. A variable, since a test can't make another user's file.
var fileOwner = func(info os.FileInfo) (uint64, bool) {
	return statNumber(info, "Uid")
}

// writeAccess returns the system's answer to whether the gate's user may write
// to the file p leads to, every link followed, and nil for yes. A variable,
// since a test doesn't make a read-only volume.
var writeAccess = func(p string) error {
	return unix.Faccessat(unix.AT_FDCWD, p, unix.W_OK, unix.AT_EACCESS)
}

// othersReadOnly reports whether the file p leads to, which info describes,
// belongs to another user than the gate's and the gate's user can't write to
// it: its mode or the system forbids that, as for a program in /usr/bin, or
// its volume is read-only. An owner that can't be read or any other error from
// writeAccess is no, and so is every file when the gate runs as root.
func othersReadOnly(p string, info os.FileInfo) bool {
	uid := os.Geteuid()
	owner, ok := fileOwner(info)
	if uid <= 0 || !ok || owner == uint64(uid) {
		return false
	}
	err := writeAccess(p)
	return errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EROFS)
}

// statNumber returns the named number of a file's platform stat record.
func statNumber(info os.FileInfo, name string) (uint64, bool) {
	v := reflect.ValueOf(info.Sys())
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return 0, false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return 0, false
	}
	f := v.FieldByName(name)
	if !f.IsValid() {
		return 0, false
	}
	switch f.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return f.Uint(), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return uint64(f.Int()), true
	}
	return 0, false
}
