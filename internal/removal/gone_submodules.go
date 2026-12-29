package removal

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/release"
)

// KeptSubmodule is a submodule's repository that keeps a worktree whose folder is
// gone. git holds such a repository in the worktree's admin directory and deletes
// it with that.
type KeptSubmodule struct {
	// Path is the repository's directory, and Evidence why it keeps.
	Path     string
	Evidence []string
	// Commits are the ids, in full, of the tips in it that no proof remote was
	// shown to hold: branches, tags, HEADs and commits only its logs hold. The
	// commits under a tip aren't listed.
	Commits []string
	// Push are the refspecs that push those to the remote PushTo, one of the
	// repository's own that is a proof remote and has no pushurl.
	// Both are empty when there is none, when a proof remote that was asked about a
	// ref couldn't be read, and when something else keeps the repository too, so
	// that a push wouldn't be enough.
	Push   []string
	PushTo string
	// more is set when something a push doesn't settle keeps the repository.
	more bool
}

// goneSubmodules judges the repositories in the admin directory of the worktree
// that was at workTree, nested submodules' included, each as the removal pass
// judges it. own is the clone, f the walk that found them all, and walked the
// walk's own keeps. It returns the repositories that keep, what the releases rs
// let go, and the entries of walked that don't concern these repositories.
func (e *Env) goneSubmodules(ctx context.Context, f *found, own *foundRepo, workTree string, rs release.Set, proof proofPolicy, walked []Check) (kept []KeptSubmodule, released []release.Release, other []Check) {
	var stores []string
	// Only the admin directory that names workTree: git worktree remove finds it by
	// that path too, whatever the directory itself is called.
	for _, r := range f.repos {
		if sameDir(r.Common, own.GitDir) && goneSamePath(r.PrunedAt, workTree) {
			stores = append(stores, filepath.Join(r.GitDir, "modules"))
		}
	}
	in := func(path string) bool {
		return slices.ContainsFunc(stores, func(s string) bool { return within(path, s) })
	}
	add := func(k KeptSubmodule) {
		i := slices.IndexFunc(kept, func(o KeptSubmodule) bool { return o.Path == k.Path })
		if i < 0 {
			kept = append(kept, k)
			return
		}
		o := &kept[i]
		o.Evidence = append(o.Evidence, k.Evidence...)
		o.Commits = appendNew(o.Commits, k.Commits...)
		o.Push = appendNew(o.Push, k.Push...)
		if o.PushTo == "" {
			o.PushTo = k.PushTo
		}
		o.more = o.more || k.more
	}

	// checkRepositories judges an instance's repositories by the same steps: one
	// added there belongs here too.
	for _, r := range f.repos {
		if !in(r.GitDir) {
			continue
		}
		t := repoTarget{Rel: r.Rel, Base: r.Base, Dirs: r.dirs(), URL: r.URL, wtInfo: r.wtInfo, gitInfo: r.gitInfo, walk: f, repo: r}
		if rs.Len() > 0 {
			// A release names the store, also for a branch checked out in a worktree of it.
			t.releaseRepo, _ = f.instanceRel(r.Common)
			t.releases = rs
		}
		rc, res, ok := e.openRepo(ctx, t)
		if ok {
			res = e.readRepo(ctx, t, repoPolicy{ignoredUnique: true, proof: proof}, rc)
			if r.Prunable {
				_, keeps := e.checkTreelessIndex(ctx, r.Rel, r.dirs())
				res.keeps = append(res.keeps, keeps...)
			}
			if !r.Linked {
				res.keeps = append(res.keeps, f.reach(r, res.worktrees)...)
			}
		}
		released = addReleased(released, res.released)
		if len(res.keeps) == 0 {
			continue
		}
		k := KeptSubmodule{Path: r.GitDir}
		if r.Linked {
			// A worktree of the submodule's repository is part of that.
			k.Path = r.Common
		}
		for _, c := range res.keeps {
			k.Evidence = append(k.Evidence, f.showNames(c.Evidence, c.Paths...))
		}
		k.Commits, k.Push = unpushedIn(res)
		k.PushTo = res.pushTo
		k.more = len(res.keeps) > res.refKeeps
		add(k)
	}

	for _, c := range walked {
		if len(c.Paths) == 0 {
			other = append(other, c)
			continue
		}
		k := KeptSubmodule{Path: filepath.Join(f.roots[0].given, filepath.FromSlash(c.Paths[0]))}
		if !in(k.Path) {
			other = append(other, c)
			continue
		}
		k.Evidence, k.more = []string{f.showNames(c.Evidence, c.Paths...)}, true
		// What is wrong inside a repository keeps the whole of it.
		store := ""
		for _, r := range f.repos {
			if !r.Linked && in(r.GitDir) && within(k.Path, r.GitDir) && len(r.GitDir) > len(store) {
				store = r.GitDir
			}
		}
		if store != "" {
			k.Path = store
		}
		add(k)
	}
	for i := range kept {
		if kept[i].more {
			kept[i].Push, kept[i].PushTo = nil, ""
		}
	}
	return kept, released, other
}

// unpushedIn is every tip res found that no proof remote was shown to hold, and the
// refspecs that push them: a tag under its own name, and a commit to a branch named
// after it.
func unpushedIn(res repoResult) (ids, specs []string) {
	add := func(id, spec string) {
		ids = appendNew(ids, id)
		if res.pushTo != "" {
			specs = appendNew(specs, spec)
		}
	}
	for _, rf := range res.unheld {
		if strings.HasPrefix(rf.Name, "refs/tags/") {
			add(rf.OID, rf.Name+":"+rf.Name)
			continue
		}
		add(rf.OID, rf.OID+":refs/heads/kept-"+shortID(rf.OID))
	}
	for _, c := range res.lost {
		add(c.Commit, c.Commit+":refs/heads/kept-"+shortID(c.Commit))
	}
	return ids, specs
}

// appendNew appends to s each of more it doesn't hold yet: git refuses a push that
// names one ref twice.
func appendNew(s []string, more ...string) []string {
	for _, m := range more {
		if !slices.Contains(s, m) {
			s = append(s, m)
		}
	}
	return s
}
