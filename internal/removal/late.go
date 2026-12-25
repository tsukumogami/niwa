package removal

import (
	"context"
	"strings"

	"github.com/tsukumogami/niwa/internal/release"
)

// The second look. A verdict is read once, and the instance is deleted
// seconds or minutes later: the workspace's before_remove command, the reads
// of each worktree and the listing of sessions run in between. The snapshots
// of reread.go compare the repositories the verdict found. LookAgain covers
// what they can't: a file outside every repository, and a repository that
// wasn't there. It has no rule of its own. It runs the instance's checks
// again, so what niwa writes itself is niwa's here for the reason it is in
// the verdict, and drops what the verdict already said.

// LateWork is what a second look found that the verdict before it didn't
// have. The zero value is nothing.
type LateWork struct {
	// found names each thing that arrived, failed each read that couldn't be
	// made.
	found, failed []string
	// loose are the ones of found that are paths outside every repository.
	loose []string
	// Released and LetGo are what the rule let go in a repository that
	// arrived, for the removal record, as the verdict's own are.
	Released []release.Release
	LetGo    []release.LetGo
}

// Differences returns what keeps the instance, in the shape the comparison of
// two snapshots has: every difference, and the ones among them that are a
// read that failed. Both are empty when nothing arrived.
func (l LateWork) Differences() (diffs, unread []string) {
	diffs = dedupe(append(append([]string(nil), l.found...), l.failed...))
	return diffs, dedupe(l.failed)
}

// lateEvidence starts the evidence of each check Checks returns, the words the
// pass's own kept line has for a change.
const lateEvidence = "changed during the pass: "

// Checks returns the same differences as the rule's checks, for a person's
// own command, which refuses with checks and records the ones a flag waives:
// one for the paths outside every repository, then one for each other
// difference. It is empty when nothing arrived.
func (l LateWork) Checks() []Check {
	var out []Check
	loose := map[string]bool{}
	if paths := dedupe(l.loose); len(paths) > 0 {
		for _, p := range paths {
			loose[p] = true
		}
		out = append(out, Check{Name: CheckOutside, Class: KeepHeld, Paths: paths, Evidence: lateEvidence + nameSome(paths)})
	}
	for _, d := range dedupe(l.found) {
		if !loose[d] {
			out = append(out, Check{Name: CheckRepository, Class: KeepHeld, Evidence: lateEvidence + d})
		}
	}
	for _, d := range dedupe(l.failed) {
		out = append(out, Check{Name: CheckOutside, Class: KeepCouldNotCheck, Evidence: lateEvidence + d})
	}
	return out
}

// LookAgain judges the instance u names again and returns what v, the verdict
// a removal rests on, didn't have: a loose file or folder, a repository, a
// hold. u and p are the ones v was given. A repository v read is found again
// but not read, since the snapshots compare those; one that wasn't there is
// judged like any other, its proof remotes included. An entry that can't be
// read and a context that ends are failed reads, so a caller that acts on
// Differences keeps the instance. It reads and never writes.
func LookAgain(ctx context.Context, u Unit, p Policy, v Verdict) LateWork {
	// What the leftover check remembers between passes is for the verdict.
	p.LeftoverMemory = nil
	known := v.Repos
	if known == nil {
		known = []RepoRead{}
	}
	again, _ := runChecks(ctx, u, p, handChecks, known)
	l := LateWork{Released: again.Released, LetGo: again.LetGo}
	l.add(withoutKnownJobPaths(again.Checks, u, v), v.Checks)
	if err := ctx.Err(); err != nil {
		l.failed = append(l.failed, "the second look at the instance didn't finish: "+err.Error())
	}
	return l
}

// LookAgainByHand is LookAgain and the comparison of the repositories v read
// with what they hold now, for a removal that takes no snapshots: a person's
// own command. A repository v couldn't read is left out. It kept the
// instance then, so a command that goes on has waived it.
func LookAgainByHand(ctx context.Context, u Unit, p Policy, v Verdict) LateWork {
	l := LookAgain(ctx, u, p, v)
	read := Verdict{}
	for _, r := range v.Repos {
		if r.read && r.inInstance {
			read.Repos = append(read.Repos, r)
		}
	}
	snap := p.Env.TakeSnapshot(ctx, read, u.InstancePath, u.InstancePath, nil)
	failed := map[string]bool{}
	for _, f := range snap.Failed() {
		failed[f] = true
		l.failed = append(l.failed, f)
	}
	for _, d := range snap.RuleDifferences(read) {
		if !failed[d] {
			l.found = append(l.found, d)
		}
	}
	return l
}

// withoutKnownJobPaths is checks without the ones that only say a unit with no
// job directory can't resolve a "job:" path of its keep record, for the paths
// the verdict v read in that record too. A person's own command judges the
// sessions' job directories apart and looks again with none. A path v's record
// didn't have still fails, so a record written since keeps the instance.
func withoutKnownJobPaths(checks []Check, u Unit, v Verdict) []Check {
	if u.JobDir != "" {
		return checks
	}
	known := map[string]bool{}
	for _, f := range v.Keep.Files {
		if strings.HasPrefix(f.Path, jobPrefix) {
			known[f.Path] = true
		}
	}
	var out []Check
	for _, c := range checks {
		if c.Name == CheckRecords && len(c.Paths) == 1 && known[c.Paths[0]] {
			continue
		}
		out = append(out, c)
	}
	return out
}

// add sorts the checks a second look kept on into what was found and what
// failed, without what before already said.
func (l *LateWork) add(checks, before []Check) {
	said, listed := map[string]bool{}, map[string]bool{}
	for _, c := range before {
		said[c.Evidence] = true
		if c.Name == CheckOutside {
			for _, p := range c.Paths {
				listed[p] = true
			}
		}
	}
	for _, c := range checks {
		switch {
		case c.Held() && c.Name == CheckOutside && len(c.Paths) > 0:
			// One check lists every loose path, and its evidence names a few
			// and counts the rest, so the same text can stand for another
			// file. The paths say which is new, and go before the text.
			for _, p := range c.Paths {
				if !listed[p] {
					l.found = append(l.found, p)
					l.loose = append(l.loose, p)
				}
			}
		case said[c.Evidence]:
		case !c.Held():
			l.failed = append(l.failed, c.Evidence)
		default:
			l.found = append(l.found, c.Evidence)
		}
	}
}

// isKnown reports whether an earlier verdict read the repository r, found in
// the instance or, with inInstance false, in the job directory. A repository
// that took a known one's place has its path, and the snapshots compare the
// directories themselves.
func (s *evalState) isKnown(r foundRepo, inInstance bool) bool {
	for _, k := range s.known {
		if k.Rel == r.Rel && k.inInstance == inInstance && k.linked == r.Linked {
			return true
		}
	}
	return false
}
