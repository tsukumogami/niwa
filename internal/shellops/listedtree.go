package shellops

import (
	"path"
	"strings"
)

// A listed script the line may have put somewhere without naming it: an
// archive extracted into a directory, another commit's files checked out, a
// directory copied, moved or linked. The file's text is then whatever came
// with it, so a run of a listed name below such a place is a written script
// (scriptWritten). Only listed names count: any other file there holds
// content that was already somewhere before the line ran, as a cp of a
// file already there does (ontoListed).

// noteListedTree records the directory p, from the scope's directory, as a
// place below which any listed name may now be another file. One whose
// directory the walker doesn't know makes a listed name anywhere count.
func (c *classifier) noteListedTree(p string, sc *scope) {
	if p == "" {
		return
	}
	abs := contentAbs(p, sc.dirOrEmpty())
	if abs == "" {
		c.listedAny = true
		return
	}
	if !c.grow(0, len(abs)) {
		return
	}
	if c.listedTrees == nil {
		c.listedTrees = map[string]bool{}
	}
	c.listedTrees[abs] = true
}

// listedTreeWritten reports a script path of a listed name at or below a
// directory noteListedTree recorded, or one a copy into a directory known
// only at run time may have put there (runTimeCopied). When the run's
// directory isn't known, any such directory is enough, as contentWritten
// matches by file name.
func (c *classifier) listedTreeWritten(p string, sc *scope) bool {
	base := path.Base(path.Clean(p))
	if !c.scripts[foldName(base)] {
		return false
	}
	if c.listedAny {
		return true
	}
	target := contentAbs(p, sc.dirOrEmpty())
	if c.runTimeCopied(base, target) {
		return true
	}
	if len(c.listedTrees) == 0 {
		return false
	}
	if target == "" || !c.grow(0, len(target)) {
		return true
	}
	for d := target; ; d = path.Dir(d) {
		if c.listedTrees[d] {
			return true
		}
		if d == "/" || d == "." {
			return false
		}
	}
}

// listedTreeByName reports a listed file name run from a directory known
// only at run time ("$D"/merge-exec.sh) when the line recorded any such
// directory, or put one in a directory known only at run time
// (intoRunTime).
func (c *classifier) listedTreeByName(base string) bool {
	return (c.listedAny || len(c.listedTrees) > 0) && c.scripts[foldName(base)] || c.runTimeCopied(base, "")
}

// runTimeCopy is a source intoRunTime recorded. any says it may bring a
// file of any listed name (a directory, or a word whose name the walker
// can't read); otherwise it lands as name, its folded file name. own is
// its path from the scope's directory, "" when that isn't known.
type runTimeCopy struct {
	any  bool
	name string
	own  string
}

// intoRunTime records a cp, install, mv, ln or rsync into a destination
// known only at run time ("$D", "$D"/) that may put a listed name there: a
// source that may be a directory (trees), or one of a listed file name, one
// whose name isn't known or a glob that may name one (runTimeCopied).
func (c *classifier) intoRunTime(sources []arg, trees bool, sc *scope) {
	for _, s := range sources {
		var r runTimeCopy
		switch {
		case s.procSubst || s.literal && (s.val == "/dev/stdin" || isFdPath(s.val)):
			continue
		case s.literal:
			r.name = foldName(path.Base(path.Clean(s.val)))
			r.own = contentAbs(s.val, sc.dirOrEmpty())
		case !s.glob && s.baseLit && s.base != "":
			r.name = foldName(s.base)
			r.own = s.pwdAbs
		case s.glob && !trees && !c.globCouldBeScript(s.pattern()):
			continue
		default:
			r.any = true
		}
		r.any = r.any || trees
		if !r.any && !c.scripts[r.name] || !c.grow(0, len(r.own)) {
			continue
		}
		c.runTimeCopies = append(c.runTimeCopies, r)
	}
}

// runTimeCopied reports a copy into a directory known only at run time that
// may have put a listed file named base at target, the run's path from the
// scope's directory: that directory may be target's own ("." or the listed
// name itself). A copy of target itself doesn't count (cp merge-exec.sh
// "$D"/ copies the script away, and a run of merge-exec.sh after it is a
// plain run), unless target isn't known, as for a run through a directory
// known only at run time or after a cd the walker can't follow.
func (c *classifier) runTimeCopied(base, target string) bool {
	name := foldName(base)
	if !c.scripts[name] {
		return false
	}
	for _, r := range c.runTimeCopies {
		if (r.any || r.name == name) && (target == "" || r.own != target) {
			return true
		}
	}
	return false
}

