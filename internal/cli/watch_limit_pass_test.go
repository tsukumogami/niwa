package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Whole `niwa watch --once` passes with [global].watch_daily_stage_limit set,
// over the cap-pass harness (watch_cap_pass_test.go): a fake GitHub listing
// acme/widget#1..n, fake provisioning, head fetch and launch. The clock is
// fixed, and the ledger is seeded under the test's HOME.

var limitPassNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func fixLimitPassClock(t *testing.T) {
	t.Helper()
	prev := timeNow
	timeNow = func() time.Time { return limitPassNow }
	t.Cleanup(func() { timeNow = prev })
}

func seedLimitLedger(t *testing.T, ages ...time.Duration) {
	t.Helper()
	home := os.Getenv("HOME")
	var entries []watch.LedgerEntry
	for i, age := range ages {
		entries = append(entries, watch.LedgerEntry{
			At:        limitPassNow.Add(-age).Format(time.RFC3339),
			Workspace: "w-elsewhere",
			Source:    watch.SourceGitHub,
			Identity:  fmt.Sprintf("other/repo#%d", i+1),
		})
	}
	data, err := json.Marshal(map[string]any{"entries": entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(watch.LedgerPath(home), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func limitLedgerEntries(t *testing.T) []watch.LedgerEntry {
	t.Helper()
	data, err := os.ReadFile(watch.LedgerPath(os.Getenv("HOME")))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Entries []watch.LedgerEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f.Entries
}

func limitPassStatus(t *testing.T, root string) *watch.PassStatus {
	t.Helper()
	st, err := watch.LoadPassStatus(os.Getenv("HOME"), root)
	if err != nil || st == nil {
		t.Fatalf("reading the outcome record: %v, %v", st, err)
	}
	return st
}

// A limit whose room is below the cap's stages exactly that many, holds the
// rest by the limit, names when the next place frees, and records the hold.
func TestRunWatchOnce_LimitBelowTheCapHoldsTheRest(t *testing.T) {
	fixLimitPassClock(t)
	e := newCapPassEnv(t, 3, "watch_daily_stage_limit = 2\n")
	seedLimitLedger(t, 3*time.Hour)

	out := e.pass(t)
	if got := stagedInPass(out); fmt.Sprint(got) != "[1]" {
		t.Fatalf("staged %v, want [1]:\n%s", got, out)
	}
	assertStdoutLine(t, out, "niwa watch: staging limit: held 2 new request(s) (limit 2, 2 staged in the last 24 hours); next place frees at "+
		limitPassNow.Add(-3*time.Hour).Add(24*time.Hour).Format(time.RFC3339))
	if strings.Contains(out, "staged-agent cap") {
		t.Errorf("printed a cap line with the limit binding:\n%s", out)
	}
	st := limitPassStatus(t, e.root)
	if st.Staged != 1 || st.HeldByLimit != 2 || st.Deferred != 0 {
		t.Errorf("outcome record staged %d, held_by_limit %d, deferred %d; want 1, 2, 0", st.Staged, st.HeldByLimit, st.Deferred)
	}
	entries := limitLedgerEntries(t)
	if len(entries) != 2 {
		t.Fatalf("ledger holds %d entries, want 2", len(entries))
	}
	want := watch.LedgerEntry{At: limitPassNow.Format(time.RFC3339), Workspace: hostdir.WorkspaceKey(e.root), Source: "github", Identity: "acme/widget#1"}
	if entries[1] != want {
		t.Errorf("the pass's entry = %+v, want %+v", entries[1], want)
	}
}

// When the cap's room is below or equal to the limit's, the leftovers are
// deferred, not held by the limit. With no limit set the same cap-blocked pass
// records the same deferred count, so `deferred` doesn't depend on whether the
// limit key exists.
func TestRunWatchOnce_CapBelowOrEqualTheLimitDefers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit int // -1: no limit set
	}{
		{"cap below", 5},
		{"equal", 2},
		{"no limit", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixLimitPassClock(t)
			cfg := "watch_max_staged = 2\n"
			if tc.limit >= 0 {
				cfg += fmt.Sprintf("watch_daily_stage_limit = %d\n", tc.limit)
			}
			e := newCapPassEnv(t, 3, cfg)
			out := e.pass(t)
			if got := stagedInPass(out); fmt.Sprint(got) != "[1 2]" {
				t.Fatalf("staged %v, want [1 2]:\n%s", got, out)
			}
			if strings.Contains(out, "staging limit") {
				t.Errorf("printed a limit line with the cap binding:\n%s", out)
			}
			st := limitPassStatus(t, e.root)
			if st.Staged != 2 || st.Deferred != 1 || st.HeldByLimit != 0 {
				t.Errorf("outcome record staged %d, deferred %d, held_by_limit %d; want 2, 1, 0", st.Staged, st.Deferred, st.HeldByLimit)
			}
		})
	}
}

// A limit of 0 holds every new staging.
func TestRunWatchOnce_LimitZeroHoldsEveryNewStaging(t *testing.T) {
	fixLimitPassClock(t)
	e := newCapPassEnv(t, 2, "watch_daily_stage_limit = 0\n")
	out := e.pass(t)
	if got := stagedInPass(out); len(got) != 0 || e.launches != 0 {
		t.Fatalf("staged %v with %d launches, want none:\n%s", got, e.launches, out)
	}
	assertStdoutLine(t, out, "niwa watch: staging limit: held 2 new request(s) (limit 0); nothing new stages until the limit is raised")
	if st := limitPassStatus(t, e.root); st.HeldByLimit != 2 {
		t.Errorf("held_by_limit = %d, want 2", st.HeldByLimit)
	}
	if strings.Contains(out, "nothing to stage") {
		t.Errorf("claimed nothing to stage while holding requests:\n%s", out)
	}
}

// With no limit set the ledger is neither read nor written, and the pass
// prints no limit line.
func TestRunWatchOnce_NoLimitLeavesTheLedgerAlone(t *testing.T) {
	e := newCapPassEnv(t, 2, "")
	out := e.pass(t)
	if got := stagedInPass(out); fmt.Sprint(got) != "[1 2]" {
		t.Fatalf("staged %v, want [1 2]:\n%s", got, out)
	}
	if strings.Contains(out, "staging limit") {
		t.Errorf("printed a limit line with no limit set:\n%s", out)
	}
	home := os.Getenv("HOME")
	for _, p := range []string{watch.LedgerPath(home), watch.LedgerLockPath(home)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s exists after a pass with no limit (err %v)", p, err)
		}
	}
	raw, err := os.ReadFile(watch.PassStatusPath(home, e.root))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "held_by_limit") {
		t.Errorf("the outcome record names held_by_limit with nothing held:\n%s", raw)
	}
}

