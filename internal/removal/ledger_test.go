package removal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// markFixture is a workspace root with one instance whose instance.json
// records a creation time, and a ledger store under a home of its own.
type markFixture struct {
	home, root, instance string
	created              time.Time
	ledger               LedgerStore
}

func newMarkFixture(t *testing.T) markFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := markFixture{
		home:     filepath.Join(base, "home"),
		root:     filepath.Join(base, "ws"),
		created:  time.Date(2026, 11, 20, 9, 12, 40, 123456789, time.UTC),
		instance: filepath.Join(base, "ws", "ws-1"),
	}
	f.writeInstance(t, f.instance, f.created)
	if err := os.MkdirAll(f.home, 0o700); err != nil {
		t.Fatal(err)
	}
	f.ledger = NewLedgerStore(f.home, f.root)
	return f
}

func (f markFixture) writeInstance(t *testing.T, inst string, created time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(inst, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"schema_version": 3, "instance_name": filepath.Base(inst), "created": created})
	if err := os.WriteFile(filepath.Join(inst, ".niwa", "instance.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f markFixture) ledgerPath() string {
	return hostdir.LedgerPath(f.home, f.root, filepath.Base(f.instance))
}

func TestLedgerWriteRecordVouchesForTheRecord(t *testing.T) {
	f := newMarkFixture(t)
	data := []byte(`{"hello":"world"}`)
	at := time.Date(2026, 11, 20, 15, 0, 2, 0, time.UTC)
	if err := f.ledger.WriteRecord(f.instance, "pids/42.json", data, WriterHelper, at); err != nil {
		t.Fatalf("WriteRecord: %v", err)
	}
	rec := filepath.Join(f.instance, ".niwa", "pids", "42.json")
	got, err := os.ReadFile(rec)
	if err != nil || string(got) != string(data) {
		t.Fatalf("record = %q, %v", got, err)
	}
	for p, want := range map[string]os.FileMode{rec: 0o600, f.ledgerPath(): 0o600, filepath.Dir(f.ledgerPath()): 0o700, filepath.Dir(rec): 0o700} {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode %v, want %v", p, info.Mode().Perm(), want)
		}
	}
	// No temp file is left beside the record or the ledger.
	for _, dir := range []string{filepath.Dir(rec), filepath.Dir(f.ledgerPath())} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".tmp") {
				t.Errorf("temp file left: %s", filepath.Join(dir, e.Name()))
			}
		}
	}

	e, err := f.ledger.Verify(f.instance, "pids/42.json", data)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if e.Writer != WriterHelper || e.Bytes != int64(len(data)) || !e.WrittenAt.Equal(at) {
		t.Errorf("entry = %+v", e)
	}
	if _, err := f.ledger.Verify(f.instance, "pids/42.json", []byte(`{"hello":"there"}`)); err == nil {
		t.Error("other bytes verified against the entry")
	}
	if _, err := f.ledger.Verify(f.instance, "discard.json", data); err == nil {
		t.Error("a record with no entry verified")
	}

	l, err := f.ledger.Load(f.instance)
	if err != nil {
		t.Fatal(err)
	}
	if l.Schema != LedgerSchema || l.Instance != "ws-1" || !l.InstanceCreated.Equal(f.created) {
		t.Errorf("ledger = %+v", l)
	}
}

func TestLedgerRefusesBadNamesAndWriters(t *testing.T) {
	f := newMarkFixture(t)
	for _, name := range []string{"", "/etc/x", "../x", "a/../b", "a//b", "."} {
		if err := f.ledger.WriteRecord(f.instance, name, []byte("x"), WriterPass, time.Now()); err == nil {
			t.Errorf("name %q was written", name)
		}
	}
	if err := f.ledger.WriteRecord(f.instance, "unit.json", []byte("x"), "agent", time.Now()); err == nil {
		t.Error("an unknown writer was accepted")
	}
}

