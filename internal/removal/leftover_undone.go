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
// does any of these and none after that makes its change again:
//
//   - its message has git's own words, "This reverts commit <id>", for it, or
//     for the commit it replaced in an amend or a rebase. What else the later
//     one does makes no difference.
//   - all it does is give files back exactly the content they had earlier, and
//     every file the earlier commit gave new content is one of them. Pushed
//     work taken back along with it makes no difference (leftover_files.go).
//   - every line it changes puts back a line an earlier commit changed, and
//     each of those commits is put back whole. That is told by the file and the
//     line alone, without what stands around it or how often it is there: a
//     neighbour may have changed in between. When the lines fit more commits
//     than were meant, all of them count.
//
// Taking back a merge takes back everything the merge brought. A merge that
// shows nothing of what one of its sides changed took that side back, whatever
// else was put in it by hand.
//
// A change counts as made again only when its files have exactly the content
// it left them with, or when git's own words say that what took it back was
// itself reverted. A line like it somewhere in the file is no proof: files
// repeat their lines. So work that was taken back and then done again in
// another way keeps, and so does everything when a read fails or doesn't parse.
//
// These are signs, not proof that nothing was missed: merges, squashes and
// reverts mixed together can hide a take-back. And one kind goes unseen by
// choice: a commit that takes out part of an earlier one, or takes work out
// while it does something else, and doesn't say so. In an ordinary line that
// looks the same as a commit that rewrites an earlier one's lines, so taking it
// for one would keep most squash merges. What it took out then goes with the
// line, and the removal record has its id and subject. One that takes out
// several commits at once, of which a later changed lines of an earlier, is the
// same when the file was changed elsewhere since.

// takeBack is what is read of one leftover to find what it took back.
type takeBack struct {
	// takes are the leftovers it takes back by its lines. That doesn't say
	// which came first.
	takes []string
	// only is set when what it takes back is all it does.
	only bool
	// size is how many lines it changes, repeated ones counted each time.
	size int
	// reverts are the leftovers its message says it reverts.
	reverts []string
	// dropped are, for a merge, the leftovers of a side it has nothing of.
	dropped []string
}

// lineSet is a change as a sorted set of hashes: of each line it adds and each
// it removes, with the file and the direction. Two lines with one hash can
// only make more commits look taken back, which keeps. size counts the lines
// before equal ones were made one.
type lineSet struct {
	does, undoes []uint64
	size         int
}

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
	// took are the commits each one took back, and remade those whose change
	// it made again. Taking that one back in turn, by git's own words, brings
	// back the first and takes back the second.
	took, remade := map[string][]string{}, map[string][]string{}
	// by are the commits that took back each one and weren't taken back
	// themselves. It comes back only when none is left: that one of them was
	// a mistake says nothing about the others.
	by := map[string]map[string]bool{}
	var set func(id string, gone bool)
	hold := func(c, id string, holds bool) {
		if !holds {
			delete(by[c], id)
		} else if by[c] == nil {
			by[c] = map[string]bool{id: true}
		} else {
			by[c][id] = true
		}
	}
	set = func(id string, gone bool) {
		if out[id] == gone {
			return
		}
		out[id] = gone
		if _, ok := remade[id]; !ok {
			// Worked out only for one that was taken back: few are.
			remade[id] = nil
			for _, c := range slices.Backward(j.left) {
				if c == id {
					break
				}
				if in[c] && j.madeAgain(id, c) {
					remade[id] = append(remade[id], c)
				}
			}
		}
		for _, t := range took[id] {
			hold(t, id, !gone)
			set(t, len(by[t]) > 0)
		}
		for _, t := range remade[id] {
			hold(t, id, gone)
			set(t, len(by[t]) > 0)
		}
	}
	for _, id := range slices.Backward(j.left) {
		if !in[id] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tb := j.takeBacks[id]
		earlier := func(ids []string) []string {
			return slices.DeleteFunc(slices.Clone(ids), func(c string) bool { return !before[c] })
		}
		var again []string
		for c, gone := range out {
			if gone && j.madeAgain(id, c) {
				again = append(again, c)
			}
		}
		slices.Sort(again)
		// A take-back made again takes its commits back again.
		for _, c := range again {
			by[c] = nil
			set(c, false)
		}
		// One of these may have marked another as taken back just now, and id
		// has the files of them all.
		for _, c := range again {
			by[c], out[c] = nil, false
		}
		targets := earlier(tb.reverts)
		for _, c := range targets {
			hold(c, id, true)
			set(c, true)
		}
		if tb.only {
			// Lines alone don't show that this took back a take-back, so what
			// that one took back stays so.
			byLine := earlier(tb.takes)
			for _, c := range byLine {
				hold(c, id, true)
				out[c] = true
			}
			targets = uniq(append(targets, byLine...))
		}
		// These aren't in took: the merge never had them, so taking back what
		// took back the merge doesn't bring them back.
		for _, c := range earlier(tb.dropped) {
			hold(c, id, true)
			set(c, true)
		}
		took[id] = targets
		before[id] = true
	}
	for id := range out {
		if len(j.files.fresh[id]) == 0 && len(j.facts[id].parents) < 2 || j.onlyReverts(id, took[id]) {
			delete(out, id)
		}
	}
	for _, id := range line {
		if j.gone(id, line[0]) {
			out[id] = true
		}
	}
	return out, nil
}

