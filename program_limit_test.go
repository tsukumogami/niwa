package niwa_test

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// dispatched dispatches a session in mode, "" for whatever the settings give,
// and returns its id and its instance's folder.
func (w *launchFixture) dispatched(t *testing.T, mode string) (session, instance string) {
	t.Helper()
	known := w.mappings(t)
	args := []string{"dispatch", "--detach"}
	if mode != "" {
		args = append(args, "--permission-mode", mode)
	}
	w.quiet(t, append(args, "earlier")...)
	for id, name := range w.mappings(t) {
		if _, ok := known[id]; !ok {
			return id, filepath.Join(w.root, name)
		}
	}
	t.Fatal("the dispatch recorded no session")
	return "", ""
}

// limitWarning is the one warning about the mode of a dispatch, "" for none.
func limitWarning(t *testing.T, inst *niwa.PreparedInstance) string {
	t.Helper()
	found := ""
	for _, w := range inst.Warnings {
		if strings.Contains(w, "permission mode") {
			if found != "" {
				t.Errorf("there is more than one warning about the mode: %q", inst.Warnings)
			}
			found = w
		}
	}
	return found
}

// A program in a dispatch's instance gets no looser mode than the dispatch
// has, in a workspace that would give bypassPermissions.
func TestPrepareInstanceIsHeldToTheDispatchItRunsUnder(t *testing.T) {
	w, opts := prepareHere(t)
	prepare := func(t *testing.T, request string) (*niwa.PreparedInstance, error) {
		t.Helper()
		o := opts
		o.Request.PermissionMode = request
		var inst *niwa.PreparedInstance
		var err error
		silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), o) })
		return inst, err
	}
	held := func(t *testing.T, want string) {
		t.Helper()
		inst, err := prepare(t, "")
		must(t, err)
		if inst.PermissionMode != want || inst.PermissionModeFrom != "dispatcher" {
			t.Errorf("the mode is %q from %q, want %q from dispatcher", inst.PermissionMode, inst.PermissionModeFrom, want)
		}
		said := limitWarning(t, inst)
		for _, part := range []string{want, "bypassPermissions", "dispatch ", "a folder outside the instance"} {
			if !strings.Contains(said, part) {
				t.Errorf("the warning %q doesn't say %q", said, part)
			}
		}
	}
	refused := func(t *testing.T, request, reason string, allowed ...string) {
		t.Helper()
		before := w.instances(t)
		_, err := prepare(t, request)
		var e *niwa.Error
		if !errors.As(err, &e) || e.Reason != reason {
			t.Errorf("a request for %q gave %v, want the reason %s", request, err, reason)
		}
		var m *niwa.PermissionModeError
		if errors.As(err, &m) && !slices.Equal(m.Allowed, allowed) {
			t.Errorf("a request may name %q, want %q", m.Allowed, allowed)
		}
		if !slices.Equal(before, w.instances(t)) {
			t.Error("the refused call made an instance")
		}
	}

	t.Run("default", func(t *testing.T) {
		_, instance := w.dispatched(t, "default")
		t.Chdir(filepath.Join(instance, "all", "app"))
		held(t, "default")
		refused(t, "acceptEdits", "permission-mode-too-loose", "plan", "default")
		inst, err := prepare(t, "plan")
		must(t, err)
		if inst.PermissionMode != "plan" || inst.PermissionModeFrom != "request" {
			t.Errorf("the mode is %q from %q", inst.PermissionMode, inst.PermissionModeFrom)
		}
	})
	t.Run("auto", func(t *testing.T) {
		_, instance := w.dispatched(t, "auto")
		t.Chdir(instance)
		refused(t, "", "permission-mode-unsupported", "plan")
	})
	t.Run("another workspace", func(t *testing.T) {
		_, instance := w.dispatched(t, "acceptEdits")
		t.Chdir(instance)
		w.write(t, "second/.niwa/workspace.toml", w.workspace(), 0o644)
		first := opts.WorkspaceRoot
		opts.WorkspaceRoot = filepath.Join(w.base, "second")
		defer func() { opts.WorkspaceRoot = first }()
		held(t, "acceptEdits")
	})
	t.Run("bypassPermissions, then switched", func(t *testing.T) {
		session, instance := w.dispatched(t, "bypassPermissions")
		t.Chdir(instance)
		inst, err := prepare(t, "")
		must(t, err)
		if inst.PermissionMode != "bypassPermissions" || inst.PermissionModeFrom != "workspace" {
			t.Errorf("the mode is %q from %q", inst.PermissionMode, inst.PermissionModeFrom)
		}
		if said := limitWarning(t, inst); !strings.Contains(said, "can't tell which mode it runs in now") {
			t.Errorf("with no mode seen since the launch the call warned %q", inst.Warnings)
		}
		must(t, workspace.RecordRunningMode(w.root, session, "acceptEdits", time.Now()))
		held(t, "acceptEdits")
	})
	t.Run("no authority record", func(t *testing.T) {
		_, instance := w.dispatched(t, "default")
		t.Chdir(instance)
		must(t, os.Remove(workspace.AuthorityRecordPath(instance)))
		held(t, "default")
	})
	t.Run("an authority record niwa can't use", func(t *testing.T) {
		_, instance := w.dispatched(t, "default")
		t.Chdir(instance)
		must(t, os.WriteFile(workspace.AuthorityRecordPath(instance), []byte("{"), 0o600))
		before := w.files(t)
		refused(t, "", "failed")
		if after := w.files(t); !maps.EqualFunc(before, after, sameFile) {
			t.Error("the refusal wrote something")
		}
	})
	// One that is gone comes to the same here, but git can't clone from it.
	t.Run("a folder niwa can't look up", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can look up every folder")
		}
		above := filepath.Join(t.TempDir(), "above")
		must(t, os.MkdirAll(filepath.Join(above, "here"), 0o755))
		t.Chdir(filepath.Join(above, "here"))
		must(t, os.Chmod(above, 0))
		defer os.Chmod(above, 0o755)
		inst, err := niwa.PrepareInstance(t.Context(), opts)
		must(t, err)
		if inst.PermissionMode != "bypassPermissions" || inst.PermissionModeFrom != "workspace" {
			t.Errorf("the mode is %q from %q", inst.PermissionMode, inst.PermissionModeFrom)
		}
		if said := limitWarning(t, inst); !strings.Contains(said, "which folder this program runs in") {
			t.Errorf("the call warned %q", inst.Warnings)
		}
	})
}
