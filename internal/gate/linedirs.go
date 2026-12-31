package gate

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// Bounds on judging a line's relative writes whose directory isn't known.
// They are counts; LineDirWrites has a time limit of its own. Past any of
// them such a write is a gate-write, as a glob past its own bounds is.
const (
	// maxLineMoves bounds the directory changes read from one line.
	maxLineMoves = 256
	// maxLineDirs bounds the directories the line could be in.
	maxLineDirs = 64
	// maxLineJudged bounds how often a write is judged from a directory.
	maxLineJudged = 2048
	// maxLineCost bounds the work of all their expansions (globReader.cost).
	// They share one reader, so MaxGlobEntries bounds the entries read for all.
	maxLineCost = 500000
)

// lineDirsStarted, when a test sets it, is called where LineDirWrites starts
// its work, so the test can make that work slow or make it panic.
// lineDirsFound is the same for where it has judged the line's writes and
// refused one, before it asks plainAllows.
var lineDirsStarted, lineDirsFound func()

// LineDirWrites is a second reading of a classified line, made after
// ResolveWrites has given its answer. It returns a gate-write for each
// relative target of ws that ResolveWrites passed only because the line reader
// doesn't know its directory: one in a function body, which runs wherever its
// caller is, after a function call, or after a directory change known only at
// run time. ws are the targets ResolveWrites was given and res what
// ClassifyLine read from text and opts. Nothing is returned for a line that is
// as good as one without a function (plainAllows).
//
// The operations are only ever added to the line's others, so the verdict
// with them is never less strict than the one without. When the targets aren't
// all judged within limit, one gate-write stands for them (ReasonLineTime), and
// one does when judging them panics (ReasonLineFailed). When they are judged
// and only plainAllows isn't done, or panics, what was found stands.
func LineDirWrites(text string, opts shellops.Options, res shellops.Result, ws []shellops.WriteTarget, env PathEnv, limit time.Duration) []shellops.Operation {
	if !slices.ContainsFunc(ws, openTarget) {
		return nil
	}
	unjudged := []shellops.Operation{{Kind: shellops.GateWrite, Reason: ReasonLineTime}}
	if limit <= 0 {
		return unjudged
	}
	done := make(chan []shellops.Operation, 1)
	// judged is what judgeLineDirs found, once it has judged every target.
	var judged atomic.Pointer[[]shellops.Operation]
	var stop atomic.Bool
	go func() {
		var ops []shellops.Operation
		defer func() {
			if recover() != nil && judged.Load() == nil {
				ops = []shellops.Operation{{Kind: shellops.GateWrite, Reason: ReasonLineFailed}}
			}
			done <- ops
		}()
		if lineDirsStarted != nil {
			lineDirsStarted()
		}
		found := judgeLineDirs(res.Commands, ws, env, &stop)
		if stop.Load() {
			return
		}
		ops = found
		judged.Store(&found)
		if len(found) == 0 {
			return
		}
		if lineDirsFound != nil {
			lineDirsFound()
		}
		if plainAllows(text, opts, env, &stop) {
			ops = nil
		}
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case ops := <-done:
		return ops
	case <-timer.C:
	}
	// Work that ended together with the timer counts as done.
	select {
	case ops := <-done:
		return ops
	default:
	}
	stop.Store(true) // the work ends at its next judgment
	if found := judged.Load(); found != nil {
		return *found
	}
	return unjudged
}

// openTarget reports whether w is a relative target whose directory the line
// reader doesn't know, the ones judgeLineDirs judges.
func openTarget(w shellops.WriteTarget) bool {
	return w.Dir == "" && w.Path != "" && !filepath.IsAbs(w.Path) && !strings.Contains(w.Path, shellops.NonLiteral)
}

