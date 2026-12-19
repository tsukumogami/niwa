package gate

import (
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"unicode"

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
	// NiwaConfigDir is the directory niwa reads its machine config from,
	// $XDG_CONFIG_HOME/niwa when that variable is set. It is protected as a
	// tree beside ~/.config/niwa, which stays protected either way.
	NiwaConfigDir string
	// AccountHome is the current account's home from the system's user
	// database, which dispatch reads the machine config and Claude Code's
	// session records from whatever HOME says. Its .config/niwa and
	// .claude/sessions are protected beside Home's.
	AccountHome string
	// WorktreeRepo maps the name of a directory under the instance's
	// .niwa/worktrees/ to the instance-relative checkout of the repository
	// niwa's worktree record says it is a worktree of. Nil, or false for a
	// name no record names, maps nothing.
	WorktreeRepo func(name string) (string, bool)
}

// maxRecordCopies bounds the entries read from a launch record copy
// directory for the hard-link check, apart from maxAnchorFiles. Only a copy
// with more than one link is compared. A variable so a test can lower it.
var maxRecordCopies = 100000

// Work bounds, counted so a verdict doesn't depend on the host's speed.
const (
	// MaxGlobMatches and MaxGlobEntries bound a literal glob's expansion;
	// past either the write is a gate-write for every session.
	MaxGlobMatches = 1000
	MaxGlobEntries = 10000
	// maxAnchorFiles bounds the files collected for the hard-link check.
	maxAnchorFiles = 2000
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
// included), with case folded, and an existing file is also compared by
// identity against the concrete protected files, so a hard link doesn't
// hide one.
func ProtectedWrite(p string, env PathEnv) bool {
	if p == "" {
		return false
	}
	if !filepath.IsAbs(p) {
		if env.Cwd == "" || !filepath.IsAbs(env.Cwd) {
			return patternProtected(splitFold(filepath.Clean(p)))
		}
		p = filepath.Join(env.Cwd, p)
	}
	p = filepath.Clean(p)
	a := newAnchors(env)
	resolved := resolvePath(p)
	for _, q := range []string{p, resolved} {
		if patternProtected(splitFold(q)) || a.covers(q) {
			return true
		}
	}
	if holdsProtected(resolved) {
		return true
	}
	return a.sameFile(resolved)
}

// WakeWrite reports whether p, a path ProtectedWrite protects, lies in the
// wake pass's tree under a .niwa directory: .niwa/wake itself, its switch
// marker (on), its needed stamp, its records under sessions/ or its log. It
// is matched as written and with every symlink resolved. A relative p
// resolves against env.Cwd, as ProtectedWrite does.
func WakeWrite(p string, env PathEnv) bool {
	if p == "" {
		return false
	}
	if !filepath.IsAbs(p) {
		if env.Cwd == "" || !filepath.IsAbs(env.Cwd) {
			return inWakeTree(splitFold(filepath.Clean(p)))
		}
		p = filepath.Join(env.Cwd, p)
	}
	p = filepath.Clean(p)
	return inWakeTree(splitFold(p)) || inWakeTree(splitFold(resolvePath(p)))
}

var fWake = foldKey("wake")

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
// runs past the expansion bounds. A target's relative path resolves against
// its own Dir (itself relative to env.Cwd when not absolute); a target whose
// Dir is unknown is matched by pattern only.
func ResolveWrites(ws []shellops.WriteTarget, env PathEnv) []shellops.Operation {
	var out []shellops.Operation
	written := writtenPaths(ws, env)
	for i, w := range ws {
		if w.Path == "" || w.Path == shellops.NonLiteral {
			continue
		}
		e := env
		switch {
		case w.Dir == "":
			e.Cwd = ""
		case filepath.IsAbs(w.Dir):
			e.Cwd = w.Dir
		case env.Cwd != "":
			e.Cwd = filepath.Join(env.Cwd, w.Dir)
		default:
			e.Cwd = ""
		}
		hit, wakeHit, encloses := false, false, false
		var lifts []string
		if hasGlob(w.Path) && (filepath.IsAbs(w.Path) || e.Cwd != "") {
			// Every protected match is read while a role could still lift
			// the write; once one can't, the first protected match decides,
			// as before.
			matches, over := expandGlob(w.Path, e.Cwd)
			hit = over
			liftable := !over
			for _, m := range matches {
				if hit && !liftable {
					break
				}
				if !ProtectedWrite(m, e) {
					continue
				}
				if !hit {
					wakeHit = WakeWrite(m, e)
				}
				hit = true
				if lp := LiftPaths(m, e); lp == nil || wakeHit {
					liftable, lifts = false, nil
				} else {
					lifts = append(lifts, lp...)
				}
			}
			if !liftable {
				lifts = nil
			}
		} else {
			hit = ProtectedWrite(w.Path, e)
			wakeHit = hit && WakeWrite(w.Path, e)
			encloses = hit && !wakeHit && enclosesProtected(w.Path, e)
			if hit && !wakeHit && !encloses {
				lifts = LiftPaths(w.Path, e)
			}
		}
		if lifts != nil && insideWritten(i, written) {
			lifts = nil
		}
		if hit {
			op := shellops.Operation{Kind: shellops.GateWrite, Dir: w.Dir, Via: w.Via, Encloses: encloses, LiftPaths: lifts}
			if wakeHit {
				op.Reason = ReasonWakeFiles
			}
			out = append(out, op)
		}
	}
	return out
}

// writtenPaths returns each write target's absolute, cleaned, case-folded
// path, or "" for one the gate can't place; a glob target gives the
// directory before its first glob component.
func writtenPaths(ws []shellops.WriteTarget, env PathEnv) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		if w.Path == "" || w.Path == shellops.NonLiteral {
			continue
		}
		p := w.Path
		if !filepath.IsAbs(p) {
			cwd := env.Cwd
			switch {
			case w.Dir == "":
				cwd = ""
			case filepath.IsAbs(w.Dir):
				cwd = w.Dir
			case cwd != "":
				cwd = filepath.Join(cwd, w.Dir)
			}
			if cwd == "" || !filepath.IsAbs(cwd) {
				continue
			}
			p = filepath.Join(cwd, p)
		}
		p = filepath.Clean(p)
		if hasGlob(p) {
			cs := strings.Split(p, string(filepath.Separator))
			for j, c := range cs {
				if hasGlob(c) {
					p = strings.Join(cs[:j], string(filepath.Separator))
					break
				}
			}
		}
		out[i] = strings.Join(foldAll(strings.Split(p, string(filepath.Separator))), "/")
	}
	return out
}

