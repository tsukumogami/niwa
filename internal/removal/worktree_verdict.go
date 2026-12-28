package removal

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The worktree verdict: the rule asked about one linked worktree inside an
// instance that stays, before a person's destroy (and, later, a session-end
// hook or a failed create's rollback) removes it. It is the sweep's
// single-worktree evaluation (the walk's keeps and the configuration check
// on every repository under the worktree, then HEAD and the per-worktree
// refs recorded) followed by the repository check's own read of each of
// those repositories. The worktree's own repository is read narrowed to the
// worktree (worktreeNarrowing): its siblings, the shared clone's branches
// and the stash entries other worktrees made are never judged. The verdict
// reads and never writes.

// maxExpandEntries bounds how many entries a directory's expansion visits
// before it stops and the directory is judged whole.
const maxExpandEntries = 10000

// WorktreeQuery names the worktree the verdict judges.
type WorktreeQuery struct {
	// Instance is the instance the worktree sits in; WorkTree is the
	// worktree, absolute, as its session record names it.
	Instance, WorkTree string
	// Branch is the session branch, for attributing stash entries.
	Branch string
	// Baseline reports whether the file at rel, relative to the worktree,
	// is one niwa recorded and still holds what it recorded. Nil: none.
	Baseline func(rel string) bool
}

// EvaluateWorktree judges the linked worktree q names. A nil SweptWorktree
// always comes with a keeping verdict; otherwise the verdict reaps and the
// SweptWorktree is the git invoker and remover the removal goes through, so
// the refs and configuration judged here are read again right before the
// delete.
//
// Every keep is a CheckRepository check: the sweep's evaluation keeps (a
// walk rule under the worktree, a walk that failed, a configuration key that
// names a program, a ref read that failed) as one check, and otherwise each
// member repository's read gives its own keeps, with the rule's evidence.
// A path is generated when the instance's managed_files or q.Baseline says
// so. With p.ConfigError set, nothing counts as disposable on the
// workspace's say, as in Evaluate.
func (e *Env) EvaluateWorktree(ctx context.Context, q WorktreeQuery, p Policy) (*SweptWorktree, Verdict) {
	keep := func(class KeepClass, evidence string, paths ...string) Verdict {
		return Verdict{Kind: Keep, Checks: []Check{{Name: CheckRepository, Paths: paths, Class: class, Evidence: evidence}}}
	}
	if p.ConfigError != nil {
		p.IgnoredUnique, p.JobScratchUnique = true, true
		p.Disposable, p.BuildTrees = nil, nil
	}
	w, why := e.sweepWorktree(ctx, q.Instance, q.WorkTree, p)
	if why != "" {
		return nil, keep(w.keepClass, why)
	}
	if p.ConfigError != nil {
		return nil, keep(KeepCouldNotCheck, w.wtRel+": configuration unreadable: "+p.ConfigError.Error(), w.wtRel)
	}
	if e.credErr != nil {
		return nil, keep(KeepCouldNotCheck, "the credential-helper read failed: "+e.credErr.Error())
	}

	s := &evalState{niwa: openNiwaDir(q.Instance)}
	defer s.niwa.close()
	managed := s.generated(q.Instance)
	prefix := w.wtRel + "/"
	// generated takes a path relative to the instance, as classifyLoose
	// asks it.
	generated := func(instRel string) bool {
		if managed(instRel) {
			return true
		}
		if q.Baseline == nil {
			return false
		}
		rel, ok := strings.CutPrefix(filepath.ToSlash(instRel), prefix)
		return ok && rel != "" && q.Baseline(rel)
	}

	rp := repoPolicy{
		ignoredUnique: p.IgnoredUnique,
		disposable:    append(append([]string(nil), ShippedDisposable...), p.Disposable...),
		unique:        p.Unique,
		generated:     generated,
		proof:         proofPolicy{cloneURLs: p.CloneURLs, cloneURLOf: p.CloneURL, prefixes: p.ProofRemotes},
	}
	nw := &worktreeNarrowing{stashBranch: q.Branch}
	if w.swept.refs["HEAD (its name)"] == "HEAD" {
		nw.detached = true
		if oid := w.swept.refs["HEAD"]; oid != "" {
			nw.head = &ref{OID: oid, Name: "HEAD"}
		}
	}
	ownTree := w.own.WorkTree
	nw.generatedDir = func(rel string) bool {
		return expandGenerated(ctx, ownTree, rel, func(fileRel string) bool {
			return generated(prefix + fileRel)
		})
	}

	var v Verdict
	seen := map[string]bool{}
	for i, m := range w.members {
		mp := rp
		if i == 0 {
			mp.worktree = nw
		}
		res := e.readRepo(ctx, m.t, mp, m.rc)
		for _, c := range res.keeps {
			if seen[c.Evidence] {
				continue
			}
			seen[c.Evidence] = true
			c.Evidence, c.What = m.t.walk.showNames(c.Evidence, c.Paths...), m.t.walk.showNames(c.What, c.Paths...)
			c.Name = CheckRepository
			v.Checks = append(v.Checks, c)
		}
		v.Paths = append(v.Paths, res.classes...)
	}
	if ctx.Err() != nil && len(v.Checks) == 0 {
		v.Checks = append(v.Checks, Check{Name: CheckRepository, Class: KeepCouldNotCheck, Evidence: w.wtRel + ": the read was cut short: " + ctx.Err().Error()})
	}
	if len(v.Checks) > 0 {
		return nil, v
	}
	v.Kind = Reap
	return w.swept, v
}

// errExpandStop ends a directory's expansion: the directory is then judged
// whole.
var errExpandStop = errors.New("the expansion stopped")

// expandGenerated reports whether the directory rel, relative to the work
// tree at root, holds nothing but files gen accepts: every regular file and
// link under it, walked without following a link, satisfies gen, given its
// path relative to the work tree. A directory holding no files at all is
// generated too, since removing it loses nothing. A file gen refuses, an
// entry that is neither a file, a link nor a directory, an unreadable
// entry, more than maxExpandEntries entries or an expired ctx ends the
// expansion with false.
func expandGenerated(ctx context.Context, root, rel string, gen func(rel string) bool) bool {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "" {
		return false
	}
	start := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(start)
	if err != nil || !info.IsDir() {
		return false
	}
	n := 0
	err = filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return errExpandStop
		}
		if ctx.Err() != nil {
			return errExpandStop
		}
		n++
		if n > maxExpandEntries {
			return errExpandStop
		}
		if path == start {
			return nil
		}
		mode := d.Type()
		switch {
		case mode.IsDir():
			return nil
		case mode.IsRegular(), mode&fs.ModeSymlink != 0:
			r, err := filepath.Rel(root, path)
			if err != nil || !gen(filepath.ToSlash(r)) {
				return errExpandStop
			}
			return nil
		default:
			return errExpandStop
		}
	})
	return err == nil
}
