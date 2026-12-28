package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// loseOwnFile makes a create fail after the setup scripts: niwa can't hash a
// file it wrote that is gone. The instance's marker stays readable.
const loseOwnFile = `rm "$NIWA_INSTANCE_ROOT/workspace-context.md"
`

// keptByCreate is the KeptInstanceError in err, with the reason niwa gave.
func keptByCreate(t *testing.T, err error) *workspace.KeptInstanceError {
	t.Helper()
	var kept *workspace.KeptInstanceError
	if !errors.As(err, &kept) || kept.Reason == "" {
		t.Fatalf("err = %v, want one saying why the folder stays", err)
	}
	return kept
}

// The removal rule decides what a failed create leaves: a folder in which the
// setup script left nothing goes, and one with work in it stays.
func TestRunCreate_FailureKeepsOnlyWork(t *testing.T) {
	for _, tc := range []struct{ name, script, want string }{
		{"nothing", "", ""},
		{"a new file in the clone", "echo x > notes.txt\n", "notes.txt"},
		{"a commit", commitWork, "tools/myapp"},
		{"a file beside the repositories", "echo x > \"$NIWA_INSTANCE_ROOT/notes.txt\"\n", "notes.txt"},
		{"a change to a file of niwa's", "echo x >> \"$NIWA_INSTANCE_ROOT/AGENTS.md\"\n", "AGENTS.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupScriptWorkspace(t, tc.script+loseOwnFile)
			folder := filepath.Join(root, "scratch")
			stderr, err := createInRoot(t)
			if err == nil || !strings.Contains(err.Error(), "workspace-context.md") {
				t.Fatalf("create err = %v, want it to miss its own file\n%s", err, stderr)
			}
			if tc.want == "" {
				if _, statErr := os.Lstat(folder); !os.IsNotExist(statErr) {
					t.Errorf("the folder without work is still there: %v; create said %v", statErr, err)
				}
				return
			}
			kept := keptByCreate(t, err)
			if kept.Path != folder || !strings.Contains(kept.Reason, tc.want) {
				t.Errorf("kept %s because %q, want %s because of %s", kept.Path, kept.Reason, folder, tc.want)
			}
			if _, statErr := os.Lstat(folder); statErr != nil {
				t.Error(statErr)
			}
		})
	}
}

// A commit the rule lets go is recorded when the folder goes with it, and not
// when the folder stays for another reason.
func TestKeepFailedCreate_RecordsWhatGoesOnlyWhenTheFolderGoes(t *testing.T) {
	root := setupScriptWorkspace(t, commitWork+`git -c user.name=t -c user.email=t@example.com commit -q --amend -m "amended"
git push -q --receive-pack="git -c receive.denyCurrentBranch=ignore receive-pack" origin HEAD:refs/heads/main
`)
	stubProcessListing(t)
	folder := filepath.Join(root, "scratch")
	if stderr, err := createInRoot(t); err != nil {
		t.Fatalf("create: %v\n%s", err, stderr)
	}
	replaced := strings.TrimSpace(passGitOut(t, filepath.Join(folder, "tools", "myapp"), "rev-parse", "HEAD@{1}"))
	ask := keepFailedCreate(root)

	if why := ask(folder, true); why != "" {
		t.Fatalf("the rule keeps the folder: %s", why)
	}
	if recs := leftoverRecords(t, root); len(recs) != 0 {
		t.Errorf("a folder that stays has the removal records %+v", recs)
	}
	if why := ask(folder, false); why != "" {
		t.Fatalf("the rule keeps the folder: %s", why)
	}
	assertRecorded(t, root, "scratch", "tools/myapp", replaced)
}

// The command the error prints works as it stands: it needs no session, says
// what is still in the folder, and removes the folder once that is pushed.
// Until then niwa list shows a half-made instance, and the next create makes
// its own folder beside it.
func TestRunCreate_KeptFolderAfterwards(t *testing.T) {
	root := setupScriptWorkspace(t, commitWork+loseOwnFile)
	stubProcessListing(t)
	folder := filepath.Join(root, "scratch")
	clone := filepath.Join(folder, "tools", "myapp")
	_, err := createInRoot(t)
	kept := keptByCreate(t, err)

	if got := textLine(t, renderList(t, root, false), "scratch"); got != "scratch (half-made)" {
		t.Errorf("niwa list shows %q", got)
	}

	_, err = createInRoot(t)
	if next := keptByCreate(t, err); next.Path == folder {
		t.Errorf("the next create built in the kept folder %s", folder)
	}
	if got := headSubject(clone); got != "setup work" {
		t.Fatalf("after the next create the clone's last commit reads %q", got)
	}

	_, command, ok := strings.Cut(kept.Notice(), "niwa destroy ")
	if !ok {
		t.Fatalf("the text names no command: %s", kept.Notice())
	}
	args := strings.Fields(command)
	err, stderr := runDestroyCaptured(t, asPerson, args...)
	if err == nil || !strings.Contains(err.Error()+stderr, "tools/myapp") {
		t.Fatalf("niwa destroy %v gave %v, want it to name what is still there\n%s", args, err, stderr)
	}
	if got := headSubject(clone); got != "setup work" {
		t.Fatalf("after the refused destroy the clone's last commit reads %q", got)
	}

	if out, err := exec.Command("git", "-C", clone, "push", "-q", "--receive-pack=git -c receive.denyCurrentBranch=ignore receive-pack", "origin", "HEAD:refs/heads/main").CombinedOutput(); err != nil {
		t.Fatalf("pushing the commit: %v\n%s", err, out)
	}
	if err, stderr := runDestroyCaptured(t, asPerson, args...); err != nil {
		t.Fatalf("niwa destroy %v once the commit is pushed: %v\n%s", args, err, stderr)
	}
	if _, err := os.Lstat(folder); !os.IsNotExist(err) {
		t.Errorf("looking for the destroyed folder gave %v", err)
	}
}

