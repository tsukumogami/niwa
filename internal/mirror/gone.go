package mirror

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// GoneFrom reports which of ids neither clone nor any store of the
// workspace's mirror of repoID holds, as evidence that a commit clone
// borrowed from the mirror is lost. Every store counts, retired ones too: one
// of those can still hold a commit the linked one was never given. Other
// workspaces' mirrors, and other clones, aren't read.
//
// It returns an error, and no answer, whenever it can't be certain: clone
// doesn't borrow from this mirror, the mirror isn't healthy, or something in a
// store of the repo, or in clone's own object files, can't be read. An id
// missing from the returned map is held by one of them. It says nothing about
// the remote. It only reads, in the mirror and in clone alike.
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
	// A clone can hold the commit itself, in a file it can't open.
	held, err := objectsHeld(ctx, filepath.Join(clone, ".git"), ids)
	if err != nil {
		return nil, fmt.Errorf("reading the clone's own objects: %w", err)
	}
	for _, id := range held {
		delete(gone, id)
	}
	return gone, nil
}

// storeHolds returns which of ids store holds. Git would follow a link in the
// store to files that aren't its own, so a store with one gives no answer.
func storeHolds(ctx context.Context, store string, ids []string) ([]string, error) {
	if !storeSafeForGit(store) {
		return nil, errors.New("its HEAD, config, packed-refs or objects isn't a plain file or directory")
	}
	if err := headCommitReadable(ctx, store); err != nil {
		return nil, err
	}
	return objectsHeld(ctx, store, ids)
}

// objectsHeld returns which of ids the repository at gitDir holds. git calls
// an object it can't get at "missing", with exit status 0, the same as one
// that was never there. So "missing" is believed only from object files that
// open, for an id with no loose file of its own, and from a git that printed
// no complaint about a file it read on the way. Anything else is an error.
func objectsHeld(ctx context.Context, gitDir string, ids []string) ([]string, error) {
	objects := filepath.Join(gitDir, "objects")
	if err := objectFilesOpen(objects); err != nil {
		return nil, err
	}
	loose := map[string]bool{}
	for _, id := range ids {
		f, err := openRegular(filepath.Join(objects, id[:2], id[2:]))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		_ = f.Close()
		loose[id] = true
	}
	out, complaint, err := gitRunStreams(ctx, "", nil, nil, strings.Join(ids, "\n")+"\n", "--git-dir="+gitDir, "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	if complaint = strings.TrimSpace(complaint); complaint != "" {
		return nil, fmt.Errorf("git cat-file: %s", complaint)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != len(ids) {
		return nil, fmt.Errorf("git answered for %d of %d objects", len(lines), len(ids))
	}
	var held []string
	for i, id := range ids {
		if lines[i] != id+" missing" {
			held = append(held, id)
		} else if loose[id] {
			return nil, fmt.Errorf("the file of object %s is there but can't be read", id)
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
