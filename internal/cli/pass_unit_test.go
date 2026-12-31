package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// unitAt is the unit record the pass left in the over fixture's instance; it
// fails the test when there is none that counts.
func (f overFixture) unitAt(t *testing.T) *removal.UnitRecord {
	t.Helper()
	r := removal.ReadUnit(f.ledger, f.inst)
	if r.Kind != removal.UnitValid {
		t.Fatalf("unit record: kind %d, %q", r.Kind, r.Reason)
	}
	return r.Record
}

// listOutput runs niwa list from the fixture's root, as text or JSON.
func (f overFixture) listOutput(t *testing.T, asJSON bool) string {
	t.Helper()
	t.Chdir(f.root)
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	prev := listJSON
	listJSON = asJSON
	t.Cleanup(func() { listJSON = prev })
	if err := runList(cmd, nil); err != nil {
		t.Fatalf("runList: %v", err)
	}
	return out.String()
}

// listedUnit is the unit object niwa list --json prints for the fixture's
// instance, and whether it has one.
func (f overFixture) listedUnit(t *testing.T) (map[string]any, bool) {
	t.Helper()
	var recs []map[string]any
	out := f.listOutput(t, true)
	if err := json.Unmarshal([]byte(out), &recs); err != nil {
		t.Fatalf("list --json: %v\n%s", err, out)
	}
	for _, r := range recs {
		if r["path"] == f.inst {
			u, ok := r["unit"].(map[string]any)
			return u, ok
		}
	}
	t.Fatalf("the instance is not listed: %s", out)
	return nil, false
}

func TestPassUnit_NotOverIsRecordedAndListed(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	before := time.Now().UTC().Truncate(time.Second)
	res := f.run(t)
	if f.asked() != 1 {
		t.Fatalf("asked %d", f.asked())
	}
	u := f.unitAt(t)
	if u.State != removal.UnitNotOver || u.Answer != removal.UnitAnswerNotOver || u.Exit == nil || *u.Exit != 1 ||
		u.Reason != "not yet" || u.AskedAt == nil || u.NotReached || u.Mark != removal.MarkNone.String() {
		t.Errorf("record = %+v", u)
	}
	if u.ReachedAt == nil || u.ReachedAt.Before(before) {
		t.Errorf("reached_at = %v, want at or after %v", u.ReachedAt, before)
	}
	if u.StoppedSince == nil || u.SizeBytes == nil || *u.SizeBytes <= 0 || u.SizeMeasuredAt == nil {
		t.Errorf("stopped %v, size %v at %v", u.StoppedSince, u.SizeBytes, u.SizeMeasuredAt)
	}
	l, err := f.ledger.Load(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := l.Records[removal.UnitName]; !ok || e.Writer != removal.WriterPass {
		t.Errorf("ledger entry = %+v, %v", e, ok)
	}

	// The counts read the record: one stopped unit, its size, nothing due.
	c := countPass(f.root, res)
	if c.Stopped != 1 || c.StoppedBytes != *u.SizeBytes || c.KeptSetDue != 0 || c.NotReached != 0 {
		t.Errorf("counts = %+v", c)
	}
	line := c.dispatchLine()
	if !strings.HasPrefix(line, "niwa: 1 stopped unit not retired, ") ||
		!strings.HasSuffix(line, "; 0 kept-set entries due; 0 units not reached (niwa list)") {
		t.Errorf("dispatch line = %q", line)
	}

	text := f.listOutput(t, false)
	if !strings.Contains(text, "test-ws-over\n  stopped ") || !strings.Contains(text, ", not over: not yet\n") {
		t.Errorf("list =\n%s", text)
	}
	if !strings.HasSuffix(text, "kept set: 0 entries, 0 due (niwa list --kept)\n") {
		t.Errorf("list doesn't end with the kept-set line:\n%s", text)
	}
	doc, ok := f.listedUnit(t)
	if !ok {
		t.Fatal("no unit object")
	}
	if doc["state"] != "not-over" || doc["answer"] != "not_over" || doc["reason"] != "not yet" ||
		doc["retired"] != false || doc["not_reached"] != false || doc["exit"] != float64(1) {
		t.Errorf("unit = %v", doc)
	}
	if kb, ok := doc["kept_by"].([]any); !ok || len(kb) != 0 {
		t.Errorf("kept_by = %#v, want an empty list", doc["kept_by"])
	}
	if _, ok := doc["stopped_seconds"].(float64); !ok {
		t.Errorf("stopped_seconds = %#v", doc["stopped_seconds"])
	}
	for _, k := range []string{"held", "unreadable", "verdict"} {
		if _, ok := doc[k]; ok {
			t.Errorf("unit carries %s: %v", k, doc)
		}
	}
}

func TestPassUnit_NoCommandIsRecorded(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"test-ws\"\n")
	f.run(t)
	if u := f.unitAt(t); u.State != removal.UnitNoCommand || u.Answer != removal.UnitAnswerNoCommand || u.Exit != nil {
		t.Errorf("record = %+v", u)
	}
	if text := f.listOutput(t, false); !strings.Contains(text, ", no over command configured\n") {
		t.Errorf("list =\n%s", text)
	}
}

