package launchreg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	sessionA  = "11111111-1111-4111-8111-111111111111"
	sessionB  = "22222222-2222-4222-8222-222222222222"
	dispatchA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	dispatchB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

var steps = []step{stepHolder, stepHold, stepAuthority, stepAuthorityCopy, stepLineage, stepLaunch, stepMapping, stepFinished}

// fixture is a workspace root with two instances a program had prepared.
func fixture(t *testing.T) (root string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root = filepath.Join(t.TempDir(), "root")
	prepare(t, root, "ws+-aaaaaaaa", dispatchA)
	prepare(t, root, "ws+-bbbbbbbb", dispatchB)
	return root
}

func prepare(t *testing.T, root, name, dispatchID string) {
	t.Helper()
	inst := filepath.Join(root, name)
	if err := workspace.MarkProvisioning(inst, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := workspace.RestoreLifecycle(inst, workspace.LifecycleReady); err != nil {
		t.Fatal(err)
	}
	if err := WritePrepared(inst, dispatchID, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func heldA(root string) Held {
	return Held{
		Root: root, Instance: filepath.Join(root, "ws+-aaaaaaaa"),
		SessionID: sessionA, DispatchID: dispatchA, CallerKey: strings.Repeat("ab", 32),
		Program: "a.program", CopyID: "copy-1", PreparedAt: time.Now(),
		MCPServers: []string{"tools"},
		Launch:     workspace.LaunchRecord{Agent: "claude", Settings: "{}", DispatchMode: "auto"},
		ClaudeDir:  filepath.Join(os.Getenv("HOME"), ".claude"),
	}
}

func heldB(root string) Held {
	h := heldA(root)
	h.Instance, h.DispatchID = filepath.Join(root, "ws+-bbbbbbbb"), dispatchB
	return h
}

func reason(err error) string {
	var r *enginebase.Refusal
	if errors.As(err, &r) {
		return r.Reason
	}
	if err != nil {
		return "failed"
	}
	return ""
}

func wantReason(t *testing.T, what string, err error, want string) {
	t.Helper()
	if got := reason(err); got != want {
		t.Errorf("%s: reason %q (%v), want %q", what, got, err, want)
	}
}

// tree is every file under dir but the locks, with its content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".lock") {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		got[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func atStep(t *testing.T, hook func(s step, done bool) error) {
	t.Helper()
	old := aroundStep
	aroundStep = hook
	t.Cleanup(func() { aroundStep = old })
}

func TestRegister(t *testing.T) {
	root := fixture(t)
	if _, err := Register(heldA(root)); err != nil {
		t.Fatal(err)
	}
	inst := heldA(root).Instance
	if held, _ := removal.DispatchRetained(inst); !held {
		t.Error("the instance isn't held")
	}
	if _, ok := removal.ReadDispatchPending(inst); ok {
		t.Error("the pending marker is still there")
	}
	h, err := ReadHolder(root, sessionA)
	if err != nil || !h.Finished() || h.Program != "a.program" || h.CopyID != "copy-1" || h.Instance != inst || h.DispatchID != dispatchA {
		t.Errorf("holder record %+v, %v", h, err)
	}
	for _, p := range []string{HolderPath(root, sessionA), filepath.Join(inst, removal.DispatchRetainMarker)} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", p, info, err)
		}
	}
	rec, found, err := workspace.ReadAuthorityCopy(root, dispatchA)
	if err != nil || !found {
		t.Fatalf("no authority copy: %v", err)
	}
	if rec.Level != authority.Strict || len(rec.Grant) != 0 || rec.MayDispatch || rec.DispatchSource != authority.LayerBuiltIn || !reflect.DeepEqual(rec.MCPServers, []string{"tools"}) {
		t.Errorf("authority record %+v", rec)
	}
	m, err := workspace.ReadSessionMapping(root, sessionA)
	if err != nil || m.Origin != workspace.MappingOriginDispatch || m.DispatchID != dispatchA || m.Handle != "" || m.CallerKeySHA256 == "" {
		t.Errorf("mapping %+v, %v", m, err)
	}
	e, found, err := workspace.ReadLineageEntry(root, dispatchA)
	if err != nil || !found || e.Parsed.Entry.SessionID != sessionA {
		t.Errorf("lineage entry %+v, %v", e, err)
	}

	before := tree(t, root)
	if _, err := Register(heldA(root)); err != nil {
		t.Errorf("registering the same again: %v", err)
	}
	b := heldB(root)
	_, err = Register(b)
	wantReason(t, "another instance", err, clidoc.ReasonSessionIDInUse)
	other := heldA(root)
	other.CopyID = "copy-2"
	_, err = Register(other)
	wantReason(t, "another holder", err, clidoc.ReasonSessionIDInUse)
	second := heldA(root)
	second.SessionID = sessionB
	_, err = Register(second)
	wantReason(t, "another session of the instance", err, "instance-in-use")
	after := tree(t, root)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("a refusal changed the first registration's files\nbefore %v\nafter  %v", before, after)
	}
	b.SessionID = sessionB
	if _, err := Register(b); err != nil {
		t.Errorf("another session in another instance: %v", err)
	}
}

