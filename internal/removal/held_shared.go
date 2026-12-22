package removal

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
)

// heldShares are the answers the repositories of one repository check share:
// one heldShare per common git directory. A clone's linked worktrees list
// the clone's branches, tags and remote-tracking refs as their own, so
// without it every worktree judges every shared ref's commit again, and the
// check's cost grows with worktrees times refs.
type heldShares struct {
	mu       sync.Mutex
	byCommon map[string]*heldShare
}

// of is the share of the repository whose common git directory is common,
// nil when it has none recorded: that repository shares nothing.
func (s *heldShares) of(common string) *heldShare {
	if common == "" {
		return nil
	}
	common = filepath.Clean(common)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byCommon == nil {
		s.byCommon = map[string]*heldShare{}
	}
	sh := s.byCommon[common]
	if sh == nil {
		sh = &heldShare{byAnswers: map[string]map[string]bool{}}
		s.byCommon[common] = sh
	}
	return sh
}

// heldShare is what one object store's commits were found to be: per set of
// proof remotes' answers, whether each commit judged against it is held.
// Only commits are shared, never a verdict on a worktree or on a ref other
// than the clone's remote-tracking refs (byTracking): each
// worktree still lists its own refs and HEAD, and its own index, changes and
// untracked files are read in it alone. So heldInStore's answer may depend
// only on the commit, the proof remotes' answers and the shared object
// store, never on anything that differs between one clone's worktrees.
type heldShare struct {
	// mu is held while commits are judged, so worktrees of one clone read
	// at the same time wait for one answer rather than each making it.
	mu        sync.Mutex
	byAnswers map[string]map[string]bool
	// byTracking is why each remote-tracking ref keeps, by what the answer
	// was made from (trackingKeeps). It is an answer on refs, which the
	// share otherwise never holds: these refs belong to the clone, and the
	// answer reads only what the clone and all its worktrees share.
	byTracking map[string]map[string]string
}

// heldCommits is heldInStore with the commits t's share already has an
// answer for left out. An answer is remembered only from a run that finished
// with no error and time left: a check that failed or was cut short proves
// nothing, so the next worktree asks again and keeps on its own evidence.
func (e *Env) heldCommits(ctx context.Context, t repoTarget, o callOpts, answers []proofAnswer, commits []string) (map[string]bool, []string) {
	if t.shared == nil {
		return e.heldInStore(ctx, t, o, answers, commits)
	}
	key := answersKey(answers)
	t.shared.mu.Lock()
	defer t.shared.mu.Unlock()
	known := t.shared.byAnswers[key]
	held := map[string]bool{}
	var ask []string
	for _, c := range commits {
		is, ok := known[c]
		switch {
		case !ok:
			ask = append(ask, c)
		case is:
			held[c] = true
		}
	}
	if len(ask) == 0 {
		return held, nil
	}
	got, errs := e.heldInStore(ctx, t, o, answers, ask)
	if len(errs) == 0 && ctx.Err() == nil {
		if known == nil {
			known = map[string]bool{}
			t.shared.byAnswers[key] = known
		}
		for _, c := range ask {
			known[c] = got[c]
		}
	}
	for _, c := range ask {
		if got[c] {
			held[c] = true
		}
	}
	return held, errs
}

// answersKey names what a commit is judged against: each proof remote's URL
// and every ref it listed, name and object.
func answersKey(answers []proofAnswer) string {
	var b strings.Builder
	for _, a := range answers {
		b.WriteString(a.pr.url + "\x00")
		for _, r := range a.refs {
			b.WriteString(r.OID + " " + r.Name + "\n")
		}
		b.WriteString("\x00")
	}
	return b.String()
}

// cloneFirst is the order repositories are started in: every repository that
// isn't a linked worktree, then the linked worktrees, each group in the
// order given. Different clones are then mostly read side by side rather than
// several worktrees waiting on one clone's share. It's only for speed: reads
// overlap, so a worktree may still judge the shared commits before its clone
// does, and the answers are the same either way.
func cloneFirst(linked []bool) []int {
	order := make([]int, 0, len(linked))
	for _, want := range []bool{false, true} {
		for i, l := range linked {
			if l == want {
				order = append(order, i)
			}
		}
	}
	return order
}
