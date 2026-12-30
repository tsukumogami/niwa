package gate

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// maxPatternWords bounds the distinct pattern words one line's expansion
// reads, a word counted once for each directory it is read in. Past it the
// line is unresolved with ReasonLimit, as a glob write past its bounds is a
// write.
const maxPatternWords = 64

// maxPatternCost bounds the work of all of one line's pattern words
// together (globReader.cost): 20,000 names tested by short patterns, such
// as 64 words over a directory of 300 entries or two over one of 9,000.
// Each directory opened costs globOpenCost of it, so about 200 directories
// at most, and a test of a long name by a long pattern costs its matching
// work (chargeMatch), so about 70 tests of a 253-byte name by a 250-byte
// piece after a star. patternwords_cost_test.go checks each of those by its
// count, not its time: the cost of each case is asserted exactly, a line past
// the budget is unresolved, and no line's cost passes maxPatternCost by more
// than one directory's scan, which MaxGlobEntries bounds. Its timings are a
// loose bound only, a quarter of the gate's 1.5 s watchdog, that holds under
// -race too. Their directories are read once each, and the entries read across
// the line count against MaxGlobEntries; each pattern's matches count
// against MaxGlobMatches. Past any of them the line is unresolved with
// ReasonLimit.
const maxPatternCost = 20000

// ClassifyLine classifies a command line as shellops.Classify does, and
// then reads the words that are globs only through zsh's EXTENDED_GLOB
// operators (shellops.Result.PatternWords) against the filesystem. A word
// that matches no file is the literal word the first reading gave: zsh runs
// it as typed or runs nothing. One that matches is the names it matched, so
// the line is classified again with those names in its place
// (shellops.Options.Matches), and the two readings are joined: with the
// option off zsh runs the literal word, with it on the names. A file that
// appears between this read and the shell's own expansion is out of reach,
// as it is for a glob write. A glob as a cd, chdir or pushd operand is
// listed too: the first reading doesn't know where cd went, and the second
// follows it into the one directory the glob matched.
func ClassifyLine(text string, opts shellops.Options) shellops.Result {
	res := shellops.Classify(text, opts)
	if len(res.PatternWords) == 0 {
		return res
	}
	matches, over := ResolvePatternWords(res.PatternWords)
	if over {
		res.Operations = append(res.Operations, shellops.Operation{Kind: shellops.Unresolved, CouldBe: catalogOf(opts), Reason: shellops.ReasonLimit})
		res.RemovalByName = false
		notByName(res.Writes)
		return res
	}
	if len(matches) == 0 {
		return res
	}
	opts.Matches = matches
	again := shellops.Classify(text, opts)
	res.Operations = append(res.Operations, again.Operations...)
	res.Commands = append(res.Commands, again.Commands...)
	res.Reads = append(res.Reads, again.Reads...)
	res.Writes = append(res.Writes, again.Writes...)
	res.Gone = append(res.Gone, again.Gone...)
	res.Refs = append(res.Refs, again.Refs...)
	res.RedirectGlobs = append(res.RedirectGlobs, again.RedirectGlobs...)
	// A removal is by name only when both readings say so: the matched
	// names may set PATH or name another rm.
	res.RemovalByName = res.RemovalByName && again.RemovalByName
	if !res.RemovalByName {
		notByName(res.Writes)
	}
	return res
}

// notByName marks none of ws as a removal compared by name, as
// shellops.Classify does for a line whose RemovalByName is false: the
// first reading may have marked its literal removals before the joined
// line lost it.
func notByName(ws []shellops.WriteTarget) {
	for i := range ws {
		ws[i].Removes = false
	}
}

// ResolvePatternWords expands each pattern word's pattern in its directory
// and returns the names that exist for those that match one, written as
// the word was: relative to the directory for a relative pattern. over is
// set past maxPatternWords words, or when the expansions run past the glob
// bounds or past maxPatternCost between them; the matches are then nil.
func ResolvePatternWords(ws []shellops.PatternWord) (matches map[shellops.PatternWord][]string, over bool) {
	matches, over, _ = resolvePatternWords(ws)
	return matches, over
}

// resolvePatternWords is ResolvePatternWords, with the cost the line's
// expansions came to (globReader.cost).
func resolvePatternWords(ws []shellops.PatternWord) (matches map[shellops.PatternWord][]string, over bool, cost int) {
	if len(ws) > maxPatternWords {
		return nil, true, 0
	}
	g := newGlobReader()
	g.maxCost = maxPatternCost
	for _, w := range ws {
		if !filepath.IsAbs(w.Dir) || w.Pattern == "" {
			continue
		}
		found, past := expandGlobShared(w.Pattern, w.Dir, g)
		if past {
			return nil, true, g.cost
		}
		var names, abs []string
		for _, m := range found {
			if g.charge(0) {
				return nil, true, g.cost
			}
			if _, err := os.Lstat(m); err != nil {
				continue
			}
			name := m
			if !filepath.IsAbs(w.Pattern) {
				rel, err := filepath.Rel(w.Dir, m)
				if err != nil {
					continue
				}
				name = rel
			}
			// A pattern that climbs with .. is expanded both through
			// the directory and from where it leads, so one name can
			// come back twice; the shell gives it once. Through a link
			// the two can be different files under one cleaned name
			// (x/../hooks, with x a link elsewhere), which stay two
			// matches.
			if sameMatch(names, abs, name, m) {
				continue
			}
			names = append(names, name)
			abs = append(abs, m)
		}
		if len(names) == 0 {
			continue
		}
		if matches == nil {
			matches = map[shellops.PatternWord][]string{}
		}
		matches[w] = names
	}
	return matches, false, g.cost
}

// sameMatch reports whether name, found at the absolute path m, is already
// among names, whose absolute paths are abs: the same name for the same
// file. Two paths are the same file when the system says so, following
// links; a dangling link is compared as the link itself.
func sameMatch(names, abs []string, name, m string) bool {
	for i, n := range names {
		if n == name && sameFile(abs[i], m) {
			return true
		}
	}
	return false
}

func sameFile(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		fa, errA = os.Lstat(a)
		fb, errB = os.Lstat(b)
		if errA != nil || errB != nil {
			return false
		}
	}
	return os.SameFile(fa, fb)
}

// catalogOf is every operation a line read under opts could be, sorted as
// an unresolved operation's CouldBe is.
func catalogOf(opts shellops.Options) []shellops.Kind {
	ks := append([]shellops.Kind(nil), shellops.Catalog...)
	if opts.Posting {
		ks = append(ks, shellops.Posting)
	}
	slices.Sort(ks)
	return slices.Compact(ks)
}
