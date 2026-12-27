package removal

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// smallFetch is more than any difference in these tests takes and far less
// than main's whole history, which carries the fixture's big file.
const smallFetch = bigFile / 10 // also far less than history's long message

// logDrops logs why a copy from the mirror was dropped while t runs, with
// git's exit status and all it wrote to standard error, URLs left out. The
// fetch that follows usually gives the same verdict, so without this a failing test
// shows only that more was fetched than it wanted.
func logDrops(t *testing.T) {
	t.Helper()
	old := seedDropped
	t.Cleanup(func() { seedDropped = old })
	seedDropped = func(_ string, err error) {
		msg := "a copy from the mirror was dropped: " + err.Error()
		var call *callError
		if errors.As(err, &call) {
			msg += fmt.Sprintf("\n%v, standard error:\n%s", call.exit, call.stderr)
		}
		t.Log(anyURL.ReplaceAllString(msg, "<url>"))
	}
}

var anyURL = regexp.MustCompile(`[a-z]+://[^\s'"]+`)

// dropObject unpacks repo's packs and deletes the object spec names. With
// like set, the bytes of the object like names are put in its place: git
// reads its header without complaint, and only hashing the content tells.
func dropObject(t *testing.T, repo, spec, like string) {
	t.Helper()
	packs, err := filepath.Glob(filepath.Join(repo, "objects", "pack", "*.pack"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packs {
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, ext := range []string{".pack", ".idx", ".rev"} {
			_ = os.Remove(strings.TrimSuffix(p, ".pack") + ext)
		}
		cmd := exec.Command("git", "unpack-objects", "-q")
		cmd.Dir, cmd.Stdin = repo, bytes.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("unpack-objects: %v %s", err, out)
		}
	}
	loose := func(spec string) string {
		id := gitRun(t, repo, "rev-parse", spec)
		return filepath.Join(repo, "objects", id[:2], id[2:])
	}
	path := loose(spec)
	var body []byte
	if like != "" {
		if body, err = os.ReadFile(loose(like)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if like != "" {
		writeFile(t, path, string(body))
	}
}

// history adds two commits to the remote's main that change one file, so an
// old version of it is only in main's past. The first has a message longer
// than smallFetch, so a fetch of the whole history shows without its files
// too.
func (f *seedFixture) history(t *testing.T) {
	t.Helper()
	long := make([]byte, 2*smallFetch)
	if _, err := rand.Read(long); err != nil {
		t.Fatal(err)
	}
	msg := filepath.Join(t.TempDir(), "message")
	writeFile(t, msg, "older main work\n\n"+base64.StdEncoding.EncodeToString(long)+"\n")
	writeFile(t, filepath.Join(f.other, "notes.txt"), "old\n")
	gitRun(t, f.other, "add", "notes.txt")
	gitRun(t, f.other, "commit", "-q", "-F", msg)
	commitFile(t, f.other, "notes.txt", "new\n", "newer main work")
	gitRun(t, f.other, "push", "-q", "origin", "main")
}

// storesHolding counts the pass's kept stores that hold spec.
func storesHolding(t *testing.T, e *Env, spec string) (n int) {
	t.Helper()
	for _, name := range sharedLeft(t, e) {
		cmd := exec.Command("git", "--git-dir", filepath.Join(e.Scratch.Dir, name), "cat-file", "-e", spec)
		if cmd.Run() == nil {
			n++
		}
	}
	return n
}

// The mirror lacks what main gained since its last refresh, which is where
// the unit's work landed. Only that comes from the remote. When it can't
// come, the unit stays: the mirror's own main is no stand-in for it.
func TestSeedAMirrorBehindFetchesOnlyTheDifference(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.history(t)
	f.feature(t)
	f.makeMirror(t)
	f.squash(t)

	f.noFetch.Store(true)
	if v := f.evaluate(t); v.Kind != Keep {
		t.Fatalf("verdict %s %+v with the difference out of reach; want the unit kept", v.Kind, v.Checks)
	}
	f.noFetch.Store(false)
	if v := f.evaluate(t); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
	}
	if n, b := f.fetches.Load(), f.sent.Load(); n == 0 || b > smallFetch {
		t.Errorf("%d fetches brought %d bytes; want the difference alone", n, b)
	}
}

// The commits of the listed refs come first, without their trees, and main's
// history after them. Those commits must not count as common ground for main,
// or the remote would leave main's trees out: main's store has to be small to
// fetch and still complete.
func TestSeedMainIsCompleteAfterTheCommitsCame(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.history(t)
	f.feature(t)
	f.makeMirror(t)
	f.squash(t)
	p := f.seedPolicy(t)
	if v := Evaluate(context.Background(), f.unit(), p); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
	}
	if b := f.sent.Load(); b > smallFetch {
		t.Errorf("the fetches brought %d bytes; want the difference alone", b)
	}
	names := sharedLeft(t, p.Env)
	if len(names) != 2 {
		t.Fatalf("the pass keeps %v; want one store of commits and one of main", names)
	}
	main := gitRun(t, f.remote, "rev-parse", "main")
	complete := 0
	for _, name := range names {
		cmd := exec.Command("git", "--git-dir", filepath.Join(p.Env.Scratch.Dir, name), "rev-list", "--objects", "--quiet", main)
		cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
		if cmd.Run() == nil {
			complete++
		}
	}
	if complete != 1 {
		t.Errorf("%d of the two stores hold main's whole history; want main's own and not the commits'", complete)
	}
	if n := storesHolding(t, p.Env, gitRun(t, f.remote, "rev-parse", "main:README")); n != 1 {
		t.Errorf("%d of the two stores hold main's files; want none copied with the commits", n)
	}
}

// The copied commits come without their trees, so their pack carries the mark
// git gives a filtered fetch's pack. Without it a newer git fails the fetch of
// the difference, which an older one here wouldn't show. The copy with main's
// files is whole and carries none.
func TestSeedMarksThePackWithoutTrees(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.feature(t)
	f.squash(t)
	f.makeMirror(t)
	p := f.seedPolicy(t)
	if v := Evaluate(context.Background(), f.unit(), p); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
	}
	if n := f.fetches.Load(); n != 0 {
		t.Fatalf("%d fetches; want every pack copied, or this shows nothing", n)
	}
	readme := gitRun(t, f.remote, "rev-parse", "main:README")
	names := sharedLeft(t, p.Env)
	if len(names) != 2 {
		t.Fatalf("the pass keeps %v; want one store of commits and one of main", names)
	}
	if n := storesHolding(t, p.Env, readme); n != 1 {
		t.Fatalf("%d of the two stores hold main's files; want one", n)
	}
	for _, name := range names {
		dir := filepath.Join(p.Env.Scratch.Dir, name)
		whole := exec.Command("git", "--git-dir", dir, "cat-file", "-e", readme).Run() == nil
		marks := marked(t, dir)
		if whole != (len(marks) == 0) {
			t.Errorf("store %s: holds main's files: %v, packs marked: %d", name, whole, len(marks))
		}
	}

	// niwa destroy and cleanup name their store to git as one more place to
	// read the clone's objects from, so that store must carry none either.
	objects, err := p.Env.ScanFetch(context.Background(), f.clone, "origin", []string{gitRun(t, f.remote, "rev-parse", "main")})
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{objects, f.clone, f.mirror} {
		if marks := marked(t, dir); len(marks) != 0 {
			t.Errorf("marked packs outside the store of commits: %v", marks)
		}
	}
}

