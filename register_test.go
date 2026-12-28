package niwa_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const registeredSession = "33333333-3333-4333-8333-333333333333"

// reasonIs fails the test unless err is a *niwa.Error with reason.
func reasonIs(t *testing.T, err error, reason string) {
	t.Helper()
	var e *niwa.Error
	if !errors.As(err, &e) || e.Reason != reason {
		t.Errorf("the call gave %v, want the reason %s", err, reason)
	}
}

// A program prepares an instance, registers its session, and ends the hold with
// nothing but the plain values it kept. A pass long after the wait leaves the
// instance whole while the hold is on and removes it once it has ended.
func TestRegisterSessionAndEndHold(t *testing.T) {
	w, opts := prepareHere(t)
	// Nothing but the hold keeps the instance then.
	fileRemotes(t)
	inst, err := niwa.PrepareInstance(t.Context(), opts)
	must(t, err)
	holder := niwa.Holder{Program: "a.program", CopyID: "copy-1"}
	request := niwa.RegisterOptions{SessionID: registeredSession, Holder: holder}

	// The exported fields alone don't make an instance of this process.
	_, err = niwa.RegisterSession(t.Context(), &niwa.PreparedInstance{Name: inst.Name, Path: inst.Path}, request)
	reasonIs(t, err, "instance-not-prepared")
	_, err = niwa.RegisterSession(t.Context(), nil, request)
	reasonIs(t, err, "instance-not-prepared")
	ending := niwa.EndHoldOptions{InstancePath: inst.Path, SessionID: registeredSession, Holder: holder}
	reasonIs(t, niwa.EndHold(t.Context(), ending), "session-unknown")

	// The second time is a program that doesn't know whether the first got
	// through.
	var first *niwa.Registration
	for range 2 {
		var reg *niwa.Registration
		silent(t, func() { reg, err = niwa.RegisterSession(t.Context(), inst, request) })
		must(t, err)
		if reg.SessionID != registeredSession || reg.InstancePath != workspace.CanonicalPath(inst.Path) || reg.DispatchID == "" {
			t.Errorf("the registration is %+v", reg)
		}
		if first != nil && reg.DispatchID != first.DispatchID {
			t.Errorf("the second registration has the launch %s, the first %s", reg.DispatchID, first.DispatchID)
		}
		first = reg
	}
	m, err := workspace.ReadSessionMapping(w.root, registeredSession)
	must(t, err)
	if m.DispatchID != first.DispatchID || m.InstancePath != first.InstancePath {
		t.Errorf("the session's record is %+v", m)
	}

	late := time.Now().Add(removalpass.DispatchBackstopTTL + time.Hour)
	before := w.files(t)
	said := w.pass(t, late)
	if !strings.Contains(said, holder.Program) {
		t.Errorf("the pass doesn't name the program:\n%s", said)
	}
	after := w.files(t)
	in, err := filepath.Rel(w.base, inst.Path)
	must(t, err)
	for path, f := range before {
		// A pass may note in niwa's own folder there that it looked.
		if !strings.HasPrefix(path, in+"/") || strings.HasPrefix(path, in+"/"+workspace.StateDir+"/") {
			continue
		}
		if got, ok := after[path]; !ok || !sameFile(f, got) {
			t.Errorf("the pass changed or removed %s of a held instance", path)
		}
	}
	if !isThere(inst.Path) {
		t.Fatalf("the pass removed a held instance:\n%s", said)
	}

	other := ending
	other.Holder.CopyID = "copy-2"
	reasonIs(t, niwa.EndHold(t.Context(), other), "held-by-program")
	for range 2 {
		silent(t, func() { err = niwa.EndHold(t.Context(), ending) })
		must(t, err)
	}
	if h, err := launchreg.ReadHolder(w.root, registeredSession); err != nil || h.Holds() {
		t.Errorf("after the end the record is %+v, %v", h, err)
	}
	if said := w.pass(t, late); isThere(inst.Path) {
		t.Errorf("the pass kept an instance whose hold has ended:\n%s", said)
	}
}

// What isn't the path of an instance is refused before anything is read of the
// hold, and a wrong path never reads as a session niwa doesn't know. While the
// workspace's configuration is being replaced, a right path isn't called wrong.
func TestEndHoldRefusesAPathNoInstanceHas(t *testing.T) {
	w, _ := prepareHere(t)
	for name, path := range map[string]string{
		"relative":          "work+gone-12345678",
		"the workspace":     w.root,
		"in no workspace":   filepath.Join(w.base, "work+gone-12345678"),
		"below an instance": filepath.Join(w.root, "work+gone-12345678", "app"),
	} {
		t.Run(name, func(t *testing.T) {
			reasonIs(t, niwa.EndHold(t.Context(), niwa.EndHoldOptions{
				InstancePath: path, SessionID: registeredSession, Holder: niwa.Holder{Program: "a.program", CopyID: "copy-1"},
			}), "not-instance-root")
		})
	}
	right := niwa.EndHoldOptions{
		InstancePath: filepath.Join(w.root, "work+gone-12345678"), SessionID: registeredSession,
		Holder: niwa.Holder{Program: "a.program", CopyID: "copy-1"},
	}
	reasonIs(t, niwa.EndHold(t.Context(), right), "session-unknown")

	// A refresh moves the old folder aside before the new one is in place.
	folder := filepath.Join(w.root, ".niwa")
	must(t, os.Rename(folder, folder+config.PrevSuffix))
	reasonIs(t, niwa.EndHold(t.Context(), right), "hold-unreadable")
	must(t, os.Rename(folder+config.PrevSuffix, folder))
	reasonIs(t, niwa.EndHold(t.Context(), right), "session-unknown")
}
