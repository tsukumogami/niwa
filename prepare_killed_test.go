package niwa_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/vault/infisical"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// prepareArg, as the first argument of the test program, has it make one call
// instead of running tests: the process a test kills. The workspace's root and
// the niwa for its hooks follow it, and then what of these it does without.
const (
	prepareArg = "prepare-for-a-test"
	// noGuard: what a source says of a variable reaches the caller.
	noGuard = "no-guard"
	// noWait: NIWA_TEST_VAULT_TIMEOUT cuts the wait for a secret store.
	noWait = "no-wait"
)

func prepareForATest(root, niwaPath string, without ...string) int {
	if slices.Contains(without, noGuard) {
		defer niwa.GuardOff()()
	}
	if slices.Contains(without, noWait) {
		infisical.AllowTestTimeout()
	}
	defer callerplace.StubAncestry(func() callerplace.AncestryVerdict { return callerplace.AncestryVerdict{} })()
	inst, err := niwa.PrepareInstance(context.Background(), niwa.PrepareOptions{WorkspaceRoot: root, NiwaPath: niwaPath, Env: os.Environ()})
	if inst != nil {
		fmt.Printf("%+v\n%q\n", inst, inst.Warnings)
	}
	eachError(err, func(e error) { fmt.Printf("%v\n%+v\n%#v\n", e, e, e) })
	return 1 // a test that kills it does so before it gets here
}

// A process that is killed during the call leaves its folder. A pass inside the
// wait leaves the folder alone and one past it takes it with its link, unless
// it holds something niwa didn't write.
func TestAKilledPrepareIsTakenBack(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	reached, killed := filepath.Join(w.base, "reached"), filepath.Join(w.base, "killed")
	// Each script that waits leaves a file named for its process in reached. It
	// ends by itself too, should the test not get to its kill.
	stop := ": > " + reached + "/$$\nwhile [ -e " + w.base + " ] && [ ! -e " + killed + " ]; do sleep 0.05; done\n"
	for _, c := range []struct {
		name  string
		waits int // how many scripts wait at once
		setup func(t *testing.T)
		put   string // a file someone writes in what's left
	}{
		// Only the first marker is there, and what git leaves when it's killed
		// while it fetches: a repository with no commit and part of a pack.
		// The two repositories are cloned at once, each by a git in a session of
		// its own, which the kill doesn't reach. This one is slow to end.
		{"while cloning", 2, func(t *testing.T) {
			w.write(t, "bin/git", `#!/bin/sh
for last; do :; done
case " $* " in *" clone "*) case "$last" in `+w.root+`/work+*)
	/usr/bin/git init --quiet "$last" && printf PACK > "$last/.git/objects/pack/tmp_pack_x"
	`+stop+`	cd "$last" && sleep 1
	exit 1 ;; esac ;; esac
exec /usr/bin/git "$@"
`, 0o755)
		}, ""},
		{"once niwa's files were written", 1, func(t *testing.T) { w.setup(t, stop) }, ""},
		{"with a file of someone's", 1, func(t *testing.T) { w.setup(t, stop) }, "notes.txt"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, path := range []string{reached, killed, filepath.Join(w.bin, "git")} {
				must(t, os.RemoveAll(path))
			}
			must(t, os.Mkdir(reached, 0o755))
			c.setup(t)
			cmd := exec.Command(testProgram(t), prepareArg, w.root, opts.NiwaPath)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			var said strings.Builder
			cmd.Stdout, cmd.Stderr = &said, &said
			cmd.WaitDelay = time.Second // a child it leaves may hold its output
			must(t, cmd.Start())
			ended := make(chan struct{})
			go func() { _ = cmd.Wait(); close(ended) }()
			waiting := func() []os.DirEntry {
				found, err := os.ReadDir(reached)
				must(t, err)
				return found
			}
			for len(waiting()) < c.waits {
				select {
				case <-ended:
					t.Fatalf("the call ended before it was killed:\n%s", said.String())
				case <-time.After(20 * time.Millisecond):
				}
			}
			must(t, syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL))
			<-ended
			must(t, os.WriteFile(killed, nil, 0o600))
			must(t, os.RemoveAll(filepath.Join(w.bin, "git")))
			// A pass keeps a folder a process works in, so none may be left.
			groupEnded(t, cmd.Process.Pid)
			for _, script := range waiting() {
				pid, err := strconv.Atoi(script.Name())
				must(t, err)
				groupEnded(t, pid)
			}
			if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGKILL {
				t.Fatalf("the process ended with %v:\n%s", cmd.ProcessState, said.String())
			}

			left := w.instances(t)
			if len(left) != 1 || len(w.links(t)) != 1 {
				t.Fatalf("the killed call left %q and %q", left, w.links(t))
			}
			if !isThere(filepath.Join(left[0], removal.DispatchPendingMarker)) {
				t.Error("the killed call left no pending marker")
			}
			if c.put != "" {
				must(t, os.WriteFile(filepath.Join(left[0], c.put), []byte("someone's\n"), 0o644))
			}
			now := time.Now()
			if said := w.pass(t, now.Add(removalpass.DispatchBackstopTTL-time.Minute)); !isThere(left[0]) {
				t.Fatalf("a pass inside the wait took it:\n%s", said)
			}
			late := now.Add(removalpass.DispatchBackstopTTL + time.Minute)
			pass := w.pass(t, late)
			if c.put != "" {
				if !isThere(filepath.Join(left[0], c.put)) || !strings.Contains(pass, c.put) {
					t.Errorf("a pass past the wait took the file, or doesn't name it:\n%s", pass)
				}
				must(t, os.Remove(filepath.Join(left[0], c.put)))
				pass = w.pass(t, late)
			}
			if gone := append(w.instances(t), w.links(t)...); len(gone) > 0 {
				t.Errorf("a pass past the wait left %q:\n%s", gone, pass)
				w.clear(t)
			}
		})
	}
}

