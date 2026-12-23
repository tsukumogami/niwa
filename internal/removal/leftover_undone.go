package removal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Which commits of a line a later one of it took back. A squash merge has a
// line's result, and what was taken back isn't in it, so lineGoes asks here
// before it lets a line go.
//
// A commit counts as taken back, which keeps it, when a later one of the line
// does either of these and none after that makes its change again:
//
//   - its message has git's own words, "This reverts commit <id>", for it, or
//     for the commit it replaced in an amend or a rebase. What else the later
//     one does makes no difference.
//   - every line it changes puts back a line an earlier commit changed, and
//     each of those commits is put back whole. That is told by the file and the
//     line alone, without what stands around it or how often it is there: a
//     neighbour may have changed in between. When the lines fit more commits
//     than were meant, all of them count.
//
// Taking back a merge takes back everything the merge brought. Taking back a
// take-back brings its commits back. A merge that has no line of what one of
// its sides changed took that side back, whatever else was put in it by hand. A
// read that fails or doesn't parse keeps everything.
//
// Nothing else counts, so one kind goes unseen: a commit that takes out part of
// an earlier one, or takes work out while it does something else, and doesn't
// say so. In an ordinary line that looks the same as a commit that rewrites an
// earlier one's lines, so taking it for one would keep most squash merges. What
// it took out then goes with the line, and the removal record has its id and
// subject.

// takeBack is what is read of one leftover to find what it took back.
type takeBack struct {
	// takes are the leftovers it takes back, and remakes those whose whole
	// change it makes, both by its lines. Neither says which came first.
	takes, remakes []string
	// only is set when what it takes back is all it does.
	only bool
	// reverts are the leftovers its message says it reverts.
	reverts []string
	// dropped are, for a merge, the leftovers of a side it has nothing of.
	dropped []string
}

// lineSet is a change as a sorted set of hashes: of each line it adds and each
// it removes, with the file and the direction. Two lines with one hash can
// only make more commits look taken back, which keeps. telling are the ones of
// does that aren't a line with no letter or digit, which any change can have.
type lineSet struct{ does, undoes, telling []uint64 }

// undone are the commits of line whose change the line's end doesn't have,
// because a later one took it back and none made it again. One that only took
// back earlier commits isn't among them: it has only what was there before.
func (j *leftoverJudge) undone(ctx context.Context, line []string) (map[string]bool, error) {
	if len(line) < 2 {
		return nil, nil
	}
	if err := j.readTakeBacks(ctx); err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, id := range line {
		in[id] = true
	}
	out, before := map[string]bool{}, map[string]bool{}
	// took are the commits each one took back. Taking that one back in turn
	// brings them back.
	took := map[string][]string{}
	// dropped are the commits a merge never took in, so taking back what took
	// back the merge doesn't bring them back.
	dropped := map[string]bool{}
	var set func(id string, gone bool)
	set = func(id string, gone bool) {
		if out[id] == gone || dropped[id] {
			return
		}
		out[id] = gone
		for _, t := range took[id] {
			set(t, !gone)
		}
	}
	for _, id := range slices.Backward(j.left) {
		if !in[id] {
			continue
		}
		tb := j.takeBacks[id]
		earlier := func(ids []string) []string {
			return slices.DeleteFunc(slices.Clone(ids), func(c string) bool { return !before[c] })
		}
		for _, c := range earlier(tb.remakes) {
			delete(dropped, c)
			set(c, false)
		}
		targets := earlier(tb.reverts)
		if tb.only {
			targets = uniq(append(targets, earlier(tb.takes)...))
		}
		for _, c := range targets {
			set(c, true)
		}
		for _, c := range earlier(tb.dropped) {
			set(c, true)
			dropped[c] = true
		}
		took[id] = targets
		before[id] = true
	}
	for id := range out {
		if tb := j.takeBacks[id]; tb.only && slices.ContainsFunc(tb.takes, func(c string) bool { return slices.Contains(took[id], c) }) {
			delete(out, id)
		}
	}
	return out, nil
}

// readTakeBacks reads takeBacks for every leftover, once.
func (j *leftoverJudge) readTakeBacks(ctx context.Context) error {
	if j.takeBacks != nil {
		return nil
	}
	sets, err := j.lineSets(ctx)
	if err != nil {
		return err
	}
	said, err := j.saidReverted(ctx)
	if err != nil {
		return err
	}
	// Each change is found by its first hash, so a commit is compared only
	// with those that can be within it.
	byFirst := map[uint64][]string{}
	for _, c := range j.left {
		if s := sets[c]; len(s.does) > 0 {
			byFirst[s.does[0]] = append(byFirst[s.does[0]], c)
		}
	}
	within := func(id string, set []uint64) []string {
		var out []string
		for _, h := range set {
			for _, c := range byFirst[h] {
				if c != id && subset(sets[c].does, set) {
					out = append(out, c)
				}
			}
		}
		return out
	}
	all := map[string]takeBack{}
	for _, id := range j.left {
		tb := takeBack{reverts: said[id]}
		// What a merge took back, a commit on one of its sides did, or it has
		// the files of an earlier one.
		if len(j.facts[id].parents) < 2 {
			s := sets[id]
			whole := within(id, s.undoes)
			covered := map[uint64]bool{}
			for _, c := range whole {
				for _, h := range sets[c].does {
					covered[h] = true
				}
				tb.takes = append(tb.takes, j.brought(c)...)
			}
			tb.takes = uniq(tb.takes)
			tb.only = len(whole) > 0 && len(covered) == len(s.undoes)
			tb.remakes = within(id, s.does)
		} else if tb.dropped, err = j.sidesDropped(ctx, id); err != nil {
			return err
		}
		all[id] = tb
	}
	j.takeBacks = all
	return nil
}

