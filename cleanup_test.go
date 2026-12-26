package niwa_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// runAtATerminal runs niwa as run does, with a terminal of its own, since
// niwa retire takes a caller for a person only at one. It goes through script,
// as the functional suite's steps do, whose two forms take the command
// differently. The terminal shows both of niwa's outputs as one.
func (w *launchFixture) runAtATerminal(t *testing.T, args ...string) result {
	t.Helper()
	line := []string{"-q", "/dev/null", w.niwa}
	line = append(line, args...)
	if runtime.GOOS == "linux" {
		line = []string{"-q", "-e", "-c", "'" + w.niwa + "' " + strings.Join(args, " "), "/dev/null"}
	}
	cmd := exec.Command("script", line...)
	cmd.Dir, cmd.Env = w.dir, w.env
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("niwa %s at a terminal: %v", strings.Join(args, " "), err)
	}
	return result{stdout: string(out), exit: cmd.ProcessState.ExitCode()}
}

// The list a person follows to clean up after a session of the trial, run in its
// order on a session that was refused once, started and resumed, leaves nothing
// of it in the workspace. The list is "Cleaning up afterwards" in
// docs/plans/PLAN-niwa-composed-launch.md, and the numbers, the commands and the
// names of the files are its own. Its first step, ending the process, is done by
// then: the stand-in has exited.
func TestConfirmHooksCleaningUpAfterASession(t *testing.T) {
	built := outsideProgram(t)
	w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "cleaned"})
	before := w.files(t)
	w.otherNiwa(t)
	w.refusedStart(t, built.outside, "-launch", w.launchInput(t, nil), folderPlace, launchPlace)
	must(t, os.Remove(filepath.Join(w.bin, "niwa")))
	reply, _, _ := w.startOutside(t, built.outside, "-resume", w.resumeInput(t, map[string]any{"NotStarted": true, "Task": w.task}))
	w.startOutside(t, built.outside, "-resume", w.resumeInput(t, nil))
	instance, dispatch := reply.Launch.Dir, reply.Launch.DispatchID
	name := filepath.Base(instance)

	// 2. The settings file and the hold.
	must(t, os.Remove(filepath.Join(instance, ".niwa", "launch-settings.json")))
	must(t, os.Remove(filepath.Join(instance, ".niwa", "dispatch-retain")))

	// 3. The folder and the session mapping. niwa retire looks for the working
	// folder of each process it runs under, so the listing has them all, in /.
	w.write(t, "bin/lsof", "#!/bin/sh\nps -axo pid=,ppid= | while read -r p pp; do printf 'p%d\\000R%d\\000\\nfcwd\\000n/\\000\\n' $p $pp; done\n", 0o755)
	w.dir = w.root
	w.env = slices.DeleteFunc(w.env, func(kv string) bool {
		// The fixture's leftover of another session, which no person's terminal has.
		return strings.HasPrefix(kv, "NIWA_REAP_KEY=")
	})
	// The repositories were cloned from this machine.
	w.env = append(w.env, "NIWA_TEST_REMOVAL_FILE_REMOTES=1")
	// Claude Code's folder of background sessions has to be there, as it is once
	// a person has started one.
	must(t, os.MkdirAll(filepath.Join(w.home, ".claude", "jobs"), 0o755))
	r := w.runAtATerminal(t, "retire", name)
	if r.exit != 0 || !strings.Contains(r.stdout+r.stderr, "removed it") || isThere(instance) {
		t.Fatalf("niwa retire exits %d, the folder there: %v\n%s%s", r.exit, isThere(instance), r.stdout, r.stderr)
	}

	// 4. The records under the root, the holder record last.
	must(t, os.Remove(w.store(dispatch+".json")))
	marks, err := filepath.Glob(w.store("starts", heldSession+"*"))
	must(t, err)
	if len(marks) != 4 {
		t.Errorf("the two confirmed starts left the marks %q", marks)
	}
	for _, path := range marks {
		must(t, os.Remove(path))
	}
	must(t, os.RemoveAll(w.store("hook-niwa", name)))
	for _, path := range []string{
		filepath.Join(w.root, ".niwa-lineage", dispatch+".json"),
		filepath.Join(w.root, ".niwa-lineage-authority", dispatch+".json"),
	} {
		must(t, os.Remove(path))
	}
	// The lock is there only once something has taken it.
	if err := os.Remove(filepath.Join(w.root, ".niwa-lineage-authority", dispatch+".json.lock")); err != nil && !os.IsNotExist(err) {
		t.Error(err)
	}
	must(t, os.Remove(w.store("holders", heldSession+".json")))

	// 5. Nothing is left.
	if out := w.run(t, "list"); strings.Contains(out.stdout, name) {
		t.Errorf("niwa list still has the instance:\n%s", out.stdout)
	}
	left, err := exec.Command("find", w.root, "-maxdepth", "3", "(",
		"-name", "*"+heldSession+"*", "-o", "-name", "*"+dispatch+"*", "-o", "-name", name, ")").CombinedOutput()
	must(t, err)
	if len(left) > 0 {
		t.Errorf("the list's own check finds\n%s", left)
	}

	// And nothing the list doesn't look for, whatever its name. The workspace's
	// own folder and lock are any create's.
	for _, path := range changed(before, w.files(t)) {
		if strings.HasPrefix(path, "work/") && !strings.HasPrefix(path, "work/.niwa/") && path != "work/.niwa.lock" {
			t.Errorf("the session left or changed %s", path)
		}
	}
	must(t, filepath.WalkDir(w.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, id := range []string{heldSession, dispatch, name} {
			if strings.Contains(path, id) || bytes.Contains(data, []byte(id)) {
				t.Errorf("%s still names %s", path, id)
			}
		}
		return nil
	}))
}