// A pass that can't get the ledger lock within the wait stages nothing new,
// holds its eligible requests by the limit and says who holds the lock.
func TestRunWatchOnce_BusyLedgerStagesNothingNew(t *testing.T) {
	fixLimitPassClock(t)
	e := newCapPassEnv(t, 2, "watch_daily_stage_limit = 10\n")
	prevWait := ledgerLockWait
	ledgerLockWait = 50 * time.Millisecond
	t.Cleanup(func() { ledgerLockWait = prevWait })
	home := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.TryFileLock(watch.LedgerLockPath(home), "niwa watch --once (pid 1, started 2026-12-14T11:59:00Z)")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	out := e.pass(t)
	if got := stagedInPass(out); len(got) != 0 || e.launches != 0 {
		t.Fatalf("staged %v with %d launches, want none:\n%s", got, e.launches, out)
	}
	if !strings.Contains(out, "staging limit: ledger busy (niwa watch --once (pid 1, started 2026-12-14T11:59:00Z))") {
		t.Errorf("no busy line naming the holder:\n%s", out)
	}
	if st := limitPassStatus(t, e.root); st.HeldByLimit != 2 {
		t.Errorf("held_by_limit = %d, want 2", st.HeldByLimit)
	}
}

// A launch that fails removes its reservation, so the count doesn't grow.
func TestRunWatchOnce_FailedLaunchReleasesItsReservation(t *testing.T) {
	fixLimitPassClock(t)
	e := newCapPassEnv(t, 1, "watch_daily_stage_limit = 3\n")
	seedLimitLedger(t, time.Hour)
	dispatchLaunch = func(context.Context, launchRequest) error {
		e.launches++
		return errors.New("planted launch failure")
	}
	cmd, out, errOut := newWatchCharCmd()
	if err := runWatchOnce(cmd, nil); err == nil {
		t.Fatalf("the pass succeeded with a failing launch:\n%s\n%s", out, errOut)
	}
	if e.launches != 1 {
		t.Fatalf("%d launches, want 1", e.launches)
	}
	if got := limitLedgerEntries(t); len(got) != 1 || got[0].Identity != "other/repo#1" {
		t.Errorf("ledger after the failed launch = %+v, want only the seeded entry", got)
	}
}

