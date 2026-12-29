package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestPass_SkipForTimeIsNeverAFailedRun: a stored mapping skipped for lack of
// time, pass after pass, well past the failure limit, keeps its count at zero
// and its record in place, since its command never ran. A later pass with
// time left then runs the command, as the skip warning promised.
func TestPass_SkipForTimeIsNeverAFailedRun(t *testing.T) {
	f := newPassFixture(t)
	marker := filepath.Join(t.TempDir(), "ran")
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile),
		"[workspace]\nname = \"test-ws\"\n\n[session.on_reap]\ncommand = \"touch "+marker+"\"\n")
	const goneID = "66666666-6666-6666-6666-666666666666"
	mapEphemeral(t, f.root, goneID, filepath.Join(f.root, "test-ws-gone"), true)
	prev := removalpass.PassDeadline
	t.Cleanup(func() { removalpass.PassDeadline = prev })

	removalpass.PassDeadline = 0
	counted := false
	for pass := 1; pass <= removalpass.OnReapFailureLimit+2; pass++ {
		if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
		m, err := workspace.ReadSessionMapping(f.root, goneID)
		if err != nil {
			t.Fatalf("after %d passes skipped for time the record is gone (%v); its command never ran\n%s", pass, err, f.stderr.String())
		}
		// Reported once, and the passes go on, so a count that rises also
		// shows where it ends.
		if m.OnReapFailures != 0 && !counted {
			counted = true
			t.Errorf("after %d passes skipped for time the failure count is %d, want 0", pass, m.OnReapFailures)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a pass with no time left ran the on-reap command")
	}

	removalpass.PassDeadline = prev
	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the later reap the skip warning promised did not run the command")
	}
	if _, err := workspace.ReadSessionMapping(f.root, goneID); err == nil {
		t.Error("the later reap did not settle the record once its command ran")
	}
}

// TestPass_StoredMappingsRunBeforeTheUnitsFillThePass: a pass whose mapped
// unit takes all its time (its session facts take until the pass's end)
// still runs the stored mapping's on-reap command, because the stored
// mappings go first, on a share of their own.
func TestPass_StoredMappingsRunBeforeTheUnitsFillThePass(t *testing.T) {
	f := newPassFixture(t)
	marker := filepath.Join(t.TempDir(), "ran")
	appendOnReapConfig(t, f.root, "command = \"touch "+marker+"\"")
	const goneID = "88888888-8888-8888-8888-888888888888"
	mapEphemeral(t, f.root, goneID, filepath.Join(f.root, "test-ws-gone"), true)
	prev := removalpass.PassDeadline
	removalpass.PassDeadline = 2 * time.Second
	t.Cleanup(func() { removalpass.PassDeadline = prev })
	prevFacts := removalpass.UnitSessionFactsFunc
	filled := false
	removalpass.UnitSessionFactsFunc = func(ctx context.Context, root, inst, jobsDir string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
		<-ctx.Done()
		filled = true
		return nil, false
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prevFacts })

	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if !filled {
		t.Fatal("the mapped unit's work did not run to the pass's end")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the stored mapping's command did not run in a pass the mapped unit filled\n%s", f.stderr.String())
	}
	if _, err := workspace.ReadSessionMapping(f.root, goneID); err == nil {
		t.Error("the stored mapping was not settled")
	}
}

// TestSettleStoredMappings_SkipsPastTheirShare: the stored mappings' runs get
// no time past their share of the pass; one with none left is kept, its count
// unchanged, with a line naming the share.
func TestSettleStoredMappings_SkipsPastTheirShare(t *testing.T) {
	f := newPassFixture(t)
	marker := filepath.Join(t.TempDir(), "ran")
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile),
		"[workspace]\nname = \"test-ws\"\n\n[session.on_reap]\ncommand = \"touch "+marker+"\"\n")
	const goneID = "99999999-9999-9999-9999-999999999999"
	mapEphemeral(t, f.root, goneID, filepath.Join(f.root, "test-ws-gone"), true)
	stored, err := removalpass.SelectStoredMappingTargets(f.root, f.jobsDir, time.Now(), idleGraceWarning)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 {
		t.Fatalf("selected %d stored mappings, want 1", len(stored))
	}
	prev := removalpass.PassDeadline
	removalpass.PassDeadline = 0
	t.Cleanup(func() { removalpass.PassDeadline = prev })

	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	removalpass.SettleStoredMappings(ctx, f.root, f.jobsDir, stored, nil, reapStderr, idleGraceWarning)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a stored mapping ran past its share of the pass")
	}
	m, err := workspace.ReadSessionMapping(f.root, goneID)
	if err != nil || m.OnReapFailures != 0 {
		t.Fatalf("mapping = %+v, %v; want it kept with no failed run", m, err)
	}
	if !strings.Contains(f.stderr.String(), removalpass.StoredShareRanOut) {
		t.Errorf("output %q does not name the stored records' share", f.stderr.String())
	}
}

// TestOrderStoredMappings: fewest failed runs first, then the oldest.
func TestOrderStoredMappings(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stored := []workspace.SessionMapping{
		{SessionID: "c", OnReapFailures: 3, Created: t0},
		{SessionID: "b", OnReapFailures: 0, Created: t0.Add(time.Hour)},
		{SessionID: "a", OnReapFailures: 0, Created: t0},
		{SessionID: "d", OnReapFailures: 1, Created: t0.Add(2 * time.Hour)},
	}
	removalpass.OrderStoredMappings(stored)
	var got []string
	for _, m := range stored {
		got = append(got, m.SessionID)
	}
	if strings.Join(got, ",") != "a,b,d,c" {
		t.Errorf("order = %v, want a,b,d,c", got)
	}
}

