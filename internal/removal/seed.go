package removal

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// A scratch store is filled from the proof remote. Most of what it asks for
// is on the host already, in the workspace's mirror of the same repository,
// so the store is first filled from there and only the rest is fetched.
//
// The mirror saves the download and answers nothing. It keeps branches the
// remote has deleted and history the remote has rewritten, so an object being
// in it, or in a store filled from it, says nothing about the remote. What
// is copied is the history of the ids the remote listed in this pass and,
// when the mirror lacks one of them, of the mirror's own default branch, to
// fetch only the difference. What counts as held is still decided from the
// listed ids alone, by what they reach (held.go).
//
// The mirror is only read, with no lock taken, and nothing in it is trusted.
// index-pack hashes every object from its content, so a damaged object
// arrives under another id and is missing under its own. A refresh or a
// rebuild running meanwhile, a shallow file, or an alternates file that names
// a store that is gone can each leave history out; replace refs, grafts and
// commit-graph files are off for every git call here (gitOverrides, gitEnv).
// Whatever is left out, the walk at the end finds, and a store that fails it
// is removed and filled from the remote alone, as when there is no mirror.

// seedLocalLimit bounds the work seeding does on this host: the lookup, the
// packing, the hashing and the walk, without the fetch between them. The
// stores a pass fills for one unit share one limit (WithSeedLimit), since the
// unit's judging has one budget for all of them. The slowest unit measured,
// with thirteen repositories, the largest of about 9,000 commits, and both
// stores needed for four of them, took 4.3 s on an idle host and 7.9 s on one
// with twice as many busy programs as cores. A lower limit would drop the work
// on a busy host for just the units that need it most. This one leaves 7 of
// the 15 s a unit's judging gets, for a full fetch or for saying why there was
// none. A variable so a test can watch it run out.
var seedLocalLimit = 8 * time.Second

// seedDropped, when set, is told why the store at dir, filled from a mirror,
// was dropped and everything fetched instead. Nothing else shows it: the fetch
// takes longer, and when it can't be made the unit stays, as with no mirror.
// Only tests set it, and it may be called from several goroutines at once.
var seedDropped func(dir string, err error)

// seedGround bounds how many commits a fetch names as already there: the
// mirror's own default branch and the newest others, whose history covers most
// of the rest. git sends 16 in its first request, and each request more is
// another round trip before the remote starts to send.
const seedGround = 16

// errNoSeed is a mirror that holds nothing of what is asked and has no default
// branch to give either. A repository with no mirror never gets this far:
// seededStore stops before it.
var errNoSeed = errors.New("the mirror holds nothing asked for")

// localBudget is what is left of a seedLocalLimit. A unit's repositories are
// read at once and share it, so it runs down while any of them works, not once
// for each.
type localBudget struct {
	mu      sync.Mutex
	left    time.Duration // as of since, while running is above 0
	since   time.Time
	running int
}

type seedLimitKey struct{}

// WithSeedLimit gives everything judged under ctx one limit for the local work
// of filling its stores from the workspace's mirrors. Without it each store
// has a limit of its own, as when a person's destroy or cleanup asks: that
// judges one instance under a longer limit than a pass gives each of its own.
func WithSeedLimit(ctx context.Context) context.Context {
	return context.WithValue(ctx, seedLimitKey{}, &localBudget{left: seedLocalLimit})
}

// seedBudget is the limit ctx carries, or a new one.
func seedBudget(ctx context.Context) *localBudget {
	if b, ok := ctx.Value(seedLimitKey{}).(*localBudget); ok {
		return b
	}
	return &localBudget{left: seedLocalLimit}
}

// tick takes the time since the last call from what is left, when something
// ran meanwhile, and changes how many run by n. It returns what is left.
func (b *localBudget) tick(n int) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.running > 0 {
		b.left -= now.Sub(b.since)
	}
	b.since = now
	b.running += n
	return b.left
}

// run runs f under what is left of the budget and takes the time it used.
// An error names the whole limit, not what this call had left of it.
func (b *localBudget) run(ctx context.Context, f func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeoutCause(ctx, b.tick(1), &TimeLimit{D: seedLocalLimit})
	defer cancel()
	err := f(ctx)
	b.tick(-1)
	if err == nil {
		err = ctx.Err()
	}
	if c := cutOff(ctx, err); c != nil {
		return c
	}
	return err
}

