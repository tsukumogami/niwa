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

	"github.com/tsukumogami/niwa/internal/shellops"
)

// TakeLimit is the time TakeWrites may take over one line, and maxTakeEntries
// the files and folders it may look at. Whichever comes first ends the look,
// and the line is then refused.
const TakeLimit = TreeLimit

var maxTakeEntries = 100_000

// TakeWrites returns a gate-write for each git clean or git stash on the line
// that would remove a protected path along with the ignored files, or whose
// folder is too large to tell. Tracked files count too, since the look goes by
// names: whether git tracks one isn't asked. text and opts are what ClassifyLine
// read res from. The commands are read on their own (shellops.ClassifyTakes),
// so the operations are only ever added to the line's others.
//
// A directory the line reader doesn't know, as in a function body, is any the
// line's own moves lead to, the one it starts in included (lineDirs). Where
// the line moves to a directory known only at run time, the command isn't
// looked at: the gate can't see what it reaches.
//
// When reading the commands panics and nothing else is found, one gate-write
// stands for them (ReasonLineFailed), where that reading had come to one or to
// a loop's limit (seen), or the line may have one by its first reading
// (mayHoldTake).
func TakeWrites(text string, opts shellops.Options, res shellops.Result, env PathEnv, limit time.Duration) (out []shellops.Operation) {
	if !mayTake(text, res) {
		return nil
	}
	until := time.Now().Add(limit)
	var stop atomic.Bool
	defer time.AfterFunc(limit, func() { stop.Store(true) }).Stop()
	opts.Stop = &stop
	var takes []shellops.Take
	var over, failed, seen bool
	read := func() {
		found, more, unread := shellops.ClassifyTakes(text, opts)
		takes, over = append(takes, found...), over || more && !unread
		failed, seen = failed || unread, seen || more && unread
	}
	read()
	if len(res.PatternWords) > 0 {
		// As in ClassifyLine, whose reading refuses a line past the bounds.
		if matches, _ := ResolvePatternWords(res.PatternWords); len(matches) > 0 {
			opts.Matches = matches
			read()
		}
	}
	defer func() {
		// Where res is unread too, the line is unresolved as it is, and only a
		// command the reading came to adds to that.
		if failed && len(out) == 0 && (seen || !shellops.Unread(res) && mayHoldTake(text, opts, res)) {
			out = []shellops.Operation{{Kind: shellops.GateWrite, Reason: ReasonLineFailed}}
		}
	}()
	if stop.Load() && !over {
		// The reading may have ended before it came to the command.
		over = slices.ContainsFunc(res.Commands, func(c shellops.Command) bool { return shellops.MayTakeIgnored(c.Argv, opts) })
	}
	if over {
		out = append(out, shellops.Operation{Kind: shellops.GateWrite, Reason: ReasonTakesMany})
	}
	if len(takes) == 0 {
		return out
	}
	env.built = newAnchors(env)
	l := &takeLook{env: env, until: until, left: maxTakeEntries, clear: map[clearLook]bool{}}
	var moves *lineDirs
	for _, w := range takes {
		op := shellops.Operation{Kind: shellops.GateWrite, Dir: w.Dir, Via: w.Via}
		var dirs []string
		switch {
		case filepath.IsAbs(w.Dir):
			dirs = []string{w.Dir}
		case w.Dir != "" && filepath.IsAbs(env.Cwd):
			dirs = []string{joinRaw(env.Cwd, w.Dir)}
		case w.Dir == "" && filepath.IsAbs(w.Rel):
			dirs = []string{w.Rel}
		case w.Dir == "" && !w.Lost:
			if moves == nil {
				moves = newLineDirs(res.Commands, env, &stop)
			}
			// A take in a loop's items has those in Rel, so it is looked at
			// from the folders the line's other moves lead to.
			if moves.strays && !w.InItem || w.InItem && slices.ContainsFunc(res.Commands, shellops.MovesUnread) {
				continue
			}
			if moves.over || stop.Load() {
				op.Reason = ReasonTakesMany
				out = append(out, op)
				continue
			}
			for _, d := range moves.dirs {
				dirs = append(dirs, joinRaw(d.path, w.Rel))
			}
		}
		for _, d := range dirs {
			if time.Now().After(until) {
				// Each path named costs time too, however little it holds.
				if !over {
					op.Reason = ReasonTakesMany
					out = append(out, op)
				}
				return out
			}
			if found, why := l.look(d, w); why != "" {
				op.Reason, op.Shown = why, ShownPath(fromCwd(found, env.Cwd), env)
				out = append(out, op)
				break
			}
		}
	}
	return out
}