// onlyReverts reports whether id did nothing but revert, in git's words, commits
// among took. Its lines all fitting theirs isn't enough: work amended into a
// revert can repeat one of those lines elsewhere in the file. So it may not
// change more lines than they did.
func (j *leftoverJudge) onlyReverts(id string, took []string) bool {
	tb := j.takeBacks[id]
	if !tb.only {
		return false
	}
	lines, merges := 0, 0
	for _, c := range tb.reverts {
		if !slices.Contains(took, c) {
			continue
		}
		// A merge's own lines are those of all it brought.
		if len(j.facts[c].parents) > 1 {
			merges += j.takeBacks[c].size
		} else {
			lines += j.takeBacks[c].size
		}
	}
	if merges > 0 {
		lines = merges
	}
	return lines > 0 && tb.size <= lines
}

// readTakeBacks reads takeBacks for every leftover, once.
func (j *leftoverJudge) readTakeBacks(ctx context.Context) error {
	if j.takeBacks != nil {
		return nil
	}
	if err := j.readFiles(ctx); err != nil {
		return err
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
		tb := takeBack{reverts: uniq(said[id]), size: sets[id].size}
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
		} else if tb.dropped, err = j.sidesDropped(ctx, id); err != nil {
			return err
		}
		all[id] = tb
	}
	j.takeBacks = all
	return nil
}

// sidesDropped are the leftovers of each side of merge m whose change m shows
// nothing of. It shows some when a file has exactly what the side made of it,
// or when one place in a file changed in m as it did on the side, with the
// same lines around it. A side that changed only what the other one did too
// isn't dropped.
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
		did, err := j.places(ctx, bases[0], side)
		if err != nil {
			return nil, err
		}
		has, err := j.places(ctx, other, m)
		if err != nil {
			return nil, err
		}
		took := false
		for f, d := range did {
			h, ok := has[f]
			took = took || ok && (h.is == d.is || slices.ContainsFunc(d.at, func(p uint64) bool { return slices.Contains(h.at, p) }))
		}
		if len(did) == 0 || took {
			continue
		}
		both, err := j.places(ctx, bases[0], other)
		if err != nil {
			return nil, err
		}
		for f, d := range did {
			if b, ok := both[f]; !ok || b.is != d.is {
				out = append(out, mine...)
				break
			}
		}
	}
	return out, nil
}

// filePlaces is one file's change: its mode and content id after it, and a
// hash of each place in it that changed, with the lines around it. A place
// where only lines with no letter or digit changed isn't among them, since any
// change can have one.
type filePlaces struct {
	is string
	at []uint64
}

// places reads the change from one commit to another, by file.
func (j *leftoverJudge) places(ctx context.Context, from, to string) (map[string]filePlaces, error) {
	var out map[string]filePlaces
	err := j.stream(ctx, "", func(r io.Reader) (err error) {
		out, err = readPlaces(r)
		return err
	}, append(append([]string{"diff-tree", "-r", "-p"}, diffFlags...), "-U10", from, to)...)
	return out, err
}

// readPlaces reads git's patch output.
func readPlaces(r io.Reader) (map[string]filePlaces, error) {
	out := map[string]filePlaces{}
	file, cur := "", filePlaces{}
	h, inHunk, telling := fnv.New64a(), false, false
	place := func() {
		if inHunk && telling {
			cur.at = append(cur.at, h.Sum64())
		}
		h.Reset()
		inHunk, telling = false, false
	}
	flush := func() {
		place()
		if file != "" {
			out[file] = cur
		}
	}
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		s, err := br.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		// In a hunk every line starts with a sign, so none looks like these.
		switch {
		case s == "":
		case strings.HasPrefix(s, "diff --git "):
			flush()
			file, cur = s, filePlaces{}
		case strings.HasPrefix(s, "@@ "):
			place()
			inHunk = true
		case inHunk:
			_, _ = io.WriteString(h, s)
			telling = telling || (s[0] == '+' || s[0] == '-') && strings.ContainsFunc(s[1:], func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
		case strings.HasPrefix(s, "index "):
			f := strings.Fields(s)
			_, is, _ := strings.Cut(f[1], "..")
			cur.is += is + strings.Join(f[2:], "")
		case strings.HasPrefix(s, "new mode "), strings.HasPrefix(s, "new file mode "), strings.HasPrefix(s, "deleted file mode "):
			cur.is += s
		}
		if err == io.EOF {
			break
		}
	}
	flush()
	return out, nil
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
			cur.size = len(cur.does)
			for _, s := range []*[]uint64{&cur.does, &cur.undoes} {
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
