package gate

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tsukumogami/niwa/internal/mounts"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// TreeLimit is the time TreeWrites may take over one line, and maxTreeEntries
// the files and folders it may look at. Whichever comes first ends the look,
// and the line is then refused. The number is the one that normally counts,
// since it gives the same answer every time.
const TreeLimit = 2 * time.Second

var maxTreeEntries = 300_000

// TreeWrites returns a gate-write for each folder the line removes with rm, or
// with a find that deletes all it finds, and that holds something the gate
// keeps further down than ResolveWrites looks, which is one level. It does so
// too for a folder mv takes from a place where the whole list counts to one
// where the shorter list does (treeLook.short). A
// target ResolveWrites refuses has its answer and isn't looked at. Nor is any
// when one of found, the line's gate-writes so far, is refused whoever asks:
// the first such gives the line its reason, so a look could only cost it that
// reason by running out of time.
//
// The operations are only ever added to the line's others, after them.
func TreeWrites(res shellops.Result, found []shellops.Operation, env PathEnv, limit time.Duration) []shellops.Operation {
	ws := append(GlobWrites(res.Commands), res.Gone...)
	if !slices.ContainsFunc(ws, func(w shellops.WriteTarget) bool { return w.Fate != (shellops.Fate{}) }) || slices.ContainsFunc(found, refusedForAll) {
		return nil
	}
	env.built = newAnchors(env)
	l := newTreeLook(env, time.Now().Add(limit), maxTreeEntries)
	l.submodules = true
	var out []shellops.Operation
	var moves *lineDirs
	for _, w := range ws {
		if w.Fate == (shellops.Fate{}) || w.Path == "" || w.NameIn != "" && !w.NameRel || strings.Contains(w.Path, shellops.NonLiteral) {
			continue
		}
		var dirs []string
		switch {
		case filepath.IsAbs(w.Dir) || filepath.IsAbs(w.Path):
			dirs = []string{w.Dir}
		case w.Dir != "" && filepath.IsAbs(env.Cwd):
			dirs = []string{joinRaw(env.Cwd, w.Dir)}
		case w.Dir == "":
			// The directory isn't known, as in a function body: it is any the
			// line's own moves lead to.
			if moves == nil {
				var stop atomic.Bool
				defer time.AfterFunc(limit, func() { stop.Store(true) }).Stop()
				moves = newLineDirs(res.Commands, env, &stop)
			}
			// Past its bounds LineDirWrites has refused the line already. After
			// a move known only at run time nobody knows the folder.
			for _, d := range moves.dirs {
				if !d.above && !moves.over && !moves.strays {
					dirs = append(dirs, d.path)
				}
			}
		}
		for _, d := range dirs {
			w.Dir = d
			if time.Now().After(l.until) {
				// Each target costs time before its folder is looked at.
				return append(out, shellops.Operation{Kind: shellops.GateWrite, Dir: w.Dir, Via: w.Via, Reason: ReasonTreeTime, Shown: ShownPath(w.Path, env)})
			}
			if slices.ContainsFunc(ResolveWrites([]shellops.WriteTarget{w}, nil, env), func(op shellops.Operation) bool { return op.Kind == shellops.GateWrite }) {
				continue
			}
			if found, why := l.target(w); why != "" {
				out = append(out, shellops.Operation{Kind: shellops.GateWrite, Dir: w.Dir, Via: w.Via, Reason: why, Shown: ShownPath(fromCwd(found, env.Cwd), env)})
				break
			}
		}
	}
	if len(l.passed) == 0 {
		return out
	}
	named, ok := l.named(append(ws, res.Writes...))
	if !ok {
		return append(out, shellops.Operation{Kind: shellops.GateWrite, Reason: ReasonTreeTime, Shown: ShownPath(fromCwd(l.passed[0].dir, env.Cwd), env)})
	}
	for _, m := range l.passed {
		// Another of the line's targets may take the git folder, or change it.
		if slices.ContainsFunc(l.goes, m.taken) || slices.ContainsFunc(named, m.touched) {
			out = append(out, shellops.Operation{Kind: shellops.GateWrite, Reason: ReasonTreeRepo, Shown: ShownPath(fromCwd(m.dir, env.Cwd), env)})
		}
	}
	return out
}

// refusedForAll reports whether op is a gate-write no role or grant lifts.
func refusedForAll(op shellops.Operation) bool {
	if op.Kind != shellops.GateWrite {
		return false
	}
	it := opItem(&op, Floor(), "")
	return it.decide == nil && it.sev == sevDeny
}