// An over answer writes the mark; the rule then keeps the marked unit for
// what it holds, so it is retired and kept, with every keeping check listed.
func TestPassUnit_RetiredAndKeptListsItsChecks(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	f.setStatus(t, 0)
	writeTestFile(t, filepath.Join(f.inst, "notes.txt"), "mine")
	f.run(t)
	u := f.unitAt(t)
	if u.State != removal.UnitRetired || u.Verdict != removal.Keep.String() || len(u.KeptBy) == 0 {
		t.Fatalf("record = %+v", u)
	}
	text := f.listOutput(t, false)
	if !strings.Contains(text, "test-ws-over\n  retired, kept by ") {
		t.Errorf("list =\n%s", text)
	}
	doc, _ := f.listedUnit(t)
	kb, _ := doc["kept_by"].([]any)
	if doc["state"] != "retired" || doc["retired"] != true || len(kb) != len(u.KeptBy) {
		t.Fatalf("unit = %v", doc)
	}
	first := kb[0].(map[string]any)
	for _, k := range []string{"check", "paths", "evidence", "due"} {
		if _, ok := first[k]; !ok {
			t.Errorf("kept_by entry lacks %s: %v", k, first)
		}
	}
}

// A record the instance's own agent wrote is never read as a state.
func TestPassUnit_ListReportsAHandWrittenRecordUnreadable(t *testing.T) {
	f := newOverFixture(t)
	writeTestFile(t, filepath.Join(f.inst, ".niwa", removal.UnitName),
		`{"schema":"niwa.unit/v1","instance":"test-ws-over","state":"retired"}`)
	text := f.listOutput(t, false)
	if !strings.Contains(text, "test-ws-over\n  unit record not written by niwa") || strings.Contains(text, "retired") {
		t.Errorf("list =\n%s", text)
	}
	doc, ok := f.listedUnit(t)
	if !ok {
		t.Fatal("no unit object")
	}
	kb, _ := doc["kept_by"].([]any)
	if _, has := doc["state"]; has || doc["not_reached"] != true || kb == nil || len(kb) != 0 ||
		!strings.HasPrefix(doc["unreadable"].(string), "unit record not written by niwa") {
		t.Errorf("unit = %v", doc)
	}
}

func TestPassUnit_ListLeavesOutAnInstanceWithNoRecord(t *testing.T) {
	f := newOverFixture(t)
	if _, ok := f.listedUnit(t); ok {
		t.Error("an instance no pass reached carries a unit object")
	}
	if text := f.listOutput(t, false); text != "test-ws-over\nprotected instances: no list (niwa protect starts one)\nkept set: 0 entries, 0 due (niwa list --kept)\n" {
		t.Errorf("list = %q", text)
	}
}

