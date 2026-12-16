package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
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
	prev := passDeadline
	t.Cleanup(func() { passDeadline = prev })

	passDeadline = 0
	counted := false
	for pass := 1; pass <= onReapFailureLimit+2; pass++ {
		if _, err := runPass(context.Background(), f.root, passActAll, passScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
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

	passDeadline = prev
	if _, err := runPass(context.Background(), f.root, passActAll, passScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the later reap the skip warning promised did not run the command")
	}
	if _, err := workspace.ReadSessionMapping(f.root, goneID); err == nil {
		t.Error("the later reap did not settle the record once its command ran")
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

	for pass := 1; pass < onReapFailureLimit; pass++ {
		if _, err := runPass(context.Background(), f.root, passActAll, passScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
		m, err := workspace.ReadSessionMapping(f.root, goneID)
		if err != nil {
			t.Fatalf("after %d failed runs the record is gone (%v), want it kept until %d", pass, err, onReapFailureLimit)
		}
		if m.OnReapFailures != pass {
			t.Fatalf("after %d failed runs the count is %d", pass, m.OnReapFailures)
		}
	}
	if _, err := runPass(context.Background(), f.root, passActAll, passScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, goneID); err == nil {
		t.Fatalf("after %d failed runs the record is still there\n%s", onReapFailureLimit, f.stderr.String())
	}
}
