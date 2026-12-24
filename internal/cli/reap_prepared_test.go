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

// A prepare killed after niwa's files were written leaves an instance with no
// list of them. A pass past the wait takes it, and each neighbouring case,
// which differs in one thing, is kept.
func TestReapPreparedLeftover(t *testing.T) {
	const wait = removalpass.DispatchBackstopTTL
	niwas := map[string]string{
		"CLAUDE.md":                          "# context\n",
		"workspace-context.md":               "context\n",
		".claude/settings.json":              "{}\n",
		".claude/rules/workspace-imports.md": "@x\n",
	}
	now := time.Now()
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, root, inst string)
		taken bool
	}{
		{"just past the wait", nil, true},
		{"just inside the wait", func(t *testing.T, root, inst string) {
			if err := launchreg.WritePrepared(inst, preparedDispatchID, now.Add(-wait+time.Minute)); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a removal of it stopped", func(t *testing.T, root, inst string) {
			if _, err := workspace.MarkRemoving(inst); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a file niwa doesn't generate", func(t *testing.T, root, inst string) {
			writeUnder(t, inst, map[string]string{"notes.txt": "mine\n"})
		}, false},
		{"a file of a person's under .claude", func(t *testing.T, root, inst string) {
			writeUnder(t, inst, map[string]string{".claude/commands/mine.md": "mine\n"})
		}, false},
		{"a tool servers' file, with servers declared", func(t *testing.T, root, inst string) {
			path := filepath.Join(root, ".niwa", "workspace.toml")
			config, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeUnder(t, root, map[string]string{".niwa/workspace.toml": string(config) + "\n[mcp.servers.one]\ncommand = \"one\"\n"})
			writeUnder(t, inst, map[string]string{".mcp.json": "{}\n"})
		}, true},
		{"a tool servers' file, with none declared", func(t *testing.T, root, inst string) {
			writeUnder(t, inst, map[string]string{".mcp.json": "{}\n"})
		}, false},
		{"a dispatch's leftover", func(t *testing.T, root, inst string) {
			writeDispatchMarkerAt(t, inst, now.Add(-wait-time.Minute))
		}, false},
		{"a create that finished", func(t *testing.T, root, inst string) {
			st, err := workspace.LoadState(inst)
			if err != nil {
				t.Fatal(err)
			}
			st.Lifecycle = workspace.LifecycleReady
			if err := workspace.SaveState(inst, st); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a holder record that names it", func(t *testing.T, root, inst string) {
			const id = "11111111-1111-4111-8111-111111111111"
			if err := workspace.PrepareStoreDirs(root, launchreg.HolderDirName); err != nil {
				t.Fatal(err)
			}
			writeUnder(t, root, map[string]string{".niwa-launch/holders/" + id + ".json": `{"schema":"niwa.holder/v1","session_id":"` + id + `","instance":"` + inst + `"}`})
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
			if c.setup != nil {
				c.setup(t, root, inst)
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