// A ledger that can't be written stages nothing new and says so.
func TestRunWatchOnce_UnwritableLedgerStagesNothingNew(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through the directory mode")
	}
	fixLimitPassClock(t)
	e := newCapPassEnv(t, 2, "watch_daily_stage_limit = 5\n")
	// An empty ledger that reads fine in a ~/.niwa the pass can't create a
	// file in: every reservation fails. The lock and the workspace's host
	// directory are made first, as earlier passes would have.
	home := os.Getenv("HOME")
	seedLimitLedger(t)
	if err := os.MkdirAll(filepath.Join(home, ".niwa", "locks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hostdir.WorkspaceDir(home, e.root), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(home, ".niwa"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(home, ".niwa"), 0o700) })

	out := e.pass(t)
	if got := stagedInPass(out); len(got) != 0 || e.launches != 0 {
		t.Fatalf("staged %v with %d launches, want none:\n%s", got, e.launches, out)
	}
	if !strings.Contains(out, "staging limit: the staging ledger "+watch.LedgerPath(home)+" can't be written") {
		t.Errorf("no line saying the ledger can't be written:\n%s", out)
	}
	if st := limitPassStatus(t, e.root); st.HeldByLimit != 2 {
		t.Errorf("held_by_limit = %d, want 2", st.HeldByLimit)
	}
}

// A ledger that doesn't parse fails the pass, naming its path.
func TestRunWatchOnce_UnparsableLedgerFailsThePass(t *testing.T) {
	fixLimitPassClock(t)
	e := newCapPassEnv(t, 1, "watch_daily_stage_limit = 5\n")
	home := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(watch.LedgerPath(home), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, out, _ := newWatchCharCmd()
	err := runWatchOnce(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), watch.LedgerPath(home)) {
		t.Fatalf("err = %v, want a failure naming %s", err, watch.LedgerPath(home))
	}
	if e.launches != 0 {
		t.Errorf("%d launches with an unreadable ledger:\n%s", e.launches, out)
	}
}

// Schedule status reads held_by_limit back for the workspace's last pass, in
// text and JSON, with no schedule installed; the field is absent when zero.
func TestScheduleStatus_ReadsHeldByLimitBack(t *testing.T) {
	e := newScheduleTestEnv(t)
	save := func(held int) {
		t.Helper()
		st := watch.PassStatus{LastStart: limitPassNow, LastEnd: limitPassNow.Add(time.Minute), Outcome: watch.OutcomeOK, Staged: 1, HeldByLimit: held}
		if err := watch.SavePassStatus(e.home, e.root, st); err != nil {
			t.Fatal(err)
		}
	}
	status := func(asJSON bool) string {
		t.Helper()
		scheduleStatusJSON = asJSON
		out, _, err := runSchedule(t, runScheduleStatus)
		if err != nil {
			t.Fatalf("status: %v\n%s", err, out)
		}
		return out
	}

	save(2)
	out := status(false)
	if !strings.Contains(out, "Last pass: ok, started 2026-12-14T12:00:00Z, ended 2026-12-14T12:01:00Z (staged 1, deferred 0, held by limit 2)") {
		t.Errorf("text status doesn't show the hold:\n%s", out)
	}
	var doc struct {
		LastPass map[string]any `json:"last_pass"`
	}
	out = status(true)
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decoding status: %v\n%s", err, out)
	}
	if doc.LastPass["held_by_limit"] != float64(2) {
		t.Errorf("last_pass = %v, want held_by_limit 2", doc.LastPass)
	}

	save(0)
	if out := status(false); strings.Contains(out, "held by limit") || !strings.Contains(out, "(staged 1, deferred 0)") {
		t.Errorf("text status with nothing held:\n%s", out)
	}
	doc.LastPass = nil
	out = status(true)
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.LastPass["held_by_limit"]; ok || doc.LastPass == nil {
		t.Errorf("last_pass = %v, want one with no held_by_limit", doc.LastPass)
	}
}

// Continuations run with the limit reached and add no ledger entry.
func TestRunWatchOnce_ContinuationRunsWithTheLimitReached(t *testing.T) {
	p := newWatchPassFixture(t, true, nil)
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"),
		"[global]\nwatch_sandbox = \"required\"\nwatch_daily_stage_limit = 0\n")
	p.setHead(watchCharHeadSHA)
	out, err := p.pass(t)
	p.assertDelivered(t, out, err, 1, watchCharHeadSHA)
	if p.provisions != 0 {
		t.Errorf("provision calls = %d, want 0", p.provisions)
	}
	if _, err := os.Stat(watch.LedgerPath(os.Getenv("HOME"))); !os.IsNotExist(err) {
		t.Errorf("the continuation wrote the ledger (stat err %v)", err)
	}
}
