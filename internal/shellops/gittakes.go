package shellops

import (
	"path"
	"slices"
	"strings"
)

// Take is what one git clean or git stash takes away with the files git
// ignores: everything below Path, as git reads it (a folder or file, a
// pattern, or a form starting with a colon).
type Take struct {
	Path string
	// Dir is the directory git runs in, or "" where the reader doesn't know
	// it. Rel then holds the git -C directories from there on, if any.
	Dir, Rel string
	Via      string
	// Top: from the repository's top folder, wherever in it git runs.
	Top bool
	// Nested: repositories inside the folder go too (git clean -ff).
	Nested bool
	// Lost: Dir is unknown because a git -C is known only at run time.
	Lost bool
	// InItem: Rel leads from the directory a loop runs in through the loop's
	// item, by a cd or a git -C to it. It may start with a folder or a ..
	// before the item.
	InItem bool
}

// takesPass is what ClassifyTakes' reading notes beside the targets: seen,
// that the line runs such a command, and over, that a limit ended part of
// the reading.
type takesPass struct{ seen, over bool }

// takeMark starts the Path of a target ClassifyTakes' reading records, and
// parts what it packs into Path and Via (packTake). No path holds it.
const takeMark = "\x03"

// takeInItem is Take.InItem among the flags packTake puts in Via.
const takeInItem = "i"

// ClassifyTakes returns what the git clean -x and git stash --all commands of
// a line take away. It is a reading of its own, so Classify's answer and its
// limits are the same with such a command on the line as without. The targets
// go through the reading as write targets, which fills them in for a loop's
// items and a call's words, and nothing else of that reading is returned. over
// says a limit ended the reading, or that of a loop, on a line with such a
// command: some may be missing. unread is Unread of the reading: then none is
// returned, and over says that the reading came to such a command, or that a
// limit ended its reading of a loop, whether or not the line has one.
func ClassifyTakes(cmd string, opts Options) (takes []Take, over, unread bool) {
	opts.takes = &takesPass{}
	res := Classify(cmd, opts)
	if Unread(res) {
		return nil, opts.takes.seen || opts.takes.over, true
	}
	had := map[Take]bool{}
	for _, w := range res.Writes {
		if t, ok := unpackTake(w); ok && !had[t] {
			had[t] = true
			takes = append(takes, t)
		}
	}
	stopped := slices.ContainsFunc(res.Operations, func(o Operation) bool {
		return o.Kind == Unresolved && (o.Reason == ReasonLimit || o.Reason == ReasonUnparseable)
	})
	return takes, opts.takes.seen && (opts.takes.over || stopped), false
}

// Unread reports whether res is all Classify returns when its reading panics,
// or for a text that doesn't parse. Only the second is the same in every
// reading of the text. A text inside the line that doesn't parse isn't one: the
// command that runs it is in res.
func Unread(res Result) bool {
	return len(res.Commands) == 0 && len(res.Operations) == 1 &&
		res.Operations[0].Kind == Unresolved && res.Operations[0].Reason == ReasonUnparseable
}

// MayTakeIgnored reports whether argv may run a git clean or git stash that
// takes ignored files along, by its words alone. It is for a line whose
// ClassifyTakes reading ended before it came to the command.
func MayTakeIgnored(argv []string, opts Options) bool {
	if !slices.Contains(argv, "clean") && !slices.Contains(argv, "stash") {
		return false
	}
	git := slices.IndexFunc(argv, func(w string) bool { return IsGit(w, opts) })
	if git < 0 {
		return false
	}
	name := ""
	for _, w := range argv[git+1:] {
		short := strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--")
		switch {
		case w == "clean" || w == "stash":
			name = w
		case name == "clean" && short && strings.ContainsAny(w, "xX"),
			name == "stash" && (short && strings.Contains(w, "a") || strings.HasPrefix(w, "--a")):
			return true
		}
	}
	return false
}

