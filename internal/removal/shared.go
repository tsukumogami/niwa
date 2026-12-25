package removal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
)

// The held check fetches, for each repository of each unit, the proof
// remotes' history into scratch stores: the commits of every ref the remotes
// list, and each remote default branch's whole history. Every instance of a
// workspace clones the same repositories, and the remotes' refs are read once
// per pass (lsRemote), so those fetches bring the same objects again for every
// unit. A pass keeps each such store for its later units instead.
//
// A store is kept under what was fetched into it: each proof remote's URL,
// in the unit's order, with the ids asked of it. A unit is only ever handed a
// store fetched from exactly its own proof remotes for exactly its own ids,
// which is the store it would have fetched for itself; a repository of the
// same name with another remote gets a store of its own. Nothing a unit
// brings in stays: the ancestry store is never written after its fetch, and
// the content store, which takes the unit's own commits and the trees its
// merges write, is used by one unit at a time and put back to the files it
// held after the fetch before the next unit gets it. A store whose fetch
// failed in any part, or whose roll-back failed, isn't kept. The pass removes
// the kept stores with its scratch directory.
//
// Both kinds are filled from the workspace's mirror first, where there is
// one, and fetch only what it lacks (seed.go). A store filled that way can
// hold more than the ids asked for reach: the mirror's own default branch,
// even a version of it the remote has replaced. So a commit being in a store
// never proves it is on a remote; only what the asked ids reach counts.

// sharedStore is one kept store and what it held after its fetch.
type sharedStore struct {
	// mu is held while the store is fetched, and for a content store for
	// the whole of one unit's use.
	mu sync.Mutex
	st *store
	// files is every path under the store after its fetch, relative to it,
	// with what it was then: what a content store is put back to, and what a
	// kept store must still match before a later unit is given it.
	files map[string]fileMark
}

// fileMark is what a path under a store was after the fetch: its kind, its
// size and the file it was (device and inode), so a file replaced or grown
// since is seen. Modification times aren't compared, as git freshens an
// object it would write again by touching the file that holds it.
type fileMark struct {
	mode     fs.FileMode
	size     int64
	dev, ino uint64
}

// maxShared bounds how many stores a pass keeps. Past it a unit fetches its
// own and removes it, as before.
const maxShared = 64

// fetchPart is one proof remote's part of a store: its URL and the ids asked
// of it.
type fetchPart struct {
	url   string
	wants []string
}

// sharedKey names a store by its kind and every part fetched into it, in
// order.
func sharedKey(kind string, parts []fetchPart) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%d\x00", kind, len(parts))
	for _, p := range parts {
		wants := append([]string(nil), p.wants...)
		sort.Strings(wants)
		fmt.Fprintf(h, "%d\x00%s\x00%d\x00", len(p.url), p.url, len(wants))
		for _, w := range wants {
			fmt.Fprintf(h, "%s\x00", w)
		}
	}
	return kind + "-" + hex.EncodeToString(h.Sum(nil))
}

// sharedFor is the pass's entry for key, made empty the first time. Once
// the pass keeps maxShared entries, a new key gets an entry of its own that
// nothing else is given, so its store is used once and removed.
func (e *Env) sharedFor(key string) (sh *sharedStore, keep bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.shared == nil {
		e.shared = map[string]*sharedStore{}
	}
	if sh := e.shared[key]; sh != nil {
		return sh, true
	}
	if len(e.shared) >= maxShared {
		return &sharedStore{}, false
	}
	sh = &sharedStore{}
	e.shared[key] = sh
	return sh, true
}

// reuse is the kept store, when there is one and it still holds just what
// its fetch left. One that doesn't is removed and forgotten, so the caller
// fetches its own.
func (sh *sharedStore) reuse() *store {
	if sh.st == nil {
		return nil
	}
	if err := sameFiles(sh.st.dir, sh.files); err != nil {
		sh.st.remove()
		sh.st, sh.files = nil, nil
		return nil
	}
	return sh.st
}

// ancestryStore returns a store holding the commits of every ref each answer
// listed, from the workspace's mirror and that answer's URL: the pass's kept
// one when an earlier unit asked for the same, else a new one. done releases it: nothing for a
// kept store, its removal for one whose fetch failed in part. failed is set,
// with the reason in errs, when the store can't be used at all.
func (e *Env) ancestryStore(ctx context.Context, answers []proofAnswer) (st *store, done func(), errs []string, failed bool) {
	parts := make([]fetchPart, 0, len(answers))
	for _, a := range answers {
		parts = append(parts, fetchPart{url: a.pr.url, wants: wantsOf(a.refs)})
	}
	sh, keep := e.sharedFor(sharedKey("ancestry", parts))
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if st := sh.reuse(); st != nil {
		return st, func() {}, nil, false
	}
	st = e.seededStore(ctx, "shared-", parts, true)
	if st == nil {
		var err error
		st, err = e.newStoreAs("shared-")
		if err != nil {
			return nil, nil, []string{"scratch store unusable: " + err.Error()}, true
		}
		for i, a := range answers {
			err := st.fetchCommits(ctx, a.pr.url, parts[i].wants)
			switch {
			case errors.Is(err, errStoreCap), errors.Is(err, errStoreUnusable):
				// The fetch was killed; nothing the store holds is trusted to
				// be complete, so nothing is held through it.
				st.remove()
				return nil, nil, append(errs, "scratch store unusable: "+err.Error()), true
			case err != nil:
				errs = append(errs, unreachableText(a.pr, fmt.Errorf("fetching its history: %v", err)))
			}
		}
	}
	if !keep || len(errs) > 0 || ctx.Err() != nil {
		return st, st.remove, errs, false
	}
	files, err := storeListing(st.dir)
	if err != nil {
		return st, st.remove, nil, false
	}
	sh.st, sh.files = st, files
	return st, func() {}, nil, false
}

