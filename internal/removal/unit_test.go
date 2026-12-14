package removal

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func (f markFixture) unitPath() string { return filepath.Join(f.instance, ".niwa", UnitName) }

// sampleUnit is a record the pass would write for a not-over stopped unit
// kept by two holds.
func sampleUnit() UnitRecord {
	reached := markNow
	review := markNow.Add(24 * time.Hour)
	exit := 1
	size := int64(2048)
	return UnitRecord{
		State:          UnitNotOver,
		ReachedAt:      &reached,
		Answer:         UnitAnswerNotOver,
		Exit:           &exit,
		Reason:         "pull request open",
		AskedAt:        &reached,
		StoppedSince:   &reached,
		SizeBytes:      &size,
		SizeMeasuredAt: &reached,
		Mark:           MarkNone.String(),
		Verdict:        Keep.String(),
		KeptBy: []UnitKeep{
			{Check: CheckHold, Evidence: "held by session a: mode interactive", Review: &review},
			{Check: CheckHold, Evidence: "held by session b: its mode record can't be read", Undated: true},
		},
	}
}

func (f markFixture) writeUnit(t *testing.T, u UnitRecord) {
	t.Helper()
	if err := WriteUnit(f.ledger, f.instance, u, markNow); err != nil {
		t.Fatal(err)
	}
}

func wantUnit(t *testing.T, r UnitRead, kind UnitReadKind, reason string) {
	t.Helper()
	if r.Kind != kind || !strings.Contains(r.Reason, reason) {
		t.Fatalf("unit read = %d %q, want %d containing %q", r.Kind, r.Reason, kind, reason)
	}
}

func TestWriteUnitThenReadIt(t *testing.T) {
	f := newMarkFixture(t)
	f.writeUnit(t, sampleUnit())
	r := ReadUnit(f.ledger, f.instance)
	wantUnit(t, r, UnitValid, "")
	u := r.Record
	if u.Schema != UnitSchema || u.Instance != "ws-1" || u.State != UnitNotOver || u.Reason != "pull request open" ||
		*u.Exit != 1 || *u.SizeBytes != 2048 || len(u.KeptBy) != 2 {
		t.Errorf("record = %+v", u)
	}
	if at, ok := r.Reached(); !ok || !at.Equal(markNow) {
		t.Errorf("reached = %v %v", at, ok)
	}
	info, err := os.Lstat(f.unitPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("record mode %v, %v", info, err)
	}
	l, err := f.ledger.Load(f.instance)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := l.Entry(UnitName); !ok || e.Writer != WriterPass {
		t.Errorf("ledger entry = %+v, %v", e, ok)
	}
	raw, _ := os.ReadFile(f.unitPath())
	for _, want := range []string{`"schema": "niwa.unit/v1"`, `"reached_at": "2026-11-20T15:00:02Z"`, `"restored_at": null`, `"kept_by": [`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("record lacks %s:\n%s", want, raw)
		}
	}
}

// Due is worked out when the record is read, from the stored review date.
func TestUnitKeepDueIsComputedOnRead(t *testing.T) {
	review := markNow.Add(time.Hour)
	k := UnitKeep{Check: CheckHold, Review: &review}
	if k.Due(markNow) {
		t.Error("due before its review date")
	}
	if !k.Due(markNow.Add(2 * time.Hour)) {
		t.Error("not due after its review date")
	}
	if !(UnitKeep{Undated: true}).Due(markNow) {
		t.Error("an undated keep isn't due")
	}
	if (UnitKeep{Check: CheckRepository}).Due(markNow) {
		t.Error("a keep with no review is due")
	}
	if got := UnitKeepOf(Check{Name: CheckHold, Due: true}); !got.Undated || got.Review != nil {
		t.Errorf("a due keep with no date = %+v", got)
	}
	if got := UnitKeepOf(Check{Name: CheckHold, Review: review, Due: true}); got.Undated || got.Review == nil {
		t.Errorf("a dated keep = %+v", got)
	}
}

func TestReadUnitNoneWhenAbsent(t *testing.T) {
	f := newMarkFixture(t)
	r := ReadUnit(f.ledger, f.instance)
	wantUnit(t, r, UnitNone, "")
	if _, ok := r.Reached(); ok {
		t.Error("an absent record reads as reached")
	}
}

