package cli

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// claimHelperRootEnv names the workspace root a claim helper process claims a
// numbered instance name under. The helper is this test binary run again with
// -test.run naming TestClaimHelperProcess; it claims, prints the name and
// waits to be killed.
const claimHelperRootEnv = "CLAIM_HELPER_WORKSPACE_ROOT"

// claimHelperPrefix starts the line the helper prints once its claim is made.
const claimHelperPrefix = "claim-helper claimed "

// TestClaimHelperProcess is not a test: run by startClaimHelper in a child
// process, it stands in for a niwa create that has claimed its numbered name
// and is still building. Run directly it returns at once.
func TestClaimHelperProcess(t *testing.T) {
	root := os.Getenv(claimHelperRootEnv)
	if root == "" {
		return
	}
	name, _, err := claimInstanceName("ws", "", "-", root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "claim-helper: %v\n", err)
		os.Exit(3)
	}
	fmt.Printf("%s%s\n", claimHelperPrefix, name)
	// Wait to be killed. The parent kills the helper well before this ends.
	time.Sleep(10 * time.Minute)
	os.Exit(4)
}

// startClaimHelper starts a helper process that claims a numbered name under
// root and returns once the claim is made, with the process and the name it
// claimed. The helper's HOME and TMPDIR are inside the test's temp directory,
// so nothing it leaves behind outlives the test. The test must kill it.
func startClaimHelper(t *testing.T, root string) (*exec.Cmd, string) {
	t.Helper()
	home := t.TempDir()
	tmp := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestClaimHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), claimHelperRootEnv+"="+root, "HOME="+home, "TMPDIR="+tmp)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	lines := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), claimHelperPrefix) {
				lines <- strings.TrimPrefix(sc.Text(), claimHelperPrefix)
				break
			}
		}
		close(lines)
	}()
	select {
	case name, ok := <-lines:
		if !ok {
			t.Fatal("the claim helper exited without claiming a name")
		}
		return cmd, name
	case <-time.After(60 * time.Second):
		t.Fatal("the claim helper did not claim a name within a minute")
	}
	return nil, ""
}

// killClaimHelper kills the helper the way a signal or a crash ends a create,
// and waits until it is gone.
func killClaimHelper(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
}

// numberedDirs lists the entries of root, sorted.
func numberedDirs(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// A create killed after claiming its numbered name leaves a directory that the
// next create cleans up: the next claim gets the killed create's name, and no
// empty directory is left beside it (issue #1094).
func TestClaimInstanceName_KilledClaimerLeavesNoLastingDirectory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()

	helper, killed := startClaimHelper(t, root)
	if killed != "ws" {
		t.Fatalf("the helper claimed %q, want ws", killed)
	}
	killClaimHelper(t, helper)

	got, claimed, err := claimInstanceName("ws", "", "-", root)
	if err != nil {
		t.Fatal(err)
	}
	if !claimed {
		t.Fatalf("claim returned %q unclaimed", got)
	}
	if got != killed {
		t.Errorf("after a killed create, the empty numbered directory stays under the workspace root: the next claim got %q, root holds %v", got, numberedDirs(t, root))
	}
	if dirs := numberedDirs(t, root); len(dirs) != 1 || dirs[0] != got {
		t.Errorf("root holds %v after the claim, want only %s", dirs, got)
	}
	entries, err := os.ReadDir(filepath.Join(root, got))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".niwa-claim") {
			t.Errorf("the reused directory holds %s, want only this claim's marker", e.Name())
		}
	}
}