// treeLook looks all the way down through the folders one line removes or
// moves. They share its bounds.
type treeLook struct {
	env   PathEnv
	until time.Time
	left  int
	// temps are the folders where the shorter list counts below them: the
	// system's temporary ones and the session's own (sessionTemp).
	temps [][]string
	// clear are the folders looked through without a find, each with whether
	// that was with the whole list.
	clear map[clearTree]bool
	// start is the folder being looked through, folded; whole says every name
	// the gate protects counts in it; nested that repositories inside it
	// count too, which only git clean leaves out.
	start         []string
	whole, nested bool
	// submodules says one whose git folder stays may go (submodule). passed
	// are those that did, and goes the folders the line removes or moves,
	// folded.
	submodules bool
	passed     []passedModule
	goes       [][]string
}

// passedModule is a submodule: its folder, its git folder, and the repository
// around it with that one's git folder, all but the first folded.
type passedModule struct {
	dir            string
	git, repo, own []string
}

// taken reports whether a command that takes the folder g away takes the
// submodule's git folder, and not the whole repository around it too.
func (m passedModule) taken(g []string) bool {
	return (within(m.git, g) || within(g, m.git)) && !within(m.repo, g)
}

// touched reports whether a target at the folded path at is something in the
// git folder of the repository around the submodule, and is the submodule's
// git folder, lies in it or holds it.
func (m passedModule) touched(at []string) bool {
	return within(at, m.own) && (within(m.git, at) || within(at, m.git))
}

// named returns the places ws name, folded. A pattern names what it matches,
// or, where that is too much to read, the folder it starts in. ok is false
// when the time is up.
func (l *treeLook) named(ws []shellops.WriteTarget) (at [][]string, ok bool) {
	type place struct{ path, dir string }
	seen := map[place]bool{}
	for _, w := range ws {
		if !filepath.IsAbs(w.Dir) && filepath.IsAbs(l.env.Cwd) {
			w.Dir = joinRaw(l.env.Cwd, w.Dir)
		}
		if seen[place{w.Path, w.Dir}] {
			continue
		}
		seen[place{w.Path, w.Dir}] = true
		paths := []string{w.Path}
		if hasGlob(w.Path) {
			matches, over := l.env.expandGlob(w.Path, w.Dir)
			if paths = matches; over {
				paths = []string{globBase(w.Path)}
			}
		}
		for _, p := range paths {
			if time.Now().After(l.until) {
				return nil, false
			}
			_, resolved, _ := pathReadings(p, w.Dir)
			for _, r := range resolved {
				at = append(at, splitFold(r))
			}
		}
	}
	return at, true
}

type clearTree struct {
	start         string
	whole, nested bool
}

func newTreeLook(env PathEnv, until time.Time, entries int) *treeLook {
	l := &treeLook{env: env, until: until, left: entries, clear: map[clearTree]bool{}}
	temps := tempFolders()
	if t := sessionTemp(env); t != "" {
		temps = append(temps, t)
	}
	for _, t := range temps {
		if info, err := os.Lstat(t); err != nil || !info.IsDir() {
			continue
		}
		at := splitFold(t)
		// With the workspace, an instance or a home in it, it is no place for
		// throwaway folders only.
		if !slices.ContainsFunc(l.kept(), func(p string) bool { return within(splitFold(p), at) }) {
			l.temps = append(l.temps, at)
		}
	}
	return l
}

// kept are the homes, the workspace root and the instance, with their links
// resolved.
func (l *treeLook) kept() []string {
	var out []string
	for _, p := range []string{l.env.Home, l.env.AccountHome, l.env.WorkspaceRoot, l.env.Instance} {
		if filepath.IsAbs(p) {
			out = append(out, resolvePath(p))
		}
	}
	return out
}

// jobFolders are the places Claude Code keeps its sessions' job folders.
func (l *treeLook) jobFolders() []string {
	var out []string
	for _, p := range []string{l.env.ClaudeConfigDir, joinIf(l.env.Home, ".claude"), joinIf(l.env.AccountHome, ".claude")} {
		if filepath.IsAbs(p) {
			out = append(out, filepath.Join(resolvePath(p), "jobs"))
		}
	}
	return out
}

