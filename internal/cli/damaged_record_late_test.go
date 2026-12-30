package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A record damaged during a pass, after the re-read under the instance's lock,
// is seen by each session-store read that follows it, the last one before the
// first removal included. Claude Code lists no session here, so before the
// damage every one of them lets the instance go.
func TestDamagedRecord_StopsEachReadAfterTheReread(t *testing.T) {
	reads := []struct {
		name string
		why  func(a *removalpass.PassActor, u removalpass.PassUnit) removalpass.KeepWhy
	}{
		{"the session step", func(a *removalpass.PassActor, u removalpass.PassUnit) removalpass.KeepWhy { return a.SessionStep(u) }},
		{"the last check", func(a *removalpass.PassActor, u removalpass.PassUnit) removalpass.KeepWhy {
			return a.LastSessionCheck(u)
		}},
		{"a marked unit's session step", func(a *removalpass.PassActor, u removalpass.PassUnit) removalpass.KeepWhy {
			_, why := a.MarkedSessions(u)
			return why
		}},
		{"a marked unit's last check", func(a *removalpass.PassActor, u removalpass.PassUnit) removalpass.KeepWhy {
			return a.LastMarkedSessionCheck(u, nil)
		}},
	}
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newMarkedPass(t, 0, true)
		free := addFreeInstance(t, f.root, "test-ws-free")
		f.fake.rows = nil
		ask := func(read func(*removalpass.PassActor, removalpass.PassUnit) removalpass.KeepWhy, inst string) removalpass.KeepWhy {
			var u removalpass.PassUnit
			u.InstancePath = inst
			return read(&removalpass.PassActor{Ctx: context.Background(), Root: f.root, JobsDir: f.jobsDir, Sessions: &removalpass.PassSessions{}}, u)
		}
		for _, r := range reads {
			if why := ask(r.why, f.inst); why.Reason != "" {
				t.Fatalf("%s keeps the instance before the damage: %+v", r.name, why)
			}
		}
		damage(f.root, passSessionID)
		for _, r := range reads {
			why := ask(r.why, f.inst)
			if why.Answer != clidoc.AnswerCouldNotCheck {
				t.Errorf("%s answers %+v, want could-not-check", r.name, why)
			}
			assertNamesDamage(t, r.name, why.Reason, passSessionID)
			if why := ask(r.why, free); why.Reason != "" {
				t.Errorf("%s keeps the instance a readable record names: %+v", r.name, why)
			}
		}
	})
}

// The line reap prints cuts a reason at 200 characters. The step, with its
// condition and the folder, and the damaged file's whole name come before the
// cut, with more than one record damaged too.
func TestDamagedRecord_TheReapLineNamesTheFile(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newMarkedPass(t, 0, true)
		inst := addFreeInstance(t, f.root, dispInstOld)
		writeDispatchMarkerAt(t, inst, time.Now().Add(-2*removalpass.DispatchBackstopTTL))
		damage(f.root, otherMappedID)
		damage(f.root, passSessionID)

		var err error
		errOut := captureOSStderr(t, func() { _, _, err = runReapCommand(t, f.root) }) + f.stderr.String()
		if err != nil {
			t.Fatalf("reap: %v\n%s", err, errOut)
		}
		var line string
		for _, l := range strings.Split(errOut, "\n") {
			if strings.Contains(l, "would not reclaim") && strings.Contains(l, filepath.Base(inst)) {
				line = l
			}
		}
		for _, want := range []string{
			"could not check",
			damagedStep + " from the root's .niwa/sessions once no live or stopped session needs it: ",
		} {
			if !strings.Contains(line, want) {
				t.Errorf("the kept line doesn't say %q:\n%s", want, errOut)
			}
		}
		if !strings.Contains(line, otherMappedID+".json") && !strings.Contains(line, passSessionID+".json") {
			t.Errorf("the kept line cuts the damaged file's name:\n%s", line)
		}
	})
}