// IsGit reports whether ClassifyTakes' reading looks at what a command that
// starts with word takes away: word names git in any case, or is another name
// of the same file (Options.Identify), a shared one included, that the reading
// doesn't know as a program of its own.
func IsGit(word string, opts Options) bool {
	base := foldName(path.Base(word))
	if base == "git" {
		return true
	}
	listed := func(name string) bool { return foldName(name) == base }
	if opts.Identify == nil || (&classifier{}).known(base) || slices.ContainsFunc(opts.ReadOnly, listed) || slices.ContainsFunc(opts.Scripts, listed) {
		return false
	}
	tool, _ := opts.Identify(word)
	return tool == "git"
}

// packTake returns t as a write target: the reading fills in and carries on a
// target's Path, Dir and Via, and takeMark keeps this one apart from others.
func packTake(t Take) WriteTarget {
	flags := ""
	for _, f := range []struct {
		on   bool
		name string
	}{{t.Top, "t"}, {t.Nested, "n"}, {t.Lost, "l"}} {
		if f.on {
			flags += f.name
		}
	}
	return WriteTarget{Path: takeMark + t.Rel + takeMark + t.Path, Dir: t.Dir, Via: t.Via + takeMark + flags}
}

// unpackTake returns the Take w holds. One with a name in place of its path
// came from a loop over a glob, whose folders aren't looked at.
func unpackTake(w WriteTarget) (Take, bool) {
	p, ok := strings.CutPrefix(w.Path, takeMark)
	rel, p, cut := strings.Cut(p, takeMark)
	via, flags, _ := strings.Cut(w.Via, takeMark)
	if !ok || !cut || w.NameIn != "" || strings.Contains(w.Path+w.Dir, NonLiteral) {
		return Take{}, false
	}
	return Take{Path: p, Dir: w.Dir, Rel: rel, Via: via, Top: strings.Contains(flags, "t"),
		Nested: strings.Contains(flags, "n"), Lost: strings.Contains(flags, "l"), InItem: strings.Contains(flags, takeInItem)}, true
}

// onlyTakes returns those of ws that packTake made.
func onlyTakes(ws []WriteTarget) []WriteTarget {
	return slices.DeleteFunc(slices.Clone(ws), func(w WriteTarget) bool { return !strings.HasPrefix(w.Path, takeMark) })
}

// takesOver notes that a limit ended part of ClassifyTakes' reading.
func (c *classifier) takesOver() {
	if c.opts.takes != nil {
		c.opts.takes.over = true
	}
}

// takesWords returns git's words with $PWD and $HOME filled in where the
// reader knows them (noteFilled), in ClassifyTakes' reading only.
func (c *classifier) takesWords(rest []arg) []arg {
	if c.opts.takes == nil {
		return rest
	}
	rest = slices.Clone(rest)
	for i, a := range rest {
		if a.filled != "" {
			rest[i] = arg{val: a.filled, literal: true}
		}
	}
	return rest
}

// takesDir is where git's -C options lead from a directory the reader
// doesn't know: rel from there, or lost when one is known only at run time.
type takesDir struct {
	rel  string
	lost bool
}

// takesMove follows the operand of a git -C, which inv.dir has followed.
func (c *classifier) takesMove(inv *gitInvocation, to arg) {
	switch {
	case c.opts.takes == nil:
	case inv.dir.dirKnown:
		inv.takes = takesDir{}
	case !to.literal:
		inv.takes.lost = true
	default:
		inv.takes.rel = path.Join(inv.takes.rel, to.val)
	}
}

// gitTakes records what the git command name takes away (addTakes).
func (c *classifier) gitTakes(name string, args []arg, inv *gitInvocation, via string) {
	switch name {
	case "clean":
		c.gitClean(args, inv, via)
	case "stash":
		c.gitStash(args, inv, via)
	}
}