// mirrorDropped is why a store filled from a mirror was dropped and everything
// fetched instead, for a reader who sees that fetch fail too. A nil one, as
// when there is no mirror or the remote was the one that failed, says nothing.
type mirrorDropped struct {
	part int // which part's mirror
	why  string
}

// note is what to add to the reason part's own fetch failed for, or "".
func (m *mirrorDropped) note(part int) string {
	if m == nil || m.part != part {
		return ""
	}
	return "; the workspace's mirror of it couldn't be used: " + m.why
}

// noted is err with note added.
func (m *mirrorDropped) noted(part int, err error) error {
	if note := m.note(part); note != "" {
		return &notedError{err: err, note: note}
	}
	return err
}

// notedError is a failed fetch with what to add about the mirror.
type notedError struct {
	err  error
	note string
}

func (e *notedError) Error() string { return e.err.Error() + e.note }
func (e *notedError) Unwrap() error { return e.err }

// MirrorNote is the part about the mirror alone, for the scan, which words a
// fetch that ran out of its time itself.
func (e *notedError) MirrorNote() string { return e.note }

// droppedFor is the mirrorDropped for a copy that failed with err, or nil when
// err says nothing about the mirror: it holds nothing asked for, or the time
// the whole instance has ran out, which the fetch then says itself.
func droppedFor(part int, err error) *mirrorDropped {
	var c *cutOffError
	switch {
	case errors.Is(err, errNoSeed):
		return nil
	case errors.As(err, &c):
		if !c.own {
			return nil
		}
		return &mirrorDropped{part: part, why: "copying from it " + c.how}
	}
	return &mirrorDropped{part: part, why: err.Error()}
}

// seededStore returns a new store holding the history of every part's ids,
// filled from the workspace's mirrors and, for what they lack, from the
// part's URL. commitsOnly leaves trees and blobs out, as fetchCommits does.
// It returns a nil store when any step fails or the local work runs past its
// limit; the caller then fills a store from the remotes alone, and what that
// fetch says is what the pass reports. When the mirror was why, dropped says
// so, for the caller to add should that fetch fail.
func (e *Env) seededStore(ctx context.Context, prefix string, parts []fetchPart, commitsOnly bool) (st *store, dropped *mirrorDropped) {
	// An older git can't fetch commits without their trees. Whole history
	// would work there, but isn't worth a second way through for a git that
	// old: it fetches everything, as without a mirror.
	if !e.gitVersion.atLeast(partialFetchVersion.major, partialFetchVersion.minor) {
		return nil, nil
	}
	var mirrors []string
	for _, p := range parts {
		dir := ""
		if len(p.wants) > 0 {
			if dir = e.mirrorOf(p.url); dir == "" {
				return nil, nil
			}
		}
		mirrors = append(mirrors, dir)
	}
	st, err := e.newStoreAs(prefix)
	if err != nil {
		return nil, nil
	}
	budget := seedBudget(ctx)
	for i, p := range parts {
		if len(p.wants) == 0 {
			continue
		}
		if fromRemote, err := st.seed(ctx, budget, mirrors[i], p, commitsOnly); err != nil {
			if seedDropped != nil {
				seedDropped(st.dir, err)
			}
			st.remove()
			if fromRemote {
				return nil, nil
			}
			return nil, droppedFor(i, err)
		}
	}
	return st, nil
}

// mirrorOf is the real path of the workspace's mirror of the repository url
// names, or "" when there is none niwa made and the user owns. The mirror is
// found by the repository's name in url, which another owner's repository may
// share. Its ids are then not in the mirror, which looks the same as a mirror
// that is behind: the mirror's default branch is copied for nothing, and the
// ids are fetched whole. A repository the workspace's config gives another name
// than its URL has its mirror under that name, so it isn't found here and
// everything is fetched, as without a mirror.
func (e *Env) mirrorOf(url string) string {
	name := strings.TrimSuffix(strings.TrimRight(url, "/"), ".git")
	name = name[strings.LastIndexAny(name, "/:")+1:]
	target, err := mirror.LinkedStore(e.Home, e.Root, name)
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(mirror.StablePath(e.Home, e.Root, name)), target)
}