// marked lists the packs under dir that carry the mark of a filtered fetch.
func marked(t *testing.T, dir string) (found []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if strings.HasSuffix(path, ".promisor") {
			found = append(found, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// To git the mark on a pack means the remote can still send what is missing.
// Here that must hold for the trees and files alone: with a parent commit
// missing, each question the check asks of the store gets the answer it gets
// without the mark, and none of them fetches.
func TestSeedTheMarkExcusesNoMissingCommit(t *testing.T) {
	f := newSeedFixture(t)
	f.history(t)
	f.makeMirror(t)
	tip, below := gitRun(t, f.mirror, "rev-parse", "main"), gitRun(t, f.mirror, "rev-parse", "main~1")
	lost, first := gitRun(t, f.mirror, "rev-parse", "main~2"), gitRun(t, f.mirror, "rev-list", "--max-parents=0", "main")
	writeFile(t, filepath.Join(f.mirror, "shallow"), below+"\n")
	p := f.seedPolicy(t)
	ctx := context.Background()

	answers := map[bool][]string{}
	for _, mark := range []bool{true, false} {
		st, err := p.Env.newStoreAs("shared-")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.packFrom(ctx, repoDirs{GitDir: f.mirror}, callOpts{}, []string{tip}, "the mirror's objects", true); err != nil {
			t.Fatal(err)
		}
		marks := marked(t, st.dir)
		if len(marks) != 1 {
			t.Fatalf("marked packs %v; want the copied one", marks)
		}
		if !mark {
			if err := os.Remove(marks[0]); err != nil {
				t.Fatal(err)
			}
		}
		say := func(what string, answer any, err error) {
			answers[mark] = append(answers[mark], fmt.Sprintf("%s: %v, %v", what, answer, err))
		}

		err = st.walkAll(ctx, []string{tip}, false)
		say("walk", nil, err)
		if err == nil {
			t.Errorf("mark %v: the walk passes over a missing parent commit", mark)
		}
		types, err := st.objectTypes(ctx, []string{tip, lost, first})
		say("types", types, err)
		if types[tip] != "commit" || types[lost] != "missing" {
			t.Errorf("mark %v: types %v, %v; want the lost commit missing", mark, types, err)
		}
		for _, c := range []string{lost, first} {
			held, err := st.isAncestorOfSome(ctx, c, []string{tip})
			say("ancestor", held, err)
			if held {
				t.Errorf("mark %v: a commit the store lacks counts as held", mark)
			}
			reached, err := st.reachedBySome(ctx, c, []string{tip})
			say("reached", reached, err)
			path, err := st.ancestryPath(ctx, c, tip)
			say("path", path, err)
			err = st.verifyObjects(ctx, []string{c})
			say("hash", nil, err)
			if err == nil {
				t.Errorf("mark %v: a commit the store lacks passes its hash check", mark)
			}
		}
		code, err := st.exitOf(ctx, "cat-file", "-e", tip+"^{tree}")
		say("tree", code, err)
		if code == 0 && err == nil {
			t.Errorf("mark %v: the store holds a tree; want none, or this shows nothing", mark)
		}
		st.remove()
	}
	if !slices.Equal(answers[true], answers[false]) {
		t.Errorf("the mark changes an answer:\n%s\nwithout it:\n%s", strings.Join(answers[true], "\n"), strings.Join(answers[false], "\n"))
	}
	// The store's config names no remote, which is what keeps it from fetching
	// a missing object. The mark alone wouldn't.
	if n := f.fetches.Load(); n != 0 {
		t.Errorf("reading the store fetched %d times", n)
	}
}

// A branch deleted on the remote lives on in the mirror. Its commits are on no
// listed ref, so they are saved nowhere the remote vouches for: the unit
// stays, and they don't even reach a store.
func TestSeedABranchGoneFromTheRemoteKeeps(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	work := f.feature(t)
	gitRun(t, f.clone, "push", "-q", "origin", "feature")
	f.makeMirror(t)
	gitRun(t, f.remote, "update-ref", "-d", "refs/heads/feature")
	gitRun(t, f.mirror, "cat-file", "-e", work)

	p := f.seedPolicy(t)
	v := Evaluate(context.Background(), f.unit(), p)
	keepWith(t, v, "commits the clone URL does not show", "branch feature")
	if n := storesHolding(t, p.Env, work); n != 0 {
		t.Errorf("%d stores hold the deleted branch's commit; want only what listed refs reach", n)
	}
}

// Main was rewritten on the remote, and the mirror still has the old one. Work
// that only the old main holds, as the same commit or as a commit with the
// same change, is gone from the remote: the unit stays. The old main does
// reach both stores, as common ground, so being there must count for nothing.
func TestSeedARewrittenMainKeeps(t *testing.T) {
	logDrops(t)
	for name, byContent := range map[string]bool{"by ancestry": false, "by content": true} {
		t.Run(name, func(t *testing.T) {
			f := newSeedFixture(t)
			before := gitRun(t, f.remote, "rev-parse", "main")
			want := "branch main"
			if byContent {
				f.feature(t)
				f.squash(t)
				want = "branch feature"
			} else {
				commitFile(t, f.clone, "work.txt", "w\n", "work on main")
				gitRun(t, f.clone, "push", "-q", "origin", "main")
			}
			f.makeMirror(t)
			old := gitRun(t, f.remote, "rev-parse", "main")
			if v := f.evaluate(t); v.Kind != Reap {
				t.Fatalf("verdict %s %+v before the rewrite; want the work held", v.Kind, v.Checks)
			}
			gitRun(t, f.other, "fetch", "-q", "origin")
			gitRun(t, f.other, "reset", "-q", "--hard", before)
			commitFile(t, f.other, "else.txt", "e\n", "another history")
			gitRun(t, f.other, "push", "-q", "--force", "origin", "main")

			p := f.seedPolicy(t)
			v := Evaluate(context.Background(), f.unit(), p)
			keepWith(t, v, "commits the clone URL does not show", want)
			if n := storesHolding(t, p.Env, old); n != 2 {
				t.Errorf("%d stores hold the old main; want both to, or this shows nothing", n)
			}

			// And when the new main can't be fetched, the mirror's old one,
			// which holds the work, must not stand in for it.
			f.noFetch.Store(true)
			keepWith(t, f.evaluate(t), "clone URL unreachable")
		})
	}
}

// A mirror with a fault. While the remote delivers, the answer is the one no
// mirror gives. While it doesn't, the unit stays wherever the fault touches
// what the check reads, because only the remote could fill the gap.
func TestSeedAFaultyMirror(t *testing.T) {
	logDrops(t)
	for _, c := range []struct {
		name  string
		fault func(t *testing.T, f *seedFixture)
		// alone is the verdict from the mirror with every fetch refused.
		alone Kind
	}{
		// Nothing is missing, so nothing has to be fetched.
		{"none", func(*testing.T, *seedFixture) {}, Reap},
		// The history of every listed ref goes through the commit.
		{"a missing commit", func(t *testing.T, f *seedFixture) {
			dropObject(t, f.mirror, "main~2", "")
		}, Keep},
		// Hashed on arrival, it's another commit, so the right one is missing.
		{"a damaged commit", func(t *testing.T, f *seedFixture) {
			dropObject(t, f.mirror, "main~2", "main~3")
		}, Keep},
		// Only main's past has the file, and a merge could need any of it.
		{"a missing old file", func(t *testing.T, f *seedFixture) {
			dropObject(t, f.mirror, "main~2:notes.txt", "")
		}, Keep},
		{"a damaged old file", func(t *testing.T, f *seedFixture) {
			dropObject(t, f.mirror, "main~2:notes.txt", "main:README")
		}, Keep},
		// The file the comparison by content is about.
		{"the landed file missing", func(t *testing.T, f *seedFixture) {
			dropObject(t, f.mirror, "main:feature.txt", "")
		}, Keep},
		{"the newest tree missing", func(t *testing.T, f *seedFixture) {
			dropObject(t, f.mirror, "main^{tree}", "")
		}, Keep},
		// It packs without an error down to its cut; the walk finds the rest
		// missing.
		{"shallow", func(t *testing.T, f *seedFixture) {
			writeFile(t, filepath.Join(f.mirror, "shallow"), gitRun(t, f.mirror, "rev-parse", "main~1")+"\n")
		}, Keep},
		// The store it borrows from is gone.
		{"a lost alternate", func(t *testing.T, f *seedFixture) {
			from := filepath.Join(filepath.Dir(f.home), "lender")
			if err := os.Rename(filepath.Join(f.mirror, "objects", "pack"), from); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(f.mirror, "objects", "info", "alternates"), from+"\n")
		}, Keep},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newSeedFixture(t)
			f.history(t)
			f.feature(t)
			f.squash(t)
			f.makeMirror(t)
			c.fault(t, f)
			f.noFetch.Store(true)
			if v := f.evaluate(t); v.Kind != c.alone {
				t.Errorf("verdict %s %+v with no fetch answered; want %s", v.Kind, v.Checks, c.alone)
			}
			f.noFetch.Store(false)
			if v := f.evaluate(t); v.Kind != Reap {
				t.Errorf("verdict %s %+v with the remote delivering; want the landed work held", v.Kind, v.Checks)
			}
		})
	}
}