// gitClean records what git clean removes when it takes ignored files along
// (-x or -X): each path it names, or the folder it runs in. It counts with or
// without -f, which clean.requireForce can make needless, and not in a dry
// run. -e lifts nothing: which files it spares is git's to say. A path known
// only at run time is left out, as git rm's is.
func (c *classifier) gitClean(args []arg, inv *gitInvocation, via string) {
	var paths []arg
	ignored, dry, options := false, false, true
	force := 0
	for j := 0; j < len(args); j++ {
		a := args[j]
		switch v := a.val; {
		case !options || !a.literal || v == "-" || !strings.HasPrefix(v, "-"):
			paths = append(paths, a)
		case v == "--" || v == "--end-of-options":
			options = false
		case strings.HasPrefix(v, "--"):
			switch {
			case longOption(v, "--dry-run", 3):
				dry = true
			case longOption(v, "--no-dry-run", 6):
				dry = false
			case longOption(v, "--force", 3):
				force++
			case longOption(v, "--exclude", 3):
				j++
			}
		default:
		cluster:
			for k, r := range v[1:] {
				switch r {
				case 'x', 'X':
					ignored = true
				case 'n':
					dry = true
				case 'f':
					force++
				case 'e':
					// Its pattern is the rest of the word, or the next one.
					if k == len(v)-2 {
						j++
					}
					break cluster
				}
			}
		}
	}
	if ignored && !dry {
		c.addTakes(paths, Take{Nested: force > 1}, inv, via)
	}
}

// gitStash records what git stash takes away with --all (-a), which sets
// ignored files aside too: each path push names, or everything from the
// repository's top folder down.
func (c *classifier) gitStash(args []arg, inv *gitInvocation, via string) {
	save := false
	if len(args) > 0 && args[0].literal && !strings.HasPrefix(args[0].val, "-") {
		if save = args[0].val == "save"; !save && args[0].val != "push" {
			return
		}
		args = args[1:]
	}
	var paths []arg
	all, options := false, true
	for j := 0; j < len(args); j++ {
		a := args[j]
		switch v := a.val; {
		case !options || !a.literal || v == "-" || !strings.HasPrefix(v, "-"):
			paths = append(paths, a)
		case v == "--" || v == "--end-of-options":
			options = false
		case strings.HasPrefix(v, "--"):
			switch {
			case longOption(v, "--all", 3):
				all = true
			case longOption(v, "--message", 3):
				j++
			case strings.HasPrefix(v, "--pathspec-from-file"):
				// The file's paths aren't known here.
				paths = append(paths, arg{val: NonLiteral})
				if !strings.Contains(v, "=") {
					j++
				}
			}
		default:
		cluster:
			for k, r := range v[1:] {
				switch r {
				case 'a':
					all = true
				case 'm':
					// Its message is the rest of the word, or the next one.
					if k == len(v)-2 {
						j++
					}
					break cluster
				}
			}
		}
	}
	if save {
		paths = nil // the words are the stash's message
	}
	if all {
		c.addTakes(paths, Take{Top: len(paths) == 0}, inv, via)
	}
}

// longOption reports whether v is the long option name or a shorter form of
// it with at least least characters, which git accepts where no other option
// starts the same way.
func longOption(v, name string, least int) bool {
	return len(v) >= least && strings.HasPrefix(name, v)
}

// addTakes records paths, or the whole folder where there are none, as what
// a git command run in inv's directory takes away. A path the shell expands
// is kept as a pattern in the folder before its first special character. The
// line's limits count the command in every reading; what it takes is recorded
// in ClassifyTakes' only.
func (c *classifier) addTakes(paths []arg, t Take, inv *gitInvocation, via string) {
	c.opts.limits.noteTakes()
	if c.opts.takes == nil {
		return
	}
	c.opts.takes.seen = true
	t.Rel, t.Lost, t.Via = inv.takes.rel, inv.takes.lost, via
	var specs []string
	for _, p := range paths {
		switch {
		case p.literal && p.val != "":
			specs = append(specs, p.val)
		case p.glob && !p.tilde && !strings.Contains(p.val, NonLiteral):
			pat := p.pattern()
			if i := strings.IndexAny(pat, "*?[{(^~#<"); i >= 0 {
				pat = pat[:i] + "*"
			}
			specs = append(specs, pat)
		}
	}
	if len(paths) == 0 {
		specs = []string{"."}
	}
	sc := inv.dir
	dirs := []string{sc.dirOrEmpty()}
	if phys, ok := c.physDirs[dirs[0]]; ok && dirs[0] != "" {
		dirs = append(dirs, phys)
	}
	if !sc.dirKnown && sc.homeAt != "" {
		dirs = append(dirs, sc.homeAt)
	}
	for _, s := range specs {
		for _, d := range dirs {
			t.Path, t.Dir = s, d
			c.writes = push(c.writes, packTake(t))
		}
	}
}
