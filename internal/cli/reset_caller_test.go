package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
)

// resetCallerFixture is destroyCallerFixture for reset, with a short lock
// wait and HOME at a temp directory, and every instance's lock held by a
// probe for the test's length. A caller reset lets through stops at the held
// lock; a caller it refuses is refused before it, so the refusal comes back
// rather than the busy lock.
func resetCallerFixture(t *testing.T) string {
	t.Helper()
	shortLockWait(t, 20*time.Millisecond)
	return resetCallerFixtureHere(t)
}

// resetCallerFixtureHere is resetCallerFixture with HOME as the test set it.
func resetCallerFixtureHere(t *testing.T) string {
	t.Helper()
	realLock := instancelock.TryFunc
	root, _ := destroyCallerFixture(t)
	// destroyCallerFixture stands in for the lock; reset's tests need the
	// real one, so the probe's hold is one reset can see.
	instancelock.TryFunc = realLock
	prev, prevForce := resetPlace, resetForce
	t.Cleanup(func() { resetPlace, resetForce = prev, prevForce })
	for _, inst := range []string{destroyOwnInst, destroySibInst, destroyReapInst, destroyBareInst} {
		release, err := instancelock.Take(filepath.Join(root, inst), "probe")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
	}
	return root
}

// runResetAs runs niwa reset on inst as place and returns its error and
// stderr.
func runResetAs(t *testing.T, place attribution.Attribution, force bool, inst string) (error, string) {
	t.Helper()
	resetPlace = func(string) attribution.Attribution { return place }
	resetForce = force
	var stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&stderr)
	cmd.SetContext(context.Background())
	var args []string
	if inst != "" {
		args = []string{inst}
	}
	err := runReset(cmd, args)
	return err, stderr.String()
}

// assertResetCallerRefused checks reset refused inst for reason before the
// lock, kept it, and sent a person to a terminal outside any agent session.
func assertResetCallerRefused(t *testing.T, root string, err error, inst, reason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("reset of %s went on; want it refused", inst)
	}
	if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(reason) {
		t.Errorf("refusal reason %q, want %q: %v", got, reason, err)
	}
	for _, want := range []string{"niwa reset " + inst, personOutsideSessions, "nothing was reset"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q doesn't say %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "is busy") {
		t.Errorf("reset reached the instance lock before refusing its caller: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(root, inst, ".niwa", "instance.json")); serr != nil {
		t.Errorf("instance %s is gone after the refusal: %v", inst, serr)
	}
}

// assertResetCallerPassed checks reset let its caller through: it went on
// to the instance lock the fixture holds.
func assertResetCallerPassed(t *testing.T, err error, inst string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "is busy") {
		t.Errorf("reset of %s didn't reach the instance lock past the caller check: %v", inst, err)
	}
}

// An agent is refused a sibling's instance, with and without --force.
func TestResetRefusesASiblingsInstance(t *testing.T) {
	for _, force := range []bool{false, true} {
		root := resetCallerFixture(t)
		err, _ := runResetAs(t, destroyManagerA, force, destroySibInst)
		assertResetCallerRefused(t, root, err, destroySibInst, clidoc.ReasonSessionContext)
	}
}

// A manager resets its own worker's instance, and a reaped worker's.
func TestResetAManagerResetsItsOwnWorkersInstance(t *testing.T) {
	for _, inst := range []string{destroyOwnInst, destroyReapInst} {
		resetCallerFixture(t)
		err, _ := runResetAs(t, destroyManagerA, true, inst)
		assertResetCallerPassed(t, err, inst)
	}
}

// An instance no session records is a person's to reset.
func TestResetRefusesAnAgentAnInstanceWithNoSession(t *testing.T) {
	root := resetCallerFixture(t)
	err, _ := runResetAs(t, destroyManagerA, true, destroyBareInst)
	assertResetCallerRefused(t, root, err, destroyBareInst, clidoc.ReasonNotDispatched)
}

// Callers niwa can't place as a person or as a session with a subtree are
// refused before the lock.
func TestResetRefusesCallersNiwaCantPlace(t *testing.T) {
	for _, tc := range []struct {
		name  string
		place attribution.Attribution
		want  string
	}{
		{"unknown", destroyCron, clidoc.ReasonCallerUnplaced},
		{"unread ancestor", attribution.Attribution{Kind: attribution.Unknown, Evidence: "process 12 couldn't be read (permission denied)"}, clidoc.ReasonCallerUnplaced},
		{"unidentified agent", attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}, clidoc.ReasonUnboundSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := resetCallerFixture(t)
			err, _ := runResetAs(t, tc.place, true, destroyOwnInst)
			assertResetCallerRefused(t, root, err, destroyOwnInst, tc.want)
		})
	}
}

// destroyWorkerOwn is the worker in destroyOwnInst, placed by its session.
var destroyWorkerOwn = attribution.Attribution{Kind: attribution.Agent, Session: destroyOwnSession, Evidence: callerplace.EvidenceCallerKey}