var (
	oneFunc  = regexp.MustCompile(`(?s)^\s*(?:function\s+)?([A-Za-z_]\w*)\s*(?:\(\s*\)\s*)?\{\s(.*?)[;\n]\s*\}\s*[;\n]\s*(.*?)[;\s]*$`)
	joined   = regexp.MustCompile(`(&&|\|\|?)\s*\n`)
	ownArg   = regexp.MustCompile(`\$\{?([\d@*]|(argv|ARGC)\b)`)
	callEnd  = regexp.MustCompile(`^\s*(;|\n|&&|\|\||$)`)
	callHead = regexp.MustCompile(`(^|;|\n|&&|\|\|)\s*$`)
	anyCd    = regexp.MustCompile(`\b(cd|chdir|pushd|popd)\b`)
	sureCd   = regexp.MustCompile(`^\s*cd\s+[^\s;&|<>+-][^\s;&|<>]*\s*((&&|\|\|).*)?$`)
)

// plainAllows reports whether text is one function of plain commands and one
// bare call to it, before or after other plain commands, and is let through
// with the body in place of the call. No $1, which is the function's own, and
// each cd sure to run, to a directory there or known only at run time.
func plainAllows(text string, opts shellops.Options, env PathEnv, stop *atomic.Bool) bool {
	m := oneFunc.FindStringSubmatch(joined.ReplaceAllString(text, "$1 "))
	if m == nil || strings.ContainsAny(text, "#\\\r") || ownArg.MatchString(text) { // a shell reads \r as part of a word
		return false
	}
	before, last := strings.CutSuffix(m[3], m[1])
	after, first := strings.CutPrefix(m[3], m[1])
	if last && callHead.MatchString(before) {
		after = ""
	} else if before = ""; !first || !callEnd.MatchString(after) || strings.Contains(m[2], "return") {
		return false
	}
	all, cds := m[2]+";"+m[3], 0
	for _, s := range strings.FieldsFunc(all, func(r rune) bool { return r == ';' || r == '\n' }) {
		if strings.TrimSpace(s) != "" && !shellops.PlainCalls(s) {
			return false
		} else if sureCd.MatchString(s) {
			cds++
		}
	}
	if cds != len(anyCd.FindAllString(all, -1)) || regexp.MustCompile(`(^|[^\w.-])`+m[1]+`([^\w.-]|$)`).MatchString(m[2]+" "+before+" "+after) {
		return false
	}
	r := ClassifyLine(before+"{ "+m[2]+"\n}"+after, opts)
	gone := slices.ContainsFunc(r.Commands, func(c shellops.Command) bool { return c.Dir != "" && !isDir(c.Dir, env) })
	ws := append(append([]shellops.WriteTarget(nil), r.Writes...), LineGlobWrites(r)...)
	return !gone && !r.Unresolved() && len(ResolveWrites(ws, nil, env)) == 0 && len(judgeLineDirs(r.Commands, ws, env, stop)) == 0
}

func judgeLineDirs(cmds []shellops.Command, ws []shellops.WriteTarget, env PathEnv, stop *atomic.Bool) []shellops.Operation {
	env.built = newAnchors(env)
	var l *lineDirs
	var out []shellops.Operation
	asked := map[shellops.WriteTarget]bool{}
	for _, w := range ws {
		if stop.Load() {
			return nil
		}
		if asked[w] || !openTarget(w) {
			continue
		}
		asked[w] = true
		if len(ResolveWrites([]shellops.WriteTarget{w}, nil, env)) > 0 {
			// It has its answer, which a role may lift.
			continue
		}
		if l == nil {
			l = newLineDirs(cmds, env, stop)
		}
		if l.reaches(w) {
			why := ReasonLineDir
			if l.over || l.globOver {
				why = ReasonLineBounds
			}
			out = append(out, shellops.Operation{Kind: shellops.GateWrite, Via: w.Via, Shown: ShownPath(strings.TrimSuffix(w.Path, "/"), env), Reason: why})
		}
	}
	return out
}

