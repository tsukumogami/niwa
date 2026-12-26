package niwa_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// desktopStart is how a program opened from the desktop starts: with no
// terminal, with the system's own process as its parent, and with little more
// than its account's name in its environment. $1 is the first shell, $2 a file
// for what was found, and the rest is the program and its variables.
//
// The first shell ends at once. The second waits for that, no longer than ten
// seconds, and then becomes the program, so no shell is left between the program
// and the process that took it over.
const desktopStart = `exec 3<&0
/bin/sh -c '
first=$1; found=$2; shift 2
parent() { ps -o ppid= -p $$ | tr -d " "; }
tries=0
while [ "$(parent)" = "$first" ]; do
	tries=$((tries + 1))
	if [ $tries -gt 500 ]; then echo "the first shell is still there" >&2; exit 97; fi
	sleep 0.02
done
echo "$$ $first $(parent) $(ps -o tty= -p $$)" > "$found"
exec env -i "$@" <&3 3<&-
' second $$ "$@" &`

// TestDesktopStart starts the outside program as the desktop would. niwa finds
// no agent above it, so the program prepares an instance and starts its
// session. With one agent variable the same start is refused and creates
// nothing.
//
// It opens no app and asks the system to start nothing. What the Finder, a
// login item or a restart puts between the program and the system's process is
// in internal/callerplace's made-up table, and no real one is tried.
func TestDesktopStart(t *testing.T) {
	built := outsideProgram(t)
	for _, variable := range []string{"", "CLAUDECODE=1"} {
		name := "nothing of an agent's"
		if variable != "" {
			name = "an agent's variable"
		}
		t.Run(name, func(t *testing.T) {
			w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "desktop"})
			closed := []string{
				"HOME=" + w.home, "PATH=" + w.bin + ":" + filepath.Join(w.base, "system"), "SHELL=/bin/sh",
				"USER=person", "LOGNAME=person", "TMPDIR=" + w.base,
			}
			if variable != "" {
				closed = append(closed, variable)
			}
			before := w.files(t)

			found := filepath.Join(t.TempDir(), "found")
			args := append([]string{"-c", desktopStart, "first", found}, closed...)
			cmd := exec.Command("/bin/sh", append(args, built.outside, "-launch")...)
			cmd.Dir, cmd.Env = "/", []string{"PATH=" + filepath.Join(w.base, "system")}
			cmd.Stdin = bytes.NewReader(w.launchInput(t, map[string]any{"LeaveOut": []string{}}))
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			must(t, cmd.Start())
			t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
			// The program holds the pipes open until it ends.
			must(t, cmd.Wait())

			// The second shell became the program, so what it found is the
			// program's.
			facts := strings.Fields(string(contents(t, found)))
			if len(facts) != 4 {
				t.Fatalf("the second shell found %q and says %s", facts, stderr.String())
			}
			first, parent, terminal := facts[1], facts[2], facts[3]
			comm, _ := exec.Command("ps", "-o", "comm=", "-p", parent).Output()
			t.Logf("the program's parent is process %s, %s", parent, strings.TrimSpace(string(comm)))
			if first != strconv.Itoa(cmd.Process.Pid) || parent == first {
				t.Errorf("the program's parent is %s, and the shell that started it is %s, want it gone", parent, first)
			}
			if runtime.GOOS == "darwin" && parent != "1" {
				t.Errorf("the program's parent is %s, want launchd", parent)
			}
			if !strings.HasPrefix(terminal, "?") {
				t.Errorf("the program has the terminal %s", terminal)
			}

			if variable != "" {
				t.Logf("with %s: %s", variable, strings.TrimSpace(stderr.String()))
				if !strings.HasPrefix(stderr.String(), "inside-agent-session: ") || stdout.Len() > 0 {
					t.Errorf("the program prints %q and says %q", stdout.String(), stderr.String())
				}
				// files names no empty folder.
				if paths := append(changed(before, w.files(t)), w.instances(t)...); len(paths) > 0 {
					t.Errorf("the refused start changed %q", paths)
				}
				return
			}
			var reply launchReply
			if err := json.Unmarshal(stdout.Bytes(), &reply); err != nil {
				t.Fatalf("the program prints %q and says %q", stdout.String(), stderr.String())
			}
			t.Logf("without one: PrepareInstance made %s", reply.Instance.Name)
			// The session has the program's variables and niwa's, so one the program
			// shouldn't have had shows there.
			allowed := append(closed, "OTEL_RESOURCE_ATTRIBUTES=")
			starts := w.newStarts(t)
			for _, kv := range starts[len(starts)-1].Env {
				name, _, _ := strings.Cut(kv, "=")
				if !strings.HasPrefix(name, "NIWA_") && !slices.ContainsFunc(allowed, func(kv string) bool { return strings.HasPrefix(kv, name+"=") }) {
					t.Errorf("the program had the variable %s", name)
				}
			}
			if !isThere(filepath.Join(reply.Instance.Path, ".niwa", "instance.json")) || len(w.marksOf(t, reply.Launch.StartID)) != 2 {
				t.Errorf("the instance is %+v, and its start left the marks %q", reply.Instance, w.marksOf(t, reply.Launch.StartID))
			}
		})
	}
}