// A fault in a mirror that is also behind: the commits-only fetch for the
// difference succeeds over the gap, so only the walk after it can tell.
func TestSeedAGapUnderADifferenceIsFound(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.history(t)
	f.feature(t)
	f.makeMirror(t)
	writeFile(t, filepath.Join(f.mirror, "shallow"), gitRun(t, f.mirror, "rev-parse", "main~1")+"\n")
	f.squash(t)
	p := f.seedPolicy(t)
	drops := f.watchDrops(t, p.Env, false)
	if v := Evaluate(context.Background(), f.unit(), p); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
	}
	first := gitRun(t, f.remote, "rev-list", "--max-parents=0", "main")
	if n := storesHolding(t, p.Env, first); n != 2 {
		t.Errorf("%d of the pass's two stores hold main's first commit; want a store with a gap thrown away", n)
	}
	drops(2)
}

// watchDrops has the returned function check that n copies were dropped, each
// only after that same store asked the remote for what the mirror lacked. With
// refuse set, the remote sends nothing more once one was. It sets e.observe.
func (f *seedFixture) watchDrops(t *testing.T, e *Env, refuse bool) func(n int) {
	t.Helper()
	var mu sync.Mutex
	dropped, asked := 0, map[string]bool{}
	e.observe = func(r repoDirs, args []string) {
		if slices.Contains(args, "fetch") {
			mu.Lock()
			defer mu.Unlock()
			asked[r.GitDir] = true
		}
	}
	log := seedDropped
	t.Cleanup(func() { seedDropped = log })
	seedDropped = func(dir string, err error) {
		mu.Lock()
		defer mu.Unlock()
		dropped++
		if !asked[dir] {
			t.Errorf("a copy was dropped before its fetch for the difference: %v", err)
		}
		if refuse {
			f.noFetch.Store(true)
		}
		if log != nil {
			log(dir, err)
		}
	}
	return func(n int) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if dropped != n {
			t.Errorf("%d copies were dropped; want %d", dropped, n)
		}
	}
}

