package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A stopped Claude Code session still exists: Claude Code lists it and it can
// be woken. Its instance is kept until the session is deleted, whatever else
// is mapped to the same instance (#534).

// stoppedSessionID sorts before passSessionID, so the mapping store lists it
// first and the gone session's mapping last.
const stoppedSessionID = "11111111-1111-4111-8111-111111111111"

func TestReap_AnInstanceNamedByALiveMappingIsKept(t *testing.T) {
	f := newPassFixture(t)
	// The fixture maps passSessionID, which has no job entry and so reads
	// gone. A second session, stopped, still has its job entry and is
	// mapped to the same instance, as a continuation of a stopped worker
	// leaves it.
	mapEphemeral(t, f.root, stoppedSessionID, f.inst, true)
	writeJobEntry(t, f.jobsDir, stoppedSessionID)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: stoppedSessionID[:8], SessionID: stoppedSessionID}}})

	targets, _, err := removalpass.SelectReapTargets(f.root, f.jobsDir, time.Now(), idleGraceWarning)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 0 {
		t.Errorf("the instance should survive a reap: selection chose %+v while session %s is mapped to it and still exists", targets, stoppedSessionID[:8])
	}

	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(*removed) != 0 {
		t.Fatalf("the instance should survive a reap: reaped %d, removed %v while session %s is mapped to it and still exists\nstderr:\n%s",
			res.Reaped, *removed, stoppedSessionID[:8], f.stderr.String())
	}
	if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
		t.Fatalf("the instance isn't at its own path: %v", err)
	}
	for _, sid := range []string{passSessionID, stoppedSessionID} {
		if _, err := workspace.ReadSessionMapping(f.root, sid); err != nil {
			t.Errorf("mapping %s is gone: %v", sid[:8], err)
		}
	}
}

func TestPassSessionStep_AStoppedListedSessionKeepsTheUnit(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	// The job directory is there but holds no state the liveness read can
	// decode, so selection reads the session as gone; Claude Code still
	// lists it, stopped.
	passJobDir(t, f)
	fake := fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{passRow()}}
	installFakeClaudeSessions(t, &fake)

	before := mappingBytes(t, f.root, passSessionID)
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(*removed) != 0 || len(fake.removed) != 0 {
		t.Fatalf("the instance should survive a reap: reaped %d, removed %v, claude rm %v while Claude Code lists its session stopped\nstderr:\n%s",
			res.Reaped, *removed, fake.removed, f.stderr.String())
	}
	if len(res.Kept) != 1 {
		t.Fatalf("kept %+v; want the unit kept with a line naming its listed session\nstderr:\n%s", res.Kept, f.stderr.String())
	}
	want := "Claude session " + passSessionID[:8] + " still exists"
	if got := res.Kept[0].Reason; !strings.Contains(got, want) {
		t.Errorf("kept reason %q; want it to hold %q", got, want)
	}
	assertNoTombstone(t, f.root)
	if after := mappingBytes(t, f.root, passSessionID); string(after) != string(before) {
		t.Errorf("the mapping changed:\n%s\n->\n%s", before, after)
	}
}
