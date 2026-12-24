package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/pluginstore"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests cover resume checking a declared plugin's copy again, as the
// retask ones in retask_declared_copy_test.go do for retask: the record keeps
// the path apply listed, and resume resolves it as it stands then and runs
// dispatch's check on what it resolves to before it launches anything. The
// fixture's HOME and enginebase.HomeDir seam are a temporary directory, so the host
// plugin store these tests build lives there.

// recordDeclaredCopy rewrites the fixture's launch record to carry the launch
// environment a dispatch with bin and the declared copy listed writes.
func recordDeclaredCopy(t *testing.T, f *resumeFixture, bin, listed string) {
	t.Helper()
	rec := f.record()
	withLaunchEnvironment(t, bin, listed)(&rec)
	f.writeRecord(t, rec)
}

// assertResumeRefusedCopy checks a resume was refused with
// environment-unusable, its standard error naming the plugin's copy and, when
// it isn't empty, want, and that nothing was launched.
func assertResumeRefusedCopy(t *testing.T, launches [][]string, stdout, stderr string, code int, want string) {
	t.Helper()
	if code == 0 {
		t.Fatalf("resume launched a worker whose declared copy now resolves where the worker can write\nstderr:\n%s", stderr)
	}
	if len(launches) != 0 {
		t.Errorf("resume launched %q", launches)
	}
	if doc := decodeRefusal(t, []byte(stdout)); doc.Reason != clidoc.ReasonEnvironmentUnusable {
		t.Errorf("reason %q, want %s; stderr:\n%s", doc.Reason, clidoc.ReasonEnvironmentUnusable, stderr)
	}
	for _, w := range []string{`cannot resume "` + resumeTestInstance + `"`, `plugin "demo": its copy`, want} {
		if w != "" && !strings.Contains(stderr, w) {
			t.Errorf("resume's refusal doesn't say %q:\n%s", w, stderr)
		}
	}
}

// TestResumeDeclaredCopyAfterApplyMovedTheCurrentLink: a worker dispatched
// with the managed copy of a repo: marketplace is resumed after apply has
// moved the copy's current link. The record names the current link, so
// resume follows it as it stands. Moved to a new checkout, with the old one
// removed, the copy passes the check and resume launches it by the listed
// path. Moved into the instance, where the worker can write, resume refuses
// before launching anything.
func TestResumeDeclaredCopyAfterApplyMovedTheCurrentLink(t *testing.T) {
	t.Run("to a new checkout", func(t *testing.T) {
		bin, _, _ := envResumeDirs(t)
		var launches, envs [][]string
		var listed string
		c := resumeGoldenCase{
			name:    "declared-copy-new-checkout",
			present: true,
			before: func(t *testing.T, f *resumeFixture) {
				countResumeLaunches(&launches, &envs)
				listed = managedDemoCopy(t, f.root, "aaa")
				recordDeclaredCopy(t, f, bin, listed)
				giveInstanceRepo(t, f.instancePath())

				if got := managedDemoCopy(t, f.root, "bbb"); got != listed {
					t.Fatalf("the listed path moved: %q, want %q", got, listed)
				}
				if err := os.RemoveAll(filepath.Join(f.root, workspace.StateDir, "marketplaces", "app", workspace.ManagedMarketplaceCheckoutsDir, "aaa")); err != nil {
					t.Fatal(err)
				}
			},
		}
		_, _, stderr, code, err := runResumeCase(t, c)
		if code != 0 {
			t.Fatalf("resume after apply replaced the checkout exited %d: %v\nstderr:\n%s", code, err, stderr)
		}
		if len(launches) != 1 {
			t.Fatalf("%d launches, want 1", len(launches))
		}
		spec := claudeLaunchSpec()
		args := launches[0]
		if i := indexOf(args, spec.Flags.PluginDir); i < 0 || i+1 >= len(args) || args[i+1] != listed {
			t.Errorf("launch argv %q: want %s %s, the path apply listed", args, spec.Flags.PluginDir, listed)
		}
	})

	t.Run("into the instance", func(t *testing.T) {
		bin, _, _ := envResumeDirs(t)
		var launches, envs [][]string
		c := resumeGoldenCase{
			name:    "declared-copy-into-instance",
			present: true,
			before: func(t *testing.T, f *resumeFixture) {
				countResumeLaunches(&launches, &envs)
				recordDeclaredCopy(t, f, bin, managedDemoCopy(t, f.root, "aaa"))
				giveInstanceRepo(t, f.instancePath())

				inside := filepath.Join(f.instancePath(), "planted")
				envTestPluginDir(t, inside, filepath.Join("plugins", "demo"), "demo")
				relink(t, filepath.Join(f.root, workspace.StateDir, "marketplaces", "app", workspace.ManagedMarketplaceCurrentLink), inside)
			},
		}
		_, stdout, stderr, code, _ := runResumeCase(t, c, "--json")
		assertResumeRefusedCopy(t, launches, stdout, stderr, code, "")
	})
}

// TestResumeDeclaredCopyNowResolvesIntoTheInstance: a worker dispatched with
// a declared copy reached through a link inside its instance into the
// workspace's host plugin store passes resume's check as apply left it. Once
// that link is swapped for one to elsewhere in the instance, the recorded
// copy resolves where the worker can write, and resume refuses before
// launching anything.
func TestResumeDeclaredCopyNowResolvesIntoTheInstance(t *testing.T) {
	bin, _, _ := envResumeDirs(t)
	var launches, envs [][]string
	c := resumeGoldenCase{
		name:    "declared-copy-resolves-into-instance",
		present: true,
		before: func(t *testing.T, f *resumeFixture) {
			countResumeLaunches(&launches, &envs)
			link := filepath.Join(f.instancePath(), ".niwa", "marketplaces", "demo-market")
			listed := filepath.Join(link, "plugins", "demo")
			release := filepath.Join(pluginstore.Dir(f.home, f.root), "demo-release")
			envTestPluginDir(t, release, filepath.Join("plugins", "demo"), "demo")
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(release, link); err != nil {
				t.Fatal(err)
			}
			recordDeclaredCopy(t, f, bin, listed)

			// As apply left it, resume's check passes the copy.
			rec, err := workspace.ReadLaunchRecord(f.root, resumeTestDispatchID)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkRecordedEnvironmentDirs(verbResume, resumeTestInstance, f.instancePath(), rec); err != nil {
				t.Fatalf("the link into the host plugin store was refused: %v", err)
			}

			inside := filepath.Join(f.instancePath(), "planted")
			envTestPluginDir(t, inside, filepath.Join("plugins", "demo"), "demo")
			relink(t, link, inside)
		},
	}
	_, stdout, stderr, code, _ := runResumeCase(t, c, "--json")
	assertResumeRefusedCopy(t, launches, stdout, stderr, code, "inside the instance, where the worker can write it")
}