// The pass takes the units no pass reached first, then the oldest; a record
// that doesn't count reads as never reached.
func TestOrderByReached(t *testing.T) {
	f := newOverFixture(t)
	old := f.makeInstance(t, "test-ws-old")
	recent := f.makeInstance(t, "test-ws-recent")
	never := f.makeInstance(t, "test-ws-never")
	forged := f.makeInstance(t, "test-ws-forged")
	now := time.Now().UTC().Truncate(time.Second)
	for path, at := range map[string]time.Time{old: now.Add(-2 * time.Hour), recent: now.Add(-time.Minute), f.inst: now.Add(-time.Hour)} {
		at := at
		if err := removal.WriteUnit(f.ledger, path, removal.UnitRecord{State: removal.UnitNotOver, ReachedAt: &at}, now); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(forged, ".niwa", removal.UnitName),
		`{"schema":"niwa.unit/v1","instance":"test-ws-forged","state":"kept","reached_at":"2000-01-01T00:00:00Z"}`)
	for i := 0; i < 20; i++ {
		items := []string{recent, f.inst, never, old, forged}
		removalpass.OrderByReached(f.ledger, items, func(p string) string { return p })
		head := map[string]bool{items[0]: true, items[1]: true}
		if !head[never] || !head[forged] || items[2] != old || items[3] != f.inst || items[4] != recent {
			t.Fatalf("order = %v", items)
		}
	}
}