// groupEnded waits until no process is left in the group pid led, if it led one.
func groupEnded(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the group of process %d never ended", pid)
		}
	}
}

func testProgram(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	must(t, err)
	return path
}

// A call that takes longer than the wait keeps its folder: while it runs it has
// the instance's lock, and when it returns the wait begins.
func TestASlowPrepareKeepsItsFolder(t *testing.T) {
	const wait = removalpass.DispatchBackstopTTL
	fileRemotes(t)
	w, opts := prepareHere(t)
	reached, goOn := filepath.Join(w.base, "reached"), filepath.Join(w.base, "go-on")
	w.setup(t, ": > "+reached+"\nwhile [ -e "+w.base+" ] && [ ! -e "+goOn+" ]; do sleep 0.02; done\n")
	began := time.Now()
	const took = wait + 15*time.Minute
	onMarker(t, func() time.Time {
		if isThere(reached) {
			return began.Add(took)
		}
		return began
	})
	var inst *niwa.PreparedInstance
	var err error
	var call sync.WaitGroup
	call.Go(func() { inst, err = niwa.PrepareInstance(t.Context(), opts) })
	eventually(t, reached)
	during := w.pass(t, began.Add(took))
	running := w.instances(t)
	must(t, os.WriteFile(goOn, nil, 0o600))
	call.Wait()
	must(t, err)
	if !slices.Equal(running, []string{inst.Path}) {
		t.Fatalf("a pass during the call left %q:\n%s", running, during)
	}
	for _, c := range []struct {
		after time.Duration
		stays bool
	}{{time.Minute, true}, {wait - time.Minute, true}, {wait + time.Minute, false}} {
		said := w.pass(t, began.Add(took+c.after))
		if isThere(inst.Path) != c.stays || len(w.links(t)) == 0 == c.stays {
			t.Fatalf("%s after the call returned, the folder is there: %v, want %v:\n%s", c.after, !c.stays, c.stays, said)
		}
	}
}