func TestRegister_RefusesBadNames(t *testing.T) {
	root := fixture(t)
	for _, id := range []string{"", "x", strings.ToUpper(dispatchA), "../" + sessionA} {
		h := heldA(root)
		h.SessionID = id
		_, err := Register(h)
		wantReason(t, "session id "+id, err, clidoc.ReasonSessionIDInvalid)
	}
	for _, name := range []string{"", "a b", "a\n", "a\x1b", "a:b", "a/b", "a@b", "é", strings.Repeat("a", 65)} {
		h := heldA(root)
		h.Program = name
		_, err := Register(h)
		wantReason(t, fmt.Sprintf("program %q", name), err, clidoc.ReasonHolderNameInvalid)
		h = heldA(root)
		h.CopyID = name
		_, err = Register(h)
		wantReason(t, fmt.Sprintf("copy id %q", name), err, clidoc.ReasonHolderNameInvalid)
	}
	if entries, err := os.ReadDir(filepath.Join(root, ".niwa-launch")); err == nil && len(entries) > 0 {
		t.Errorf("the refusals wrote %v", entries)
	}
	longest := heldB(root)
	longest.SessionID, longest.Program, longest.CopyID = sessionB, strings.Repeat("a", 64), "A.z_0-9"
	if _, err := Register(longest); err != nil {
		t.Errorf("a name of 64 characters: %v", err)
	}
	if _, err := Register(heldA(root)); err != nil {
		t.Errorf("a good registration after the refusals: %v", err)
	}
}

func TestRegister_RefusesAnIDSomethingHas(t *testing.T) {
	put := map[string]func(t *testing.T, root string){
		"a mapping": func(t *testing.T, root string) {
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: sessionA, InstanceName: "other", InstancePath: filepath.Join(root, "other"), Created: time.Now()}); err != nil {
				t.Fatal(err)
			}
		},
		"a launch record": func(t *testing.T, root string) {
			if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{DispatchID: dispatchB, SessionID: sessionA, Agent: "claude", InstanceName: "other+-bbbbbbbb"}); err != nil {
				t.Fatal(err)
			}
		},
		"a conversation": func(t *testing.T, root string) {
			dir := filepath.Join(os.Getenv("HOME"), ".claude", "projects", "-elsewhere")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, sessionA+".jsonl"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for what, has := range put {
		t.Run(what, func(t *testing.T) {
			root := fixture(t)
			has(t, root)
			before := tree(t, root)
			_, err := Register(heldA(root))
			wantReason(t, what, err, clidoc.ReasonSessionIDInUse)
			if after := tree(t, root); !reflect.DeepEqual(before, after) {
				t.Errorf("the refusal wrote something: %v", after)
			}
			h := heldA(root)
			h.SessionID = sessionB
			if _, err := Register(h); err != nil {
				t.Errorf("another id: %v", err)
			}
		})
	}
	t.Run("niwa can't tell", func(t *testing.T) {
		root := fixture(t)
		h := heldA(root)
		h.ClaudeDir = ""
		_, err := Register(h)
		wantReason(t, "no folder", err, "state-unknown")
	})
}

