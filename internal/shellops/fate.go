package shellops

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

// findTakesAll are the words of a find's expression that leave out nothing of
// what it finds. Those that take a value are read apart: of them only
// -mindepth and -maxdepth are such, since with an rm -r even a find that looks
// at one level takes all below it.
var findTakesAll = opts("-delete", "-depth", "-d", "-xdev", "-x", "-mount", "-print", "-print0", "-ls", "-true", "-noleaf", "-warn", "-nowarn", "-follow", "-o", "-or", "-a", "-and", ",", "(", ")")

// takesFolders reports whether rm, given the words rest, may take folders with
// all they hold: it has -r, -R or --recursive, or a word known only at run
// time that may be one. A glob isn't read as one.
func takesFolders(rest []arg) bool {
	for _, a := range rest {
		if !a.literal && !a.glob || a.literal && isRecursive(a.val) {
			return true
		}
	}
	return false
}

func isRecursive(word string) bool {
	if strings.HasPrefix(word, "--") {
		return len(word) > 2 && strings.HasPrefix("--recursive", word)
	}
	return strings.HasPrefix(word, "-") && strings.ContainsAny(word, "rR")
}

// moveDest returns the place an mv with the words rest puts what it moves, or
// "" when that is known only at run time, and the places in rest of what it
// moves. It reads them as GNU does (gnuOperands): a BSD mv has no option that
// names the place, and takes none after an operand.
func moveDest(rest []arg) (to string, from []int) {
	from, dir := gnuOperands("mv", rest)
	if dir == nil {
		if len(from) < 2 {
			return "", nil
		}
		dir, from = &rest[from[len(from)-1]], from[:len(from)-1]
	}
	if !dir.literal {
		return "", from
	}
	return dir.val, from
}

// FateOf returns the Fate of the word at i of argv, a command's words with
// NonLiteral in each one known only at run time (Command.Argv). patterns has
// the pattern of each glob among them, "" for any other word.
func FateOf(argv, patterns []string, i int) Fate {
	if len(argv) == 0 || i <= 0 || i >= len(argv) {
		return Fate{}
	}
	base := foldName(path.Base(argv[0]))
	if name, ok := gnuWriterNames[base]; ok {
		base = name
	}
	switch base {
	case "rm":
		for k, w := range argv {
			glob := k < len(patterns) && patterns[k] != ""
			if k > 0 && !glob && (isRecursive(w) || strings.HasPrefix(w, NonLiteral)) {
				return Fate{Deleted: true}
			}
		}
	case "mv":
		rest := make([]arg, 0, len(argv))
		for _, w := range argv[1:] {
			rest = append(rest, arg{val: w, literal: !strings.Contains(w, NonLiteral)})
		}
		if to, from := moveDest(rest); slices.Contains(from, i-1) {
			return Fate{MovedTo: to}
		}
	}
	return Fate{}
}

// gone returns the targets with a Fate, each once.
func (c *classifier) gone() []WriteTarget {
	var out []WriteTarget
	for _, ws := range [][]WriteTarget{c.writes, c.redirectGlobs} {
		for _, w := range ws {
			if w.Fate != (Fate{}) {
				out = append(out, w)
			}
		}
	}
	return dedupe(out, func(x WriteTarget) string {
		return x.Path + "|" + x.Dir + "|" + x.NameIn + "|" + x.Name + "|" + strconv.FormatBool(x.NameRel) + "|" + strconv.FormatBool(x.Fate.Deleted) + "|" + x.Fate.MovedTo
	})
}

// and joins what two commands do with one target.
func (f Fate) and(g Fate) Fate {
	if f.MovedTo == "" {
		f.MovedTo = g.MovedTo
	}
	f.Deleted = f.Deleted || g.Deleted
	return f
}

// distinct returns the targets of ws that differ in more than their Fate, each
// with all that becomes of it, so a Fate adds nothing to what a loop counts.
func distinct(ws []WriteTarget) []WriteTarget {
	at := map[WriteTarget]int{}
	var out []WriteTarget
	for _, w := range ws {
		key := w
		key.Fate = Fate{}
		i, ok := at[key]
		if !ok {
			at[key] = len(out)
			out = append(out, w)
			continue
		}
		out[i].Fate = out[i].Fate.and(w.Fate)
	}
	return out
}

// matchFate returns what becomes of the matched name itself in ws, the targets
// of a probe: rm -r "$f" deletes it, and rm -r "$f"/x doesn't.
func matchFate(ws []WriteTarget) Fate {
	var out Fate
	for _, w := range ws {
		if strings.TrimRight(w.Path, "/") == findMatch && w.NameIn == "" {
			out = out.and(w.Fate)
		}
	}
	return out
}

// withoutFate returns ws with no Fate, which would make two of one target.
func withoutFate(ws []WriteTarget) []WriteTarget {
	out := make([]WriteTarget, len(ws))
	for i, w := range ws {
		w.Fate = Fate{}
		out[i] = w
	}
	return out
}
