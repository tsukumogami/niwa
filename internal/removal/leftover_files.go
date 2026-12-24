package removal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// What each file held at each commit of the leftovers' history, and whose
// work was in it then. Exact content is the only proof used here: a file that
// has the content it had earlier has the work of then, and nothing since.
//
// A commit that only gives files back content they had earlier took back all
// that changed those files in between. One that does something else besides is
// passed over, since what left one file may have gone into another, as in a
// rename. A deleted file always counts as one that was absent earlier.

// fileState is what one commit made of one file.
type fileState struct {
	// blob is the file's mode and content id, "" when it isn't there.
	blob string
	// has are the leftovers whose work is in it.
	has map[string]bool
	// prev is the file as each parent had it.
	prev []*fileState
}

// fileStates is the history of every file a leftover changes.
type fileStates struct {
	at map[string]map[string]*fileState
	// fresh are the files each leftover gave content they never had before.
	// One that has none did nothing but put files back.
	fresh map[string][]string
	// merged are the states worked out for a merge that doesn't change the
	// file, by commit and path.
	merged map[[2]string]*fileState
	// lines are the leftovers in the history of the parents dropTakenBack asked
	// about.
	lines map[string]map[string]bool
}

// fileChange is one file's mode and content id on both sides of a diff.
type fileChange struct{ was, is string }

// state is the file at path as commit id had it, nil when nothing in the
// history that was read changed it up to there.
func (j *leftoverJudge) state(id, path string) *fileState {
	for {
		if s := j.files.at[id][path]; s != nil {
			return s
		}
		ps := j.past[id].parents
		if len(ps) == 0 {
			return nil
		}
		if len(ps) > 1 {
			return j.mergedState(id, path)
		}
		id = ps[0]
	}
}

// mergedState is state for a merge that doesn't change the file. Its content is
// the same in every parent, but one side may have changed it and put it back.
func (j *leftoverJudge) mergedState(id, path string) *fileState {
	key := [2]string{id, path}
	if s, ok := j.files.merged[key]; ok {
		return s
	}
	var all []*fileState
	for _, p := range j.past[id].parents {
		if s := j.state(p, path); s != nil && !slices.Contains(all, s) {
			all = append(all, s)
		}
	}
	var s *fileState
	switch len(all) {
	case 0:
	case 1:
		s = all[0]
	default:
		s = &fileState{blob: all[0].blob, has: map[string]bool{}, prev: all}
		for _, a := range all {
			maps.Copy(s.has, a.has)
		}
		for _, p := range j.past[id].parents {
			j.dropTakenBack(s.has, p, j.state(p, path))
		}
	}
	j.files.merged[key] = s
	return s
}

// dropTakenBack takes out of has, the work in one file of a merge, what parent
// p took back. was is the file at p, and the merge left it as it was there. So
// work that is in p's history and not in was isn't in the merge either, though
// another parent that never saw it taken back still has it.
func (j *leftoverJudge) dropTakenBack(has map[string]bool, p string, was *fileState) {
	if was == nil {
		return
	}
	for c := range has {
		if was.has[c] {
			continue
		}
		if j.files.lines[p] == nil {
			// Kept, since the other files of a merge ask for the same one.
			line := map[string]bool{}
			for _, id := range j.line(p) {
				line[id] = true
			}
			j.files.lines[p] = line
		}
		if j.files.lines[p][c] {
			delete(has, c)
		}
	}
}

// gone reports whether nothing of what c did to its files is in tip.
func (j *leftoverJudge) gone(c, tip string) bool {
	fresh := j.files.fresh[c]
	return len(fresh) > 0 && !slices.ContainsFunc(fresh, func(f string) bool {
		s := j.state(tip, f)
		return s == nil || s.has[c]
	})
}

// madeAgain reports whether commit id gave back every file of c as c left it. A
// merge never did: it can only have it from a parent.
func (j *leftoverJudge) madeAgain(id, c string) bool {
	if len(j.past[id].parents) > 1 {
		return false
	}
	did, touched := j.files.at[c], false
	// What id itself changed is looked up at once, so it goes first.
	for f, now := range j.files.at[id] {
		if s := did[f]; s != nil {
			if now.blob != s.blob {
				return false
			}
			touched = true
		}
	}
	if !touched {
		return false
	}
	for f, s := range did {
		if now := j.state(id, f); now == nil || now.blob != s.blob {
			return false
		}
	}
	return true
}

