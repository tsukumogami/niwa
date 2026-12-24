package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const preparedDispatchID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

func writeUnder(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A prepare killed after niwa's files were written leaves an instance whose
// state lists them with their hashes. A pass past the wait takes it, and each
// neighbouring case, which differs in one thing, is kept.
func TestReapPreparedLeftover(t *testing.T) {
	const wait = removalpass.DispatchBackstopTTL
	niwas := map[string]string{
		"CLAUDE.md":                          "# context\n",
		"workspace-context.md":               "context\n",
		".mcp.json":                          "{}\n",
		".claude/settings.json":              "{}\n",
		".claude/rules/workspace-imports.md": "@x\n",
	}
	now := time.Now()
	type prepared struct {
		inst  string
		state *workspace.InstanceState
	}
	writes := func(name string) func(*testing.T, prepared) {
		return func(t *testing.T, p prepared) { writeUnder(t, p.inst, map[string]string{name: "mine\n"}) }
	}
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, p prepared)
		taken bool
	}{
		{"just past the wait", nil, true},
		{"just inside the wait", func(t *testing.T, p prepared) {
			if err := launchreg.WritePrepared(p.inst, preparedDispatchID, now.Add(-wait+time.Minute)); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a removal of it stopped", func(t *testing.T, p prepared) {
			if _, err := workspace.MarkRemoving(p.inst); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"the tool servers' file edited", writes(".mcp.json"), false},
		{"a context file edited", writes("workspace-context.md"), false},
		{"a settings file edited", writes(".claude/settings.json"), false},
		{"a file niwa didn't write", writes("notes.txt"), false},
		{"a file niwa didn't write, under .claude", writes(".claude/commands/mine.md"), false},
		{"a name niwa generates, in no list", writes("CLAUDE.global.md"), false},
		{"no list", func(t *testing.T, p prepared) {
			p.state.ManagedFiles = nil
			if err := workspace.SaveState(p.inst, p.state); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			lockTestHome(t)
			inst := filepath.Join(root, dispInstOld)
			if err := workspace.MarkProvisioning(inst, now); err != nil {
				t.Fatal(err)
			}
			if err := launchreg.WritePrepared(inst, preparedDispatchID, now.Add(-wait-time.Minute)); err != nil {
				t.Fatal(err)
			}
			writeUnder(t, inst, niwas)
			st, err := workspace.LoadState(inst)
			if err != nil {
				t.Fatal(err)
			}
			for name := range niwas {
				path := filepath.Join(inst, name)
				hash, err := workspace.HashFile(path)
				if err != nil {
					t.Fatal(err)
				}
				st.ManagedFiles = append(st.ManagedFiles, workspace.ManagedFile{Path: path, ContentHash: hash, Generated: now})
			}
			if err := workspace.SaveState(inst, st); err != nil {
				t.Fatal(err)
			}
			if c.setup != nil {
				c.setup(t, prepared{inst, st})
			}
			realRemoval(t)
			if _, err := reapBackstop(root, emptyJobsRoot(t), now); err != nil {
				t.Fatal(err)
			}
			if taken := !exists(inst); taken != c.taken {
				t.Errorf("taken is %v, want %v", taken, c.taken)
			}
		})
	}
}

// A create killed before its pending marker has nothing but its state, and
// goes by the folder's age.
func TestReapPreparedLeftover_BeforeTheMarker(t *testing.T) {
	root := setupHookWorkspace(t, true)
	lockTestHome(t)
	now := time.Now()
	inst := filepath.Join(root, dispInstOld)
	if err := workspace.MarkProvisioning(inst, now); err != nil {
		t.Fatal(err)
	}
	realRemoval(t)
	for _, age := range []time.Duration{removalpass.DispatchBackstopTTL - time.Minute, removalpass.DispatchBackstopTTL + time.Minute} {
		if _, err := reapBackstop(root, emptyJobsRoot(t), time.Now().Add(age)); err != nil {
			t.Fatal(err)
		}
		if taken := !exists(inst); taken != (age > removalpass.DispatchBackstopTTL) {
			t.Errorf("taken is %v at age %s", taken, age)
		}
	}
}

// The settings file of a composed launch is niwa's own, and so is what a kill
// left of writing it: alone neither keeps anything. The same file under another
// name does.
func TestReapLaunchSettingsFile(t *testing.T) {
	for name, taken := range map[string]bool{
		"launch-settings.json": true, "launch-settings.json.12.tmp": true,
		"launch-settings.txt": false, "launch-settings.json.bak": false,
	} {
		root := setupHookWorkspace(t, true)
		lockTestHome(t)
		now := time.Now()
		inst := makeReapInstance(t, root, dispInstOld)
		writeUnder(t, inst, map[string]string{".niwa/" + name: "{}\n"})
		touchInstanceMtime(t, inst, now.Add(-2*removalpass.DispatchBackstopTTL))
		realRemoval(t)
		if _, err := reapBackstop(root, emptyJobsRoot(t), now); err != nil {
			t.Fatal(err)
		}
		if got := !exists(inst); got != taken {
			t.Errorf("%s: taken is %v, want %v", name, got, taken)
		}
	}
}

// A session a program registered may never have started, so its launch record
// stays although no conversation has its id; without the hold it goes.
func TestReapLaunchRecords_HeldByAProgram(t *testing.T) {
	now := time.Now().UTC()
	root, home, rec := launchRecordFixture(t, now.Add(-2*removalpass.LaunchRecordGrace))
	inst := filepath.Join(root, rec.InstanceName)
	if err := workspace.PrepareStoreDirs(root, launchreg.HolderDirName); err != nil {
		t.Fatal(err)
	}
	holder := `{"schema":"niwa.holder/v1","session_id":"` + rec.SessionID + `","dispatch_id":"` + rec.DispatchID + `","instance":"` + inst + `","registered_at":"` + now.Format(time.RFC3339) + `"}`
	writeUnder(t, root, map[string]string{".niwa-launch/holders/" + rec.SessionID + ".json": holder})
	writeUnder(t, inst, map[string]string{removal.DispatchRetainMarker: "held\n"})
	var out bytes.Buffer
	if n := removalpass.SweepLaunchRecords(root, home, &out, now); n != 0 || !launchRecordKept(t, root, rec) {
		t.Errorf("removed %d while held", n)
	}
	if err := os.Remove(filepath.Join(inst, removal.DispatchRetainMarker)); err != nil {
		t.Fatal(err)
	}
	if n := removalpass.SweepLaunchRecords(root, home, &out, now); n != 1 || launchRecordKept(t, root, rec) {
		t.Errorf("removed %d without the hold", n)
	}
	if s := strings.TrimSpace(out.String()); s != "" {
		t.Errorf("output: %s", s)
	}
}
