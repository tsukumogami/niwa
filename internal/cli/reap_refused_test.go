package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
)

// TestReap_GoesOnPastAFolderTheInstanceCheckRefuses: a folder with a
// .niwa.prev beside its .niwa isn't an instance, so the pass keeps it with a
// line of its own. An ordinary instance taken after it is removed in the same
// pass.
func TestReap_GoesOnPastAFolderTheInstanceCheckRefuses(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	removed := realRemoval(t)

	// Both names sort before the ordinary instance's, by folder and by session.
	const refused = "test-ws-a-refused"
	inst := makeReapInstance(t, f.root, refused)
	remote := filepath.Join(filepath.Dir(f.root), "remote", "app.git")
	passGit(t, f.root, "clone", "-q", "file://"+remote, filepath.Join(inst, "tools", "app"))
	mapEphemeral(t, f.root, "00000001-7777-4777-8777-777777777777", inst, true)
	if err := os.Mkdir(filepath.Join(inst, config.ConfigDir+config.PrevSuffix), 0o755); err != nil {
		t.Fatal(err)
	}

	n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
	if err != nil {
		t.Fatalf("the pass stopped: %v\nstderr:\n%s", err, f.stderr.String())
	}
	if !unitOnDisk(f.root, refused) {
		t.Errorf("the refused folder is gone\nstderr:\n%s", f.stderr.String())
	}
	var line string
	for _, l := range strings.Split(f.stderr.String(), "\n") {
		if strings.HasPrefix(l, "niwa: kept "+refused+":") {
			line = l
		}
	}
	if !strings.Contains(line, "the destroy was refused") || !strings.Contains(line, config.ConfigDir+config.PrevSuffix) {
		t.Errorf("the refused folder's line = %q; want the refusal, naming %s\nstderr:\n%s", line, config.ConfigDir+config.PrevSuffix, f.stderr.String())
	}
	if n != 1 || len(*removed) != 1 || (*removed)[0] != f.inst || exists(f.inst) {
		t.Errorf("reaped %d, removed %v; want the ordinary instance alone\nstderr:\n%s", n, *removed, f.stderr.String())
	}
}