func TestLedgerRemove(t *testing.T) {
	f := newMarkFixture(t)
	if err := f.ledger.WriteRecord(f.instance, "unit.json", []byte("x"), WriterPass, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.ledger.Remove("ws-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(f.ledgerPath()); !os.IsNotExist(err) {
		t.Errorf("ledger survived: %v", err)
	}
	if err := f.ledger.Remove("ws-1"); err != nil {
		t.Errorf("removing a missing ledger: %v", err)
	}
	if err := f.ledger.Remove("../x"); err == nil {
		t.Error("a path was accepted as an instance name")
	}
}

// Forgetting a record the ledger has no entry for writes nothing: no ledger
// file appears, and an existing one keeps its other entries unchanged.
func TestLedgerForgetRecordWithNoEntryWritesNothing(t *testing.T) {
	f := newMarkFixture(t)
	if err := f.ledger.ForgetRecord(f.instance, MarkName); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(f.ledgerPath()); !os.IsNotExist(err) {
		t.Fatalf("forgetting a record wrote a ledger: %v", err)
	}

	if err := f.ledger.WriteRecord(f.instance, "unit.json", []byte("x"), WriterPass, time.Now()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.ledgerPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.ledger.ForgetRecord(f.instance, MarkName); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(f.ledgerPath()); err != nil || string(after) != string(before) {
		t.Fatalf("the ledger changed: %v\n%s\n->\n%s", err, before, after)
	}

	if err := f.ledger.ForgetRecord(f.instance, "unit.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ledger.Verify(f.instance, "unit.json", []byte("x")); err == nil {
		t.Error("a forgotten record still verifies")
	}
}

// A ledger whose instance is gone, or whose instance was made again with
// another creation time, is ignored and removed.
func TestLedgerStaleInstanceIsIgnoredAndRemoved(t *testing.T) {
	t.Run("creation time differs", func(t *testing.T) {
		f := newMarkFixture(t)
		if err := f.ledger.WriteRecord(f.instance, "unit.json", []byte("x"), WriterPass, time.Now()); err != nil {
			t.Fatal(err)
		}
		f.writeInstance(t, f.instance, f.created.Add(time.Hour))
		l, err := f.ledger.Load(f.instance)
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Records) != 0 {
			t.Errorf("a stale ledger vouched for %v", l.Records)
		}
		if _, err := os.Lstat(f.ledgerPath()); !os.IsNotExist(err) {
			t.Errorf("stale ledger survived: %v", err)
		}
	})
	t.Run("instance gone", func(t *testing.T) {
		f := newMarkFixture(t)
		if err := f.ledger.WriteRecord(f.instance, "unit.json", []byte("x"), WriterPass, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(f.instance); err != nil {
			t.Fatal(err)
		}
		l, err := f.ledger.Load(f.instance)
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Records) != 0 {
			t.Errorf("a gone instance's ledger vouched for %v", l.Records)
		}
		if _, err := os.Lstat(f.ledgerPath()); !os.IsNotExist(err) {
			t.Errorf("gone instance's ledger survived: %v", err)
		}
	})
}

func TestLedgerDisagreement(t *testing.T) {
	f := newMarkFixture(t)
	if err := RecordMarkDisagreement(f.ledger, f.instance, "gate", "no", time.Now()); err == nil {
		t.Error("a disagreement was recorded with no mark entry")
	}
	if err := f.ledger.WriteRecord(f.instance, MarkName, []byte("m"), WriterOver, time.Now()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 21, 1, 2, 3, 0, time.UTC)
	if err := RecordMarkDisagreement(f.ledger, f.instance, "before_remove", "kept by the gate", at); err != nil {
		t.Fatal(err)
	}
	l, _ := f.ledger.Load(f.instance)
	d := l.Records[MarkName].Disagreement
	if d == nil || d.Step != "before_remove" || d.Message != "kept by the gate" || !d.At.Equal(at) {
		t.Fatalf("disagreement = %+v", d)
	}
	if _, err := l.Verify(MarkName, []byte("m")); err != nil {
		t.Errorf("a disagreement changed what the entry vouches for: %v", err)
	}
	if err := ClearMarkDisagreement(f.ledger, f.instance); err != nil {
		t.Fatal(err)
	}
	l, _ = f.ledger.Load(f.instance)
	if l.Records[MarkName].Disagreement != nil {
		t.Error("the disagreement survived its clearing")
	}
}
