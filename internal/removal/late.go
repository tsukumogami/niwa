package removal

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
	// found is each thing that arrived, failed each read that couldn't be
	// made.
	found, failed []lateFind
	// Released and LetGo are what the rule let go in a repository that
	// arrived, for the removal record, as the verdict's own are.
	Released []release.Release
	LetGo    []release.LetGo
}

// lateFind is one thing a second look found or couldn't read.
type lateFind struct {
	// check is the check that found it, which a refusal's next step and a
	// removal record go by.
	check CheckName
	// text names it: a path outside every repository when loose is set, the
	// check's evidence otherwise.
	text  string
	loose bool
}

// texts are the distinct texts of finds, in order.
func texts(finds []lateFind) []string {
	var out []string
	for _, f := range finds {
		out = append(out, f.text)
	}
	return dedupe(out)
}

// Differences returns what keeps the instance, in the shape the comparison of
// two snapshots has: every difference, and the ones among them that are a
// read that failed. Both are empty when nothing arrived.
func (l LateWork) Differences() (diffs, unread []string) {
	unread = texts(l.failed)
	return dedupe(append(texts(l.found), unread...)), unread
}

// Checks returns the same differences as the rule's checks, for a person's
// own command, which refuses with checks and records the ones a flag waives:
// one for the paths outside every repository, then one for each other
// difference, under the name of the check that found it. It is empty when
// nothing arrived.
func (l LateWork) Checks() []Check {
	var paths []string
	var rest []Check
	seen := map[lateFind]bool{}
	add := func(finds []lateFind, class KeepClass) {
		for _, f := range finds {
			switch {
			case seen[f]:
			case f.loose:
				paths = append(paths, f.text)
			default:
				rest = append(rest, Check{Name: f.check, Class: class, Evidence: changedDuringThePass + f.text})
			}
			seen[f] = true
		}
	}
	add(l.found, KeepHeld)
	add(l.failed, KeepCouldNotCheck)
	if len(paths) == 0 {
		return rest
	}
	return append([]Check{{Name: CheckOutside, Class: KeepHeld, Paths: paths, Evidence: changedDuringThePass + nameSome(paths)}}, rest...)
}

// LookAgain judges the instance u names again and returns what v, the verdict
// a removal rests on, didn't have: a loose file or folder, a repository, a
// hold. u and p are the ones v was given. A repository v read is found again
// but not read, since the snapshots compare those; one that wasn't there is
// judged like any other, its proof remotes included. An entry that can't be
// read and a context that ends are failed reads, so a caller that acts on
// Differences keeps the instance. It reads and never writes.
func LookAgain(ctx context.Context, u Unit, p Policy, v Verdict) LateWork {
	return lookAgain(ctx, u, p, v, func(again Verdict) []Check { return again.Checks })
}

// lookAgain is LookAgain on the checks that count returns of the second
// verdict.
func lookAgain(ctx context.Context, u Unit, p Policy, v Verdict, count func(again Verdict) []Check) LateWork {
	// What the leftover check remembers between passes is for the verdict.
	p.LeftoverMemory = nil
	known := v.Repos
	if known == nil {
		known = []RepoRead{}
	}
	again, _ := runChecks(ctx, u, p, handChecks, known)
	l := LateWork{Released: again.Released, LetGo: again.LetGo}
	l.add(count(again), v.Checks)
	if err := ctx.Err(); err != nil {
		text := "the second look at the instance didn't finish: " + err.Error()
		if ran := TimedOut(ctx); ran != "" {
			text = "the second look at the instance " + ran
		}
		l.failed = append(l.failed, lateFind{check: CheckOutside, text: text})
	}
	return l
}

// LookAgainByHand is LookAgain and the comparison of the repositories v read
// with what they hold now, for a removal that takes no snapshots: a person's
// own command. u is the unit v was given on, its job directory included: a
// linked worktree there of a clone in the instance, or the other way round,
// is only judged right when both are read. What is new in the job directory
// alone is left out (besideTheJobDir). A repository v couldn't read is left
// out too. It kept the instance then, so a command that goes on has waived
// it.
func LookAgainByHand(ctx context.Context, u Unit, p Policy, v Verdict) LateWork {
	l := lookAgain(ctx, u, p, v, func(again Verdict) []Check { return besideTheJobDir(again, u, v) })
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
		l.failed = append(l.failed, lateFind{check: CheckRepository, text: f})
	}
	for _, d := range snap.RuleDifferences(read) {
		if !failed[d] {
			l.found = append(l.found, lateFind{check: CheckRepository, text: d})
		}
	}
	return l
}

// besideTheJobDir is the checks of again, a second look by hand, without the
// ones that are only about the job directory: the look is for what arrived in
// the instance. What the keep record names there is the exception. A file the
// record names that the verdict v's record didn't is a check of its own, so a
// record written since keeps the instance.
func besideTheJobDir(again Verdict, u Unit, v Verdict) []Check {
	// A file in the instance can be called "job:x" too, and stays in.
	inJobDir := func(p string) bool {
		if !strings.HasPrefix(p, jobPrefix) {
			return false
		}
		_, err := os.Lstat(filepath.Join(u.InstancePath, p))
		return errors.Is(err, fs.ErrNotExist)
	}
	var out []Check
	for _, c := range again.Checks {
		if len(c.Paths) == 0 || slices.ContainsFunc(c.Paths, func(p string) bool { return !inJobDir(p) }) {
			out = append(out, c)
		}
	}
	known := map[string]bool{}
	for _, f := range v.Keep.Files {
		known[f.Path] = true
	}
	for _, f := range again.Keep.Files {
		if strings.HasPrefix(f.Path, jobPrefix) && !known[f.Path] {
			out = append(out, Check{Name: CheckRecords, Class: KeepHeld, Paths: []string{f.Path},
				Evidence: "the keep record now names " + f.Path})
		}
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
					l.found = append(l.found, lateFind{check: c.Name, text: p, loose: true})
				}
			}
		case said[c.Evidence]:
		case !c.Held():
			l.failed = append(l.failed, lateFind{check: c.Name, text: c.Evidence})
		default:
			l.found = append(l.found, lateFind{check: c.Name, text: c.Evidence})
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