// intoListed records what a cp, install, mv, ln or rsync of sources into
// the literal destination dest may put under a listed name, where dest may
// be a directory. A source of a listed file name lands as that name in it
// (cp /tmp/x/merge-exec.sh .). A source that may be a directory (trees: a
// recursive copy, any mv or ln) puts its whole tree there, at its own name
// or, when it is the only source and dest may be a new name, at dest. A
// source whose name isn't known, or a glob, may be either, so dest's whole
// tree counts. slash is rsync's reading of a source ending in /, which puts
// its contents in dest itself. A destination that is the listed name
// itself is ontoListed's.
func (c *classifier) intoListed(sources []arg, dest string, trees, slash bool, sc *scope, via string) {
	if dest == "" {
		return
	}
	newName := len(sources) == 1 && !strings.HasSuffix(dest, "/") && !strings.HasSuffix(dest, "/.") && dest != "." && dest != ".."
	for _, s := range sources {
		var b string
		switch {
		case s.procSubst || s.literal && (s.val == "/dev/stdin" || isFdPath(s.val)):
			continue
		case s.literal && slash && strings.HasSuffix(s.val, "/"):
			if trees {
				c.noteListedTree(dest, sc)
			}
			continue
		case s.literal:
			b = path.Base(path.Clean(s.val))
		case !s.glob && s.baseLit && s.base != "":
			b = s.base
		case s.glob && !trees && !c.globCouldBeScript(s.pattern()):
			continue
		default:
			c.noteListedTree(dest, sc)
			continue
		}
		if c.scripts[foldName(b)] {
			c.noteContent(path.Join(dest, b), sc, via)
		}
		if trees {
			c.noteListedTree(path.Join(dest, b), sc)
			if newName {
				c.noteListedTree(dest, sc)
			}
		}
	}
}

// copiesTrees reports a cp or rsync that copies directories (-r, -R, -a,
// --recursive, --archive), or a word that may be such an option. mv and ln
// always may: they move or link a directory as they do a file.
func copiesTrees(base string, rest []arg) bool {
	if base == "mv" || base == "ln" {
		return true
	}
	for _, a := range rest {
		if !a.literal {
			if mayBeOption(a) {
				return true
			}
			continue
		}
		switch {
		case a.val == "--":
			return false
		case strings.HasPrefix(a.val, "--"):
			name, _, _ := strings.Cut(a.val, "=")
			if len(name) >= 5 && (strings.HasPrefix("--recursive", name) || strings.HasPrefix("--archive", name)) {
				return true
			}
		case strings.HasPrefix(a.val, "-"):
			if strings.ContainsAny(a.val[1:], "rRa") {
				return true
			}
		}
	}
	return false
}

// rsyncRelative reports an rsync that keeps each source's path below the
// destination (-R, --relative), or a word that may be that option.
func rsyncRelative(rest []arg) bool {
	for _, a := range rest {
		switch {
		case !a.literal:
			if mayBeOption(a) {
				return true
			}
		case a.val == "--":
			return false
		case strings.HasPrefix(a.val, "--"):
			if name, _, _ := strings.Cut(a.val, "="); len(name) >= 5 && strings.HasPrefix("--relative", name) {
				return true
			}
		case strings.HasPrefix(a.val, "-"):
			if strings.ContainsRune(a.val[1:], 'R') {
				return true
			}
		}
	}
	return false
}

// mayBeOption reports a word the walker can't read that may expand to one
// of the options copiesTrees and rsyncRelative look for: anything but a
// glob of literal text that doesn't start with -, which expands to names
// it matches or to itself, or a word ending in / that stays one word
// ("$D"/), since / is no option letter and none of those options takes a
// value. An unquoted $D/ may split: D='-r /tmp/e' makes it two words.
func mayBeOption(a arg) bool {
	if a.oneField && strings.HasSuffix(a.val, "/") {
		return false
	}
	return !a.glob || strings.Contains(a.val, NonLiteral) || strings.HasPrefix(a.val, "-")
}

// extractors are the archive programs whose extraction extractWrites reads.
var extractors = map[string]string{"tar": "tar", "gtar": "tar", "bsdtar": "tar", "unzip": "unzip"}

