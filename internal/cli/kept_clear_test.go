package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// keptClearFixture is the retire fixture, whose guard and terminal stubs
// kept clear shares, with a kept set holding one entry due a day after its
// move, at moved.
type keptClearFixture struct {
	retireFixture
	ks    removal.KeptSet
	moved time.Time
	entry string
	dir   string
}

func newKeptClearFixture(t *testing.T) keptClearFixture {
	t.Helper()
	f := keptClearFixture{retireFixture: newRetireFixture(t, true)}
	prevPlace, prevNow := keptClearPlace, keptClearNow
	t.Cleanup(func() { keptClearPlace, keptClearNow = prevPlace, prevNow })
	keptClearPlace = func(string) attribution.Attribution { return testPerson }

	f.ks = removalpass.WorkspaceKeptSet(f.root, nil, "test")
	f.moved = time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "r.txt"), []byte("r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, err := f.ks.Move(context.Background(), removal.KeptMove{Base: removal.Base{Instance: src}, Instance: "ws-1",
		Files: []removal.KeepFile{{Path: "r.txt", SHA256: keptSum("r\n")}}, Now: f.moved, Window: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	f.dir, f.entry = dir, "ws-1/"+filepath.Base(dir)
	return f
}

func keptSum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// clear runs niwa kept clear with args against the fixture's workspace and
// returns its standard output.
func (f keptClearFixture) clear(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newKeptClearCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"--workspace", f.root}, args...))
	err := cmd.Execute()
	logStderr(t, &errOut)
	return out.String(), err
}

func (f keptClearFixture) entryThere(t *testing.T) bool {
	t.Helper()
	_, err := os.Lstat(f.dir)
	return err == nil
}

func keptRefusalWord(err error) string {
	word, _ := refusalReasonAndDetail(err)
	return word
}

func TestKeptClear_UsageRefusals(t *testing.T) {
	f := newKeptClearFixture(t)
	for _, args := range [][]string{{}, {"--due", f.entry}, {"ws-1"}, {"ws-1/../x"}, {"a/b/c"}} {
		if _, err := f.clear(t, args...); keptRefusalWord(err) != clidoc.ReasonUsage {
			t.Errorf("%q: %v, want usage", args, err)
		}
	}
	if !f.entryThere(t) {
		t.Fatal("a refused clear removed the entry")
	}
}

// --due leaves an entry not yet due and takes it once due, with no day's
// notice and no confirmation.
func TestKeptClear_DueTakesOnlyDueParts(t *testing.T) {
	f := newKeptClearFixture(t)
	keptClearNow = func() time.Time { return f.moved.Add(time.Hour) }
	out, err := f.clear(t, "--due")
	if err != nil || !strings.Contains(out, "Nothing in the kept set was due.") || !f.entryThere(t) {
		t.Fatalf("clear --due before due: %q %v", out, err)
	}
	keptClearNow = func() time.Time { return f.moved.Add(25 * time.Hour) }
	out, err = f.clear(t, "--due", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc clidoc.KeptClear
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	if doc.Schema != clidoc.KindKeptClear || len(doc.Removed) != 1 || doc.Removed[0].Entry != f.entry || doc.Removed[0].Part != "files" || f.entryThere(t) {
		t.Fatalf("clear --due when due: %+v", doc)
	}
	log, err := os.ReadFile(f.ks.LogPath)
	if err != nil || !strings.Contains(string(log), `"by":"clear"`) {
		t.Fatalf("removal log %q %v", log, err)
	}
}

// A named entry not yet due needs a person's typed code: an agent, a caller
// niwa can't place, no terminal and a wrong code are each refused, and the
// right code removes it.
func TestKeptClear_NamedEntryBeforeItsDueDateNeedsAPerson(t *testing.T) {
	f := newKeptClearFixture(t)
	keptClearPlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Agent, Evidence: "a test agent"}
	}
	if _, err := f.clear(t, f.entry); keptRefusalWord(err) != clidoc.ReasonSessionContext {
		t.Fatalf("agent: %v", err)
	}
	keptClearPlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Unknown, Evidence: "a test"}
	}
	if _, err := f.clear(t, f.entry); keptRefusalWord(err) != clidoc.ReasonCallerUnplaced {
		t.Fatalf("unplaced: %v", err)
	}
	keptClearPlace = func(string) attribution.Attribution { return testPerson }
	if _, err := f.clear(t, f.entry); keptRefusalWord(err) != clidoc.ReasonNoTerminal {
		t.Fatalf("no terminal: %v", err)
	}
	withTerminal("wrong\n")
	if _, err := f.clear(t, f.entry); keptRefusalWord(err) != clidoc.ReasonNotConfirmed {
		t.Fatalf("wrong code: %v", err)
	}
	if !f.entryThere(t) {
		t.Fatal("a refused clear removed the entry")
	}
	tty := withTerminal("abcd2345\n")
	out, err := f.clear(t, f.entry)
	if err != nil || !strings.Contains(out, "removed "+f.entry+"/files") || f.entryThere(t) {
		t.Fatalf("confirmed clear: %q %v", out, err)
	}
	if shown := tty.shown.String(); !strings.Contains(shown, "r.txt") || !strings.Contains(shown, "is not due until") {
		t.Fatalf("the prompt didn't name what goes: %q", shown)
	}
}