// TestPass_CutShortByThePassIsNeverAFailedRun: a slow but correct command that
// starts each pass with less time left than its own timeout, and is killed
// when the pass's time runs out, is cut short by niwa's clock, not timed out
// by its own. Pass after pass, past the failure limit, its count stays at zero
// and its record stays, and each warning says it was cut short and that a
// later reap runs it again.
func TestPass_CutShortByThePassIsNeverAFailedRun(t *testing.T) {
	f := newPassFixture(t)
	started := filepath.Join(t.TempDir(), "started")
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile),
		"[workspace]\nname = \"test-ws\"\n\n[session.on_reap]\ncommand = \"touch "+started+"; exec sleep 5\"\ntimeout = \"10s\"\n")
	const goneID = "5a5a5a5a-5a5a-4a5a-8a5a-5a5a5a5a5a5a"
	mapEphemeral(t, f.root, goneID, filepath.Join(f.root, "test-ws-gone"), true)
	prev := removalpass.PassDeadline
	// The stored records' share is a third of this, far under the command's
	// 10s timeout, so every run starts and is cut short by the share.
	removalpass.PassDeadline = 900 * time.Millisecond
	t.Cleanup(func() { removalpass.PassDeadline = prev })

	for pass := 1; pass <= removalpass.OnReapFailureLimit+1; pass++ {
		if err := os.Remove(started); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(started); err != nil {
			t.Fatalf("pass %d did not start the command, so it shows nothing about a cut run\n%s", pass, f.stderr.String())
		}
		m, err := workspace.ReadSessionMapping(f.root, goneID)
		if err != nil {
			t.Fatalf("after %d runs cut short by the pass's time the record is gone (%v)\n%s", pass, err, f.stderr.String())
		}
		if m.OnReapFailures != 0 {
			t.Fatalf("after %d runs cut short by the pass's time the failure count is %d, want 0\n%s", pass, m.OnReapFailures, f.stderr.String())
		}
	}
	out := f.stderr.String()
	if n := strings.Count(out, "on-reap for session "+goneID+": cut short"); n != removalpass.OnReapFailureLimit+1 {
		t.Errorf("%d cut-short lines, want one per pass (%d):\n%s", n, removalpass.OnReapFailureLimit+1, out)
	}
	if !strings.Contains(out, "a later reap runs it again") {
		t.Errorf("the cut-short warning does not promise a later run:\n%s", out)
	}
	if strings.Contains(out, "timed out") || strings.Contains(out, "gave up") {
		t.Errorf("a run cut short by the pass was reported as a timeout or a failure:\n%s", out)
	}
}

// TestPass_TenFullTimeoutsStillDropTheRecord: a command killed at its own full
// configured timeout did fail, so ten of those still drop the record.
func TestPass_TenFullTimeoutsStillDropTheRecord(t *testing.T) {
	f := newPassFixture(t)
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile),
		"[workspace]\nname = \"test-ws\"\n\n[session.on_reap]\ncommand = \"exec sleep 5\"\ntimeout = \"200ms\"\n")
	const goneID = "4b4b4b4b-4b4b-4b4b-8b4b-4b4b4b4b4b4b"
	mapEphemeral(t, f.root, goneID, filepath.Join(f.root, "test-ws-gone"), true)

	for pass := 1; pass < removalpass.OnReapFailureLimit; pass++ {
		if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
		m, err := workspace.ReadSessionMapping(f.root, goneID)
		if err != nil {
			t.Fatalf("after %d full timeouts the record is gone (%v), want it kept until %d", pass, err, removalpass.OnReapFailureLimit)
		}
		if m.OnReapFailures != pass {
			t.Fatalf("after %d full timeouts the count is %d\n%s", pass, m.OnReapFailures, f.stderr.String())
		}
	}
	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, goneID); err == nil {
		t.Fatalf("after %d full timeouts the record is still there\n%s", removalpass.OnReapFailureLimit, f.stderr.String())
	}
	out := f.stderr.String()
	if n := strings.Count(out, "on-reap for session "+goneID+": timed out after 200ms"); n != removalpass.OnReapFailureLimit {
		t.Errorf("%d full-timeout lines, want %d:\n%s", n, removalpass.OnReapFailureLimit, out)
	}
	if strings.Contains(out, "cut short") {
		t.Errorf("a run killed at its own full timeout was reported as cut short:\n%s", out)
	}
}

// TestPass_TenFailedRunsStillDropTheRecord: the limit still holds for runs
// that started and failed: the tenth drops the record.
func TestPass_TenFailedRunsStillDropTheRecord(t *testing.T) {
	f := newPassFixture(t)
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile),
		"[workspace]\nname = \"test-ws\"\n\n[session.on_reap]\ncommand = \"exit 1\"\n")
	const goneID = "77777777-7777-7777-7777-777777777777"
	mapEphemeral(t, f.root, goneID, filepath.Join(f.root, "test-ws-gone"), true)

	for pass := 1; pass < removalpass.OnReapFailureLimit; pass++ {
		if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
		m, err := workspace.ReadSessionMapping(f.root, goneID)
		if err != nil {
			t.Fatalf("after %d failed runs the record is gone (%v), want it kept until %d", pass, err, removalpass.OnReapFailureLimit)
		}
		if m.OnReapFailures != pass {
			t.Fatalf("after %d failed runs the count is %d", pass, m.OnReapFailures)
		}
	}
	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, goneID); err == nil {
		t.Fatalf("after %d failed runs the record is still there\n%s", removalpass.OnReapFailureLimit, f.stderr.String())
	}
}