// extractWrites records an extraction's directory (noteListedTree): tar -x
// and unzip put each member under it, by any name the archive holds, and
// neither lets a member out of it unless told to (tar -P, unzip -:). The
// member list isn't read: a member may be a directory. An extraction into
// more than one directory, one the walker can't read, or one whose members
// may leave it makes a listed name anywhere count.
func (c *classifier) extractWrites(kind string, rest []arg, sc *scope) {
	var extract, unsure bool
	var dirs []arg
	if kind == "tar" {
		extract, unsure, dirs = tarExtract(rest)
	} else {
		extract, unsure, dirs = unzipExtract(rest)
	}
	switch {
	case !extract:
	case unsure || len(dirs) > 1:
		c.listedAny = true
	case len(dirs) == 0:
		c.noteListedTree(".", sc)
	case !dirs[0].literal || dirs[0].val == "":
		c.listedAny = true
	default:
		c.noteListedTree(dirs[0].val, sc)
	}
}

// tarValueLetters are tar's short options that take a value, the rest of
// the cluster or the next word, and, in the old-style key (tar xf a.tar),
// the next word in turn.
const tarValueLetters = "bCfFgHIKLNTVX"

// tarExtract reads tar's words for whether it extracts, the directories
// it changes to (-C, --directory, --cd), and whether a member may land
// outside them (-P, --absolute-names) or a word the walker can't read may
// be any option.
func tarExtract(rest []arg) (extract, unsure bool, dirs []arg) {
	value := func(i *int, attached string, lit bool) arg {
		if attached != "" {
			return arg{val: attached, literal: lit}
		}
		if *i+1 < len(rest) {
			*i++
			return rest[*i]
		}
		return arg{}
	}
	start := 0
	if len(rest) > 0 && rest[0].literal && !strings.HasPrefix(rest[0].val, "-") {
		// The old-style key: its letters' values are the next words.
		i := 0
		for _, l := range rest[0].val {
			switch {
			case l == 'x':
				extract = true
			case l == 'P':
				unsure = true
			case strings.ContainsRune(tarValueLetters, l):
				v := value(&i, "", true)
				if l == 'C' {
					dirs = append(dirs, v)
				}
			}
		}
		start = i + 1
	} else if len(rest) > 0 && !rest[0].literal {
		extract, unsure = true, true
	}
	ended := false
	for i := start; i < len(rest); i++ {
		a := rest[i]
		v := a.val
		switch {
		case !a.literal:
			// An operand the walker can't read may be any option.
			unsure = true
		case ended || !strings.HasPrefix(v, "-") || v == "-":
		case v == "--":
			ended = true
		case strings.HasPrefix(v, "--"):
			name, val, attached := strings.Cut(v, "=")
			switch {
			case len(name) >= 5 && strings.HasPrefix("--extract", name), name == "--get":
				extract = true
			case len(name) >= 5 && strings.HasPrefix("--absolute-names", name):
				unsure = true
			case len(name) >= 5 && strings.HasPrefix("--directory", name), name == "--cd":
				if attached {
					dirs = append(dirs, arg{val: val, literal: true})
				} else {
					dirs = append(dirs, value(&i, "", true))
				}
			case !attached && tarLongValue[name]:
				i++
			}
		default:
		letters:
			for k := 1; k < len(v); k++ {
				switch l := v[k]; {
				case l == 'x':
					extract = true
				case l == 'P':
					unsure = true
				case strings.IndexByte(tarValueLetters, l) >= 0:
					val := value(&i, v[k+1:], true)
					if l == 'C' {
						dirs = append(dirs, val)
					}
					break letters
				}
			}
		}
	}
	return extract, unsure && extract, dirs
}

// tarLongValue are tar's long options that take the next word as their
// value when it isn't attached with =.
var tarLongValue = map[string]bool{
	"--file": true, "--files-from": true, "--exclude-from": true, "--exclude": true, "--format": true,
	"--group": true, "--owner": true, "--mode": true, "--mtime": true, "--newer": true, "--after-date": true,
	"--label": true, "--tape-length": true, "--info-script": true, "--new-volume-script": true,
	"--to-command": true, "--use-compress-program": true, "--checkpoint-action": true, "--record-size": true,
	"--blocking-factor": true, "--transform": true, "--xform": true, "--strip-components": true,
	"--suffix": true, "--listed-incremental": true, "--starting-file": true, "--volno-file": true,
	"--rsh-command": true, "--index-file": true, "--options": true,
}

// unzipListing are unzip's options that list, test or print an archive's
// members rather than extract them.
const unzipListing = "ltvZzcp"

