package removal

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// rememberingPass is one pass over the unit with the memory on: a new
// environment, as every pass has, and whether it compared any commit.
type rememberingPass struct {
	Verdict
	policy   Policy
	compared bool
}

func (h heldFixture) rememberingPass(t *testing.T) rememberingPass {
	t.Helper()
	ledger := NewLedgerStore(h.home, h.root)
	p := h.policy(t)
	p.LeftoverMemory = &ledger
	var r rememberingPass
	p.Env.observe = func(_ repoDirs, args []string) {
		// Only the judge asks for patches of commits.
		if slices.Contains(args, "log") && slices.Contains(args, "-p") {
			r.compared = true
		}
	}
	r.Verdict = Evaluate(context.Background(), h.unit(), p)
	p.Env.observe = nil
	r.policy = p
	return r
}

func newRememberingFixture(t *testing.T) heldFixture {
	t.Helper()
	h := newHeldFixture(t)
	writeFile(t, filepath.Join(h.instance, ".niwa", "instance.json"), `{"created":"2026-01-02T03:04:05Z"}`)
	return h
}

// carriedOn leaves a commit on a detached HEAD and makes its change again on
// a pushed branch, so only that branch lets the leftover go.
const carriedOn = `git checkout -q --detach; put a.txt one; git commit -qm mine; c=$(git rev-parse HEAD)
git checkout -q -b again main; put z.txt z; git commit -qm z; git cherry-pick "$c" >/dev/null; git push -q origin again
git checkout -q main; git branch -q -D topic; echo "$c"`

func TestARememberedJudgmentStandsWhileNothingChanges(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		want   Kind
	}{
		"let go": {carriedOn, Reap},
		"kept":   {`git checkout -q --detach; put a.txt one; git commit -qm mine; git checkout -q main`, Keep},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRememberingFixture(t)
			h.history(t, tc.script)
			first := h.rememberingPass(t)
			if first.Kind != tc.want || !first.compared {
				t.Fatalf("first pass: %s, compared %v, %+v", first.Kind, first.compared, first.Checks)
			}
			second := h.rememberingPass(t)
			if second.Kind != tc.want || second.compared {
				t.Errorf("second pass: %s, compared %v; want %s with nothing compared again", second.Kind, second.compared, tc.want)
			}
			if !slices.Equal(first.LetGo, second.LetGo) || !reflect.DeepEqual(first.Lost, second.Lost) {
				t.Errorf("the second pass says %+v %+v; the first %+v %+v", second.LetGo, second.Lost, first.LetGo, first.Lost)
			}
		})
	}
}

// somebodyElses leaves a commit whose change only a branch somebody else
// pushed carries. That branch's own commits aren't this clone's work, so when
// it goes, nothing but a new judgment of the leftover can keep the unit.
const somebodyElses = `git checkout -q --detach; put a.txt one; git commit -qm mine; git checkout -q main; git branch -q -D topic
(others; git checkout -q -b theirs; put z.txt z; git commit -qm z; put a.txt one; git commit -qm copy; git push -q origin theirs)
git fetch -q origin`

// A comparison cut short keeps the unit and leaves nothing behind for the
// next pass, which compares in full.
func TestRunningOutOfTimeIsNotRemembered(t *testing.T) {
	h := newRememberingFixture(t)
	h.history(t, carriedOn)
	was := leftoverTime
	defer func() { leftoverTime = was }()
	leftoverTime = time.Nanosecond
	cut := h.rememberingPass(t)
	if c := keepWith(t, cut.Verdict, "the check timed out after 1ns"); cut.Kind != Keep || c.Class != KeepCouldNotCheck {
		t.Errorf("cut short: %s, class %v; want kept as could not check", cut.Kind, c.Class)
	}
	leftoverTime = was
	if next := h.rememberingPass(t); next.Kind != Reap || !next.compared {
		t.Errorf("the next pass: %s, compared %v, %+v; want a full comparison and reap", next.Kind, next.compared, next.Checks)
	}
}

