package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Two sessions use one instance, and the record of one of them is damaged. The
// readable record doesn't make up for it: the other session may be running, so
// every command that removes an instance keeps this one and names the file.

// besideID is the session whose record is damaged. It runs, and works outside the
// instance, so its record is all that ties it there.
const besideID = "cccccccc-0000-4000-8000-00000000000c"

func besideRow() removalpass.ClaudeSessionRow {
	return removalpass.ClaudeSessionRow{ID: besideID[:8], SessionID: besideID, Cwd: "/", PID: 4242, Status: "busy"}
}

// besideDamage is how the second record is damaged. Each writes the file at path,
// whose record named the instance at inst.
var besideDamage = []struct {
	name string
	do   func(t *testing.T, path, inst string)
}{
	{"can't be opened", func(t *testing.T, path, _ string) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		unopenableRecord(t, path)
	}},
	{"cut short", func(t *testing.T, path, _ string) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data[:len(data)/2], 0o600); err != nil {
			t.Fatal(err)
		}
	}},
	{"a field of the wrong type", func(t *testing.T, path, inst string) {
		writeTestFile(t, path, fmt.Sprintf(`{"session_id":%q,"instance_name":%q,"instance_path":%q,"ephemeral":"yes"}`, besideID, filepath.Base(inst), inst))
	}},
	{"no instance_path", func(t *testing.T, path, inst string) {
		writeTestFile(t, path, fmt.Sprintf(`{"session_id":%q,"instance_name":%q,"ephemeral":true}`, besideID, filepath.Base(inst)))
	}},
}

// besideCommands is every command that removes an instance. Each sets up a
// workspace with an instance whose one session is stopped and has a readable
// record, hands its root and the instance to damage, and returns the instance and
// what the command said.
var besideCommands = []struct {
	name string
	run  func(t *testing.T, damage func(root, inst string)) (inst, said string)
}{
	{"cleanup", func(t *testing.T, damage func(root, inst string)) (string, string) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		f.rows = append(f.rows, besideRow())
		damage(f.root, f.inst)
		_, errOut, err := f.run(t, tgtAlpha.sessionID)
		return f.inst, fmt.Sprint(errOut, err)
	}},
	{"retire", func(t *testing.T, damage func(root, inst string)) (string, string) {
		f := newRetireFixture(t, true)
		f.fake.rows = append(f.fake.rows, besideRow())
		damage(f.root, f.inst)
		out, errOut, err := f.run(t, passSessionID)
		return f.inst, fmt.Sprint(out, errOut, err)
	}},
	{"destroy", func(t *testing.T, damage func(root, inst string)) (string, string) {
		f := newMarkedPass(t, 0, true)
		f.fake.rows = append(f.fake.rows, besideRow())
		damage(f.root, f.inst)
		errOut, err := destroyFrom(t, f.root)
		return f.inst, fmt.Sprint(errOut, err)
	}},
	{"destroy --workspace", func(t *testing.T, damage func(root, inst string)) (string, string) {
		lateTestHome(t)
		root := destroyTestSetup(t, []string{"alpha"})
		inst := filepath.Join(root, "alpha")
		mapNamedSession(t, root, ownerSID, inst, "one")
		installListingFake(t, &listingFake{rows: []removalpass.ClaudeSessionRow{besideRow()}})
		damage(root, inst)
		chdirTo(t, root)
		stderr := quietDestroyCmd()
		setDestroyFlags(t, false, true, "testws")
		err := runDestroy(destroyCmd, nil)
		return inst, fmt.Sprint(stderr, err)
	}},
	{"reset", func(t *testing.T, damage func(root, inst string)) (string, string) {
		root := resetPair(t)
		inst := filepath.Join(root, "held")
		mapNamedSession(t, root, ownerSID, inst, "one")
		installListingFake(t, &listingFake{rows: []removalpass.ClaudeSessionRow{besideRow()}})
		damage(root, inst)
		err, stderr := runResetCheckNamed(t, "held")
		return inst, fmt.Sprint(stderr, err)
	}},
	{"reap", func(t *testing.T, damage func(root, inst string)) (string, string) {
		f := newMarkedPass(t, 0, true)
		f.fake.rows = append(f.fake.rows, besideRow())
		damage(f.root, f.inst)
		f.run(t)
		return f.inst, f.stderr.String()
	}},
}

func TestDamagedRecord_BesideAReadableOneKeepsTheInstance(t *testing.T) {
	for _, c := range besideCommands {
		for _, d := range besideDamage {
			t.Run(c.name+"/"+d.name, func(t *testing.T) {
				inst, said := c.run(t, func(root, inst string) {
					mapNamedSession(t, root, besideID, inst, "beside")
					d.do(t, filepath.Join(workspace.SessionsDir(root), besideID+".json"), inst)
				})
				if _, err := os.Stat(filepath.Join(inst, ".niwa", "instance.json")); err != nil {
					t.Fatalf("niwa judges the instance by the other one alone: %s removed it while the session of the damaged record runs (%v)\n%s", c.name, err, said)
				}
				if !strings.Contains(said, besideID+".json") {
					t.Errorf("%s kept the instance and doesn't name the damaged record:\n%s", c.name, said)
				}
			})
		}
	}
}