func TestBuildUnitRecord(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	earlier := now.Add(-time.Hour)
	size := int64(4096)
	prev := &removal.UnitRecord{State: removal.UnitNotOver, ReachedAt: &earlier, Answer: removal.UnitAnswerNotOver,
		Reason: "pull request open", SizeBytes: &size, SizeMeasuredAt: &earlier}

	t.Run("never started keeps the previous record, not reached", func(t *testing.T) {
		r := removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeUnreached, Reach: removalpass.ReachNone}, prev, time.Time{}, nil, now)
		if r.State != removal.UnitNotOver || !r.NotReached || !r.ReachedAt.Equal(earlier) || r.Reason != "pull request open" {
			t.Errorf("record = %+v", r)
		}
	})
	t.Run("never started with no record", func(t *testing.T) {
		r := removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeUnreached, Reach: removalpass.ReachNone}, nil, time.Time{}, nil, now)
		if r.State != removal.UnitNotReached || !r.NotReached || r.ReachedAt != nil {
			t.Errorf("record = %+v", r)
		}
	})
	t.Run("cut short keeps the state and moves reached_at", func(t *testing.T) {
		r := removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeUnreached, Reach: removalpass.ReachCut}, prev, time.Time{}, nil, now)
		if r.State != removal.UnitNotOver || !r.NotReached || !r.ReachedAt.Equal(now) || *r.SizeBytes != size {
			t.Errorf("record = %+v", r)
		}
	})
	t.Run("kept by the rule", func(t *testing.T) {
		review := now.Add(24 * time.Hour)
		o := removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Judged: true, Checks: []removal.Check{
			{Name: removal.CheckOutside, Paths: []string{"notes.txt"}, Evidence: "a file"},
			{Name: removal.CheckHold, Evidence: "mode interactive", Review: review},
			{Name: removal.CheckHold, Evidence: "undated", Due: true},
		}}
		r := removalpass.BuildUnitRecord(o, nil, time.Time{}, &size, now)
		if r.State != removal.UnitKept || r.Verdict != "keep" || len(r.KeptBy) != 3 || r.NotReached || *r.SizeBytes != size {
			t.Fatalf("record = %+v", r)
		}
		if r.KeptBy[1].Review == nil || r.KeptBy[1].Undated || !r.KeptBy[2].Undated {
			t.Errorf("kept_by = %+v", r.KeptBy)
		}
	})
	t.Run("a step kept a unit the rule let go", func(t *testing.T) {
		o := removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Judged: true, Reason: "the before_remove command kept it"}
		r := removalpass.BuildUnitRecord(o, nil, time.Time{}, nil, now)
		if r.State != removal.UnitKept || r.Verdict != "reap" || r.KeptReason != "the before_remove command kept it" || r.KeptBy != nil {
			t.Errorf("record = %+v", r)
		}
	})
	t.Run("retired on its mark, kept by a disagreement", func(t *testing.T) {
		d := &removal.Disagreement{Step: "gate", Message: "a review is open", At: now}
		o := removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Judged: true, Marked: true, Disagreement: d}
		r := removalpass.BuildUnitRecord(o, nil, time.Time{}, nil, now)
		if r.State != removal.UnitRetired || r.Mark != "valid" || r.Disagreement == nil || r.Disagreement.Message != "a review is open" {
			t.Errorf("record = %+v", r)
		}
	})
	for _, tc := range []struct {
		name string
		over removalpass.UnitOver
		want string
	}{
		{"not over", removalpass.UnitOver{Asked: true, Answer: "not_over", Exit: 1}, removal.UnitNotOver},
		{"unknown", removalpass.UnitOver{Asked: true, Answer: "unknown", Exit: 3}, removal.UnitUnknown},
		{"over with no mark", removalpass.UnitOver{Asked: true, Answer: "over", Exit: 0, Note: "the mark could not be written"}, removal.UnitUnknown},
		{"no command", removalpass.UnitOver{Answer: removalpass.OverAnswerNoCommand, Exit: -1}, removal.UnitNoCommand},
		{"not asked", removalpass.UnitOver{Skipped: "held by the dispatch-retain marker", Exit: -1}, removal.UnitNotAsked},
		{"a valid mark", removalpass.UnitOver{Skipped: "it carries a valid mark", Mark: removal.MarkValid, Exit: -1}, removal.UnitRetired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tc.over
			r := removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Over: &v}, nil, time.Time{}, nil, now)
			if r.State != tc.want {
				t.Errorf("state = %q, want %q (%+v)", r.State, tc.want, r)
			}
		})
	}
	t.Run("an unknown exit is left out", func(t *testing.T) {
		v := removalpass.UnitOver{Asked: true, Answer: "unknown", Exit: -1, Note: "the over command timed out after 5s"}
		r := removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Over: &v}, prev, time.Time{}, nil, now)
		if r.Exit != nil || r.Reason != "" || r.Note != "the over command timed out after 5s" {
			t.Errorf("record = %+v", r)
		}
	})
	t.Run("strings are scrubbed", func(t *testing.T) {
		v := removalpass.UnitOver{Asked: true, Answer: "not_over", Exit: 1, Reason: "see https://user:ghp_abcdefghijklmnopqrstuvwxyz0123456789@host/x"}
		r := removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Over: &v}, nil, time.Time{}, nil, now)
		if strings.Contains(r.Reason, "ghp_") || strings.Contains(r.Reason, "user:") {
			t.Errorf("reason = %q", r.Reason)
		}
	})
}