// lineDirs judges the relative write targets of one line whose directory
// isn't known. The gate can't say which directory such a path is in, so it
// gives the write the answer the plain one gets in any directory it could be
// in. Two readings find those, and either is enough:
//
//   - The path's own text (reachesByName): each component that is a pattern
//     stands for every protected name it matches, so .niw*/x may be .niwa/x
//     wherever the line is.
//   - The directories the line could be in (reachesFrom): the one it starts
//     in, and each one its moves lead to from there, in any order and any
//     number of times. The write is judged in each as if the line had said
//     so, except for a plain name in a .niwa directory the line only strays
//     into (strayName).
//
// A write neither reaches keeps the answer it had.
type lineDirs struct {
	env  PathEnv
	stop *atomic.Bool
	dirs []lineDir
	// missing is set when a move led to a directory that doesn't exist.
	missing bool
	// strays is set when the line has a cd known only at run time, so that a
	// cd .. after it may only lead back.
	strays bool
	// named holds each .niwa directory the line leads to other than by
	// straying up out of a worktree in it (nameNiwa, strayName).
	named map[string]bool
	// real is each directory with its links resolved, once resolve read it.
	real map[string]string
	// over is set when the line is past one of the bounds.
	over   bool
	judged int
	// globOver is set when the write being judged is a pattern past the
	// bounds on reading one.
	globOver bool
}

// lineDir is one of lineDirs.dirs.
type lineDir struct {
	path string
	// gone is set when nothing is there, so no move is followed from it.
	gone bool
	// above is set on a directory above the workspace root and the home that
	// only a .. led to (cd .. in a loop goes all the way up). Such a one may
	// be as large as /tmp, and of what it holds only the way down to those
	// two matters, so it isn't read (reachesBelow).
	above bool
}

// lineMove is where one directory change on the line leads: a path, or with
// glob set a pattern for one.
type lineMove struct {
	dir  string
	glob bool
}

func newLineDirs(cmds []shellops.Command, env PathEnv, stop *atomic.Bool) *lineDirs {
	env.globs = newGlobReader()
	env.globs.maxCost = maxLineCost
	l := &lineDirs{env: env, stop: stop, named: map[string]bool{}, real: map[string]string{}}
	moves, strays := lineMoves(cmds, env)
	l.strays = strays
	if len(moves) > maxLineMoves {
		l.over = true
		return l
	}
	l.followMoves(moves)
	return l
}

