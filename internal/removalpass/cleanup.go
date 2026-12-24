package removalpass

import (
	"context"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ReleasedDocs is rels as the released entries a document lists, in order,
// an entry whose values don't pass clidoc.Clean left out. Every removal
// command that lets a released item go lists them the same way: cleanup,
// retire, the reap's preview, destroy and the gone-worktree destroy.
func ReleasedDocs(rels []release.Release) []clidoc.Released {
	var docs []clidoc.Released
	for _, rel := range rels {
		d := clidoc.Released{
			Repo:   rel.Item.Repo,
			Kind:   string(rel.Item.Kind),
			Name:   rel.Item.Name,
			Commit: rel.Commit,
			Proof:  rel.Proof,
			Check:  "checked",
		}
		if !rel.Checked {
			d.Check, d.Cause = "unchecked", rel.Cause
		}
		if cleanReleased(d) {
			docs = append(docs, d)
		}
	}
	return docs
}

// cleanReleased reports whether every value of d passes clidoc.Clean.
func cleanReleased(d clidoc.Released) bool {
	for _, v := range []string{d.Repo, d.Kind, d.Name, d.Commit, d.Proof, d.Check, d.Cause} {
		if c, ok := clidoc.Clean(v); !ok || c != v {
			return false
		}
	}
	return true
}

// CleanupScanWalk is walk, destroy's scan walk, less each linked worktree in
// found whose repository walk also hands the scan with a work tree to read.
// The scan reads such a worktree through its repository's worktree list,
// under the worktree's path; handed the worktree as a repository of its own
// too, it would read it a second time, and the repository's branches,
// stashes and other worktrees with it, so cleanup and an unforced destroy
// would list the same work twice, and a detached HEAD a release lets go
// would still be listed under the worktree's own name.
//
// Everything is matched by file identity, so the spelling of a path doesn't
// matter. An entry is dropped only when it is the same tree as the worktree
// found, the worktree's admin directory names that tree back (so the
// repository's worktree list gives the scan the tree it will read), and the
// admin directory's grandparent is the git directory of a repository walk
// hands over with a work tree and no reason: the walk that found the
// worktree accepts only an admin directory at <git dir>/worktrees/<id>. Any
// other case keeps the entry, which can list work twice but never hides it.
func CleanupScanWalk(walk workspace.RepositoryWalkFunc, found []removal.Worktree) workspace.RepositoryWalkFunc {
	return func(ctx context.Context, instanceDir string) []workspace.WalkedRepository {
		repos := walk(ctx, instanceDir)
		var gitDirs []os.FileInfo
		for _, r := range repos {
			if r.Reason != "" || r.WorkTree == "" {
				continue
			}
			if info, ok := CleanupGitDir(r.WorkTree); ok {
				gitDirs = append(gitDirs, info)
			}
		}
		readThrough := map[string]os.FileInfo{}
		for _, w := range found {
			tree, err := os.Stat(w.WorkTree)
			if err != nil || !cleanupAdminNamesTree(w) {
				continue
			}
			common, err := os.Stat(filepath.Dir(filepath.Dir(w.AdminDir)))
			if err != nil {
				continue
			}
			for _, g := range gitDirs {
				if os.SameFile(g, common) {
					readThrough[w.Rel] = tree
					break
				}
			}
		}
		out := make([]workspace.WalkedRepository, 0, len(repos))
		for _, r := range repos {
			if tree, ok := readThrough[r.Name]; ok && r.Reason == "" {
				if info, err := os.Stat(r.WorkTree); err == nil && os.SameFile(info, tree) {
					continue
				}
			}
			out = append(out, r)
		}
		return out
	}
}

// CleanupGitDir is the git directory of the work tree at workTree: its .git
// directory, or the directory its .git file names.
func CleanupGitDir(workTree string) (os.FileInfo, bool) {
	dotGit := filepath.Join(workTree, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return nil, false
	}
	if info.IsDir() {
		return info, true
	}
	target, err := removal.ReadGitFileTarget(dotGit, "gitdir: ")
	if err != nil {
		return nil, false
	}
	info, err = os.Stat(target)
	if err != nil || !info.IsDir() {
		return nil, false
	}
	return info, true
}

// cleanupAdminNamesTree reports whether w's admin directory names w's work
// tree back: its gitdir file holds the path of the work tree's .git file.
func cleanupAdminNamesTree(w removal.Worktree) bool {
	target, err := removal.ReadGitFileTarget(filepath.Join(w.AdminDir, "gitdir"), "")
	if err != nil {
		return false
	}
	named, err := os.Stat(target)
	if err != nil {
		return false
	}
	dotGit, err := os.Stat(filepath.Join(w.WorkTree, ".git"))
	return err == nil && os.SameFile(named, dotGit)
}

// CleanupScanErrorDetail is the detail of a scan-error loss cleanup writes for
// a repository or worktree the scan couldn't read.
const CleanupScanErrorDetail = "the scan couldn't finish, so niwa can't say what this repository holds"