// fromCwd returns p relative to cwd where it lies below it, or else p.
func fromCwd(p, cwd string) string {
	real, _ := filepath.EvalSymlinks(cwd)
	for _, d := range []string{cwd, real} {
		if rel, err := filepath.Rel(d, p); d != "" && err == nil && filepath.IsLocal(rel) {
			return rel
		}
	}
	return p
}

// mayTake reports whether the line names git's clean or stash, in its text or
// in a command's words, where quoting may part them in the text. Only then is
// it read again.
func mayTake(text string, res shellops.Result) bool {
	names := func(s string) bool { return strings.Contains(s, "clean") || strings.Contains(s, "stash") }
	return names(text) || slices.ContainsFunc(res.Commands, func(c shellops.Command) bool { return slices.ContainsFunc(c.Argv, names) })
}

// mayHoldTake reports whether a line mayTake names may run a command TakeWrites
// looks at, by the first reading. It is one of its commands, or the line names
// git and isn't plain (shellops.PlainCalls), so a loop, a function or a variable
// may give a command words that reading doesn't have. git counts in any case,
// and under another name where a command starts with it (shellops.IsGit).
func mayHoldTake(text string, opts shellops.Options, res shellops.Result) bool {
	git := func(w string) bool { return strings.Contains(strings.ToLower(w), "git") }
	named := git(unquoted.Replace(text))
	for _, c := range res.Commands {
		if shellops.MayTakeIgnored(c.Argv, opts) {
			return true
		}
		named = named || slices.ContainsFunc(c.Argv, git) || len(c.Argv) > 0 && shellops.IsGit(c.Argv[0], opts)
	}
	return named && !shellops.PlainCalls(text)
}

// takeLook looks through the folders one line's git commands remove files
// from. The commands share its bounds.
type takeLook struct {
	env   PathEnv
	until time.Time
	left  int
	// below are the protected paths of the gate's own list inside the folder
	// being looked at, folded and relative to it.
	below map[string]bool
	// clear are the folders looked through without a find, so a second
	// command on the same folder doesn't count its entries again.
	clear map[clearLook]bool
	// tree looks through a folder named by itself, once there is one.
	tree *treeLook
}

// clearLook is one look: where it started, whether that is the repository's
// top folder, and whether it went into repositories inside.
type clearLook struct {
	start       string
	top, nested bool
}

// look returns the protected path w removes when git runs in dir, with
// ReasonTakes, or the folder it couldn't look through, with
// ReasonTakesUnread. Outside a repository git removes nothing. A file or
// folder w names by itself is judged as rm -r of it is, with treeLook's
// reasons.
func (l *takeLook) look(dir string, w shellops.Take) (found, why string) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", ""
	}
	top := RepoRoot(dir)
	if top == "" {
		return "", ""
	}
	start, named := takeStart(dir, top, w)
	info, err := os.Lstat(start)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return start, ReasonTakesUnread
		}
		return "", ""
	}
	if !within(splitFold(start), splitFold(top)) {
		return "", "" // git refuses a path outside the repository
	}
	if !w.Nested && nestedAt(start, top) {
		return "", ""
	}
	if named && !within(splitFold(dir), splitFold(start)) {
		if !protectedRemoval(start, l.env) {
			if !info.IsDir() {
				return "", ""
			}
			if l.tree == nil {
				l.tree = newTreeLook(l.env, l.until, maxTreeEntries)
			}
			return l.tree.look(start, !l.tree.short(start), w.Nested)
		}
		if n := protectedIn(start); n != "" && info.IsDir() {
			start = filepath.Join(start, n)
		}
		return start, ReasonTakes
	}
	// What a protected folder holds goes, whichever part of it git is in.
	if at := splitFold(start); namesProtectedDir(at) || start != top && patternProtected(at) || l.env.built.inside(start) {
		return start, ReasonTakes
	}
	if !info.IsDir() {
		return "", ""
	}
	this := clearLook{start: start, top: start == top, nested: w.Nested}
	if l.clear[this] {
		return "", ""
	}
	l.below = map[string]bool{}
	a, at := l.env.built, splitFold(start)
	for _, group := range [][]string{a.trees, a.files, a.niwaDirs, a.copyDirs} {
		for _, p := range group {
			if t := splitFold(p); len(t) > len(at) && within(t, at) {
				l.below[strings.Join(t[len(at):], "/")] = true
			}
		}
	}
	found, why = l.walk(start, "", this.top, this.nested)
	l.clear[this] = why == ""
	return found, why
}