// The fetch for the difference names the branches the mirror gave, and the
// remote then leaves out all they reach, files and trees included. With a gap
// in such a branch the fetch leaves the store incomplete, whether or not git
// notices: it must be dropped, and with the remote sending nothing more, the
// unit stays.
func TestSeedAGapInANamedBranch(t *testing.T) {
	for name, gap := range map[string]struct{ spec, like string }{
		// In the commits of every listed ref.
		"a commit of a branch": {"side~1", "side~2"},
		// In main's whole history.
		"a tree of main": {"main~2^{tree}", "main~3^{tree}"},
		"a file of main": {"main~1:notes.txt", "main:README"},
	} {
		for _, c := range []struct {
			name            string
			refuse, unsaved bool
			keeps           string // in the reason; empty when the unit goes
		}{
			{"the remote delivers", false, false, ""},
			{"the remote sends nothing more", true, false, "clone URL unreachable"},
			{"unsaved work", false, true, "branch feature"},
		} {
			t.Run(name+", "+c.name, func(t *testing.T) {
				logDrops(t)
				f := newSeedFixture(t)
				f.history(t)
				f.side(t)
				f.feature(t)
				f.makeMirror(t)
				f.squash(t)
				if c.unsaved {
					commitFile(t, f.clone, "more.txt", "m\n", "never pushed")
				}
				dropObject(t, f.mirror, gap.spec, gap.like)
				p := f.seedPolicy(t)
				drops := f.watchDrops(t, p.Env, c.refuse)
				v := Evaluate(context.Background(), f.unit(), p)
				if c.keeps == "" && v.Kind != Reap {
					t.Errorf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
				}
				if c.keeps != "" {
					if v.Kind != Keep {
						t.Errorf("verdict %s; want keep", v.Kind)
					}
					keepWith(t, v, c.keeps)
				}
				drops(1)
			})
		}
	}
}