// Every way a record doesn't count reads unreadable with its reason, never
// as a state, and the unit then reads as never reached.
func TestReadUnitRefusals(t *testing.T) {
	for _, c := range []struct {
		name   string
		setup  func(t *testing.T, f markFixture)
		reason string
	}{
		{"hand written", func(t *testing.T, f markFixture) {
			u := sampleUnit()
			u.Schema, u.Instance = UnitSchema, "ws-1"
			b, _ := json.Marshal(u)
			if err := os.WriteFile(f.unitPath(), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}, "not written by niwa"},
		{"edited after the pass wrote it", func(t *testing.T, f markFixture) {
			f.writeUnit(t, sampleUnit())
			raw, _ := os.ReadFile(f.unitPath())
			edited := strings.Replace(string(raw), "pull request open", "pull request shut", 1)
			if err := os.WriteFile(f.unitPath(), []byte(edited), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "not written by niwa"},
		{"does not parse", func(t *testing.T, f markFixture) {
			f.writeUnit(t, sampleUnit())
			if err := os.WriteFile(f.unitPath(), []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "does not parse"},
		{"unknown field", func(t *testing.T, f markFixture) {
			b := []byte(`{"schema":"niwa.unit/v1","instance":"ws-1","state":"kept","extra":1}`)
			if err := f.ledger.WriteRecord(f.instance, UnitName, b, WriterPass, markNow); err != nil {
				t.Fatal(err)
			}
		}, "unknown field"},
		{"another schema", func(t *testing.T, f markFixture) {
			b := []byte(`{"schema":"niwa.unit/v2","instance":"ws-1","state":"kept"}`)
			if err := f.ledger.WriteRecord(f.instance, UnitName, b, WriterPass, markNow); err != nil {
				t.Fatal(err)
			}
		}, "unknown schema"},
		{"unknown state", func(t *testing.T, f markFixture) {
			b := []byte(`{"schema":"niwa.unit/v1","instance":"ws-1","state":"gone"}`)
			if err := f.ledger.WriteRecord(f.instance, UnitName, b, WriterPass, markNow); err != nil {
				t.Fatal(err)
			}
		}, "unknown state"},
		{"unknown check", func(t *testing.T, f markFixture) {
			b := []byte(`{"schema":"niwa.unit/v1","instance":"ws-1","state":"kept","kept_by":[{"check":"vibes","paths":[],"evidence":"","review":null,"undated":false}]}`)
			if err := f.ledger.WriteRecord(f.instance, UnitName, b, WriterPass, markNow); err != nil {
				t.Fatal(err)
			}
		}, "unknown check"},
		{"another instance", func(t *testing.T, f markFixture) {
			b := []byte(`{"schema":"niwa.unit/v1","instance":"ws-2","state":"kept"}`)
			if err := f.ledger.WriteRecord(f.instance, UnitName, b, WriterPass, markNow); err != nil {
				t.Fatal(err)
			}
		}, "another instance"},
		{"symlink", func(t *testing.T, f markFixture) {
			f.writeUnit(t, sampleUnit())
			real := filepath.Join(f.instance, "elsewhere.json")
			if err := os.Rename(f.unitPath(), real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, f.unitPath()); err != nil {
				t.Fatal(err)
			}
		}, "symlink"},
		{"fifo", func(t *testing.T, f markFixture) {
			if err := unix.Mkfifo(f.unitPath(), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "not a regular file"},
		{"too large", func(t *testing.T, f markFixture) {
			f.writeUnit(t, sampleUnit())
			big := make([]byte, maxRecordBytes+1)
			for i := range big {
				big[i] = ' '
			}
			if err := os.WriteFile(f.unitPath(), big, 0o600); err != nil {
				t.Fatal(err)
			}
		}, "larger than"},
		{"not owned", func(t *testing.T, f markFixture) {
			f.writeUnit(t, sampleUnit())
			orig := currentUID
			t.Cleanup(func() { currentUID = orig })
			currentUID = func() int { return os.Getuid() + 1 }
		}, "not owned by the current user"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMarkFixture(t)
			c.setup(t, f)
			r := ReadUnit(f.ledger, f.instance)
			wantUnit(t, r, UnitUnreadable, c.reason)
			if r.Record != nil {
				t.Errorf("an unreadable record carries %+v", r.Record)
			}
			if _, ok := r.Reached(); ok {
				t.Error("an unreadable record reads as reached")
			}
		})
	}
}

// A unit record is niwa's own and never keeps a unit by itself.
func TestEvaluateClassesTheUnitRecordAsGenerated(t *testing.T) {
	if !niwaGenerated[UnitName] {
		t.Fatal("unit.json isn't classed generated")
	}
}

func TestMeasureSize(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "one"), make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "b", "two"), make([]byte, 50), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(outside, make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	// A link is never followed.
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	got, err := MeasureSize(context.Background(), dir)
	if err != nil || got != 150 {
		t.Errorf("size = %d, %v; want 150", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := MeasureSize(ctx, dir); err == nil {
		t.Error("a cancelled walk reported a size")
	}
}