// unzipExtract reads unzip's words, in any order, for whether it extracts,
// the directory it extracts into (-d), and whether a member may land
// outside it (-:, which keeps ../) or a word the walker can't read may be
// any option.
func unzipExtract(rest []arg) (extract, unsure bool, dirs []arg) {
	extract = true
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		v := a.val
		if !a.literal {
			unsure = true
			continue
		}
		if !strings.HasPrefix(v, "-") || v == "-" || v == "--" {
			continue
		}
	letters:
		for k := 1; k < len(v); k++ {
			switch l := v[k]; {
			case strings.IndexByte(unzipListing, l) >= 0:
				extract = false
			case l == ':':
				unsure = true
			case l == 'd' || l == 'P':
				var val arg
				if k+1 < len(v) {
					val = arg{val: v[k+1:], literal: true}
				} else if i+1 < len(rest) {
					i++
					val = rest[i]
				}
				if l == 'd' {
					dirs = append(dirs, val)
				}
				break letters
			}
		}
	}
	return extract, unsure && extract, dirs
}

// gitPathWrites records the paths git checkout and git restore write from
// another commit or the index (noteListedTree): each may be a directory,
// so any listed name below it counts. A path git matches as a pattern (a
// glob character or a leading :) or reads from a file
// (--pathspec-from-file) makes a listed name anywhere count. restore with
// --staged and no --worktree writes the index only. A checkout's words
// before -- name the branch or commit, as does its first word with no --
// when more follow (a word the walker can't read among them), or a lone
// word that is neither a listed name nor a word no ref can be (., d/, ./d).
// A restore's words are all paths. Switching branches, which rewrites every file the branches differ
// in, isn't read here.
func (c *classifier) gitPathWrites(name string, args []arg, sc *scope) {
	// notRef reports a word git's ref-name rules forbid and no revision
	// syntax takes: ., .., one ending in /, or one starting with ./, ../
	// or /. git checkout reads such a word alone as a path.
	notRef := func(v string) bool {
		return v == "." || v == ".." || strings.HasSuffix(v, "/") ||
			strings.HasPrefix(v, "./") || strings.HasPrefix(v, "../") || strings.HasPrefix(v, "/")
	}
	valued := map[string]bool{"-b": true, "-B": true, "--orphan": true, "--conflict": true}
	if name == "restore" {
		valued = map[string]bool{"-s": true, "--source": true, "--conflict": true}
	}
	staged, worktree := false, false
	var paths, before []arg
	ended := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		v := a.val
		switch {
		case !a.literal:
			if ended || name == "restore" {
				paths = append(paths, a)
			} else if name == "checkout" {
				before = append(before, a)
			}
		case ended:
			paths = append(paths, a)
		case !strings.HasPrefix(v, "-") || v == "-":
			if name == "checkout" {
				before = append(before, a)
			} else {
				paths = append(paths, a)
			}
		case v == "--":
			ended = true
		case strings.HasPrefix(v, "--pathspec-from-file"):
			c.listedAny = true
		case v == "--staged":
			staged = true
		case v == "--worktree":
			worktree = true
		case strings.HasPrefix(v, "--"):
			if n, _, attached := strings.Cut(v, "="); !attached && valued[n] {
				i++
			}
		default:
			if valued[v] {
				i++
				continue
			}
			if name == "restore" && v[1] != 's' {
				// A cluster of flags (-SW); -s takes the rest of the
				// word as its value.
				staged = staged || strings.ContainsRune(v[1:], 'S')
				worktree = worktree || strings.ContainsRune(v[1:], 'W')
			}
		}
	}
	if name == "restore" && staged && !worktree {
		return
	}
	// git checkout's words before -- name a branch or commit, then paths.
	// With a --, every one before it is the branch or commit. Without, the
	// first is when more follow, and a lone word is a branch unless it is
	// a listed name or a word no ref can be (notRef): a branch switch
	// isn't read as a write here.
	switch {
	case ended:
	case len(before) > 1:
		paths = append(before[1:], paths...)
	case len(before) == 1 && before[0].literal && (notRef(before[0].val) || c.scripts[foldName(path.Base(before[0].val))]):
		paths = append(before, paths...)
	}
	for _, p := range paths {
		switch {
		case p.literal && !strings.HasPrefix(p.val, ":") && !strings.ContainsAny(p.val, "*?["):
			c.noteListedTree(p.val, sc)
		case !p.literal && !p.glob && p.baseLit && p.base != "":
			if c.scripts[foldName(p.base)] {
				c.listedAny = true
			}
		default:
			c.listedAny = true
		}
	}
}