// A worker resets its own instance.
func TestResetAWorkerResetsItsOwnInstance(t *testing.T) {
	resetCallerFixture(t)
	err, _ := runResetAs(t, destroyWorkerOwn, true, destroyOwnInst)
	assertResetCallerPassed(t, err, destroyOwnInst)
}

// A worker is refused the instance of the manager that dispatched it: a
// parent is outside its subtree.
func TestResetRefusesAWorkerItsParentsInstance(t *testing.T) {
	for _, force := range []bool{false, true} {
		root := resetCallerFixture(t)
		parent := "mgr-" + lineageManagerA[:8]
		release, err := instancelock.Take(filepath.Join(root, parent), "probe")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
		err, _ = runResetAs(t, destroyWorkerOwn, force, parent)
		assertResetCallerRefused(t, root, err, parent, clidoc.ReasonSessionContext)
	}
}

// With no argument reset takes the instance from the working directory,
// and the caller check judges that instance: a manager inside a sibling's
// instance is refused it, and inside its own worker's goes on.
func TestResetNoArgumentTakesTheInstanceFromTheCwd(t *testing.T) {
	root := resetCallerFixture(t)
	chdirTo(t, filepath.Join(root, destroySibInst))
	err, _ := runResetAs(t, destroyManagerA, true, "")
	if err == nil {
		t.Fatal("reset from a sibling's instance went on; want it refused")
	}
	if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(clidoc.ReasonSessionContext) {
		t.Errorf("refusal reason %q, want %q: %v", got, clidoc.ReasonSessionContext, err)
	}
	if strings.Contains(err.Error(), "is busy") {
		t.Errorf("reset reached the instance lock before refusing its caller: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(root, destroySibInst, ".niwa", "instance.json")); serr != nil {
		t.Errorf("instance %s is gone after the refusal: %v", destroySibInst, serr)
	}

	root = resetCallerFixture(t)
	chdirTo(t, filepath.Join(root, destroyOwnInst))
	err, _ = runResetAs(t, destroyManagerA, true, "")
	assertResetCallerPassed(t, err, destroyOwnInst)
}

// A person resets any instance, a sibling's included.
func TestResetAPersonResetsAnyInstance(t *testing.T) {
	resetCallerFixture(t)
	err, _ := runResetAs(t, suitePerson, false, destroySibInst)
	assertResetCallerPassed(t, err, destroySibInst)
}

// The machine key that lets a scheduled job destroy lets it reset when it
// lists reset, read from the account home only, and logged; without it, or
// for an agent, reset refuses as before.
func TestResetUnattended(t *testing.T) {
	t.Run("without the key", func(t *testing.T) {
		shortLockWait(t, 20*time.Millisecond)
		home := unattendedMachine(t, unattendedKey)
		root := resetCallerFixtureHere(t)
		err, _ := runResetAs(t, destroyCron, false, destroyBareInst)
		assertResetCallerRefused(t, root, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
		if err != nil && !strings.Contains(err.Error(), "lists reset") {
			t.Errorf("refusal %q doesn't name the machine key a scheduled job can use", err.Error())
		}
		if uses := unattendedUses(t, home); len(uses) != 0 {
			t.Errorf("the use log has %v", uses)
		}
	})
	t.Run("with the key", func(t *testing.T) {
		shortLockWait(t, 20*time.Millisecond)
		home := unattendedMachine(t, "[global]\nunattended_person_commands = [\"reset\"]\n")
		root := resetCallerFixtureHere(t)
		err, _ := runResetAs(t, destroyCron, false, destroyBareInst)
		assertResetCallerPassed(t, err, destroyBareInst)
		uses := unattendedUses(t, home)
		if len(uses) != 1 || uses[0]["command"] != "reset" || uses[0]["target"] != filepath.Join(root, destroyBareInst) {
			t.Errorf("use log %v, want one reset line naming %s", uses, filepath.Join(root, destroyBareInst))
		}
	})
	t.Run("agent with the key", func(t *testing.T) {
		shortLockWait(t, 20*time.Millisecond)
		unattendedMachine(t, "[global]\nunattended_person_commands = [\"destroy\", \"reset\"]\n")
		root := resetCallerFixtureHere(t)
		err, _ := runResetAs(t, attribution.Attribution{Kind: attribution.Agent, Evidence: "process 12 is claude"}, false, destroyBareInst)
		assertResetCallerRefused(t, root, err, destroyBareInst, clidoc.ReasonUnboundSession)
	})
	t.Run("redirected config", func(t *testing.T) {
		shortLockWait(t, 20*time.Millisecond)
		unattendedMachine(t, "")
		xdg := t.TempDir()
		writeNiwaConfig(t, xdg, "[global]\nunattended_person_commands = [\"reset\"]\n")
		t.Setenv("XDG_CONFIG_HOME", xdg)
		root := resetCallerFixtureHere(t)
		err, _ := runResetAs(t, destroyCron, false, destroyBareInst)
		assertResetCallerRefused(t, root, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
	})
}