// The same for the store destroy and cleanup read through. They ask for one
// branch; the second one here has the gap where the fetch itself doesn't look.
// The store is whole, or there is none.
func TestSeedAGapInABranchTheScanNames(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		t.Run(fmt.Sprintf("refuse %v", refuse), func(t *testing.T) {
			logDrops(t)
			f := newSeedFixture(t)
			f.history(t)
			f.side(t)
			f.feature(t)
			f.makeMirror(t)
			f.squash(t)
			dropObject(t, f.mirror, "side~1:side.txt", "main:README")
			e := f.seedPolicy(t).Env
			drops := f.watchDrops(t, e, refuse)
			ids := []string{gitRun(t, f.remote, "rev-parse", "main"), gitRun(t, f.remote, "rev-parse", "side")}
			objects, err := e.ScanFetch(context.Background(), f.clone, "origin", ids)
			drops(1)
			if refuse {
				if err == nil {
					t.Error("the scan got a store with a file missing; want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			gitRun(t, filepath.Dir(objects), "rev-list", "--objects", "--quiet", ids[0], ids[1])
		})
	}
}

// side adds a branch of three commits to the remote, each changing one file.
func (f *seedFixture) side(t *testing.T) {
	t.Helper()
	gitRun(t, f.other, "checkout", "-q", "-b", "side")
	for _, v := range []string{"1", "2", "3"} {
		commitFile(t, f.other, "side.txt", v+"\n", "side "+v)
	}
	gitRun(t, f.other, "push", "-q", "origin", "side")
	gitRun(t, f.other, "checkout", "-q", "main")
}

// newest gives the branches' own newest commits. The history of one of them
// must not crowd out the others.
func TestSeedNamesBranchesAndNotTheirHistory(t *testing.T) {
	f := newSeedFixture(t)
	f.side(t)
	f.history(t)
	f.makeMirror(t)
	main, side := gitRun(t, f.mirror, "rev-parse", "main"), gitRun(t, f.mirror, "rev-parse", "side")
	p := f.seedPolicy(t)
	st, err := p.Env.newStoreAs("shared-")
	if err != nil {
		t.Fatal(err)
	}
	defer st.remove()
	ids := []string{main, side}
	if err := st.packFrom(context.Background(), repoDirs{GitDir: f.mirror}, callOpts{}, ids, "the mirror's objects", true); err != nil {
		t.Fatal(err)
	}
	got, err := st.newest(context.Background(), ids, seedGround)
	if err != nil || len(got) != 2 || !slices.Contains(got, main) || !slices.Contains(got, side) {
		t.Errorf("newest gives %v, %v; want main %s and side %s alone", got, err, main, side)
	}
}

// The remote doesn't answer at all. The mirror holds everything and still
// can't say what the remote has now, so the unit stays.
func TestSeedASilentRemoteKeeps(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.feature(t)
	f.squash(t)
	f.makeMirror(t)
	f.down.Store(true)
	keepWith(t, f.evaluate(t), "clone URL unreachable")
}

// A replacement ref in the mirror puts a commit with the unit's change in the
// place of main. It is the mirror's word, not the remote's: the unit stays.
func TestSeedAReplacementRefIsIgnored(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.feature(t)
	f.makeMirror(t)
	main := gitRun(t, f.remote, "rev-parse", "main")
	gitRun(t, f.clone, "push", "-q", f.mirror, "feature:refs/heads/theirs")
	gitRun(t, f.mirror, "replace", main, "refs/heads/theirs")
	keepWith(t, f.evaluate(t), "commits the clone URL does not show", "branch feature")
}

// Without a mirror niwa made for this repository the check fetches all of it,
// as it did before mirrors.
func TestSeedWithoutAUsableMirrorFetchesAll(t *testing.T) {
	logDrops(t)
	for name, set := range map[string]func(t *testing.T, f *seedFixture){
		"no mirror": func(*testing.T, *seedFixture) {},
		"a link niwa didn't make": func(t *testing.T, f *seedFixture) {
			f.makeMirror(t)
			link := mirror.StablePath(f.home, f.root, "app")
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(f.mirror, link); err != nil {
				t.Fatal(err)
			}
		},
		"another repository's mirror": func(t *testing.T, f *seedFixture) {
			f.makeMirror(t)
			if err := os.RemoveAll(f.mirror); err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(filepath.Dir(f.home), "unrelated")
			gitRun(t, f.home, "init", "-q", "-b", "main", src)
			commitFile(t, src, "a.txt", "a\n", "unrelated")
			gitRun(t, f.home, "clone", "-q", "--mirror", src, f.mirror)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSeedFixture(t)
			f.feature(t)
			f.squash(t)
			set(t, f)
			if v := f.evaluate(t); v.Kind != Reap {
				t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
			}
			if b := f.sent.Load(); b < bigFile/2 {
				t.Errorf("the fetches brought %d bytes; want main's whole history", b)
			}
		})
	}
}

// The mirror's objects vanish between the lookup and the packing, as when a
// rebuild swaps it. The check fetches all of it, and keeps when it can't.
func TestSeedAMirrorThatVanishesWhileRead(t *testing.T) {
	logDrops(t)
	for name, noFetch := range map[string]bool{"remote delivers": false, "remote refuses": true} {
		t.Run(name, func(t *testing.T) {
			f := newSeedFixture(t)
			f.feature(t)
			f.squash(t)
			f.makeMirror(t)
			f.noFetch.Store(noFetch)
			p := f.seedPolicy(t)
			var once sync.Once
			p.Env.observe = func(r repoDirs, args []string) {
				if r.GitDir == f.mirror && slices.Contains(args, "pack-objects") {
					once.Do(func() {
						if err := os.RemoveAll(filepath.Join(f.mirror, "objects", "pack")); err != nil {
							t.Error(err)
						}
					})
				}
			}
			want := Reap
			if noFetch {
				want = Keep
			}
			if v := Evaluate(context.Background(), f.unit(), p); v.Kind != want {
				t.Errorf("verdict %s %+v; want %s", v.Kind, v.Checks, want)
			}
			if _, err := os.Stat(filepath.Join(f.mirror, "objects", "pack")); err == nil {
				t.Error("the mirror's objects never went; this shows nothing")
			}
		})
	}
}

// The local work runs past its limit. What was copied is thrown away and the
// check fetches all of it, and keeps when it can't.
func TestSeedPastItsLocalLimitFetchesAll(t *testing.T) {
	logDrops(t)
	saved := seedLocalLimit
	t.Cleanup(func() { seedLocalLimit = saved })
	f := newSeedFixture(t)
	f.feature(t)
	f.squash(t)
	f.makeMirror(t)
	seedLocalLimit = time.Millisecond
	if v := f.evaluate(t); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
	}
	if b := f.sent.Load(); b < bigFile/2 {
		t.Errorf("the fetches brought %d bytes; want main's whole history", b)
	}
	f.noFetch.Store(true)
	if v := f.evaluate(t); v.Kind != Keep {
		t.Errorf("verdict %s %+v with no fetch answered; want the unit kept", v.Kind, v.Checks)
	}
}