// target looks through each folder w removes or moves.
func (l *treeLook) target(w shellops.WriteTarget) (found, why string) {
	cwd := w.Dir
	paths := []string{w.Path}
	if hasGlob(w.Path) {
		env := l.env
		env.Cwd = cwd
		matches, over := env.expandGlob(w.Path, cwd)
		switch {
		case over:
			// What it matches isn't all known, so the folder it starts in
			// stands for it.
			paths = []string{globBase(w.Path)}
		case len(matches) == 0:
			paths = []string{unescapeGlob(w.Path)}
		default:
			paths = matches
		}
		if w.NameRel {
			paths, cwd = namesIn(w, paths, cwd), l.env.Cwd
		}
	}
	for _, p := range paths {
		for _, start := range removedFolders(p, cwd) {
			l.goes = append(l.goes, splitFold(start))
			whole := !l.short(start)
			if !w.Fate.Deleted && (!whole || !l.easier(w.Fate.MovedTo, cwd)) {
				continue
			}
			if found, why := l.look(start, whole, true); why != "" {
				return found, why
			}
		}
	}
	return "", ""
}

// removedFolders returns the existing folder rm or mv takes away when it is
// given p in cwd, as each reading of a .. on the way gives it. A link is taken
// away itself, and not what it leads to, unless p ends in a slash.
func removedFolders(p, cwd string) []string {
	if !filepath.IsAbs(p) {
		if !filepath.IsAbs(cwd) {
			return nil
		}
		p = joinRaw(cwd, p)
	}
	var out []string
	add := func(q string) {
		if info, err := os.Lstat(q); err == nil && info.IsDir() && !slices.Contains(out, q) {
			out = append(out, q)
		}
	}
	dir, name := filepath.Split(p)
	if name == "" || name == "." || name == ".." {
		byName, exact := resolveReadings(p)
		add(byName)
		add(exact)
		return out
	}
	byName, exact := resolveReadings(dir)
	add(filepath.Join(byName, name))
	add(filepath.Join(exact, name))
	return out
}

// short reports whether the shorter list counts in the folder p, whose links
// are resolved: it lies in one of the system's temporary folders or in the
// session's own scratch folder, or inside a repository, where build tools keep
// clones of their own. Below the first level a plain clone or a .claude then
// passes.
func (l *treeLook) short(p string) bool {
	at := splitFold(p)
	for _, t := range l.temps {
		if len(at) > len(t) && within(at, t) {
			return true
		}
	}
	return filepath.Dir(p) != p && l.inRepo(filepath.Dir(p))
}

// inRepo reports whether p is or lies in a repository. One that is a home, the
// workspace root, the instance or a folder above one of them doesn't count,
// nor does one kept at Claude Code's configuration folder or its job folders:
// they would make everything there look like the inside of a repository.
func (l *treeLook) inRepo(p string) bool {
	jobs := l.jobFolders()
	for {
		if exists(filepath.Join(p, ".git")) {
			at := splitFold(p)
			holds := func(q string) bool { return within(splitFold(q), at) }
			if !slices.ContainsFunc(l.kept(), holds) && !slices.ContainsFunc(jobs, holds) {
				return true
			}
		}
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		p = up
	}
}

// easier reports whether to, the place an mv in cwd names, lies where a folder
// is removed more easily than elsewhere: in one of the system's temporary
// folders, in a job folder's tmp, or in a repository.
func (l *treeLook) easier(to, cwd string) bool {
	if to == "" {
		return false
	}
	_, resolved, ok := pathReadings(to, cwd)
	if !ok {
		return false
	}
	for _, r := range resolved {
		at := splitFold(r)
		for _, t := range l.temps {
			if within(at, t) {
				return true
			}
		}
		for _, j := range l.jobFolders() {
			if t := splitFold(j); len(at) > len(t)+1 && within(at, t) && at[len(t)+1] == foldKey("tmp") {
				return true
			}
		}
		if l.inRepo(r) {
			return true
		}
	}
	return false
}

// look looks through the folder start, whose links are resolved, and returns
// what in it the gate keeps, with the reason. whole says every name the gate
// protects counts, and nested that repositories inside are looked at too.
// Without whole these count, as they do with it: a mount, an instance's
// record, and a repository or worktree tied to one outside start.
func (l *treeLook) look(start string, whole, nested bool) (found, why string) {
	this := clearTree{start: start, whole: whole, nested: nested}
	if l.clear[this] || l.clear[clearTree{start: start, whole: true, nested: true}] {
		return "", ""
	}
	if time.Now().After(l.until) {
		return start, ReasonTreeTime
	}
	var mounted *mounts.MountedError
	if err := mounts.Under(start); errors.As(err, &mounted) {
		return mounted.Path, ReasonTreeMount
	} else if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ""
		}
		return start, ReasonTreeUnread
	}
	l.start, l.whole, l.nested = splitFold(start), whole, nested
	found, why = l.walk(start)
	l.clear[this] = why == ""
	return found, why
}