// lineMoves returns the directory changes cmds make: each directory the line
// reader placed a command in (a loop's items apart: Command.LoopItem), the
// operand of each cd, chdir and pushd, and the directory env, sudo and git are
// told to run in. One known only at run time is left out; strays is whether a
// cd, chdir or pushd had one.
func lineMoves(cmds []shellops.Command, env PathEnv) (out []lineMove, strays bool) {
	seen := map[lineMove]bool{}
	add := func(m lineMove) {
		if m.dir != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	for _, c := range cmds {
		if filepath.IsAbs(c.Dir) && !c.LoopItem {
			add(lineMove{dir: c.Dir})
		}
		if len(c.Argv) == 0 {
			continue
		}
		switch prog := filepath.Base(c.Argv[0]); prog {
		case "cd", "chdir", "pushd":
		case "env", "sudo", "git":
			for _, d := range dirOptions(prog, c.Argv) {
				add(lineMove{dir: d})
			}
			continue
		default:
			continue
		}
		last := len(c.Argv) - 1
		switch op := c.Argv[last]; {
		case last == 0:
			if c.Argv[0] != "pushd" {
				add(lineMove{dir: env.Home})
			}
		case !strings.Contains(op, shellops.NonLiteral):
			add(lineMove{dir: op})
		case last < len(c.Patterns) && c.Patterns[last] != "":
			if p, known := ExpandTilde(c.Patterns[last], env); known {
				add(lineMove{dir: closeBrackets(p), glob: true})
			}
		default:
			strays = true
		}
	}
	return out, strays
}

// onlyUp reports whether p, a cd's operand, is .. or a run of them.
func onlyUp(p string) bool {
	return HasDotDot(p) && !filepath.IsAbs(p) && strings.Trim(p, "./") == "" && !strings.Contains(p, "...")
}

// dirOptions returns the directories the options of argv, an env, sudo or git
// command, name for it to run in, in the spellings shellops reads.
func dirOptions(prog string, argv []string) []string {
	// The letter that names a directory, the letters that take no value, the
	// shortest prefix of --chdir, and the long options that take the next word.
	dir, none, long, values := "C", "i0v", "--c", " --unset "
	if prog == "sudo" {
		dir, none, long = "D", "AbEHiKknPSsB", "--ch"
		values = " --user --group --close-from --host --prompt --role --type --other-user --command-timeout "
	}
	var out []string
	for i := 1; i < len(argv); i++ {
		w, d, isNext, skip := argv[i], "", false, false
		name, val, eq := strings.Cut(w, "=")
		rest := strings.TrimLeft(strings.TrimPrefix(w, "-"), none)
		switch {
		case eq && !strings.HasPrefix(w, "-") && prog != "git": // a variable
		case !strings.HasPrefix(w, "-") || w == "--":
			return out
		case prog == "git":
			isNext, skip = w == "-C", gitValueOptions[w]
		case strings.HasPrefix(name, long) && strings.HasPrefix("--chdir", name):
			isNext, d = !eq, val
		case strings.HasPrefix(w, "--"):
			skip = strings.Contains(values, " "+w+" ")
		case strings.HasPrefix(rest, dir) && rest != dir:
			d = rest[1:]
		default:
			isNext, skip = rest == dir, len(rest) == 1
		}
		if isNext || skip {
			i++
		}
		if isNext && i < len(argv) {
			d = argv[i]
		}
		if d != "" && !strings.Contains(d, shellops.NonLiteral) {
			out = append(out, d)
		}
	}
	return out
}

// reaches reports whether w, a relative target with no known directory, is a
// gate-write in any directory the line could be in.
func (l *lineDirs) reaches(w shellops.WriteTarget) bool {
	w.Path, l.globOver = closeBrackets(w.Path), false
	return l.over || l.reachesByName(w) || l.reachesFrom(w)
}

func (l *lineDirs) reachesByName(w shellops.WriteTarget) bool {
	if w.Via == shellops.ViaInterpreterCode && !interpreterWordCounts(w.Path, PathEnv{}) {
		return false
	}
	cs := splitFold(filepath.Clean(w.Path))
	return globMayProtect(cs) || parallelMayBeNamed(cs)
}

func (l *lineDirs) reachesFrom(w shellops.WriteTarget) bool {
	for _, p := range climbs(w.Path, l.missing) {
		for _, d := range l.dirs {
			if l.stop.Load() {
				return false
			}
			if l.judged++; l.judged > maxLineJudged {
				l.over = true
				return true
			}
			w.Path, w.Dir = p, d.path
			if d.above {
				if l.reachesBelow(w) {
					return true
				}
				continue
			}
			if ops := ResolveWrites([]shellops.WriteTarget{w}, nil, l.env); len(ops) > 0 && !l.strayName(w) {
				l.globOver = ops[0].GlobOver
				return true
			}
		}
	}
	return false
}

// strayName reports whether w is a plain name in a .niwa directory the line
// can only have strayed into, and one that means nothing there: its first
// part isn't in the directory, whatever its case, and isn't one niwa keeps
// there (isNiwaFile).
// A directory that can't be read, or not within the bounds, counts as
// having it.
func (l *lineDirs) strayName(w shellops.WriteTarget) bool {
	if strings.ContainsAny(w.Path, `*?[\`) || HasDotDot(w.Path) || w.Name != "" || w.NameRel {
		return false
	}
	stray := false
	rootNiwa := l.resolve(filepath.Join(l.env.WorkspaceRoot, ".niwa"))
	for _, nd := range l.env.built.niwaDirs {
		rel, in := belowNiwa(nd, filepath.Join(l.resolve(w.Dir), w.Path))
		if !in {
			continue
		}
		if len(rel) == 0 || l.named[nd] || isNiwaFile(rel[0], l.resolve(nd) == rootNiwa) {
			return false
		}
		if _, ok, over := l.env.globs.readDir(nd); !ok || over || slices.Contains(l.env.globs.foldedNames(nd), rel[0]) {
			return false
		}
		stray = true
	}
	return stray
}

// belowNiwa returns the folded components of p below the .niwa directory nd,
// and whether p is nd or in it, what its worktrees and briefs hold left out.
func belowNiwa(nd, p string) ([]string, bool) {
	at, t := splitFold(nd), splitFold(p)
	if !within(t, at) || len(t) > len(at)+1 && openNiwaDir(t[len(at)]) {
		return nil, false
	}
	return t[len(at):], true
}

// resolve returns d with its links resolved, those above it where it isn't
// there.
func (l *lineDirs) resolve(d string) string {
	r, ok := l.real[d]
	if !ok {
		var err error
		if r, err = filepath.EvalSymlinks(d); err != nil {
			r = d
			if up := filepath.Dir(d); up != d {
				r = filepath.Join(l.resolve(up), filepath.Base(d))
			}
		}
		l.real[d] = r
	}
	return r
}

// nameNiwa marks in named the .niwa directory d is in, unless move led there
// from the directory from by straying up out of a worktree, or from was in it
// already and move has no .. in it.
func (l *lineDirs) nameNiwa(d, from, move string) {
	d, from = l.resolve(d), l.resolve(from)
	for _, nd := range l.env.built.niwaDirs {
		if _, in := belowNiwa(nd, d); !in {
			continue
		}
		at, t := splitFold(nd), splitFold(from)
		up := l.strays && onlyUp(move) && within(t, at) && len(t) > len(at) && openNiwaDir(t[len(at)])
		if _, in := belowNiwa(nd, from); !up && (!in || HasDotDot(move)) {
			l.named[nd] = true
		}
	}
}

// reachesBelow judges w in a directory above the workspace root and the home:
// as it is where its first component is a name, and otherwise with the name
// of each next directory down to those two that the component could match in
// its place. A ** is also read below the workspace root.
func (l *lineDirs) reachesBelow(w shellops.WriteTarget) bool {
	first, rest, more := strings.Cut(strings.TrimLeft(strings.TrimPrefix(w.Path, "./"), "/"), "/")
	paths := []string{w.Path}
	if hasGlob(first) {
		paths = nil
		for _, end := range []string{l.env.WorkspaceRoot, l.env.Home} {
			rel, err := filepath.Rel(w.Dir, end)
			if end == "" || err != nil {
				continue
			}
			name, _, _ := strings.Cut(rel, "/")
			if name == "." || name == ".." || !couldBe(foldKey(first), foldKey(name)) {
				continue
			}
			p := escapeGlob(name)
			if more {
				p += "/" + rest
			}
			paths = append(paths, p)
			if first == "**" && more && end == l.env.WorkspaceRoot {
				paths = append(paths, escapeGlob(rel)+"/**/"+rest)
			}
		}
	}
	for _, p := range paths {
		w.Path = p
		if len(ResolveWrites([]shellops.WriteTarget{w}, nil, l.env)) > 0 {
			return true
		}
	}
	return false
}

// isAbove reports whether d is above both the workspace root and the home.
func (l *lineDirs) isAbove(d string) bool {
	for _, end := range []string{l.env.WorkspaceRoot, l.env.Home} {
		rel, err := filepath.Rel(d, end)
		if end == "" || err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			return false
		}
	}
	return true
}

// climbs returns p and, where all is set, p with each run of its leading ..
// taken off. all is set where a directory the line could be in isn't there: no
// move is followed from it, and a .. from below it leads back to one that is.
func climbs(p string, all bool) []string {
	out := []string{p}
	if all {
		for rest, ok := strings.CutPrefix(p, "../"); ok; rest, ok = strings.CutPrefix(rest, "../") {
			out = append(out, rest)
		}
	}
	return out
}

// followMoves finds dirs: from the line's own directory, every directory each
// move leads to, and from each of those again, until no new one turns up. The
// line may make a directory that isn't there, so a write is judged in one too,
// but no move is followed from it: cd a in a loop would never end.
func (l *lineDirs) followMoves(moves []lineMove) {
	seen := map[string]bool{}
	climbed := false
	add := func(d string) {
		if !filepath.IsAbs(d) || seen[d] || l.over {
			return
		}
		seen[d] = true
		there := isDir(d, l.env)
		if !there {
			l.missing = true
		}
		if len(l.dirs) == maxLineDirs {
			l.over = true
			return
		}
		l.dirs = append(l.dirs, lineDir{path: d, gone: !there, above: climbed && l.isAbove(d)})
	}
	// from and move say which move led to the directory both is given, for
	// nameNiwa. They are empty for the line's own directory and a full path.
	from, move := "", ""
	// A .. after a link leads elsewhere by name than on disk: both count.
	both := func(d string) {
		if l.over {
			return
		}
		l.nameNiwa(filepath.Clean(d), from, move)
		add(filepath.Clean(d))
		if HasDotDot(d) {
			if r, err := filepath.EvalSymlinks(d); err == nil {
				l.nameNiwa(r, from, move)
				add(r)
			}
		}
	}
	both(l.env.Cwd)
	var rel []lineMove
	for _, m := range moves {
		switch {
		case !filepath.IsAbs(m.dir):
			rel = append(rel, m)
		case m.glob:
			l.matches(m.dir, "/", both)
		default:
			both(m.dir)
		}
	}
	for i := 0; i < len(l.dirs) && !l.over && !l.stop.Load(); i++ {
		if l.dirs[i].gone {
			continue
		}
		for _, m := range rel {
			for _, p := range climbs(m.dir, l.missing) {
				climbed = HasDotDot(p) || l.dirs[i].above
				from, move = l.dirs[i].path, p
				if m.glob {
					l.matches(p, l.dirs[i].path, both)
				} else {
					both(joinRaw(l.dirs[i].path, p))
				}
			}
		}
	}
}

// matches calls add for each directory pattern gives in dir.
func (l *lineDirs) matches(pattern, dir string, add func(string)) {
	found, over := expandGlobShared(pattern, dir, l.env.globs)
	if over {
		l.over = true
		return
	}
	for _, m := range found {
		if isDir(m, l.env) {
			add(m)
		}
	}
}

// escapeGlob puts a backslash before each glob character of a literal name.
func escapeGlob(s string) string {
	return strings.NewReplacer(`*`, `\*`, `?`, `\?`, `[`, `\[`, `\`, `\\`).Replace(s)
}

// closeBrackets spells p's bracket expressions as the matcher reads them. A [
// that no ] ends within its component is the character itself to the shell
// (.jobs[].name, a jq filter), and a ] that comes first in a bracket is one of
// its characters. The matcher fails on both, which counts as a match
// everywhere else, so each gets a backslash.
func closeBrackets(p string) string {
	cs := strings.Split(p, "/")
	for n, c := range cs {
		var b strings.Builder
		for i := 0; i < len(c); i++ {
			if c[i] == '\\' && i+1 < len(c) {
				b.WriteString(c[i : i+2])
				i++
				continue
			}
			if c[i] != '[' {
				b.WriteByte(c[i])
				continue
			}
			first := i + 1
			if first < len(c) && (c[first] == '!' || c[first] == '^') {
				first++
			}
			end := first
			if end < len(c) && c[end] == ']' {
				end++
			}
			for end < len(c) && c[end] != ']' {
				if c[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(c) {
				b.WriteString(`\[`)
				continue
			}
			b.WriteString(c[i:first])
			if c[first] == ']' {
				b.WriteByte('\\')
			}
			b.WriteString(c[first : end+1])
			i = end
		}
		cs[n] = b.String()
	}
	return strings.Join(cs, "/")
}

// parallelMayBeNamed is parallelNamed with each component one that could be
// the name asked for, so one that names nothing doesn't end the search.
func parallelMayBeNamed(cs []string) bool {
	last := len(cs) - 1
	for i, c := range cs {
		dir := i
		switch {
		case couldBe(c, fParallelRC) && i == last:
			return true
		case couldBe(c, fParallel):
			if i < last && isParallelWorkDir(cs[i+1]) {
				continue
			}
		case couldBe(c, fDotConfig) && i < last && couldBe(cs[i+1], fParallelDir):
			dir++
		default:
			continue
		}
		if !parallelMarker(cs, dir+1) {
			return true
		}
	}
	return false
}