// insideWritten reports whether write target i lies strictly inside a path
// another write target on the same line names. That write may put a
// symbolic link there (ln, cp or mv of a tree holding one) after the gate
// decides, so target i's path can't be resolved now and no role lifts it.
func insideWritten(i int, written []string) bool {
	p := written[i]
	if p == "" {
		return false
	}
	for j, q := range written {
		if j != i && q != "" && strings.HasPrefix(p, strings.TrimSuffix(q, "/")+"/") {
			return true
		}
	}
	return false
}

// enclosesProtected reports whether p, a path ProtectedWrite protects, is
// protected only because it holds a protected path: an existing directory
// that no pattern protects, inside no protected tree, holding a protected
// directory or file below it (. at an instance or workspace root). It
// decides only the reason's wording, never whether the write is denied.
func enclosesProtected(p string, env PathEnv) bool {
	if !filepath.IsAbs(p) {
		if env.Cwd == "" || !filepath.IsAbs(env.Cwd) {
			return false
		}
		p = filepath.Join(env.Cwd, p)
	}
	p = filepath.Clean(p)
	resolved := resolvePath(p)
	if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
		return false
	}
	a := newAnchors(env)
	for _, q := range []string{p, resolved} {
		if patternProtected(splitFold(q)) || a.inside(q) {
			return false
		}
	}
	return holdsProtected(resolved) || a.holdsBelow(p) || a.holdsBelow(resolved)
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
// reads; lastOnly marks the ones that write only their last operand.
var globWriters = map[string]bool{
	"rm": false, "rmdir": false, "mv": false, "unlink": false, "ln": false, "tee": false,
	"truncate": false, "chmod": false, "chown": false, "chgrp": false,
	"cp": true, "install": true,
	"link": false, "gln": false, "gcp": true,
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
		lastOnly, ok := globWriters[strings.ToLower(path.Base(c.Argv[0]))]
		if !ok {
			continue
		}
		for i := 1; i < len(c.Argv) && i < len(c.Patterns); i++ {
			if c.Patterns[i] == "" || lastOnly && i != len(c.Argv)-1 {
				continue
			}
			out = append(out, shellops.WriteTarget{Path: c.Patterns[i], Dir: c.Dir, Via: c.Via})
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
	fJSON     = foldKey(".json")
	fNiwaBin  = foldKey("niwa")
)

func isClaudeDir(c string) bool {
	for _, d := range claudeDirs {
		if c == foldKey(d) {
			return true
		}
	}
	return false
}

func isSettings(c string) bool {
	return strings.HasPrefix(c, fSettings) && strings.HasSuffix(c, fJSON)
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
	// pathDirs are the PATH directories, where a file named niwa is
	// protected.
	pathDirs []string
}

func newAnchors(env PathEnv) *anchors {
	a := &anchors{env: env}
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
	addTree(h, ".config", "git")
	addTree(h, ".config", "gh")
	// home's .claude is guarded whether or not CLAUDE_CONFIG_DIR is set, and
	// the config directory is guarded below as well: a guard covers both
	// places rather than only the one claudeconfig.Dir would pick.
	addTree(h, ".claude", "plugins")
	addTree(h, ".claude", "shell-snapshots")
	// Claude Code's per-process session records, which niwa places a
	// caller by: a planted record would name another session.
	addTree(h, ".claude", "sessions")
	// The account's home from the user database, which dispatch reads the
	// machine config and the session records from whatever the hook's HOME
	// says: both are guarded there too.
	addTree(env.AccountHome, ".config", "niwa")
	addTree(env.AccountHome, ".claude", "sessions")
	addFile(h, ".gitconfig")
	addFile(h, ".claude.json")
	for _, f := range startupFiles {
		addFile(h, f)
	}
	if c := env.ClaudeConfigDir; c != "" {
		for _, d := range append([]string{"plugins", "shell-snapshots", "sessions"}, claudeDirs...) {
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
	// Each anchor is also kept with its symlinks resolved, so a home or
	// temporary directory reached through a link still matches.
	a.trees = withResolved(a.trees)
	a.niwaDirs = withResolved(a.niwaDirs)
	a.files = withResolved(a.files)
	a.settingsDirs = withResolved(a.settingsDirs)
	a.pathDirs = withResolved(a.pathDirs)
	return a
}

func withResolved(ps []string) []string {
	out := append([]string(nil), ps...)
	for _, p := range ps {
		if r := resolvePath(filepath.Clean(p)); r != p {
			out = append(out, r)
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

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// holdsProtected reports whether the existing directory dir directly holds a
// directory or file the patterns protect, so removing, renaming or
// replacing dir would take it along.
func holdsProtected(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	for _, n := range []string{".claude", ".niwa", ".niwa-launch", ".niwa-lineage-authority", ".niwa-lineage", ".mcp.json", ".git"} {
		if exists(filepath.Join(dir, n)) {
			return true
		}
	}
	return false
}

// sameFile reports whether the existing file at p is one of the concrete
// protected files under another name (a hard link).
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
	for _, f := range a.concreteFiles() {
		if fi, err := os.Stat(f); err == nil && os.SameFile(info, fi) {
			return true
		}
	}
	return a.linkedCopy(info)
}

// linkedCopy reports whether info is one of the launch record copies under
// another name. Each copy directory is flat: its entries are read on their
// own budget, and only a regular file with more than one link is compared.
// Past the budget niwa can't tell which copy a multiply-linked target
// shares its inode with, so such a target counts as one (fails closed); a
// target with one link is no copy's other name.
func (a *anchors) linkedCopy(info os.FileInfo) bool {
	for _, d := range a.copyDirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		if len(entries) > maxRecordCopies {
			if n, ok := linkCount(info); !ok || n > 1 {
				return true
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
				return true
			}
		}
	}
	return false
}

// concreteFiles lists the protected files that exist, bounded by
// maxAnchorFiles: the file anchors, the instance's and workspace root's
// settings and authority record, the niwa binaries on PATH, and the files
// in the protected trees and the instance's .claude directory.
func (a *anchors) concreteFiles() []string {
	out := append([]string(nil), a.files...)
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
		if m, err := filepath.Glob(filepath.Join(dir, "settings*.json")); err == nil {
			out = append(out, m...)
		}
	}
	for _, d := range a.pathDirs {
		out = append(out, filepath.Join(d, "niwa"))
	}
	budget := maxAnchorFiles
	for _, tr := range a.trees {
		_ = filepath.WalkDir(tr, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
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
			break
		}
	}
	return out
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
// path past maxLinkHops stops resolution where it got to.
func resolvePath(p string) string {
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
		info, err := os.Lstat(next)
		if err != nil {
			return filepath.Join(append([]string{next}, rest[i+1:]...)...)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		hops++
		target, err := os.Readlink(next)
		if err != nil || hops > maxLinkHops {
			return filepath.Join(append([]string{next}, rest[i+1:]...)...)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(cur, target)
		}
		target = filepath.Clean(target)
		tv := filepath.VolumeName(target)
		parts := strings.Split(strings.TrimPrefix(target[len(tv):], string(filepath.Separator)), string(filepath.Separator))
		rest = append(parts, rest[i+1:]...)
		cur = tv + string(filepath.Separator)
		i = -1
	}
	return cur
}

func hasGlob(p string) bool { return strings.ContainsAny(p, "*?[") }

// expandGlob expands a glob path against the filesystem the way a shell
// would, with case folded and leading dots matched (both only widen the
// set). over is set when it reads more than MaxGlobEntries directory
// entries or finds more than MaxGlobMatches matches.
func expandGlob(pattern, cwd string) (matches []string, over bool) {
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(cwd, pattern)
	}
	pattern = filepath.Clean(pattern)
	vol := filepath.VolumeName(pattern)
	parts := strings.Split(strings.TrimPrefix(pattern[len(vol):], string(filepath.Separator)), string(filepath.Separator))
	cur := []string{vol + string(filepath.Separator)}
	entries := 0
	for _, c := range parts {
		if c == "" {
			continue
		}
		var next []string
		if !hasGlob(c) {
			for _, d := range cur {
				next = append(next, filepath.Join(d, c))
			}
			cur = next
			continue
		}
		fc := foldKey(c)
		for _, d := range cur {
			list, err := os.ReadDir(d)
			if err != nil {
				continue
			}
			entries += len(list)
			if entries > MaxGlobEntries {
				return nil, true
			}
			for _, e := range list {
				ok, err := filepath.Match(fc, foldKey(e.Name()))
				if err != nil || ok {
					next = append(next, filepath.Join(d, e.Name()))
					if len(next) > MaxGlobMatches {
						return nil, true
					}
				}
			}
		}
		cur = next
	}
	return cur, false
}

// linkCount returns a file's hard-link count from its platform stat record
// (the Nlink field of syscall.Stat_t on every unix), read by name so this
// file needs no build tags. ok is false where the record has none.
func linkCount(info os.FileInfo) (uint64, bool) {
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
	f := v.FieldByName("Nlink")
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
