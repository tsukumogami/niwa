package removal

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// A unit whose work landed as a squash fills two stores, one of commits and
// one of main. Under WithSeedLimit they share one limit: when the first used
// it up, the second takes nothing from the mirror and is fetched whole, and
// the unit stays when that can't be. A store with a limit of its own isn't
// touched by what the first one used.
func TestSeedTwoStoresOfAUnitShareTheLimit(t *testing.T) {
	logDrops(t)
	for _, c := range []struct {
		name            string
		shared, noFetch bool
		want            Kind
		whole           bool
	}{
		{"shared", true, false, Reap, true},
		{"shared, the remote sends nothing", true, true, Keep, false},
		{"a limit each", false, true, Reap, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newSeedFixture(t)
			f.feature(t)
			f.squash(t)
			f.makeMirror(t)
			f.noFetch.Store(c.noFetch)
			ctx := context.Background()
			if c.shared {
				ctx = WithSeedLimit(ctx)
			}
			budget := seedBudget(ctx)
			p := f.seedPolicy(t)
			walked := false
			p.Env.observe = func(_ repoDirs, args []string) {
				// The commits' store is walked last, so it still completes
				// within the time it was given.
				if !walked && args[0] == "rev-list" && slices.Contains(args, "--count") {
					walked = true
					budget.mu.Lock()
					budget.left = 0
					budget.mu.Unlock()
				}
			}
			if v := Evaluate(ctx, f.unit(), p); v.Kind != c.want {
				t.Errorf("verdict %s %+v; want %s", v.Kind, v.Checks, c.want)
			}
			if !walked {
				t.Fatal("no store was filled from the mirror; this shows nothing")
			}
			if b := f.sent.Load(); (b >= bigFile/2) != c.whole {
				t.Errorf("the fetches brought %d bytes; want main's whole history: %v", b, c.whole)
			}
		})
	}
}

// A unit's repositories are read at once. The time they work side by side
// comes off the limit once, not once for each.
func TestSeedLimitCountsTimeSpentSideBySideOnce(t *testing.T) {
	const limit = time.Hour
	b := &localBudget{left: limit}
	var together, done sync.WaitGroup
	start := time.Now()
	for range 4 {
		together.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			_ = b.run(context.Background(), func(context.Context) error {
				together.Done()
				together.Wait()
				time.Sleep(50 * time.Millisecond)
				return nil
			})
		}()
	}
	done.Wait()
	elapsed := time.Since(start)
	if used := limit - b.left; used < 50*time.Millisecond || used > elapsed {
		t.Errorf("four at once took %s off the limit in %s; want the time that passed", used, elapsed)
	}
	// Nothing runs now, so no time comes off.
	before := b.left
	time.Sleep(20 * time.Millisecond)
	if left := b.tick(0); left != before {
		t.Errorf("%s came off the limit while nothing ran", before-left)
	}
}

// rootCommit makes a commit with no parent in other and returns its id.
func (f *seedFixture) rootCommit(t *testing.T, message string, when time.Time) string {
	t.Helper()
	cmd := exec.Command("git", "commit-tree", "-F", "-", "HEAD^{tree}")
	cmd.Dir = f.other
	cmd.Stdin = strings.NewReader(message)
	date := fmt.Sprintf("%d +0000", when.Unix())
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// newerBranches gives the remote n branches with no history in common with
// anything else, all newer than the rest.
func (f *seedFixture) newerBranches(t *testing.T, n int) {
	t.Helper()
	if n == 0 {
		return
	}
	push := []string{"push", "-q", "origin"}
	for i := range n {
		id := f.rootCommit(t, fmt.Sprintf("branch %d", i), time.Now().Add(time.Hour+time.Duration(i)*time.Second))
		push = append(push, fmt.Sprintf("%s:refs/heads/newer-%d", id, i))
	}
	gitRun(t, f.other, push...)
}

// The mirror holds more branches newer than its main than a fetch names as
// already there. Its main is named all the same, or main's whole history
// would come again.
func TestSeedNamesTheMirrorsMainAmongManyNewerBranches(t *testing.T) {
	logDrops(t)
	f := newSeedFixture(t)
	f.history(t)
	f.feature(t)
	f.newerBranches(t, 2*seedGround)
	f.makeMirror(t)
	f.squash(t)
	if v := f.evaluate(t); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the landed work held", v.Kind, v.Checks)
	}
	if n, b := f.fetches.Load(), f.sent.Load(); n == 0 || b > smallFetch {
		t.Errorf("%d fetches brought %d bytes; want the difference alone", n, b)
	}
}

// A fetch names only some of what the store already has. A branch left out
// has its history sent again, and that is all: whether the unit's commit is
// on the remote gets the answer it gets with every branch named, and with no
// mirror at all.
func TestSeedNamingTooFewCommitsOnlyCostsBytes(t *testing.T) {
	logDrops(t)
	for _, c := range []struct {
		name    string
		landed  bool
		newer   int
		want    Kind
		history bool // the branch's history is sent again
	}{
		{"on the remote, branch named", true, 0, Reap, false},
		{"on the remote, branch left out", true, 2 * seedGround, Reap, true},
		{"not on the remote, branch named", false, 0, Keep, false},
		{"not on the remote, branch left out", false, 2 * seedGround, Keep, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newSeedFixture(t)
			long := make([]byte, 2*smallFetch)
			if _, err := rand.Read(long); err != nil {
				t.Fatal(err)
			}
			aside := f.rootCommit(t, base64.StdEncoding.EncodeToString(long), time.Now())
			gitRun(t, f.other, "push", "-q", "origin", aside+":refs/heads/aside")
			// A second branch stays at that commit, so the store has it from
			// the mirror once the first has moved on.
			gitRun(t, f.other, "fetch", "-q", "origin", "aside")
			gitRun(t, f.other, "push", "-q", "origin", "FETCH_HEAD:refs/heads/stays")
			f.newerBranches(t, c.newer)
			f.makeMirror(t)

			gitRun(t, f.clone, "fetch", "-q", "origin", "aside")
			gitRun(t, f.clone, "checkout", "-q", "-b", "work", "FETCH_HEAD")
			commitFile(t, f.clone, "work.txt", "w\n", "the unit's work")
			if c.landed {
				gitRun(t, f.clone, "push", "-q", "origin", "work:aside")
			}
			// The branch moves on, so its listed id is none the clone or the
			// mirror has, and the unit's commit has to be found below it.
			gitRun(t, f.other, "fetch", "-q", "origin", "aside")
			gitRun(t, f.other, "checkout", "-q", "-b", "aside", "FETCH_HEAD")
			commitFile(t, f.other, "more.txt", "m\n", "more on the branch")
			gitRun(t, f.other, "push", "-q", "origin", "aside")

			v := f.evaluate(t)
			if v.Kind != c.want {
				t.Errorf("verdict %s %+v; want %s", v.Kind, v.Checks, c.want)
			}
			if n, b := f.fetches.Load(), f.sent.Load(); n == 0 || (b > smallFetch) != c.history {
				t.Errorf("%d fetches brought %d bytes; want the branch's history sent again: %v", n, b, c.history)
			}
			if err := os.Remove(mirror.StablePath(f.home, f.root, "app")); err != nil {
				t.Fatal(err)
			}
			if plain := f.evaluate(t); plain.Kind != v.Kind {
				t.Errorf("verdict %s with the mirror, %s without", v.Kind, plain.Kind)
			}
		})
	}
}
