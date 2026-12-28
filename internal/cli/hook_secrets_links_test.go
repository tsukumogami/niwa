package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa destroy keeps an instance when one of the workspace's own records is a
// link niwa doesn't follow, and prints all of what to do about it. With a copy
// in the link's place the instance goes.
func TestDestroySaysWhatToDoAboutALinkedRecord(t *testing.T) {
	for _, record := range []string{workspace.StateFile, workspace.ProvenanceFile} {
		for _, kind := range []string{"absolute", "relative"} {
			t.Run(record+" "+kind, func(t *testing.T) {
				useHookStubVault(t)
				f, _ := goneConfigFixture(t)
				const source = "https://github.com/myorg/dot-niwa.git"
				probeRegistry(t, strings.TrimSuffix(probeEntry("test-ws", f.root), "\n")+"source_url = \""+source+"\"\n")
				recordFetchedFrom(t, f.root, source)
				if err := workspace.SaveState(f.root, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(f.root, config.ConfigDir)
				cfg, err := os.ReadFile(filepath.Join(dir, config.ConfigFile))
				if err != nil {
					t.Fatal(err)
				}
				rest, _, _ := strings.Cut(string(cfg), "\n[session.before_remove]")
				writeTestFile(t, filepath.Join(dir, config.ConfigFile), rest)
				appendHookSecretDecls(t, f.root)
				appendConfigText(t, f.root, absentDecls)
				body, names := namesGate(t, `optional_secrets = ["STORE_ACCESS_KEY", "SPARE_KEY"]`)
				appendBeforeRemoveConfig(t, f.root, body)

				path, moved := filepath.Join(dir, record), filepath.Join(filepath.Dir(f.root), "moved-record")
				if err := os.Rename(path, moved); err != nil {
					t.Fatal(err)
				}
				target := moved
				if kind == "relative" {
					target = filepath.Join("..", "..", "moved-record")
				}
				linkAt(t, target, path)
				chdirTo(t, f.root)
				t.Setenv("PWD", f.root)
				setDestroyFlags(t, false, false, "")

				stderr := quietDestroyCmd()
				err = runDestroy(destroyCmd, []string{freeUnit})
				out := askedOutput(stderr.String(), err)
				if err == nil || !unitOnDisk(f.root, freeUnit) {
					t.Errorf("destroy = %v, and %s on disk = %v; want it kept", err, freeUnit, unitOnDisk(f.root, freeUnit))
				}
				// The path after it may be cut, since a test's folder has a long one.
				if want := config.ErrLinkNotFollowed.Error() + " (/"; !strings.Contains(out, want) {
					t.Errorf("destroy printed\n%s\nwant it to say %q", out, want)
				}
				assertNotStarted(t, names)

				if err := os.Rename(moved, path); err != nil {
					t.Fatal(err)
				}
				stderr = quietDestroyCmd()
				if err := runDestroy(destroyCmd, []string{freeUnit}); err != nil || unitOnDisk(f.root, freeUnit) {
					t.Errorf("destroy with a copy in place = %v, and %s on disk = %v; want it gone\n%s", err, freeUnit, unitOnDisk(f.root, freeUnit), stderr)
				}
			})
		}
	}
}