// walk looks through dir. It follows no link, as rm doesn't. A folder that is
// gone by now holds nothing.
func (l *treeLook) walk(dir string) (found, why string) {
	f, err := os.Open(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ""
		}
		return dir, ReasonTreeUnread
	}
	defer f.Close()
	var subs []string
	head, objects, refs := false, false, false
	for {
		// In parts, so one very large folder ends at the bounds too.
		es, err := f.ReadDir(1024)
		for _, e := range es {
			if l.left--; l.left < 0 {
				return l.root(dir), ReasonTreeMany
			}
			name := e.Name()
			p := filepath.Join(dir, name)
			if l.whole && holdsName(name) {
				if foldKey(name) == fGit {
					return dir, ReasonTreeRepo
				}
				return p, ReasonTree
			}
			switch key := foldKey(name); {
			case key == fGit:
				if why := l.tied(dir, p, e.IsDir()); why != "" {
					return dir, why
				}
				// What a repository keeps of its own holds nothing else.
				continue
			case key == fNiwa && exists(filepath.Join(p, "instance.json")):
				return dir, ReasonTreeInstance
			case name == "HEAD":
				head = true
			case name == "objects" && e.IsDir():
				objects = true
			case name == "refs" && e.IsDir():
				refs = true
			}
			if e.IsDir() {
				subs = append(subs, name)
			}
		}
		if time.Now().After(l.until) {
			return l.root(dir), ReasonTreeTime
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return dir, ReasonTreeUnread
		}
	}
	f.Close()
	if head && objects && refs && l.leadsOut(dir) {
		// A bare repository, which may have worktrees too.
		return dir, ReasonTreeTied
	}
	for _, name := range subs {
		p := filepath.Join(dir, name)
		if !l.nested && nestedRepo(p) {
			continue
		}
		if found, why := l.walk(p); why != "" {
			return found, why
		}
	}
	return "", ""
}

// root returns the folder the look started in, which dir is or lies in: the
// one a refusal for want of room or time names.
func (l *treeLook) root(dir string) string {
	for n := len(splitFold(dir)) - len(l.start); n > 0; n-- {
		dir = filepath.Dir(dir)
	}
	return dir
}

// tied returns ReasonTreeTied when git, the .git of the folder dir, ties it to
// a place outside the folder being looked through: a file that names a
// repository there, as a worktree's does, or a repository that leadsOut. A
// submodule passes where its git folder stays (submodule), or where the whole
// clone it belongs to goes (withClone); any other whose git folder goes too is
// a repository the command removes, ReasonTreeRepo.
func (l *treeLook) tied(dir, git string, isDir bool) string {
	tied := func(is bool) string {
		if is {
			return ReasonTreeTied
		}
		return ""
	}
	if isDir {
		return tied(l.leadsOut(git))
	}
	info, err := os.Lstat(git)
	if err != nil {
		return ""
	}
	if info.Mode()&os.ModeSymlink != 0 {
		to := resolvePath(git)
		return tied(l.outside(to) && exists(to) || !l.outside(to) && l.leadsOut(to))
	}
	if !info.Mode().IsRegular() || info.Size() > maxGitFile {
		return ""
	}
	text, ok := readSmallFile(git)
	if !ok {
		return ReasonTreeTied
	}
	target, ok := strings.CutPrefix(text, "gitdir: ")
	if !ok {
		return ""
	}
	to := absUnder(dir, strings.TrimRight(target, "\r\n"))
	switch {
	case l.outside(to):
		return tied(!l.submodule(dir, to))
	case l.leadsOut(to):
		return ReasonTreeTied
	case exists(to) && !exists(filepath.Join(to, "commondir")) && !l.withClone(dir, to):
		return ReasonTreeRepo
	}
	return ""
}