// takeStart returns where git starts removing for the path w names, and
// whether w names that file or folder itself: the folder before a pattern's
// first special character, and the repository's top folder for a path that
// starts there. An exclusion lifts nothing.
func takeStart(dir, top string, w shellops.Take) (start string, named bool) {
	if w.Top {
		return top, false
	}
	p := w.Path
	if rest, ok := strings.CutPrefix(p, ":"); ok {
		switch {
		case strings.HasPrefix(rest, "/"):
			dir, p = top, strings.TrimLeft(rest, "/")
		case strings.HasPrefix(rest, "(") && strings.Contains(rest, "top"):
			return top, false
		default:
			return dir, false
		}
	}
	named = true
	if i := strings.IndexAny(p, `*?[\`); i >= 0 {
		p, named = p[:strings.LastIndex(p[:i], "/")+1], false
	}
	if filepath.IsAbs(p) {
		// Its folder's links resolved, as dir's are; its own name isn't.
		if parent, err := filepath.EvalSymlinks(filepath.Dir(filepath.Clean(p))); err == nil {
			return filepath.Join(parent, filepath.Base(p)), named
		}
		return filepath.Clean(p), named
	}
	return filepath.Join(dir, p), named
}

// nestedAt reports whether p, inside the repository at top, is or lies in
// another repository, which git leaves alone. A link to one isn't one.
func nestedAt(p, top string) bool {
	for p != top {
		if info, err := os.Lstat(p); err == nil && info.IsDir() && nestedRepo(p) {
			return true
		}
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		p = up
	}
	return false
}

// nestedRepo reports whether dir is a repository of its own to git, which then
// leaves it alone: its .git is a git directory, or a file that names one, as
// in a worktree or a submodule, or one git can't read. With any other .git,
// such as the file of a worktree whose repository moved away, dir is a folder
// like the next one.
func nestedRepo(dir string) bool {
	git := filepath.Join(dir, ".git")
	info, err := os.Stat(git)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() || info.Size() > maxGitFile {
			return false
		}
		text, ok := readSmallFile(git)
		if !ok {
			return true
		}
		target, ok := strings.CutPrefix(text, "gitdir: ")
		if !ok {
			return false
		}
		git = absUnder(dir, strings.TrimRight(target, "\r\n"))
	}
	common := git
	if c, ok := readSmallFile(filepath.Join(git, "commondir")); ok {
		common = absUnder(git, strings.TrimRight(c, "\r\n"))
	}
	return exists(filepath.Join(git, "HEAD")) && exists(filepath.Join(common, "objects")) && exists(filepath.Join(common, "refs"))
}

// walk looks through dir, at rel below the folder the look started in. top
// says dir is the repository's own top folder, whose .git git never removes.
// It follows no link: git removes the link, so only its name counts.
func (l *takeLook) walk(dir, rel string, top, nested bool) (found, why string) {
	f, err := os.Open(dir)
	if err != nil {
		return dir, ReasonTakesUnread
	}
	defer f.Close()
	var subs []string
	for {
		// In parts, so one very large folder ends at the bounds too.
		es, err := f.ReadDir(1024)
		for _, e := range es {
			if l.left--; l.left < 0 {
				return dir, ReasonTakesUnread
			}
			name := e.Name()
			if top && name == ".git" {
				continue
			}
			p := filepath.Join(dir, name)
			if holdsName(name) || len(l.below) > 0 && l.below[foldKey(rel+name)] {
				return p, ReasonTakes
			}
			if e.IsDir() {
				subs = append(subs, name)
			}
		}
		if time.Now().After(l.until) {
			return dir, ReasonTreeTime
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return dir, ReasonTakesUnread
		}
	}
	f.Close()
	for _, name := range subs {
		p := filepath.Join(dir, name)
		if !nested && nestedRepo(p) {
			if time.Now().After(l.until) {
				return dir, ReasonTreeTime
			}
			continue
		}
		if found, why := l.walk(p, rel+name+"/", false, nested); why != "" {
			return found, why
		}
	}
	return "", ""
}