// Every borrower on the host reads the mirror, so a pass leaves each file in
// it as it was, whether it takes all it needs from there or a part.
func TestSeedLeavesTheMirrorAsItWas(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.feature(t)
	f.makeMirror(t)
	f.squash(t)
	before := snapshot(t, filepath.Dir(filepath.Dir(f.mirror)))
	if v := f.evaluate(t); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
	}
	if snapshot(t, filepath.Dir(filepath.Dir(f.mirror))) != before {
		t.Error("the pass changed the mirror")
	}
}

// Refs can name tags, and tags can name files and trees. A ref on a file or a
// tree isn't a commit's history: it's fetched by itself and stops nothing.
func TestSeedRefsThatNameNoCommit(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.history(t)
	f.feature(t)
	f.squash(t)
	gitRun(t, f.remote, "tag", "-a", "-m", "release", "v1", "main~1")
	gitRun(t, f.remote, "tag", "-a", "-m", "a file", "readme-tag", "main:README")
	gitRun(t, f.remote, "update-ref", "refs/tags/a-file", "main:README")
	gitRun(t, f.remote, "update-ref", "refs/tags/a-tree", "main^{tree}")
	f.makeMirror(t)
	if v := f.evaluate(t); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
	}
	if b := f.sent.Load(); b > smallFetch {
		t.Errorf("the fetches brought %d bytes; want no history", b)
	}
}