// submodule reports whether dir, whose .git names the git folder to outside
// the folder being looked through, is a submodule that loses nothing with its
// folder: to is among the modules in the git folder of the repository dir lies
// in, says dir is its work tree, and is no worktree's. Whatever can't be read
// says no. That the line leaves to alone is TreeWrites' to check. The folder
// the look started in is judged as a repository named by itself.
func (l *treeLook) submodule(dir, to string) bool {
	if !l.submodules || len(splitFold(dir)) == len(l.start) {
		return false
	}
	_, to = resolveReadings(to)
	if _, err := os.Lstat(filepath.Join(to, "commondir")); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	tree := configWorktree(filepath.Join(to, "config"))
	if tree == "" {
		return false
	}
	if _, at := resolveReadings(absUnder(to, tree)); !slices.Equal(splitFold(at), splitFold(dir)) {
		return false
	}
	repo, own := repoAbove(dir)
	if !isModule(to, own) {
		return false
	}
	l.passed = append(l.passed, passedModule{dir, splitFold(to), splitFold(repo), splitFold(own)})
	return true
}

// withClone reports whether dir, whose .git names the git folder to in the
// folder being looked through, is a submodule of a repository that lies in
// that folder too, with its git folder. That repository gets its own answer
// when the look comes to its .git, and so does one around it when it is a
// submodule itself.
func (l *treeLook) withClone(dir, to string) bool {
	_, to = resolveReadings(to)
	repo, own := repoAbove(dir)
	return isModule(to, own) && within(splitFold(repo), l.start) && within(splitFold(own), l.start)
}

// isModule reports whether the git folder to is among the modules in the git
// folder own. Their links are resolved, and own may be "".
func isModule(to, own string) bool {
	if own == "" {
		return false
	}
	at, modules := splitFold(to), splitFold(filepath.Join(own, "modules"))
	return len(at) > len(modules) && within(at, modules)
}

// repoAbove returns the nearest repository above dir and its git folder, with
// that one's links resolved. The git folder is "" when there is no repository
// or it can't be read.
func repoAbove(dir string) (repo, own string) {
	for up := filepath.Dir(dir); ; up = filepath.Dir(up) {
		git := filepath.Join(up, ".git")
		info, err := os.Lstat(git)
		switch {
		case err == nil && info.IsDir():
			return up, resolvePath(git)
		case err == nil && info.Mode().IsRegular():
			text, _ := readSmallFile(git)
			target, ok := strings.CutPrefix(text, "gitdir: ")
			if !ok {
				return up, ""
			}
			_, own := resolveReadings(absUnder(up, strings.TrimRight(target, "\r\n")))
			return up, own
		case !errors.Is(err, fs.ErrNotExist) || up == filepath.Dir(up):
			return up, ""
		}
	}
}

// leadsOut reports whether the git directory git names a place outside the
// folder being looked through: the repository it shares (commondir), its work
// tree (core.worktree) unless that is gone, as after git rm of a submodule, or
// a worktree of its own. A worktree that is gone counts only when it is
// locked, since a disk that isn't mounted looks the same.
func (l *treeLook) leadsOut(git string) bool {
	if c, ok := readSmallFile(filepath.Join(git, "commondir")); ok && l.outside(absUnder(git, strings.TrimRight(c, "\r\n"))) {
		return true
	}
	if w := configWorktree(filepath.Join(git, "config")); w != "" && l.outside(absUnder(git, w)) {
		if _, err := os.Lstat(absUnder(git, w)); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	list := filepath.Join(git, "worktrees")
	es, err := os.ReadDir(list)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	for _, e := range es {
		entry := filepath.Join(list, e.Name())
		text, ok := readSmallFile(filepath.Join(entry, "gitdir"))
		if !ok {
			continue
		}
		at := absUnder(entry, strings.TrimRight(text, "\r\n"))
		if !l.outside(at) {
			continue
		}
		if _, err := os.Lstat(at); !errors.Is(err, fs.ErrNotExist) || exists(filepath.Join(entry, "locked")) {
			return true
		}
	}
	return false
}

// outside reports whether p, with its links resolved, lies outside the folder
// being looked through.
func (l *treeLook) outside(p string) bool {
	_, exact := resolveReadings(p)
	return !within(splitFold(exact), l.start)
}

// configWorktree returns core.worktree from the git configuration at file, or
// "". The last one set wins, as in git.
func configWorktree(file string) string {
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return ""
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	core, found := false, ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section, rest, _ := strings.Cut(line[1:], "]")
			core, line = strings.EqualFold(strings.TrimSpace(section), "core"), strings.TrimSpace(rest)
		}
		key, value, ok := strings.Cut(line, "=")
		if core && ok && strings.EqualFold(strings.TrimSpace(key), "worktree") {
			found = strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	return found
}