// A remembered judgment never outlives the branch or the commit it rests on.
// The change also makes this clone's own copies leftovers, which would keep
// the unit whatever was remembered, so nothing let go before may still be.
func TestARememberedJudgmentGoesWithWhatItRestsOn(t *testing.T) {
	for name, tc := range map[string]struct{ script, change string }{
		"somebody else's branch goes": {somebodyElses,
			`git push -q origin :theirs`},
		"somebody else's branch moves": {somebodyElses,
			`git push -q -f origin origin/theirs~1:refs/heads/theirs; git fetch -q origin`},
		"the branch is deleted": {carriedOn,
			`git checkout -q main; git push -q origin :again; git branch -q -D again`},
		"the branch moves off the commit": {carriedOn,
			`git checkout -q again; git reset -q --hard HEAD~1; git push -q -f origin again; git checkout -q main`},
		"the ref goes with no log to say so": {carriedOn,
			`git push -q origin :again; git update-ref -d refs/heads/again; rm -rf .git/logs/refs/heads/again`},
		"the replacement of an amended commit goes": {
			`put a.txt one; git commit -qm mine; put a.txt two; git commit -q --amend --no-edit; save; git checkout -q main`,
			`git push -q origin :topic; git branch -q -D topic`},
		"the remote drops the only copy": {
			`put a.txt one; git commit -qm mine; save; git checkout -q main; git branch -q -D topic; git update-ref -d refs/remotes/origin/topic`,
			`git push -q origin :topic`},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRememberingFixture(t)
			h.history(t, tc.script)
			for range 2 {
				if v := h.rememberingPass(t); v.Kind != Reap || len(v.LetGo) == 0 {
					t.Fatalf("before the change: %s, let go %+v, %+v", v.Kind, v.LetGo, v.Checks)
				}
			}
			h.shell(t, "set -e; "+tc.change)
			v := h.rememberingPass(t)
			if v.Kind != Keep || !slices.Contains(lostSubjects(v.Verdict), "mine") {
				t.Errorf("after the change: %s, lost %+v, let go %+v; want the commit kept", v.Kind, v.Lost, v.LetGo)
			}
			if len(v.LetGo) != 0 {
				t.Errorf("after the change these are still let go: %+v", v.LetGo)
			}
		})
	}
}

// The re-read right before a removal reads git again. Here the verdict comes
// from the memory, and the branch it rests on goes after it.
func TestTheRereadDoesNotTrustARememberedJudgment(t *testing.T) {
	h := newRememberingFixture(t)
	h.history(t, carriedOn)
	h.rememberingPass(t)
	v := h.rememberingPass(t)
	if v.Kind != Reap || v.compared {
		t.Fatalf("verdict %s, compared %v; want a remembered reap", v.Kind, v.compared)
	}
	ctx := context.Background()
	before := v.policy.Env.TakeSnapshot(ctx, v.Verdict, h.instance, h.instance, nil)
	if d := before.RuleDifferences(v.Verdict); len(d) != 0 {
		t.Fatalf("differences in an unchanged unit: %q", d)
	}
	gitRun(t, h.clone, "update-ref", "-d", "refs/remotes/origin/again")
	after := v.policy.Env.TakeSnapshot(ctx, v.Verdict, h.instance, h.instance, nil)
	want := []string{"ref refs/remotes/origin/again in tools/app (gone)"}
	if d := after.RuleDifferences(v.Verdict); !slices.Equal(d, want) {
		t.Errorf("against the rule: %q; want %q", d, want)
	}
	if d := CompareSnapshots(before, after, nil); !slices.Equal(d, want) {
		t.Errorf("between the two re-reads: %q; want %q", d, want)
	}
}

func TestTheMemoryIsThePassesOwn(t *testing.T) {
	h := newRememberingFixture(t)
	h.history(t, carriedOn)
	ledger := NewLedgerStore(h.home, h.root)
	file, err := ledger.leftoversPath(filepath.Base(h.instance))
	if err != nil {
		t.Fatal(err)
	}
	if v := Evaluate(context.Background(), h.unit(), h.policy(t)); v.Kind != Reap {
		t.Fatalf("verdict %s %+v", v.Kind, v.Checks)
	}
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		t.Fatalf("a caller that remembers nothing wrote %s (%v)", file, err)
	}
	h.rememberingPass(t)
	if info, err := os.Lstat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the memory: %v, %v; want a private file", info, err)
	}

	// An unreadable memory, and one of an earlier instance of the same name,
	// count for nothing.
	writeFile(t, file, "not json")
	if v := h.rememberingPass(t); v.Kind != Reap || !v.compared {
		t.Errorf("with a spoiled memory: %s, compared %v; want a full judgment", v.Kind, v.compared)
	}
	writeFile(t, filepath.Join(h.instance, ".niwa", "instance.json"), `{"created":"2026-02-02T03:04:05Z"}`)
	if v := h.rememberingPass(t); v.Kind != Reap || !v.compared {
		t.Errorf("in a new instance: %s, compared %v; want a full judgment", v.Kind, v.compared)
	}

	if err := ledger.Remove(filepath.Base(h.instance)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		t.Errorf("the memory outlived the ledger: %v", err)
	}
}
