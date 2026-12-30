package niwa_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/dispatchmode"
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
	held := func(t *testing.T, instance, want string) {
		t.Helper()
		inst, err := prepare(t, "")
		must(t, err)
		if inst.PermissionMode != want || inst.PermissionModeFrom != "dispatcher" {
			t.Errorf("the mode is %q from %q, want %q from dispatcher", inst.PermissionMode, inst.PermissionModeFrom, want)
		}
		said := limitWarning(t, inst)
		for _, part := range []string{filepath.Base(instance), want, "bypassPermissions", "dispatch ", "a folder outside the instance"} {
			if !strings.Contains(said, part) {
				t.Errorf("the warning %q doesn't say %q", said, part)
			}
		}
	}
	// asDispatch checks that a worker niwa dispatch starts from instance, with no
	// mode asked for, is launched in want too.
	asDispatch := func(t *testing.T, instance, want string) {
		t.Helper()
		from := w.dir
		w.dir = instance
		defer func() { w.dir = from }()
		session, _ := w.dispatched(t, "")
		m, err := workspace.ReadSessionMapping(w.root, session)
		must(t, err)
		rec, err := workspace.ReadLaunchRecordChecked(w.root, m.DispatchID)
		must(t, err)
		if rec.PermissionMode != want {
			t.Errorf("niwa dispatch starts a worker from there in %q, want %q", rec.PermissionMode, want)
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
		held(t, instance, "default")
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
	// The launch says why its mode isn't the settings' as the instance did.
	t.Run("a composed launch", func(t *testing.T) {
		_, instance := w.dispatched(t, "acceptEdits")
		t.Chdir(instance)
		o := opts
		o.Shell = "/opt/their/shell"
		inst, err := niwa.PrepareInstance(t.Context(), o)
		must(t, err)
		reg, err := niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: "7a7a7a7a-1111-4111-8111-7a7a7a7a7a7a", Holder: registeredHolder})
		must(t, err)
		l, err := niwa.ComposeLaunch(t.Context(), reg)
		must(t, err)
		if l.PermissionMode != "acceptEdits" || l.PermissionModeFrom != "dispatcher" {
			t.Errorf("the launch's mode is %q from %q", l.PermissionMode, l.PermissionModeFrom)
		}
		if said := limitWarning(t, inst); said == "" || !slices.Contains(l.Warnings, said) {
			t.Errorf("the launch warns %q, want the instance's %q among them", l.Warnings, said)
		}
	})
	t.Run("another workspace", func(t *testing.T) {
		_, instance := w.dispatched(t, "acceptEdits")
		t.Chdir(instance)
		w.write(t, "second/.niwa/workspace.toml", w.workspace(), 0o644)
		first := opts.WorkspaceRoot
		opts.WorkspaceRoot = filepath.Join(w.base, "second")
		defer func() { opts.WorkspaceRoot = first }()
		held(t, instance, "acceptEdits")
	})
	// The program's own workspace is mid-refresh, and WorkspaceRoot names another.
	t.Run("a workspace left partway through a refresh", func(t *testing.T) {
		_, instance := w.dispatched(t, "default")
		t.Chdir(filepath.Join(instance, "all", "app"))
		w.write(t, "third/.niwa/workspace.toml", w.workspace(), 0o644)
		first := opts.WorkspaceRoot
		opts.WorkspaceRoot = filepath.Join(w.base, "third")
		defer func() { opts.WorkspaceRoot = first }()
		folder := filepath.Join(w.root, ".niwa")
		must(t, os.Rename(folder, folder+".prev"))
		defer func() { must(t, os.Rename(folder+".prev", folder)) }()
		refused(t, "", "mid-refresh")
		refused(t, "bypassPermissions", "mid-refresh")

		// The outermost instance counts, also from another workspace's inside it.
		inner := filepath.Join(instance, "all", "app", "nested", "inner")
		must(t, os.MkdirAll(filepath.Join(inner, ".niwa"), 0o755))
		must(t, os.WriteFile(filepath.Join(inner, ".niwa", "instance.json"), []byte("{}"), 0o644))
		must(t, os.Mkdir(filepath.Join(inner, "..", ".niwa"), 0o755))
		must(t, os.WriteFile(filepath.Join(inner, "..", ".niwa", "workspace.toml"), []byte(w.workspace()), 0o644))
		t.Chdir(inner)
		refused(t, "bypassPermissions", "mid-refresh")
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
		held(t, instance, "acceptEdits")
	})
	t.Run("no authority record", func(t *testing.T) {
		_, instance := w.dispatched(t, "default")
		t.Chdir(instance)
		must(t, os.Remove(workspace.AuthorityRecordPath(instance)))
		held(t, instance, "default")
		asDispatch(t, instance, "default")
	})
	t.Run("no authority record, and a session record niwa can't read", func(t *testing.T) {
		session, instance := w.dispatched(t, "default")
		t.Chdir(instance)
		must(t, os.Remove(workspace.AuthorityRecordPath(instance)))
		record := filepath.Join(w.root, ".niwa", "sessions", session+".json")
		body, err := os.ReadFile(record)
		must(t, err)
		must(t, os.WriteFile(record, []byte("{"), 0o600))
		defer func() { must(t, os.WriteFile(record, body, 0o600)) }()
		inst, err := prepare(t, "")
		must(t, err)
		if inst.PermissionMode != "bypassPermissions" || inst.PermissionModeFrom != "workspace" {
			t.Errorf("the mode is %q from %q", inst.PermissionMode, inst.PermissionModeFrom)
		}
		if said := limitWarning(t, inst); !strings.Contains(said, "can't read every session record") || !strings.Contains(said, filepath.Base(instance)) {
			t.Errorf("the call warned %q", inst.Warnings)
		}
	})
	// What was seen under the first id is from before the resume.
	t.Run("a session resumed under a new id", func(t *testing.T) {
		session, instance := w.dispatched(t, "bypassPermissions")
		t.Chdir(instance)
		const resumed = "5e5e5e5e-2222-4222-8222-5e5e5e5e5e5e"
		must(t, workspace.RecordRunningMode(w.root, session, "bypassPermissions", time.Now()))
		must(t, workspace.RecordRunningMode(w.root, resumed, "plan", time.Now()))
		state := filepath.Join(w.home, ".claude", "jobs", session[:8], "state.json")
		body, err := os.ReadFile(state)
		must(t, err)
		var doc map[string]any
		must(t, json.Unmarshal(body, &doc))
		doc["resumeSessionId"] = resumed
		body, err = json.Marshal(doc)
		must(t, err)
		must(t, os.WriteFile(state, body, 0o600))
		held(t, instance, "plan")
	})
	// lostRecord expects the warning of a session whose launch record is lost.
	lostRecord := func(t *testing.T) {
		t.Helper()
		inst, err := prepare(t, "")
		must(t, err)
		if said := limitWarning(t, inst); !strings.Contains(said, "missing or fails its checks") || strings.Contains(said, "no launch of it was composed") {
			t.Errorf("with the launch record lost the call warned %q", said)
		}
	}
	// Until its launch is composed, its session has a mapping as a dispatch's has
	// and no launch record, so its mode counts as default, whatever mode the
	// program was told to start it in. Then the recorded mode counts.
	t.Run("a session a program registered", func(t *testing.T) {
		from := opts.Shell
		opts.Shell = "/opt/their/shell"
		defer func() { opts.Shell = from }()
		inst, err := prepare(t, "acceptEdits")
		must(t, err)
		if inst.PermissionMode != "acceptEdits" {
			t.Fatalf("the instance is prepared for %q", inst.PermissionMode)
		}
		t.Chdir(inst.Path)
		// With no session there yet, nothing limits it.
		free, err := prepare(t, "")
		must(t, err)
		if free.PermissionMode != "bypassPermissions" || free.PermissionModeFrom != "workspace" {
			t.Errorf("before the session is registered the mode is %q from %q", free.PermissionMode, free.PermissionModeFrom)
		}
		asDispatch(t, inst.Path, "bypassPermissions")
		reg, err := niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: registeredSession, Holder: registeredHolder})
		must(t, err)
		held(t, inst.Path, "default")
		asDispatch(t, inst.Path, "default")
		waiting, err := prepare(t, "")
		must(t, err)
		said := limitWarning(t, waiting)
		if !strings.Contains(said, "a program registered its session, and no launch of it was composed") || !strings.Contains(said, "niwa keeps no mode for such a session") {
			t.Errorf("before the launch is composed the call warned %q", said)
		}

		// A mode on record counts, whether or not the record names the session.
		must(t, workspace.WriteLaunchRecord(w.root, workspace.LaunchRecord{DispatchID: reg.DispatchID, Agent: "claude", PermissionMode: "plan"}))
		held(t, inst.Path, "plan")
		must(t, workspace.RemoveLaunchRecord(w.root, reg.DispatchID))

		_, err = niwa.ComposeLaunch(t.Context(), reg)
		must(t, err)
		held(t, inst.Path, "acceptEdits")
		refused(t, "bypassPermissions", "permission-mode-too-loose", "plan", "default", "acceptEdits")
		// niwa dispatch refuses there: the session has no right to dispatch.
		before := w.instances(t)
		child := run(t, inst.Path, w.env, w.niwa, "dispatch", "--detach", "more work")
		if child.exit == 0 || !slices.Equal(before, w.instances(t)) || !strings.Contains(child.stderr, "leaves out dispatching") {
			t.Errorf("niwa dispatch from there exits %d:\n%s%s", child.exit, child.stdout, child.stderr)
		}
		must(t, workspace.RecordRunningMode(w.root, registeredSession, "plan", time.Now()))
		held(t, inst.Path, "plan")

		// A composed launch whose records are lost is said to have lost them.
		must(t, os.Remove(workspace.AuthorityRecordPath(inst.Path)))
		must(t, workspace.RemoveLaunchRecord(w.root, reg.DispatchID))
		lostRecord(t)
	})
	// Only the session's own record and the workspace root's copy of the authority
	// record are left. There is no program behind such a session.
	t.Run("a dispatch with only its session record and the root's copy", func(t *testing.T) {
		_, instance := w.dispatched(t, "default")
		t.Chdir(instance)
		rec, _, _, err := dispatchmode.InstanceRecord(w.root, instance)
		must(t, err)
		must(t, os.Remove(workspace.AuthorityRecordPath(instance)))
		must(t, workspace.RemoveLaunchRecord(w.root, rec.DispatchID))
		must(t, workspace.RemoveLineageEntry(w.root, rec.DispatchID))
		lostRecord(t)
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
	// The limit lets the call go on, and then git can't clone from there.
	t.Run("a folder that is gone", func(t *testing.T) {
		gone := filepath.Join(t.TempDir(), "gone")
		must(t, os.Mkdir(gone, 0o755))
		t.Chdir(gone)
		must(t, os.Remove(gone))
		_, err := niwa.PrepareInstance(t.Context(), opts)
		if err == nil || !strings.Contains(err.Error(), "cloning repo") {
			t.Errorf("the call gave %v, want git's refusal to clone", err)
		}
	})
}