// Which histories the check reads for a branch that landed as another commit
// and was then deleted, and that none of it is fetched.
func TestSeedALandedBranchWithAPullRequest(t *testing.T) {
	logDrops(t)
	for _, c := range []struct {
		name           string
		amended, below bool
		pull           bool
		// stores is how many histories were read: the listed refs' commits,
		// and main's when those didn't settle it.
		stores int
	}{
		// The remote lists the pull request's head, which is the commit. The
		// clone's own main is behind, so the listed refs' commits are read for
		// that alone.
		{name: "listed as the pull request's head", pull: true, stores: 1},
		// An ancestor of that head: the listed refs' commits settle it.
		{name: "a commit below the pull request's head", pull: true, below: true, stores: 1},
		// The version before the amend is on no ref of the clone, so no store
		// is asked about it. It's a leftover (leftover.go), let go because the
		// pull request's head has the same files.
		{name: "amended before the push", pull: true, amended: true, stores: 1},
		// No ref reaches the commit at all, so main's content has to.
		{name: "no pull request ref", stores: 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newSeedFixture(t)
			first := f.feature(t)
			if c.amended {
				gitRun(t, f.clone, "commit", "-q", "--amend", "-m", "feature work, reworded")
				first = gitRun(t, f.clone, "rev-parse", "HEAD")
			}
			head := first
			if c.below {
				head = commitFile(t, f.clone, "feature.txt", "f\ng\n", "more feature work")
			}
			gitRun(t, f.clone, "push", "-q", "origin", "feature")
			gitRun(t, f.other, "fetch", "-q", "origin")
			gitRun(t, f.other, "merge", "-q", "--squash", "origin/feature")
			gitRun(t, f.other, "commit", "-q", "-m", "feature (#1)")
			gitRun(t, f.other, "push", "-q", "origin", "main", ":feature")
			if c.pull {
				gitRun(t, f.remote, "update-ref", "refs/pull/1/head", head)
			}
			if c.below {
				gitRun(t, f.clone, "reset", "-q", "--hard", first)
				gitRun(t, f.clone, "update-ref", "-d", "refs/remotes/origin/feature")
			}
			f.makeMirror(t)
			p := f.seedPolicy(t)
			v := Evaluate(context.Background(), f.unit(), p)
			if v.Kind != Reap {
				t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
			}
			if c.amended && (len(v.LetGo) != 1 || v.LetGo[0].Reason != goSameFiles) {
				t.Errorf("let go %+v; want the version before the amend, for its files", v.LetGo)
			}
			if got := len(sharedLeft(t, p.Env)); got != c.stores {
				t.Errorf("the check read %d histories; want %d", got, c.stores)
			}
			if n := f.fetches.Load(); n != 0 {
				t.Errorf("%d fetches; want none with all of it in the mirror", n)
			}
		})
	}
}