// Two calls at once in one workspace make two instances, each with a link of
// its own to a niwa in a folder whose name has a space.
func TestTwoPreparesAtOnce(t *testing.T) {
	w, opts := prepareHere(t)
	opts.NiwaPath = filepath.Join(w.base, "a folder", "niwa")
	must(t, os.Mkdir(filepath.Dir(opts.NiwaPath), 0o755))
	must(t, os.Link(w.niwa, opts.NiwaPath))
	// Neither goes on before both have made their folder.
	var met, calls sync.WaitGroup
	met.Add(2)
	var mu sync.Mutex
	marked := 0
	onMarker(t, func() time.Time {
		mu.Lock()
		marked++
		first := marked <= 2
		mu.Unlock()
		if first {
			met.Done()
			met.Wait()
		}
		return time.Now()
	})
	var made [2]*niwa.PreparedInstance
	var errs [2]error
	silent(t, func() {
		for i := range made {
			calls.Go(func() { made[i], errs[i] = niwa.PrepareInstance(t.Context(), opts) })
		}
		calls.Wait()
	})
	must(t, errs[0])
	must(t, errs[1])
	if made[0].Path == made[1].Path || len(w.instances(t)) != 2 || len(w.links(t)) != 2 {
		t.Errorf("the calls made %q and %q, and the workspace has %q", made[0].Path, made[1].Path, w.instances(t))
	}
	for _, inst := range made {
		link := workspace.HookNiwaLink(w.root, inst.Name)
		if target, err := os.Readlink(link); err != nil || target != opts.NiwaPath {
			t.Errorf("the hooks' niwa is %q, %v", target, err)
		}
		settings := string(contents(t, filepath.Join(inst.Path, ".claude", "settings.json")))
		if !strings.Contains(settings, link) || strings.Contains(settings, opts.NiwaPath) {
			t.Errorf("%s names its link: %v, and the program behind it: %v", inst.Name, strings.Contains(settings, link), strings.Contains(settings, opts.NiwaPath))
		}
		if state, err := workspace.LoadState(inst.Path); err != nil || state.EffectiveLifecycle() != workspace.LifecycleReady {
			t.Errorf("%s: the state is %+v, %v", inst.Name, state, err)
		}
	}
}

// What a session needs is there when the call returns: Claude Code trusts the
// folder when the workspace says so, and then no warning says it doesn't.
// NoProfile silences the warning about the profile and no other.
func TestPrepareInstanceTrustAndWarnings(t *testing.T) {
	w, opts := prepareKind(t, recordedKind{name: "profile", profile: true})
	w.write(t, "home/.claude.json", "{}\n", 0o600)
	call := func(noProfile bool) (*niwa.PreparedInstance, []string) {
		opts.Request.NoProfile = noProfile
		inst, err := niwa.PrepareInstance(t.Context(), opts)
		must(t, err)
		var said []string
		for _, text := range inst.Warnings {
			said = append(said, strings.ReplaceAll(text, inst.Name, "<instance>"))
		}
		return inst, said
	}
	const profile, untrusted = `"usual" isn't applied`, "is untrusted in Claude Code"
	has := func(said []string, text string) bool {
		return slices.ContainsFunc(said, func(s string) bool { return strings.Contains(s, text) })
	}
	inst, with := call(false)
	_, without := call(true)
	if !has(with, profile) || !has(with, untrusted) || !slices.Equal(without, slices.DeleteFunc(slices.Clone(with), func(s string) bool { return strings.Contains(s, profile) })) {
		t.Errorf("the warnings are %q, and with NoProfile %q", with, without)
	}
	if slices.Contains(w.trusted(t), inst.Path) {
		t.Error("the call had Claude Code trust a folder the workspace doesn't say to trust")
	}
	w.write(t, "work/.niwa/workspace.toml", strings.Replace(w.workspace(), "[claude]\n", "[claude]\ntrust_instances = true\n", 1), 0o644)
	inst, said := call(true)
	if !slices.Contains(w.trusted(t), inst.Path) || has(said, untrusted) {
		t.Errorf("Claude Code trusts %q, and the warnings are %q", w.trusted(t), said)
	}
}