// dispatchIntoScripts runs a dispatch of the workspace at root through the real
// provisioner and returns its error and the folder it left, "" for none.
func dispatchIntoScripts(t *testing.T, root string) (string, error) {
	t.Helper()
	f := installDispatchFakes(t, root)
	provisionInstanceFunc = realProvisionInstance
	_, _, err := runDispatchCmd(t, "do a thing")
	if f.launchCalled != 0 {
		t.Errorf("a session was launched %d times", f.launchCalled)
	}
	left, globErr := filepath.Glob(filepath.Join(root, "scratch*"))
	if globErr != nil || len(left) > 1 {
		t.Fatalf("the dispatch left %v, %v", left, globErr)
	}
	if len(left) == 0 {
		return "", err
	}
	return left[0], err
}

// A dispatch whose provisioning fails, by itself or for a signal, keeps a
// folder with work and says so; one without work goes.
func TestDispatch_FailedProvisioningKeepsWork(t *testing.T) {
	const interrupt = "kill -TERM $PPID\nsleep 1\n"
	for _, tc := range []struct {
		name, script string
		stays        bool
	}{
		{"failed", commitWork + loseOwnFile, true},
		{"interrupted", commitWork + loseOwnFile + interrupt, true},
		{"failed without work", loseOwnFile, false},
		{"interrupted without work", loseOwnFile + interrupt, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupScriptWorkspace(t, tc.script)
			folder, err := dispatchIntoScripts(t, root)
			if err == nil {
				t.Fatal("the dispatch succeeded")
			}
			if strings.HasPrefix(tc.name, "interrupted") != errors.As(err, new(*dispatchInterruptedError)) {
				t.Errorf("err = %v", err)
			}
			if !tc.stays {
				if folder != "" {
					t.Errorf("%s is still there; the dispatch said %v", folder, err)
				}
				return
			}
			if folder == "" {
				t.Fatalf("the folder is gone; the dispatch said %v", err)
			}
			for _, want := range []string{folder, "tools/myapp", "niwa destroy " + filepath.Base(folder)} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error lacks %q: %v", want, err)
				}
			}
			if strings.Contains(err.Error(), "no instance was created") {
				t.Errorf("the error says nothing was created: %v", err)
			}
		})
	}
}

// A kept dispatch folder has no session. The backstop pass leaves it and still
// removes an old leftover beside it, and niwa cleanup finds nothing to act on.
func TestReap_KeptDispatchFolderStaysAndHoldsUpNobody(t *testing.T) {
	root := setupScriptWorkspace(t, commitWork+loseOwnFile)
	folder, err := dispatchIntoScripts(t, root)
	if folder == "" {
		t.Fatalf("the folder is gone; the dispatch said %v", err)
	}
	if !removalpass.IsDispatchInstanceName(filepath.Base(folder)) {
		t.Fatalf("%s isn't a name the backstop looks at", folder)
	}
	leftover := makeReapInstance(t, root, "scratch+zz-0000aa11")
	now := time.Now()
	old := now.Add(-2 * removalpass.DispatchBackstopTTL)
	touchInstanceMtime(t, folder, old)
	writeDispatchMarkerAt(t, leftover, old)

	destroyed := stubDestroyAll(t)
	if n, err := reapBackstop(root, t.TempDir(), now); err != nil || n != 1 {
		t.Errorf("the backstop removed %d, %v; want the leftover alone", n, err)
	}
	if len(*destroyed) != 1 || (*destroyed)[0] != leftover {
		t.Errorf("destroyed %v, want only %s", *destroyed, leftover)
	}

	var out, errOut bytes.Buffer
	if err := cleanupCommand(context.Background(), &out, &errOut, false, []string{filepath.Base(folder)}, false, "", false, false); err == nil {
		t.Errorf("niwa cleanup took a folder no session names:\n%s%s", out.String(), errOut.String())
	}
	if got := headSubject(filepath.Join(folder, "tools", "myapp")); got != "setup work" {
		t.Errorf("the clone's last commit reads %q", got)
	}

	var recs []map[string]any
	if err := json.Unmarshal([]byte(renderList(t, root, true)), &recs); err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r["name"] == filepath.Base(folder) && r["state"] != "half-made" {
			t.Errorf("niwa list --json gives it the state %v", r["state"])
		}
	}
}