// The scan behind destroy and cleanup brings main's history the same way.
func TestSeedTheScansFetch(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.history(t)
	f.makeMirror(t)
	scan := func(t *testing.T, id string) error {
		t.Helper()
		e := f.seedPolicy(t).Env
		f.fetches.Store(0)
		f.sent.Store(0)
		objects, err := e.ScanFetch(context.Background(), f.clone, "origin", []string{id})
		if err != nil {
			return err
		}
		gitRun(t, filepath.Dir(objects), "rev-list", "--objects", "--quiet", id)
		return nil
	}
	if err := scan(t, gitRun(t, f.remote, "rev-parse", "main")); err != nil {
		t.Fatal(err)
	}
	if n := f.fetches.Load(); n != 0 {
		t.Errorf("%d fetches; want none with main in the mirror", n)
	}
	f.squash(t)
	main := gitRun(t, f.remote, "rev-parse", "main")
	if err := scan(t, main); err != nil {
		t.Fatal(err)
	}
	if n, b := f.fetches.Load(), f.sent.Load(); n == 0 || b > smallFetch {
		t.Errorf("%d fetches brought %d bytes; want the difference alone", n, b)
	}
	f.noFetch.Store(true)
	if err := scan(t, main); err == nil || !strings.Contains(err.Error(), "fetching from origin") {
		t.Errorf("the scan's fetch of a main out of reach gave %v; want its failure", err)
	}
}