func TestRegister_InstanceGone(t *testing.T) {
	root := fixture(t)
	h := heldA(root)
	if err := os.RemoveAll(h.Instance); err != nil {
		t.Fatal(err)
	}
	_, err := Register(h)
	wantReason(t, "no folder", err, "instance-gone")
	// A folder of the same name that isn't the one prepared.
	prepare(t, root, "ws+-aaaaaaaa", dispatchB)
	_, err = Register(h)
	wantReason(t, "another's folder", err, "instance-gone")
	if err := os.RemoveAll(h.Instance); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "ws+-bbbbbbbb"), h.Instance); err != nil {
		t.Fatal(err)
	}
	_, err = Register(h)
	wantReason(t, "a link", err, "instance-gone")

	// The session is registered to another instance: that answer comes first.
	other := heldB(root)
	other.SessionID = h.SessionID
	if _, err := Register(other); err != nil {
		t.Fatal(err)
	}
	_, err = Register(h)
	wantReason(t, "no folder, and the session is another instance's", err, clidoc.ReasonSessionIDInUse)
}

// refusedAsItIs registers and composes for A, wants reason of the first and the
// refusal or failure composed of the second, and that neither wrote anything.
func refusedAsItIs(t *testing.T, what, root, registering, composing string) {
	t.Helper()
	before := tree(t, root)
	_, err := Register(heldA(root))
	wantReason(t, what+", registering", err, registering)
	_, err = RegisteredLaunch(root, heldA(root).Instance, sessionA, dispatchA)
	wantReason(t, what+", composing", err, composing)
	if after := tree(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("%s: left behind\nbefore %v\nafter  %v", what, before, after)
	}
}

