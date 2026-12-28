package worktree

import "path/filepath"

// LiveAt is the id of the live niwa worktree of the instance at
// instanceRoot whose folder is wantPath, and whether there is one.
//
// Both the requested path and each recorded WorktreePath are canonicalized
// (EvalSymlinks + Clean) before comparison, so a path passed with `..`
// components, a trailing slash, or through a symlink still matches the session
// that owns the same on-disk directory. A recorded path that no longer exists
// on disk falls back to a lexical Clean so an already-removed worktree's
// session can still be resolved (e.g. when destroy is retried).
//
// Terminal sessions (ended/abandoned) are skipped: their worktree directory is
// gone, and matching one would attempt to destroy an already-destroyed session.
func LiveAt(instanceRoot, wantPath string) (id string, found bool, err error) {
	sessionsDir := filepath.Join(instanceRoot, ".niwa", "sessions")
	states, err := ListSessionLifecycleStates(sessionsDir)
	if err != nil {
		return "", false, err
	}

	wantCanon := CanonicalPath(wantPath)
	for _, st := range states {
		if st.WorktreePath == "" {
			continue
		}
		if st.Status == SessionStatusEnded || st.Status == SessionStatusAbandoned {
			continue
		}
		if CanonicalPath(st.WorktreePath) == wantCanon {
			return st.SessionID, true, nil
		}
	}
	return "", false, nil
}

// CanonicalPath resolves symlinks and cleans path for comparison.
// When the path does not exist on disk (EvalSymlinks fails), it falls back to
// the absolute, lexically-cleaned form so an already-removed worktree still
// compares equal to the same lexical path recorded in its session state.
func CanonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	// A path that is gone resolves through its nearest existing ancestor,
	// so it is spelled as the same directory was while it existed.
	var rest []string
	for dir := filepath.Clean(abs); ; {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		rest = append([]string{filepath.Base(dir)}, rest...)
		if resolved, rerr := filepath.EvalSymlinks(parent); rerr == nil {
			return filepath.Join(append([]string{resolved}, rest...)...)
		}
		dir = parent
	}
	return filepath.Clean(abs)
}