// readFiles reads files, once.
func (j *leftoverJudge) readFiles(ctx context.Context) error {
	if j.files != nil {
		return nil
	}
	order := j.oldestFirst()
	changes, err := j.readChanges(ctx, order)
	if err != nil {
		return err
	}
	ours := map[string]int{}
	for _, c := range j.left {
		files := map[string]bool{}
		for _, side := range changes[c] {
			for f := range side {
				files[f] = true
			}
		}
		for f := range files {
			ours[f]++
		}
	}
	older, err := j.readOlder(ctx, changes, ours)
	if err != nil {
		return err
	}
	fs := &fileStates{at: map[string]map[string]*fileState{}, fresh: map[string][]string{}, merged: map[[2]string]*fileState{},
		lines: map[string]map[string]bool{}}
	j.files = fs
	for _, id := range order {
		if err := ctx.Err(); err != nil {
			j.files = nil
			return err
		}
		j.addStates(id, changes[id], ours, older)
	}
	return nil
}

// addStates works out what commit id made of its files, once its parents are
// done. sides are its changes against each parent.
func (j *leftoverJudge) addStates(id string, sides []map[string]fileChange, ours map[string]int, older map[string]map[string]bool) {
	parents := j.past[id].parents
	is, known := map[string]string{}, true
	for _, side := range sides {
		for f, c := range side {
			is[f] = c.is
			known = known && ours[f] > 0
		}
	}
	if len(is) == 0 {
		return
	}
	// before is the work in f when it last had the content blob.
	before := func(prev []*fileState, f, blob string) (map[string]bool, bool) {
		has, found := map[string]bool{}, blob == "" || older[f][blob]
		seen, todo := map[*fileState]bool{}, slices.Clone(prev)
		for len(todo) > 0 {
			s := todo[0]
			todo = todo[1:]
			if seen[s] {
				continue
			}
			seen[s] = true
			if s.blob == blob {
				maps.Copy(has, s.has)
				found = true
				continue
			}
			todo = append(todo, s.prev...)
		}
		return has, found
	}
	states := map[string]*fileState{}
	back, returned := map[string]map[string]bool{}, map[string]bool{}
	for f, blob := range is {
		if ours[f] == 0 {
			continue
		}
		s := &fileState{blob: blob}
		for i, side := range sides {
			var p *fileState
			if i < len(parents) {
				p = j.state(parents[i], f)
			}
			if p == nil {
				was := blob
				if c, ok := side[f]; ok {
					was = c.was
				}
				p = &fileState{blob: was}
			}
			s.prev = append(s.prev, p)
		}
		states[f] = s
		back[f], returned[f] = before(s.prev, f, blob)
	}
	merge := len(parents) > 1
	// only is set when all the commit does is put files back.
	only := known && !merge
	for f := range states {
		only = only && returned[f]
	}
	// whole is set when a merge has all the files of one parent.
	whole := merge && slices.ContainsFunc(parents, func(p string) bool { return j.past[p].tree == j.past[id].tree })
	for f, s := range states {
		if only || whole || merge && returned[f] && s.blob != "" {
			s.has = back[f]
		} else {
			s.has = map[string]bool{}
			for _, p := range s.prev {
				maps.Copy(s.has, p.has)
			}
			maps.Copy(s.has, back[f])
		}
		if merge {
			for i, p := range parents {
				if s.prev[i].blob == s.blob {
					j.dropTakenBack(s.has, p, s.prev[i])
				}
			}
		}
		if !only && !whole && !returned[f] && j.isMy[id] {
			s.has[id] = true
			j.files.fresh[id] = append(j.files.fresh[id], f)
		}
	}
	j.files.at[id] = states
}

