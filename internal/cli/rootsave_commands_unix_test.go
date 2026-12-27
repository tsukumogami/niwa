//go:build unix

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Each command here refreshes the workspace's configuration and then saves
// the workspace root's state, in one process. With nothing else holding the
// lock both take, any wait is the command waiting for itself, and the fault
// turns it into a failed save the state shows.
func TestCommandsThatRefreshAndSaveTheRootsState_NeverWaitForThemselves(t *testing.T) {
	needGit(t)
	isolateProvisioning(t)
	giveInitAContext(t)
	src := filepath.Join(canonicalTempDir(t), "conf")
	passGit(t, filepath.Dir(src), "init", "-q", "-b", "main", src)
	upstream := func(line string) {
		t.Helper()
		writeTestFile(t, filepath.Join(src, "workspace.toml"), "[workspace]\nname = \"conf\"\n# "+line+"\n")
		passGit(t, src, "add", ".")
		passGit(t, src, "commit", "-q", "-m", line)
	}
	upstream("first")
	dir := chdirAndXDG(t)
	t.Setenv("NIWA_TEST_FAULT", "error:self-wait@snapshot-lock-wait")

	root := filepath.Join(dir, "my-ws")
	configDir := filepath.Join(root, workspace.StateDir)
	if err := executeInit(t, "my-ws", "--from", "file://"+src); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config.SnapshotLockPath(configDir)); err != nil {
		t.Fatalf("init left no lock file, so the saves have none to take: %v", err)
	}
	st, err := workspace.LoadState(root)
	if err != nil {
		t.Fatalf("init didn't save the root's state: %v", err)
	}
	if st.ConfigNameOverride != "my-ws" {
		t.Errorf("name override = %q, want my-ws", st.ConfigNameOverride)
	}

	// check forgets the notices the root recorded, moves the source on, runs
	// the command, and wants the new configuration and a notice recorded.
	check := func(name, line string, run func(*cobra.Command, []string) error) {
		t.Helper()
		st, err := workspace.LoadState(root)
		if err != nil {
			t.Fatal(err)
		}
		st.DisclosedNotices = nil
		if err := workspace.SaveState(root, st); err != nil {
			t.Fatal(err)
		}
		upstream(line)

		var out bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetContext(t.Context())
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		if err := run(cmd, nil); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out.String())
		}
		data, err := os.ReadFile(filepath.Join(configDir, workspace.WorkspaceConfigFile))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), line) {
			t.Errorf("%s didn't refresh the configuration:\n%s", name, data)
		}
		after, err := workspace.LoadState(root)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(after.DisclosedNotices, workspace.NoticeIDRank2TeamConfig) {
			t.Errorf("%s saved no notice: %v", name, after.DisclosedNotices)
		}
		if after.ConfigNameOverride != "my-ws" {
			t.Errorf("%s lost the name override", name)
		}
	}

	chdir(t, root)
	check("create", "second", runCreate)
	insts, err := workspace.EnumerateInstances(root)
	if err != nil || len(insts) != 1 {
		t.Fatalf("instances = %v (%v), want one", insts, err)
	}
	chdir(t, insts[0])
	check("apply", "third", func(cmd *cobra.Command, args []string) error {
		cascade, noCascade := applyCascade, applyNoCascade
		defer func() { applyCascade, applyNoCascade = cascade, noCascade }()
		applyCascade, applyNoCascade = false, false
		return runApply(cmd, args)
	})
}
