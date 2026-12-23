package mirror

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// GoneFrom reports which of ids no store on the host holds for repoID, as
// evidence that a commit clone borrowed from the mirror is lost. Every store
// counts, retired ones too: one of those can still hold a commit the linked
// one was never given.
//
// It returns an error, and no answer, whenever it can't be certain: clone
// doesn't borrow from this mirror, the mirror isn't healthy, or some store of
// the repo can't be read in full. An id missing from the returned map is held
// by a store. It says nothing about the remote. It only reads, in the mirror
// and in clone alike.
func GoneFrom(ctx context.Context, home, workspaceRoot, repoID, clone string, ids []string) (map[string]bool, error) {
	if !ValidRepoID(repoID) {
		return nil, fmt.Errorf("repo id %q can't name a mirror", CleanText(repoID))
	}
	for _, id := range ids {
		if !commitIDPattern.MatchString(id) {
			return nil, fmt.Errorf("%q is not a commit id", CleanText(id))
		}
	}
	if !BorrowsFrom([]string{clone}, home, workspaceRoot, repoID) {
		return nil, errors.New("the clone doesn't borrow from the host mirror")
	}
	_ = prepareEmptyHooks(home)
	ctx = withEmptyHooks(ctx, emptyHooksDir(home))
	mdir := mirrorsDir(home, workspaceRoot)
	if fault := check(ctx, mdir, Repo{ID: repoID}); fault != FaultNone {
		return nil, fmt.Errorf("the host mirror isn't healthy (%s)", fault)
	}

	entries, err := os.ReadDir(filepath.Join(mdir, ".store"))
	if err != nil {
		return nil, fmt.Errorf("listing the host mirror's stores: %w", err)
	}
	gone := map[string]bool{}
	for _, id := range ids {
		gone[id] = true
	}
	for _, e := range entries {
		if !validStoreName(repoID, e.Name()) {
			continue
		}
		if !storeDirSafe(mdir, e.Name()) {
			return nil, fmt.Errorf("the host mirror's store %s is not a directory the user owns", e.Name())
		}
		held, err := storeHolds(ctx, filepath.Join(mdir, ".store", e.Name()), ids)
		if err != nil {
			return nil, fmt.Errorf("reading the host mirror's store %s: %w", e.Name(), err)
		}
		for _, id := range held {
			delete(gone, id)
		}
	}
	return gone, nil
}

// storeHolds returns which of ids store holds. git calls an object it can't
// get at "missing", the same word it uses for one that was never there, so
// the store's files are opened first: only a store that reads in full can
// say an object isn't in it.
func storeHolds(ctx context.Context, store string, ids []string) ([]string, error) {
	if err := objectFilesOpen(filepath.Join(store, "objects")); err != nil {
		return nil, err
	}
	if err := headCommitReadable(ctx, store); err != nil {
		return nil, err
	}
	out, err := gitOutput(ctx, nil, strings.Join(ids, "\n")+"\n", "--git-dir="+store, "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != len(ids) {
		return nil, fmt.Errorf("git answered for %d of %d objects", len(lines), len(ids))
	}
	var held []string
	for i, id := range ids {
		if lines[i] != id+" missing" {
			held = append(held, id)
		}
	}
	return held, nil
}

// objectFilesOpen checks that every loose-object directory under objects can
// be listed, and that every pack and its index are both there and open.
func objectFilesOpen(objects string) error {
	entries, err := os.ReadDir(objects)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if looseDirPattern.MatchString(e.Name()) {
			if _, err := os.ReadDir(filepath.Join(objects, e.Name())); err != nil {
				return err
			}
		}
	}
	packDir := filepath.Join(objects, "pack")
	packs, err := os.ReadDir(packDir)
	if err != nil {
		return err
	}
	for _, e := range packs {
		base, isPack := strings.CutSuffix(e.Name(), ".pack")
		if !isPack {
			var isIdx bool
			if base, isIdx = strings.CutSuffix(e.Name(), ".idx"); !isIdx {
				continue
			}
		}
		for _, ext := range []string{".pack", ".idx"} {
			f, err := openRegular(filepath.Join(packDir, base+ext))
			if err != nil {
				return err
			}
			_ = f.Close()
		}
	}
	return nil
}
