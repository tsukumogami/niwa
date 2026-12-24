package removal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// contents is what path holds, or a word for why it can't be read, so two
// reads compare whatever is there.
func contents(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "unreadable: " + err.Error()
	}
	return string(b)
}

// overwrite replaces what path holds.
func overwrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// foreignLedger puts another instance's ledger, copied byte for byte, in place
// of f's own.
func foreignLedger(t *testing.T, f markFixture) {
	t.Helper()
	other := filepath.Join(f.root, "ws-2")
	f.writeInstance(t, other, f.created.Add(time.Hour))
	m, err := NewMark(other, WriterOver, "v1", nil, nil, markNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteMark(f.ledger, other, m); err != nil {
		t.Fatal(err)
	}
	overwrite(t, f.ledgerPath(), contents(hostdir.LedgerPath(f.home, f.root, "ws-2")))
}

// PeekMark tells a mark that can't be judged from one that isn't there or
// doesn't count, and leaves mark and ledger byte for byte as they were in
// every case. ReadMark reads each the same way, so a removal pass and a wake
// pass, which look at the kind and the reason, treat each as they did.
func TestPeekMarkTellsUnreadableFromNoMarkAndChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		break_     func(t *testing.T, f markFixture)
		kind       MarkKind
		unreadable bool
	}{
		"a mark niwa wrote": {func(*testing.T, markFixture) {}, MarkValid, false},
		"no mark": {func(t *testing.T, f markFixture) {
			if err := os.Remove(f.markPath()); err != nil {
				t.Fatal(err)
			}
		}, MarkNone, false},
		"a mark the ledger doesn't vouch for": {func(t *testing.T, f markFixture) {
			m, err := NewMark(f.instance, WriterOver, "v2", nil, nil, markNow)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(m)
			overwrite(t, f.markPath(), string(b))
		}, MarkNone, false},
		"another instance's ledger": {foreignLedger, MarkNone, false},
		"another instance's mark and ledger": {func(t *testing.T, f markFixture) {
			foreignLedger(t, f)
			overwrite(t, f.markPath(), contents(filepath.Join(f.root, "ws-2", ".niwa", MarkName)))
		}, MarkNone, false},
		"a mark that doesn't parse": {func(t *testing.T, f markFixture) { overwrite(t, f.markPath(), "{not json") }, MarkNone, true},
		"a mark that is a directory": {func(t *testing.T, f markFixture) {
			if err := os.Remove(f.markPath()); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(f.markPath(), 0o700); err != nil {
				t.Fatal(err)
			}
		}, MarkNone, true},
		"a ledger that doesn't parse": {func(t *testing.T, f markFixture) { overwrite(t, f.ledgerPath(), "{not json") }, MarkNone, true},
		"a .niwa that is a link": {func(t *testing.T, f markFixture) {
			niwa := filepath.Join(f.instance, ".niwa")
			if err := os.Rename(niwa, niwa+"-moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(niwa+"-moved", niwa); err != nil {
				t.Fatal(err)
			}
		}, MarkNone, true},
		"a creation time that can't be read": {func(t *testing.T, f markFixture) {
			overwrite(t, filepath.Join(f.instance, ".niwa", "instance.json"), "{not json")
		}, MarkNone, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMarkFixture(t)
			f.writeValidMark(t, nil)
			tc.break_(t, f)
			mark, ledger := contents(f.markPath()), contents(f.ledgerPath())
			peeked := PeekMark(f.ledger, f.instance, markNow.Add(time.Hour))
			if peeked.Kind != tc.kind || peeked.Unreadable != tc.unreadable {
				t.Errorf("PeekMark = %s, unreadable %v (%q), want %s, %v", peeked.Kind, peeked.Unreadable, peeked.Reason, tc.kind, tc.unreadable)
			}
			if contents(f.markPath()) != mark || contents(f.ledgerPath()) != ledger {
				t.Error("PeekMark changed the mark or the ledger")
			}
			if read := f.read(nil); read.Kind != peeked.Kind || read.Reason != peeked.Reason || read.Unreadable != peeked.Unreadable {
				t.Errorf("ReadMark = %s %q, PeekMark = %s %q", read.Kind, read.Reason, peeked.Kind, peeked.Reason)
			}
		})
	}
}

// ReadMark still removes a ledger that belongs to another instance and the
// leftovers file beside it, as the removal pass relies on. PeekMark, which the
// watcher uses, never does.
func TestOnlyReadMarkRemovesAStaleLedger(t *testing.T) {
	f := newMarkFixture(t)
	f.writeValidMark(t, nil)
	foreignLedger(t, f)
	leftovers, err := f.ledger.leftoversPath(filepath.Base(f.instance))
	if err != nil {
		t.Fatal(err)
	}
	overwrite(t, leftovers, "{}")
	PeekMark(f.ledger, f.instance, markNow.Add(time.Hour))
	for _, p := range []string{f.ledgerPath(), leftovers} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("PeekMark removed %s: %v", filepath.Base(p), err)
		}
	}
	f.read(nil)
	for _, p := range []string{f.ledgerPath(), leftovers} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("ReadMark left another instance's %s: %v", filepath.Base(p), err)
		}
	}
}