// withContentStore runs use on a store holding each answer's default-branch
// history (wants[i] for answers[i]), from the workspace's mirror and that
// answer's URL. One filled from a mirror that was behind also has the history
// of the mirror's own default branch, so a commit being in the store proves
// nothing; only what wants reach counts. The kept store is held for the whole
// of use and put back after it; a store fetched now is kept for later units
// only when every fetch succeeded. errs gains a remote's fetch failure as
// before. failed is set when the store couldn't be had at all, with the
// reason in errs.
func (e *Env) withContentStore(ctx context.Context, answers []proofAnswer, wants [][]string, errs *[]string, use func(cst *store)) (failed bool) {
	parts := make([]fetchPart, 0, len(answers))
	for i, a := range answers {
		parts = append(parts, fetchPart{url: a.pr.url, wants: wants[i]})
	}
	sh, keep := e.sharedFor(sharedKey("content", parts))
	sh.mu.Lock()
	defer sh.mu.Unlock()

	cst := sh.reuse()
	kept := cst != nil
	if !kept {
		var fetchErrs []string
		// A store of its own, never the ancestry one: a commit that lacks its
		// trees, named to the remote as already here, would make it leave
		// them out.
		cst = e.seededStore(ctx, "shared-", parts, false)
		if cst == nil {
			var err error
			cst, err = e.newStoreAs("shared-")
			if err != nil {
				*errs = append(*errs, "scratch store unusable: "+err.Error())
				return true
			}
			for i, a := range answers {
				err := cst.fetch(ctx, a.pr.url, wants[i])
				switch {
				case errors.Is(err, errStoreCap):
					cst.remove()
					*errs = append(*errs, "scratch store unusable: "+err.Error())
					return true
				case err != nil:
					fetchErrs = append(fetchErrs, unreachableText(a.pr, fmt.Errorf("fetching its default branch: %v", err)))
				}
			}
		}
		*errs = append(*errs, fetchErrs...)
		if keep && len(fetchErrs) == 0 && ctx.Err() == nil {
			if files, err := storeListing(cst.dir); err == nil {
				sh.st, sh.files, kept = cst, files, true
			}
		}
	}
	defer func() {
		if !kept {
			cst.remove()
			return
		}
		if err := rollBack(cst.dir, sh.files); err != nil {
			// What the unit brought in may still be there: the store
			// goes, and a later unit fetches its own.
			cst.remove()
			sh.st, sh.files = nil, nil
		}
	}()
	use(cst)
	return false
}

// storeListing is every path under dir, relative to it, with its mark;
// links are listed, never followed.
func storeListing(dir string) (map[string]fileMark, error) {
	files := map[string]fileMark{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files[rel] = markOf(info)
		return nil
	})
	return files, err
}

// markOf is info's mark. A directory's size isn't compared: it changes as
// entries are added and removed.
func markOf(info fs.FileInfo) fileMark {
	m := fileMark{mode: info.Mode()}
	if !info.IsDir() {
		m.size = info.Size()
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		m.dev, m.ino = uint64(st.Dev), uint64(st.Ino)
	}
	return m
}

// sameFiles reports, as an error, any difference between what dir holds and
// files: a path added, gone, or changed in kind, size or identity.
func sameFiles(dir string, files map[string]fileMark) error {
	now, err := storeListing(dir)
	if err != nil {
		return err
	}
	for rel, m := range now {
		was, ok := files[rel]
		if !ok {
			return fmt.Errorf("the scratch store holds %s, which its fetch didn't leave", rel)
		}
		if was != m {
			return fmt.Errorf("%s in the scratch store changed since its fetch", rel)
		}
	}
	for rel := range files {
		if _, ok := now[rel]; !ok {
			return fmt.Errorf("%s is gone from the scratch store", rel)
		}
	}
	return nil
}

// rollBack removes every path under dir that files doesn't name: the packs,
// loose objects and directories a unit's use added. Then dir must match
// files exactly. Any error means the store may hold something it shouldn't.
func rollBack(dir string, files map[string]fileMark) error {
	var extra []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if _, ok := files[rel]; ok {
			return nil
		}
		extra = append(extra, p)
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range extra {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return sameFiles(dir, files)
}