// seed brings p's ids and their history into the store: from the mirror at
// dir what it holds, from p.url the rest. It fails unless every id's history
// is then complete in the store. fromRemote is set when the fetch from p.url is
// what failed.
func (st *store) seed(ctx context.Context, budget *localBudget, dir string, p fetchPart, commitsOnly bool) (fromRemote bool, err error) {
	var missing, ground []string
	err = budget.run(ctx, func(ctx context.Context) error {
		held, lacking, head, err := st.e.mirrorHolds(ctx, dir, p.wants, commitsOnly)
		if err != nil {
			return err
		}
		missing = lacking
		if len(missing) > 0 && head != "" {
			// The remote has something newer than the mirror. The mirror's
			// own default branch most often is a little behind it, and
			// spares fetching all but the difference.
			held = append(held, head)
		}
		if len(held) == 0 {
			return errNoSeed
		}
		if err := st.packFrom(ctx, repoDirs{GitDir: dir}, callOpts{}, held, "the mirror's objects", commitsOnly); err != nil {
			return err
		}
		if len(missing) > 0 {
			ground, err = st.newest(ctx, held, seedGround)
			if len(ground) == seedGround && head != "" && !slices.Contains(ground, head) {
				// Newer branches filled the list. The default branch
				// covers more than any one of them.
				ground[len(ground)-1] = head
			}
		}
		return err
	})
	if err != nil {
		return false, err
	}
	if len(missing) > 0 {
		var tips []string
		for _, id := range ground {
			tips = append(tips, "--negotiation-tip="+id)
		}
		if commitsOnly {
			err = st.fetchCommits(ctx, p.url, missing, tips...)
		} else {
			err = st.fetchWith(ctx, p.url, missing, tips...)
		}
		if err != nil {
			return true, err
		}
	}
	// Whether or not there was a fetch: one that succeeded doesn't show that
	// what was copied is whole. A commits-only one takes a missing commit for
	// one the remote can still send, and any other checks only what it asked
	// for, not the wanted ids the mirror held.
	return false, budget.run(ctx, func(ctx context.Context) error {
		return st.walkAll(ctx, p.wants, !commitsOnly)
	})
}

// mirrorHolds splits ids into those the mirror at dir holds and those it
// lacks, and returns the commit its own HEAD names, "" for none. A store of
// commits only takes no tree or blob from the mirror, so an id that names
// one there counts as lacking.
func (e *Env) mirrorHolds(ctx context.Context, dir string, ids []string, commitsOnly bool) (held, missing []string, head string, err error) {
	cmd, err := e.gitCommand(ctx, repoDirs{GitDir: dir}, callOpts{}, "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, nil, "", err
	}
	const headSpec = "HEAD^{commit}"
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n" + headSpec + "\n")
	out, err := run(ctx, cmd)
	if err != nil {
		return nil, nil, "", stepErr("reading the mirror", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != len(ids)+1 {
		return nil, nil, "", fmt.Errorf("reading the mirror: %d answers for %d names", len(lines), len(ids)+1)
	}
	for i, id := range ids {
		name, kind, _ := strings.Cut(lines[i], " ")
		switch {
		case name != id:
			return nil, nil, "", fmt.Errorf("reading the mirror: a line does not parse: %q", lines[i])
		case kind == "commit", kind == "tag", !commitsOnly && kind != "missing":
			held = append(held, id)
		default:
			missing = append(missing, id)
		}
	}
	if name, kind, _ := strings.Cut(lines[len(ids)], " "); kind == "commit" && isObjectID(name) {
		head = name
	}
	return held, missing, head, nil
}

// newest is the n newest commits ids name in the store. --max-count comes
// first: after --no-walk it turns git's walk on again, and the answer would be
// the n newest commits of the whole history.
func (st *store) newest(ctx context.Context, ids []string, n int) ([]string, error) {
	cmd, err := st.storeCall(ctx, false, callOpts{}, "rev-list", "--max-count="+strconv.Itoa(n), "--no-walk", "--stdin")
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	out, err := run(ctx, cmd)
	if err != nil {
		return nil, stepErr("reading the store", err)
	}
	return strings.Fields(string(out)), nil
}

// walkAll reads the whole history of ids in the store, down to each first
// commit, and with objects every tree and blob of it too. It fails when any
// of it is missing.
func (st *store) walkAll(ctx context.Context, ids []string, objects bool) error {
	args := []string{"rev-list", "--count"}
	if objects {
		args = append(args, "--objects")
	}
	cmd, err := st.storeCall(ctx, false, callOpts{}, append(args, "--stdin")...)
	if err != nil {
		return err
	}
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	if _, err := run(ctx, cmd); err != nil {
		return stepErr("walking the store", err)
	}
	return nil
}