// oldestFirst is the leftovers' history with every commit after its parents.
func (j *leftoverJudge) oldestFirst() []string {
	var out []string
	done := map[string]bool{}
	for _, start := range j.left {
		todo := []string{start}
		for len(todo) > 0 {
			id := todo[len(todo)-1]
			wait := false
			for _, p := range j.past[id].parents {
				if _, ok := j.past[p]; ok && !done[p] {
					todo = append(todo, p)
					wait = true
				}
			}
			if wait {
				continue
			}
			todo = todo[:len(todo)-1]
			if !done[id] {
				done[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// readChanges reads what each commit changed against each of its parents. The
// one where the history that was read ends has none.
func (j *leftoverJudge) readChanges(ctx context.Context, order []string) (map[string][]map[string]fileChange, error) {
	// Parents just outside that history are read for their files.
	var outside []string
	for _, id := range order {
		if !j.isMy[id] {
			continue
		}
		for _, p := range j.past[id].parents {
			if _, ok := j.past[p]; !ok {
				outside = append(outside, p)
			}
		}
	}
	facts, err := j.read(ctx, uniq(outside))
	if err != nil {
		return nil, err
	}
	tree := func(id string) string {
		if p, ok := j.past[id]; ok {
			return p.tree
		}
		return facts[id].tree
	}
	type pair struct {
		id   string
		side int
	}
	var in strings.Builder
	var pairs []pair
	out := map[string][]map[string]fileChange{}
	for _, id := range order {
		parents := j.past[id].parents
		if len(parents) == 0 {
			empty := "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
			if len(id) == 64 {
				empty = "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321"
			}
			fmt.Fprintf(&in, "%s %s\n", empty, tree(id))
			pairs = append(pairs, pair{id, 0})
			out[id] = make([]map[string]fileChange, 1)
			continue
		}
		if !j.isMy[id] && slices.ContainsFunc(parents, func(p string) bool { _, ok := j.past[p]; return !ok }) {
			continue
		}
		out[id] = make([]map[string]fileChange, len(parents))
		for i, p := range parents {
			if tree(p) == "" {
				return nil, errors.New("the files of a commit under one only its logs hold can't be read")
			}
			fmt.Fprintf(&in, "%s %s\n", tree(p), tree(id))
			pairs = append(pairs, pair{id, i})
		}
	}
	n := -1
	args := []string{"diff-tree", "--stdin", "-r", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-ext-diff", "--ignore-submodules=none"}
	err = j.stream(ctx, in.String(), func(r io.Reader) error {
		return readRaw(r, func() error {
			if n++; n >= len(pairs) {
				return errors.New("git diff-tree: more answers than commits")
			}
			out[pairs[n].id][pairs[n].side] = map[string]fileChange{}
			return nil
		}, func(f string, c fileChange) {
			out[pairs[n].id][pairs[n].side][f] = c
		})
	}, args...)
	if err != nil {
		return nil, err
	}
	if n != len(pairs)-1 {
		return nil, errors.New("git diff-tree: fewer answers than commits")
	}
	return out, nil
}

// readOlder reads the content that files had before the leftovers' history,
// for the leftovers that change a file more than one of them changes: one of
// these can take back pushed work along with work of the clone's own.
func (j *leftoverJudge) readOlder(ctx context.Context, changes map[string][]map[string]fileChange, ours map[string]int) (map[string]map[string]bool, error) {
	older := map[string]map[string]bool{}
	for _, c := range j.left {
		if len(changes[c]) != 1 {
			continue
		}
		shared := false
		for f := range changes[c][0] {
			shared = shared || ours[f] > 1
		}
		if !shared {
			continue
		}
		for f, ch := range changes[c][0] {
			if ch.is != "" {
				older[f] = map[string]bool{}
			}
		}
	}
	// The history ends at commits with a parent outside it.
	var ends []string
	for id, p := range j.past {
		for _, up := range p.parents {
			if _, ok := j.past[up]; !ok {
				ends = append(ends, id)
				break
			}
		}
	}
	if len(older) == 0 || len(ends) == 0 {
		return older, nil
	}
	slices.Sort(ends)
	args := []string{"log", "--stdin", "-m", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-ext-diff",
		"--ignore-submodules=none", "--no-color", "--format=", "--"}
	for f := range older {
		args = append(args, ":(literal)"+f)
	}
	err := j.stream(ctx, strings.Join(ends, "\n")+"\n", func(r io.Reader) error {
		return readRaw(r, nil, func(f string, c fileChange) {
			if older[f] != nil {
				older[f][c.was], older[f][c.is] = true, true
			}
		})
	}, args...)
	return older, err
}

// readRaw reads git's raw diff output, written with -z. head is called at each
// line that starts a new diff, and file for each file in it.
func readRaw(r io.Reader, head func() error, file func(path string, c fileChange)) error {
	br := bufio.NewReaderSize(r, 1<<16)
	bad := errors.New("git's list of changed files doesn't parse")
	for {
		b, err := br.ReadByte()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch b {
		case 0, '\n':
			continue
		case ':':
		default:
			if head == nil {
				return bad
			}
			if _, err := br.ReadString('\n'); err != nil {
				return bad
			}
			if err := head(); err != nil {
				return err
			}
			continue
		}
		meta, err := br.ReadString(0)
		if err != nil {
			return bad
		}
		path, err := br.ReadString(0)
		if err != nil {
			return bad
		}
		f := strings.Fields(strings.TrimSuffix(meta, "\x00"))
		if len(f) != 5 {
			return bad
		}
		side := func(mode, id string) string {
			if strings.Trim(mode, "0") == "" {
				return ""
			}
			return mode + " " + id
		}
		file(strings.TrimSuffix(path, "\x00"), fileChange{was: side(f[0], f[2]), is: side(f[1], f[3])})
	}
}