// The clear re-checks under the lock that the entry is the one confirmed:
// one whose entry.json changed after the code was typed is refused, with
// nothing removed.
func TestKeptClear_EntryChangedAfterTheConfirmationIsRefused(t *testing.T) {
	f := newKeptClearFixture(t)
	prev := keptClearConfirmed
	t.Cleanup(func() { keptClearConfirmed = prev })
	keptClearConfirmed = func() {
		path := filepath.Join(f.dir, "entry.json")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var rec removal.KeptEntryRecord
		if err := json.Unmarshal(b, &rec); err != nil {
			t.Fatal(err)
		}
		rec.Due = rec.Due.Add(30 * 24 * time.Hour)
		if b, err = json.Marshal(rec); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	withTerminal("abcd2345\n")
	out, err := f.clear(t, f.entry)
	if keptRefusalWord(err) != clidoc.ReasonNotConfirmed || !strings.Contains(err.Error(), "changed after the confirmation") {
		t.Fatalf("clear of a changed entry: %q %v; want it refused as not confirmed", out, err)
	}
	if !f.entryThere(t) {
		t.Fatal("a refused clear removed the entry")
	}
}

// A named entry already due needs no confirmation.
func TestKeptClear_NamedDueEntryNeedsNoConfirmation(t *testing.T) {
	f := newKeptClearFixture(t)
	keptClearNow = func() time.Time { return f.moved.Add(25 * time.Hour) }
	if out, err := f.clear(t, f.entry); err != nil || f.entryThere(t) {
		t.Fatalf("clear of a due entry: %q %v", out, err)
	}
}

func TestKeptClear_UnknownEntryIsRefused(t *testing.T) {
	f := newKeptClearFixture(t)
	if _, err := f.clear(t, "ws-1/20000101T000000Z"); keptRefusalWord(err) != clidoc.ReasonKeptEntryUnknown {
		t.Fatalf("unknown: %v", err)
	}
}

// kept clear refuses inside a dispatched session, a reap's command, and an
// instance of the workspace.
func TestKeptClear_RefusesInsideAnInstance(t *testing.T) {
	f := newKeptClearFixture(t)
	keptClearNow = func() time.Time { return f.moved.Add(25 * time.Hour) }
	t.Setenv("NIWA_DISPATCH_ID", "d-1")
	if _, err := f.clear(t, "--due"); keptRefusalWord(err) != clidoc.ReasonInsideInstance {
		t.Fatalf("dispatched: %v", err)
	}
	t.Setenv("NIWA_DISPATCH_ID", "")
	t.Setenv("NIWA_REAP_KEY", "k")
	if _, err := f.clear(t, "--due"); keptRefusalWord(err) != clidoc.ReasonInsideInstance {
		t.Fatalf("reap key: %v", err)
	}
	t.Setenv("NIWA_REAP_KEY", "")
	guardGetwd = func() (string, error) { return f.inst, nil }
	if _, err := f.clear(t, "--due"); keptRefusalWord(err) != clidoc.ReasonInsideInstance {
		t.Fatalf("cwd inside: %v", err)
	}
	if !f.entryThere(t) {
		t.Fatal("a refused clear removed the entry")
	}
}

// niwa list --kept says which due part the next pass removes and which a
// removal would keep, and shows a capped review date.
func TestKeptList_ShowsRemovableAndHeld(t *testing.T) {
	f := newKeptClearFixture(t)
	due := f.moved.Add(24 * time.Hour)
	// The first pass to show the part due only marks it.
	if res, err := f.ks.Expire(context.Background(), due); err != nil || res.Shown != 1 || len(res.Removed) != 0 {
		t.Fatalf("first pass: %+v %v", res, err)
	}
	var out bytes.Buffer
	if err := runListKept(&out, f.root, false, due.Add(25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), ", removable, first shown due") || !strings.Contains(out.String(), "the next pass removes it") {
		t.Fatalf("listing %q", out.String())
	}
	if err := os.WriteFile(filepath.Join(f.dir, "files", "r.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runListKept(&out, f.root, true, due.Add(25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var views []keptListEntry
	if err := json.Unmarshal(out.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].State != keptStateHeld || views[0].Files.State != keptStateHeld || !strings.Contains(views[0].Files.Held, "SHA-256") {
		t.Fatalf("listing %+v", views)
	}
}
