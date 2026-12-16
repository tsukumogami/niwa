package removal

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var markNow = time.Date(2026, 11, 20, 15, 0, 2, 0, time.UTC)

func (f markFixture) markPath() string { return filepath.Join(f.instance, ".niwa", MarkName) }

// writeValidMark writes a mark through the ledger, as the pass does.
func (f markFixture) writeValidMark(t *testing.T, branches []BasisBranch) Mark {
	t.Helper()
	m, err := NewMark(f.instance, WriterOver, "v1.2.3", []string{"s-1"}, branches, markNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteMark(f.ledger, f.instance, m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (f markFixture) read(void *VoidInput) MarkState {
	return ReadMark(f.ledger, f.instance, markNow.Add(time.Hour), void)
}

func wantMark(t *testing.T, st MarkState, kind MarkKind, reason string) {
	t.Helper()
	if st.Kind != kind || !strings.Contains(st.Reason, reason) {
		t.Fatalf("mark = %s %q, want %s containing %q", st.Kind, st.Reason, kind, reason)
	}
}

func TestReadMarkValid(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, []BasisBranch{{Repo: "tools/app", Name: "main", Head: strings.Repeat("a", 40)}})
	st := f.read(nil)
	wantMark(t, st, MarkValid, "")
	m := st.Mark
	if m.Schema != MarkSchema || m.InstanceName != "ws-1" || !m.InstanceCreated.Equal(f.created) ||
		!m.MarkedAt.Equal(markNow) || m.MarkedBy.Writer != WriterOver || m.MarkedBy.Niwa != "v1.2.3" {
		t.Errorf("mark = %+v", m)
	}
	if st.Entry == nil || st.Entry.Writer != WriterOver {
		t.Errorf("entry = %+v", st.Entry)
	}
	raw, _ := os.ReadFile(f.markPath())
	if !strings.Contains(string(raw), `"marked_at": "2026-11-20T15:00:02Z"`) {
		t.Errorf("marked_at isn't UTC RFC 3339:\n%s", raw)
	}
	info, _ := os.Lstat(f.markPath())
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mark mode %v", info.Mode().Perm())
	}
}

func TestReadMarkNoneWhenAbsent(t *testing.T) {
	f := newMarkFixture(t)
	wantMark(t, f.read(nil), MarkNone, "")
}

// A mark deleted by hand reads as no mark.
func TestReadMarkRemovedByHand(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	if err := os.Remove(f.markPath()); err != nil {
		t.Fatal(err)
	}
	st := f.read(nil)
	wantMark(t, st, MarkNone, "")
	if st.Reason != "" {
		t.Errorf("reason %q for a missing mark", st.Reason)
	}
}

func TestReadMarkDoesNotParse(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	if err := os.WriteFile(f.markPath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantMark(t, f.read(nil), MarkNone, "does not parse")
}

// A mark written by hand, well formed and for this instance, has no ledger
// entry and counts for nothing.
func TestReadMarkHandWrittenIsNotNiwas(t *testing.T) {
	f := newMarkFixture(t)
	m, err := NewMark(f.instance, WriterOver, "v1", nil, nil, markNow)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(f.markPath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	st := f.read(nil)
	wantMark(t, st, MarkNone, ReasonNotWrittenByNiwa)
	if st.Reason != ReasonNotWrittenByNiwa {
		t.Errorf("reason %q, want exactly %q", st.Reason, ReasonNotWrittenByNiwa)
	}
}

// Rewriting a niwa mark by hand (same fields, other bytes) breaks its hash.
func TestReadMarkEditedIsNotNiwas(t *testing.T) {
	f := newMarkFixture(t)
	m := f.writeValidMark(t, nil)
	m.Basis.Sessions = []string{"other"}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(f.markPath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	wantMark(t, f.read(nil), MarkNone, ReasonNotWrittenByNiwa)
}

// A mark copied from another instance reads as no mark where it was copied.
func TestReadMarkCopiedFromAnotherInstance(t *testing.T) {
	t.Run("another directory", func(t *testing.T) {
		f := newMarkFixture(t)
		f.writeValidMark(t, nil)
		other := filepath.Join(f.root, "ws-2")
		f.writeInstance(t, other, f.created)
		b, _ := os.ReadFile(f.markPath())
		if err := os.WriteFile(filepath.Join(other, ".niwa", MarkName), b, 0o600); err != nil {
			t.Fatal(err)
		}
		st := ReadMark(f.ledger, other, markNow.Add(time.Hour), nil)
		wantMark(t, st, MarkNone, "another instance")
	})
	t.Run("another creation time", func(t *testing.T) {
		f := newMarkFixture(t)
		f.writeValidMark(t, nil)
		// The instance is made again under the same name: the mark left in
		// place names the old one's creation time.
		f.writeInstance(t, f.instance, f.created.Add(time.Minute))
		wantMark(t, f.read(nil), MarkNone, "creation time differs")
	})
}

func TestReadMarkSymlink(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	real := filepath.Join(f.instance, "elsewhere.json")
	if err := os.Rename(f.markPath(), real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, f.markPath()); err != nil {
		t.Fatal(err)
	}
	wantMark(t, f.read(nil), MarkNone, "symlink")
}

func TestReadMarkNotOwned(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	orig := currentUID
	t.Cleanup(func() { currentUID = orig })
	currentUID = func() int { return os.Getuid() + 1 }
	wantMark(t, f.read(nil), MarkNone, "not owned by the current user")
}

func TestReadMarkTooLarge(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	big := make([]byte, maxRecordBytes+1)
	for i := range big {
		big[i] = ' '
	}
	if err := os.WriteFile(f.markPath(), big, 0o600); err != nil {
		t.Fatal(err)
	}
	wantMark(t, f.read(nil), MarkNone, "larger than")
}

func TestReadMarkOtherSchema(t *testing.T) {
	f := newMarkFixture(t)
	m, _ := NewMark(f.instance, WriterOver, "v1", nil, nil, markNow)
	m.Schema = "someone.else/v1"
	b, _ := json.Marshal(m)
	if err := f.ledger.WriteRecord(f.instance, MarkName, b, WriterOver, markNow); err != nil {
		t.Fatal(err)
	}
	wantMark(t, f.read(nil), MarkNone, "unknown schema")
}

func TestReadMarkFutureDated(t *testing.T) {
	f := newMarkFixture(t)
	m, _ := NewMark(f.instance, WriterOver, "v1", nil, nil, markNow.Add(48*time.Hour))
	if err := WriteMark(f.ledger, f.instance, m); err != nil {
		t.Fatal(err)
	}
	wantMark(t, f.read(nil), MarkNone, "future")
}

func TestReadMarkVoidedByActivity(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	// Activity before the mark, or within its second, voids nothing.
	for _, at := range []time.Time{markNow.Add(-time.Hour), markNow.Add(500 * time.Millisecond)} {
		wantMark(t, f.read(&VoidInput{LastActivity: at}), MarkValid, "")
	}
	st := f.read(&VoidInput{LastActivity: markNow.Add(time.Minute)})
	wantMark(t, st, MarkVoided, "mark voided: a session was active after the mark")
	if _, err := os.Lstat(f.markPath()); err != nil {
		t.Errorf("a voided mark was removed: %v", err)
	}
}

// An unattributed turn after the mark voids it exactly as a person's later
// turn does; one before it voids nothing.
func TestReadMarkVoidedByAnUnattributedTurn(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	before := SessionFacts{Activity: markNow.Add(-2 * time.Hour), UnattributedActivity: markNow.Add(-time.Hour)}
	wantMark(t, f.read(&VoidInput{LastActivity: before.LatestActivity()}), MarkValid, "")
	after := SessionFacts{Activity: markNow.Add(-time.Hour), UnattributedActivity: markNow.Add(time.Minute)}
	wantMark(t, f.read(&VoidInput{LastActivity: after.LatestActivity()}), MarkVoided, "mark voided: a session was active after the mark")
}

func TestReadMarkVoidedByBranches(t *testing.T) {
	f := newMarkFixture(t)
	head := strings.Repeat("a", 40)
	f.writeValidMark(t, []BasisBranch{{Repo: "tools/app", Name: "main", Head: head}})
	cases := []struct {
		name   string
		now    []BasisBranch
		err    error
		kind   MarkKind
		reason string
	}{
		{"unchanged", []BasisBranch{{Repo: "tools/app", Name: "main", Head: head}, {Repo: "tools/app", Name: "new", Head: head}}, nil, MarkValid, ""},
		{"moved", []BasisBranch{{Repo: "tools/app", Name: "main", Head: strings.Repeat("b", 40)}}, nil, MarkVoided, "branch main in tools/app moved"},
		{"gone", nil, nil, MarkVoided, "branch main in tools/app is gone"},
		{"unreadable", nil, errors.New("boom"), MarkVoided, "could not be read"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := f.read(&VoidInput{Branches: func() ([]BasisBranch, error) { return tc.now, tc.err }})
			wantMark(t, st, tc.kind, tc.reason)
		})
	}
}

// RemoveMarkWrittenSince removes a mark dated at or after the call's start
// that niwa didn't write, and leaves an earlier one and niwa's own.
func TestRemoveMarkWrittenSince(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	// niwa's own mark stays, whatever its date.
	if removed, err := RemoveMarkWrittenSince(f.ledger, f.instance, markNow.Add(300*time.Millisecond)); err != nil || removed {
		t.Fatalf("niwa's own mark was removed: %v %v", removed, err)
	}
	// The command overwrites it with its own, dated in the call's second.
	m, _ := NewMark(f.instance, WriterOver, "agent", nil, nil, markNow)
	b, _ := json.Marshal(m)
	if err := os.WriteFile(f.markPath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if removed, err := RemoveMarkWrittenSince(f.ledger, f.instance, markNow.Add(time.Second)); err != nil || removed {
		t.Fatalf("an earlier mark was removed: %v %v", removed, err)
	}
	if removed, err := RemoveMarkWrittenSince(f.ledger, f.instance, markNow.Add(300*time.Millisecond)); err != nil || !removed {
		t.Fatalf("a mark from the call's second was left: %v %v", removed, err)
	}
	if _, err := os.Lstat(f.markPath()); !os.IsNotExist(err) {
		t.Errorf("mark survived: %v", err)
	}
	l, _ := f.ledger.Load(f.instance)
	if _, ok := l.Records[MarkName]; ok {
		t.Error("the removed mark's entry survived")
	}
}

// ReadBranches lists each repository's local branches and heads, through
// the removal's git builder.
func TestReadBranches(t *testing.T) {
	f := newFixture(t)
	gitRun(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
	gitRun(t, f.clone, "branch", "topic")
	p := f.policy(t)
	got, err := p.Env.ReadBranches(context.Background(), f.instance)
	if err != nil {
		t.Fatal(err)
	}
	head := gitRun(t, f.clone, "rev-parse", "HEAD")
	want := []BasisBranch{{Repo: "tools/app", Name: "main", Head: head}, {Repo: "tools/app", Name: "topic", Head: head}}
	if len(got) != len(want) {
		t.Fatalf("branches = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("branch %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// A commit on a branch moves its head, which voids a mark on it.
	if err := os.WriteFile(filepath.Join(f.clone, "new"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.clone, "add", "new")
	gitRun(t, f.clone, "commit", "-q", "-m", "more")
	again, err := p.Env.ReadBranches(context.Background(), f.instance)
	if err != nil {
		t.Fatal(err)
	}
	if why := voided(Mark{MarkedAt: markNow, Basis: MarkBasis{Branches: got}}, VoidInput{Branches: func() ([]BasisBranch, error) { return again, nil }}); !strings.Contains(why, "branch main in tools/app moved") {
		t.Errorf("voided = %q", why)
	}

	// Deleting an untracked file changes no head and voids nothing.
	if err := os.WriteFile(filepath.Join(f.clone, "scratch.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := p.Env.ReadBranches(context.Background(), f.instance)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.clone, "scratch.txt")); err != nil {
		t.Fatal(err)
	}
	after, err := p.Env.ReadBranches(context.Background(), f.instance)
	if err != nil {
		t.Fatal(err)
	}
	if why := voided(Mark{MarkedAt: markNow, Basis: MarkBasis{Branches: before}}, VoidInput{Branches: func() ([]BasisBranch, error) { return after, nil }}); why != "" {
		t.Errorf("deleting an untracked file voided the mark: %s", why)
	}
}