// TestRegister_HalfRemoved stops a removal after each thing it does, in
// removal's order. Whether the session was registered before or not, the
// answer is that the instance is gone, and nothing is written.
func TestRegister_HalfRemoved(t *testing.T) {
	for _, registered := range []bool{false, true} {
		root := fixture(t)
		inst := heldA(root).Instance
		if err := os.MkdirAll(filepath.Join(inst, "app", ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if registered {
			if _, err := Register(heldA(root)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := workspace.MarkRemoving(inst); err != nil {
			t.Fatal(err)
		}
		refusedAsItIs(t, "marked as being removed", root, "instance-gone", "instance-gone")
		for _, p := range []string{"app", removal.DispatchPendingMarker, removal.DispatchRetainMarker, ".niwa/authority.json", ".niwa/instance.json", ".niwa", "."} {
			if err := os.RemoveAll(filepath.Join(inst, p)); err != nil {
				t.Fatal(err)
			}
			refusedAsItIs(t, p+" removed", root, "instance-gone", "instance-gone")
		}
	}
}

// TestRegister_StoppedRemoval has a real removal stop at a folder it can't
// empty, which leaves the pending marker.
func TestRegister_StoppedRemoval(t *testing.T) {
	if os.Getuid() == 0 {
		t.Fatal("run this as an ordinary user: root can empty any folder")
	}
	root := fixture(t)
	inst := heldA(root).Instance
	if err := os.MkdirAll(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	closed := filepath.Join(inst, "app", "closed")
	if err := os.MkdirAll(filepath.Join(closed, "in"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(closed, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
	})
	plan, err := workspace.PrepareDestroy(root, inst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.MarkRemoving(inst); err != nil {
		t.Fatal(err)
	}
	var stopped *workspace.RemovalStartedError
	if err := plan.Remove(inst); !errors.As(err, &stopped) {
		t.Fatalf("the removal gave %v, want one that stopped", err)
	}
	if _, id, ok := removal.ReadPrepared(inst); !ok || id != dispatchA {
		t.Fatal("the stopped removal took the pending marker")
	}
	refusedAsItIs(t, "a removal that stopped", root, "instance-gone", "instance-gone")
}

// TestRegister_State reads the instance's own state: half made is gone, one
// niwa can't read is unknown, and one from before niwa kept a lifecycle is
// ready.
func TestRegister_State(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(heldA(root).Instance, ".niwa", "instance.json")
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	put := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const ready = `"lifecycle": "ready"`
	if !strings.Contains(string(whole), ready) {
		t.Fatalf("the state names no lifecycle:\n%s", whole)
	}
	put(strings.Replace(string(whole), ready, `"lifecycle": "provisioning"`, 1))
	refusedAsItIs(t, "half made", root, "instance-gone", "instance-gone")
	put("{")
	refusedAsItIs(t, "damaged", root, "state-unknown", "failed")
	put(`{"schema_version": 100000}`)
	refusedAsItIs(t, "a newer niwa's", root, "state-unknown", "failed")
	put(strings.Replace(string(whole), ready, `"lifecycle": ""`, 1))
	if _, err := Register(heldA(root)); err != nil {
		t.Errorf("a state with no lifecycle: %v", err)
	}
	if _, err := RegisteredLaunch(root, heldA(root).Instance, sessionA, dispatchA); err != nil {
		t.Errorf("composing with no lifecycle: %v", err)
	}
	if _, state, err := ResumableLaunch(root, heldA(root).Instance, sessionA); err != nil || state == nil {
		t.Errorf("resuming with no lifecycle: %v", err)
	}
}

// TestRegister_FailedWrite fails each write: nothing of the call is left, and
// the same instance then takes the same session or another.
func TestRegister_FailedWrite(t *testing.T) {
	for i, s := range steps {
		t.Run(string(s), func(t *testing.T) {
			root := fixture(t)
			before := tree(t, root)
			fail := true
			atStep(t, func(at step, done bool) error {
				if fail && at == s && !done {
					return errors.New("no room")
				}
				return nil
			})
			if _, err := Register(heldA(root)); reason(err) != "failed" || !strings.Contains(err.Error(), string(s)) {
				t.Fatalf("got %v", err)
			}
			if after := tree(t, root); !reflect.DeepEqual(before, after) {
				t.Errorf("left behind\nbefore %v\nafter  %v", before, after)
			}
			fail = false
			h := heldA(root)
			if i%2 == 1 {
				h.SessionID = sessionB
			}
			if _, err := Register(h); err != nil {
				t.Errorf("trying again: %v", err)
			}
		})
	}
}

// TestRegister_Killed ends a process after each write but the last. The hold
// is there whenever a record of the session is, and a new process registers
// the same session with another instance, which frees the first.
func TestRegister_Killed(t *testing.T) {
	if s := os.Getenv("LAUNCHREG_DIE_AFTER"); s != "" {
		aroundStep = func(at step, done bool) error {
			if done && string(at) == s {
				os.Exit(9)
			}
			return nil
		}
		_, err := Register(heldA(os.Getenv("LAUNCHREG_ROOT")))
		t.Fatalf("still here: %v", err)
	}
	for i, s := range steps {
		t.Run(string(s), func(t *testing.T) {
			root := fixture(t)
			cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestRegister_Killed$")
			cmd.Env = append(os.Environ(), "LAUNCHREG_DIE_AFTER="+string(s), "LAUNCHREG_ROOT="+root)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 9 {
				t.Fatalf("the process didn't die at the step: %v\n%s", err, out)
			}
			inst := heldA(root).Instance
			held, _ := removal.DispatchRetained(inst)
			_, mapErr := workspace.ReadSessionMapping(root, sessionA)
			records, err := workspace.ListLaunchRecords(root)
			if err != nil {
				t.Fatal(err)
			}
			if held != (i >= 1) {
				t.Errorf("held is %v after write %d", held, i+1)
			}
			if (mapErr == nil || len(records) > 0) && !held {
				t.Error("there's a record of the session and no hold")
			}
			// Only the last write lets a later process start the session.
			_, _, err = ResumableLaunch(root, inst, sessionA)
			if s == stepFinished {
				if err != nil {
					t.Errorf("the finished registration can't be resumed: %v", err)
				}
				if _, err := Register(heldA(root)); err != nil {
					t.Errorf("the finished registration again: %v", err)
				}
				return
			}
			wantReason(t, "resuming it", err, clidoc.ReasonSessionNotRegistered)

			// Another holder can't clear it.
			other := heldB(root)
			other.CopyID = "copy-2"
			_, err = Register(other)
			wantReason(t, "another holder", err, clidoc.ReasonSessionIDInUse)
			// Nor can the same one while the first instance is locked.
			release, err := instancelock.Take(inst, "test")
			if err != nil {
				t.Fatal(err)
			}
			_, err = Register(heldB(root))
			release()
			wantReason(t, "locked", err, clidoc.ReasonInstanceLocked)

			if _, err := Register(heldB(root)); err != nil {
				t.Fatalf("registering with a new instance: %v", err)
			}
			if held, why := removal.DispatchRetained(inst); held {
				t.Errorf("the first instance is still held: %s", why)
			}
			if _, _, ok := removal.ReadPrepared(inst); !ok {
				t.Error("the first instance lost its pending marker")
			}
			for p := range tree(t, root) {
				if strings.Contains(p, dispatchA) {
					t.Errorf("%s of the first registration is left", p)
				}
			}
			h, err := ReadHolder(root, sessionA)
			if err != nil || !h.Finished() || h.DispatchID != dispatchB {
				t.Errorf("holder record %+v, %v", h, err)
			}
		})
	}
}

// TestRegister_KilledFolderGone clears what a dead process left when its
// instance is gone too, and leaves a folder that has taken its place alone.
func TestRegister_KilledFolderGone(t *testing.T) {
	left := func(t *testing.T) string {
		root := fixture(t)
		died := errors.New("died")
		atStep(t, func(at step, done bool) error {
			if at == stepFinished {
				panic(died)
			}
			return nil
		})
		func() {
			defer func() { _ = recover() }()
			_, _ = Register(heldA(root))
		}()
		aroundStep = func(step, bool) error { return nil }
		return root
	}
	t.Run("gone", func(t *testing.T) {
		root := left(t)
		if err := os.RemoveAll(heldA(root).Instance); err != nil {
			t.Fatal(err)
		}
		if _, err := Register(heldB(root)); err != nil {
			t.Fatal(err)
		}
		if records, _ := workspace.ListLaunchRecords(root); len(records) != 1 || records[0].Record.DispatchID != dispatchB {
			t.Errorf("launch records %+v", records)
		}
	})
	t.Run("replaced", func(t *testing.T) {
		root := left(t)
		inst := heldA(root).Instance
		if err := WritePrepared(inst, "cccccccc-cccc-4ccc-8ccc-cccccccccccc", time.Now()); err != nil {
			t.Fatal(err)
		}
		// Only the holder record goes, so the mapping it left still has the id.
		_, err := Register(heldB(root))
		wantReason(t, "the folder isn't the record's", err, clidoc.ReasonSessionIDInUse)
		if held, _ := removal.DispatchRetained(inst); !held {
			t.Error("the other instance's hold was taken off")
		}
	})
}

// TestRegister_TwoAtOnce races two registrations of one session id.
func TestRegister_TwoAtOnce(t *testing.T) {
	for range 20 {
		root := fixture(t)
		errs := make(chan error, 2)
		for _, h := range []Held{heldA(root), heldB(root)} {
			go func() { _, err := Register(h); errs <- err }()
		}
		first, second := <-errs, <-errs
		if (first == nil) == (second == nil) {
			t.Fatalf("not one winner: %v; %v", first, second)
		}
		if r := reason(errors.Join(first, second)); r != clidoc.ReasonSessionIDInUse && r != clidoc.ReasonInstanceLocked {
			t.Errorf("the loser's reason is %q", r)
		}
	}
}