// sidesDropped are the leftovers of each side of merge m whose change m has
// nothing of. A side that changed only what the other one did too isn't one.
func (j *leftoverJudge) sidesDropped(ctx context.Context, m string) ([]string, error) {
	var out []string
	parents := j.facts[m].parents
	for i, side := range parents {
		other := parents[0]
		if i == 0 {
			other = parents[1]
		}
		mine := j.between(other, side)
		if len(mine) == 0 {
			continue
		}
		bases, err := j.words(ctx, true, "", "merge-base", side, other)
		if err != nil {
			return nil, err
		}
		if len(bases) == 0 {
			// Nothing says what the side changed.
			out = append(out, mine...)
			continue
		}
		did, err := j.changed(ctx, bases[0], side)
		if err != nil {
			return nil, err
		}
		has, err := j.changed(ctx, other, m)
		if err != nil {
			return nil, err
		}
		if len(did.does) == 0 || slices.ContainsFunc(did.telling, has.holds) {
			continue
		}
		both, err := j.changed(ctx, bases[0], other)
		if err != nil {
			return nil, err
		}
		if !subset(did.does, both.does) {
			out = append(out, mine...)
		}
	}
	return out, nil
}

// changed reads the change from one commit to another as lines.
func (j *leftoverJudge) changed(ctx context.Context, from, to string) (lineSet, error) {
	var sets map[string]lineSet
	err := j.stream(ctx, "", func(r io.Reader) (err error) {
		sets, err = readLineSets(io.MultiReader(strings.NewReader("commit "+to+"\n"), r))
		return err
	}, append(append([]string{"diff-tree", "-r", "-p"}, diffFlags...), "-U0", from, to)...)
	return sets[to], err
}

// holds reports whether h is one of the lines the change makes.
func (s lineSet) holds(h uint64) bool {
	_, ok := slices.BinarySearch(s.does, h)
	return ok
}

// brought is c, and for a merge the leftovers it brought to its first parent.
func (j *leftoverJudge) brought(c string) []string {
	if ps := j.facts[c].parents; len(ps) > 1 {
		return j.between(ps[0], c)
	}
	return []string{c}
}

// between are the leftovers in to's history and not in from's.
func (j *leftoverJudge) between(from, to string) []string {
	has := map[string]bool{}
	for _, id := range j.line(from) {
		has[id] = true
	}
	return slices.DeleteFunc(j.line(to), func(id string) bool { return has[id] })
}

// subset reports whether every hash of a is in b. Both are sorted sets.
func subset(a, b []uint64) bool {
	if len(a) > len(b) {
		return false
	}
	for _, h := range a {
		i, ok := slices.BinarySearch(b, h)
		if !ok {
			return false
		}
		b = b[i+1:]
	}
	return true
}

// revertWords are git's own in the message of a revert, with a short id as
// --reference writes it or a whole one, and for a merge the parent it went
// back to.
var revertWords = regexp.MustCompile(`This reverts commit ([0-9a-f]{7,64})(?:,\s+reversing\s+changes\s+made\s+to\s+([0-9a-f]{7,64}))?`)

// saidReverted maps a leftover to the leftovers its message says it reverts.
// The message of one made anew by a rebase or an amend still has the old id,
// so what replaced that one counts too.
func (j *leftoverJudge) saidReverted(ctx context.Context) (map[string][]string, error) {
	cmd, err := j.git(ctx, "log", "--no-walk=unsorted", "--stdin", "--no-color", "-z", "--format=%H%n%B")
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(strings.Join(j.left, "\n") + "\n")
	msgs, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}
	named := func(short string) []string {
		var out []string
		if short == "" {
			return nil
		}
		for _, id := range j.left {
			if strings.HasPrefix(id, short) {
				out = append(out, id)
			}
		}
		for i := 0; i < len(out); i++ {
			for _, n := range j.replacedBy(out[i]) {
				if !slices.Contains(out, n) {
					out = append(out, n)
				}
			}
		}
		return out
	}
	said := map[string][]string{}
	for _, msg := range strings.Split(string(msgs), "\x00") {
		id, body, _ := strings.Cut(msg, "\n")
		for _, m := range revertWords.FindAllStringSubmatch(body, -1) {
			for _, c := range named(m[1]) {
				if len(j.facts[c].parents) < 2 {
					said[id] = append(said[id], c)
					continue
				}
				from := j.facts[c].parents[0]
				if ps := j.facts[c].parents; m[2] != "" {
					if i := slices.IndexFunc(ps, func(p string) bool { return strings.HasPrefix(p, m[2]) }); i >= 0 {
						from = ps[i]
					}
				}
				said[id] = append(said[id], j.between(from, c)...)
			}
		}
	}
	return said, nil
}

