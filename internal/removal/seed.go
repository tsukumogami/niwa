package removal

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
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
// is copied starts from the ids the remote listed in this pass, and what
// counts as held is still decided from those ids alone, by what they reach
// (held.go).
//
// The mirror is only read, with no lock taken, and nothing in it is trusted.
// index-pack hashes every object from its content, so a damaged object
// arrives under another id and is missing under its own. A refresh or a
// rebuild running meanwhile, a shallow file, or an alternates file that names
// a store that is gone can each leave history out; replace refs, grafts and
// commit-graph files are off for every git call here (gitOverrides, gitEnv).
// Whatever is left out, the walk at the end finds, and a store that fails it
// is removed and filled from the remote alone, as when there is no mirror.

// seedLocalLimit bounds the work one store's seeding does on this host: the
// lookup, the packing, the hashing and the walk, without the fetch between
// them. The largest repository measured, about 9,000 commits, took 1.8 s with
// four repositories read at once, as a unit's are, and 2.5 s with thirteen,
// so the limit is over twice the slowest. A lower one would drop the work on a
// busy host for just the units that need it most. It still leaves more than
// half of the 15 s a unit's judging gets for the full fetch. A variable so a
// test can watch it run out.
var seedLocalLimit = 6 * time.Second

// seedGround bounds how many commits a fetch names as already there. The
// newest ones cover the rest, whose history they share.
const seedGround = 50

// errNoSeed is a mirror that has nothing to give: none for the repository, or
// one that holds nothing of what is asked.
var errNoSeed = errors.New("the mirror holds nothing asked for")

// localBudget is what is left of a store's seedLocalLimit.
type localBudget struct{ left time.Duration }

// run runs f under what is left of the budget and takes the time it used.
func (b *localBudget) run(ctx context.Context, f func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, b.left)
	defer cancel()
	start := time.Now()
	err := f(ctx)
	b.left -= time.Since(start)
	if err == nil {
		err = ctx.Err()
	}
	return err
}

// seededStore returns a new store holding the history of every part's ids,
// filled from the workspace's mirrors and, for what they lack, from the
// part's URL. commitsOnly leaves trees and blobs out, as fetchCommits does.
// It returns nil when any step fails or the local work runs past its limit;
// the caller then fills a store from the remotes alone, and what that fetch
// says is what the pass reports.
func (e *Env) seededStore(ctx context.Context, prefix string, parts []fetchPart, commitsOnly bool) *store {
	// An older git can't fetch commits without their trees.
	if !e.gitVersion.atLeast(partialFetchVersion.major, partialFetchVersion.minor) {
		return nil
	}
	var mirrors []string
	for _, p := range parts {
		dir := ""
		if len(p.wants) > 0 {
			if dir = e.mirrorOf(p.url); dir == "" {
				return nil
			}
		}
		mirrors = append(mirrors, dir)
	}
	st, err := e.newStoreAs(prefix)
	if err != nil {
		return nil
	}
	budget := &localBudget{left: seedLocalLimit}
	for i, p := range parts {
		if len(p.wants) == 0 {
			continue
		}
		if err := st.seed(ctx, budget, mirrors[i], p, commitsOnly); err != nil {
			st.remove()
			return nil
		}
	}
	return st
}

// mirrorOf is the real path of the workspace's mirror of the repository url
// names, or "" when there is none niwa made and the user owns. The mirror is
// found by the repository's name in url, which another owner's repository may
// share; its ids are then simply not in the mirror.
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
// is then complete in the store.
func (st *store) seed(ctx context.Context, budget *localBudget, dir string, p fetchPart, commitsOnly bool) error {
	var missing, ground []string
	err := budget.run(ctx, func(ctx context.Context) error {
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
		var filter []string
		if commitsOnly {
			filter = []string{"--filter=tree:0"}
		}
		if err := st.packFrom(ctx, repoDirs{GitDir: dir}, callOpts{}, held, "the mirror's objects", filter...); err != nil {
			return err
		}
		if len(missing) > 0 {
			ground, err = st.newest(ctx, held)
		}
		return err
	})
	if err != nil {
		return err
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
			return err
		}
	}
	// Whether or not there was a fetch: a commits-only one succeeds over a
	// gap in what was copied, taking the missing commit for one the remote
	// can still send.
	return budget.run(ctx, func(ctx context.Context) error {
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
	out, err := run(cmd)
	if err != nil {
		return nil, nil, "", fmt.Errorf("reading the mirror: %v", err)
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

// newest is the seedGround newest commits ids name in the store.
func (st *store) newest(ctx context.Context, ids []string) ([]string, error) {
	cmd, err := st.storeCall(ctx, false, callOpts{}, "rev-list", "--no-walk", "--max-count="+strconv.Itoa(seedGround), "--stdin")
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("reading the store: %v", err)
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
	if _, err := run(cmd); err != nil {
		return fmt.Errorf("walking the store: %v", err)
	}
	return nil
}