func TestUnitStateLines(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	stopped := now.Add(-(3*24*time.Hour + 4*time.Hour))
	size := int64(2254857830) // 2.1 GiB
	exit0, exit3 := 0, 3
	voided := "the mark was voided: a session was active after it"
	for _, tc := range []struct {
		name string
		rec  removal.UnitRecord
		want []string
	}{
		{"not over", removal.UnitRecord{State: removal.UnitNotOver, StoppedSince: &stopped, SizeBytes: &size, Reason: "pull request open"},
			[]string{"stopped 3d 4h, 2.1 GiB, not over: pull request open"}},
		{"unknown with a reason", removal.UnitRecord{State: removal.UnitUnknown, StoppedSince: &stopped, SizeBytes: &size, Reason: "ci pending"},
			[]string{"stopped 3d 4h, 2.1 GiB, unknown: ci pending"}},
		{"unknown with an exit", removal.UnitRecord{State: removal.UnitUnknown, StoppedSince: &stopped, SizeBytes: &size, Exit: &exit3},
			[]string{"stopped 3d 4h, 2.1 GiB, unknown (exit 3)"}},
		{"over with no mark", removal.UnitRecord{State: removal.UnitUnknown, StoppedSince: &stopped, SizeBytes: &size,
			Answer: removal.UnitAnswerOver, Exit: &exit0, Reason: "all merged", Note: "the branches could not be read: why"},
			[]string{"stopped 3d 4h, 2.1 GiB, over, but not marked: the branches could not be read: why"}},
		{"no command", removal.UnitRecord{State: removal.UnitNoCommand, StoppedSince: &stopped},
			[]string{"stopped 3d 4h, size unknown, no over command configured"}},
		{"not asked", removal.UnitRecord{State: removal.UnitNotAsked, StoppedSince: &stopped, SizeBytes: &size, Skipped: "held by the dispatch-retain marker"},
			[]string{"stopped 3d 4h, 2.1 GiB, not asked: held by the dispatch-retain marker"}},
		{"retired and kept", removal.UnitRecord{State: removal.UnitRetired, KeptBy: []removal.UnitKeep{
			{Check: removal.CheckOutside, Paths: []string{"notes.txt"}},
			{Check: removal.CheckHold, Evidence: "mode interactive"},
		}}, []string{"retired, kept by outside: notes.txt", "also kept by hold: mode interactive"}},
		{"retired and disagreed", removal.UnitRecord{State: removal.UnitRetired,
			Disagreement: &removal.Disagreement{Step: "gate", Message: "a review is open"}},
			[]string{"retired, kept by a disagreement: gate refused: a review is open"}},
		{"kept by a step", removal.UnitRecord{State: removal.UnitKept, KeptReason: "the before_remove command kept it"},
			[]string{"kept: the before_remove command kept it"}},
		{"not reached", removal.UnitRecord{State: removal.UnitNotReached, NotReached: true},
			[]string{"not reached by the last pass"}},
		{"cut short, voided mark", removal.UnitRecord{State: removal.UnitNotOver, NotReached: true, StoppedSince: &stopped,
			SizeBytes: &size, Reason: "open", MarkVoided: &voided},
			[]string{"stopped 3d 4h, 2.1 GiB, not over: open", "not reached by the last pass", voided}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.rec
			got := unitStateLines(removal.UnitRead{Kind: removal.UnitValid, Record: &rec}, now)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("lines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
	if got := unitStateLines(removal.UnitRead{}, now); got != nil {
		t.Errorf("no record printed %v", got)
	}
	got := unitStateLines(removal.UnitRead{Kind: removal.UnitUnreadable, Reason: "unit record not written by niwa"}, now)
	if len(got) != 1 || got[0] != "unit record not written by niwa" {
		t.Errorf("unreadable = %v", got)
	}
	// A record edited after the pass wrote it is scrubbed again on read.
	rec := removal.UnitRecord{State: removal.UnitNotOver, Reason: "token ghp_abcdefghijklmnopqrstuvwxyz0123456789 \x1b[31mred"}
	for _, l := range unitStateLines(removal.UnitRead{Kind: removal.UnitValid, Record: &rec}, now) {
		if strings.Contains(l, "ghp_") || strings.Contains(l, "\x1b") {
			t.Errorf("unscrubbed line %q", l)
		}
	}
}

// Whether a keep is due is worked out on read: a dated keep turns due once
// its review passes, and an undated one always is.
func TestUnitDocDueIsComputedOnRead(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	review := now.Add(time.Hour)
	stopped := now.Add(-90 * time.Second)
	rec := removal.UnitRecord{State: removal.UnitKept, StoppedSince: &stopped, KeptBy: []removal.UnitKeep{
		{Check: removal.CheckHold, Paths: []string{}, Evidence: "dated", Review: &review},
		{Check: removal.CheckHold, Paths: []string{}, Evidence: "undated", Undated: true},
		{Check: removal.CheckOutside, Paths: []string{"a"}, Evidence: "a file"},
	}}
	read := removal.UnitRead{Kind: removal.UnitValid, Record: &rec}
	d, _ := unitDoc(read, now)
	if d.KeptBy[0].Due || !d.KeptBy[1].Due || d.KeptBy[2].Due || d.KeptBy[0].Review != "2026-12-13T13:00:00Z" {
		t.Errorf("kept_by = %+v", d.KeptBy)
	}
	if d.StoppedSeconds == nil || *d.StoppedSeconds != 90 {
		t.Errorf("stopped_seconds = %v", d.StoppedSeconds)
	}
	d, _ = unitDoc(read, review.Add(time.Second))
	if !d.KeptBy[0].Due {
		t.Error("a dated keep past its review is not due")
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "null") || strings.Contains(string(b), `"held"`) {
		t.Errorf("document = %s", b)
	}
}

// The state words the pass writes are the ones the reference page lists.
func TestUnitStatesMatchClidoc(t *testing.T) {
	if strings.Join(removal.UnitStates(), ",") != strings.Join(clidoc.UnitStates(), ",") {
		t.Errorf("removal %v, clidoc %v", removal.UnitStates(), clidoc.UnitStates())
	}
}

func TestFormatSizeAndAge(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 432013312: "412 MiB",
		4509715660: "4.2 GiB", 10 * 1024 * 1024: "10 MiB", 10239: "10 KiB",
	} {
		if got := formatSize(n); got != want {
			t.Errorf("formatSize(%d) = %q, want %q", n, got, want)
		}
	}
	for d, want := range map[time.Duration]string{
		76 * time.Hour: "3d 4h", 5*time.Hour + 12*time.Minute: "5h 12m", 12 * time.Minute: "12m", 30 * time.Second: "0m",
	} {
		if got := formatAge(d); got != want {
			t.Errorf("formatAge(%s) = %q, want %q", d, got, want)
		}
	}
}

// TestPassCountsKeptSet covers the kept set's due count and size warning on
// the dispatch and reap lines: the due entries are counted with their own
// plural, and a kept set at or past its limit adds a warning line after the
// count line.
func TestPassCountsKeptSet(t *testing.T) {
	c := passCounts{KeptSetDue: 1}
	if got := c.dispatchLine(); !strings.Contains(got, "; 1 kept-set entry due; ") {
		t.Errorf("dispatch line = %q", got)
	}
	c.KeptSetDue = 2
	if got := c.dispatchLine(); !strings.Contains(got, "; 2 kept-set entries due; ") {
		t.Errorf("dispatch line = %q", got)
	}
	c.KeptSetWarning = removal.KeptSummary{Size: 6 << 30, Max: 5 << 30}.LimitWarning()
	for name, line := range map[string]string{"dispatch": c.dispatchLine(), "reap": c.reapLine()} {
		parts := strings.Split(line, "\n")
		if len(parts) != 2 || !strings.HasPrefix(parts[1], "niwa: warning: the kept set holds ") || !strings.Contains(parts[1], "kept_set_max_gib") {
			t.Errorf("%s line = %q", name, line)
		}
	}
}

func TestPassCountsLines(t *testing.T) {
	c := passCounts{Reaped: 1, Kept: 2, Trimmed: 1, Stopped: 3, StoppedBytes: 4509715660, KeptSetDue: 0, NotReached: 1}
	if got, want := c.dispatchLine(), "niwa: 3 stopped units not retired, 4.2 GiB; 0 kept-set entries due; 1 unit not reached (niwa list)"; got != want {
		t.Errorf("dispatch line = %q, want %q", got, want)
	}
	if got, want := c.reapLine(), "niwa: reaped 1 unit, trimmed 1 build tree, kept 2 (0 held, 0 could not check); 3 stopped units not retired, 4.2 GiB; 0 kept-set entries due; 1 unit not reached (niwa list)"; got != want {
		t.Errorf("reap line = %q, want %q", got, want)
	}
	c.Trimmed = 0
	if got, want := c.reapLine(), "niwa: reaped 1 unit, trimmed 0 build trees, kept 2 (0 held, 0 could not check); 3 stopped units not retired, 4.2 GiB; 0 kept-set entries due; 1 unit not reached (niwa list)"; got != want {
		t.Errorf("reap line = %q, want %q", got, want)
	}
}