// lineSets reads each leftover's change as lines, a merge's against its first
// parent.
func (j *leftoverJudge) lineSets(ctx context.Context) (map[string]lineSet, error) {
	args := append([]string{"log", "--no-walk=unsorted", "--stdin", "-m", "--first-parent", "-p", "--format=commit %H"}, diffFlags...)
	var sets map[string]lineSet
	err := j.stream(ctx, strings.Join(j.left, "\n")+"\n", func(r io.Reader) (err error) {
		sets, err = readLineSets(r)
		return err
	}, append(args, "-U0")...)
	return sets, err
}

// readLineSets reads git's patch output with no context lines. The two modes
// of a file, that it was made or deleted, and the ids of one git shows as
// binary count as lines of it.
func readLineSets(r io.Reader) (map[string]lineSet, error) {
	sets := map[string]lineSet{}
	var id, file, index string
	var cur lineSet
	flush := func() {
		if id != "" {
			for _, s := range []*[]uint64{&cur.does, &cur.undoes, &cur.telling} {
				slices.Sort(*s)
				*s = slices.Clip(slices.Compact(*s))
			}
			sets[id] = cur
		}
		cur = lineSet{}
	}
	hash := func(sign byte, kind, text string) uint64 {
		h := fnv.New64a()
		_, _ = io.WriteString(h, string(sign)+kind+file+"\x00"+text)
		return h.Sum64()
	}
	add := func(sign byte, kind, text string) {
		other := byte('+')
		if sign == '+' {
			other = '-'
		}
		cur.does = append(cur.does, hash(sign, kind, text))
		cur.undoes = append(cur.undoes, hash(other, kind, text))
		if kind == "file" || kind == "binary" || strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			cur.telling = append(cur.telling, hash(sign, kind, text))
		}
	}
	br := bufio.NewReaderSize(r, 1<<16)
	// left is how many lines of the hunk are still to come: what looks like a
	// header in there is content.
	left, last := 0, byte('+')
	for {
		s, err := br.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		s = strings.TrimSuffix(s, "\n")
		switch {
		case s == "" && left == 0:
		case left > 0 && (s[:min(1, len(s))] == "+" || s[:min(1, len(s))] == "-"):
			last = s[0]
			add(last, "line", s[1:])
			left--
		case left > 0:
			if !strings.HasPrefix(s, `\`) {
				return nil, errors.New("git log: a hunk doesn't parse")
			}
			add(last, "end", "")
		case strings.HasPrefix(s, `\`):
			// No newline at the end of the file, after the hunk's last line.
			add(last, "end", "")
		case strings.HasPrefix(s, "commit "):
			flush()
			id = strings.TrimPrefix(s, "commit ")
		case strings.HasPrefix(s, "diff --git "):
			file, index = s, ""
		case strings.HasPrefix(s, "@@ "):
			if left, err = hunkLines(s); err != nil {
				return nil, err
			}
		case strings.HasPrefix(s, "old mode "):
			add('-', "mode", strings.TrimPrefix(s, "old mode "))
		case strings.HasPrefix(s, "new mode "):
			add('+', "mode", strings.TrimPrefix(s, "new mode "))
		case strings.HasPrefix(s, "deleted file mode "):
			add('-', "file", strings.TrimPrefix(s, "deleted file mode "))
		case strings.HasPrefix(s, "new file mode "):
			add('+', "file", strings.TrimPrefix(s, "new file mode "))
		case strings.HasPrefix(s, "index "):
			index = strings.Fields(s)[1]
		case strings.HasPrefix(s, "Binary files "):
			was, is, _ := strings.Cut(index, "..")
			add('-', "binary", was)
			add('+', "binary", is)
		}
		if err == io.EOF {
			break
		}
	}
	if left > 0 {
		return nil, errors.New("git log: a hunk doesn't parse")
	}
	flush()
	return sets, nil
}

// hunkLines is how many lines follow the hunk header s, "@@ -1,2 +3 @@": both
// counts, each 1 when it isn't given.
func hunkLines(s string) (int, error) {
	f := strings.Fields(s)
	total := 0
	for i := 1; i <= 2; i++ {
		if len(f) < 4 {
			return 0, errors.New("git log: a hunk doesn't parse")
		}
		n := 1
		if _, count, ok := strings.Cut(f[i], ","); ok {
			var err error
			if n, err = strconv.Atoi(count); err != nil || n < 0 {
				return 0, errors.New("git log: a hunk doesn't parse")
			}
		}
		total += n
	}
	return total, nil
}
