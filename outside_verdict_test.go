package niwa_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/modserve"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// versioned is a niwa of the version the outside program was built against.
var versioned = sync.OnceValues(func() (string, error) {
	bin := filepath.Join(shared, "niwa")
	out, err := exec.Command("go", "build", "-tags", "niwa_functional", "-o", bin,
		"-ldflags", "-X "+module+"/internal/buildinfo.version="+strings.TrimPrefix(modserve.Version, "v"), "./cmd/niwa").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("building niwa: %w\n%s", err, out)
	}
	return bin, nil
})

// judged is a fixture with niwa and the outside program of one version.
func judged(t *testing.T) pair {
	t.Helper()
	niwa, err := versioned()
	must(t, err)
	program, err := outside()
	must(t, err)
	return pair{niwa, program, fixturews.New(t)}
}

// verdict is what niwa reap --verdict-only --json prints for s's instance.
func (p pair) verdict(t *testing.T, s fixturews.Session) result {
	t.Helper()
	return run(t, s.Root, niwaEnv(p.w), p.niwa, "reap", "--verdict-only", "--json", s.Instance)
}

// asked is the outside program's verdict: what it left, the fields it read
// and the warnings.
func (p pair) asked(t *testing.T, args ...string) (r result, fields, warnings string) {
	t.Helper()
	dir := t.TempDir()
	f, w := filepath.Join(dir, "fields"), filepath.Join(dir, "warnings")
	r = p.program(t, append(args, "-fields", f, "-warnings", w)...)
	if r.exit != 0 || r.stderr != "" {
		t.Fatalf("the outside program exited %d and wrote to standard error:\n%s", r.exit, r.stderr)
	}
	return r, string(contents(t, f)), string(contents(t, w))
}

// markedAt is when an over answer was given, in whole seconds: the one member
// of a verdict two reads of an unchanged instance can differ in.
var markedAt = regexp.MustCompile(`"marked_at": "[^"]+"`)

func sameVerdict(t *testing.T, got, want string) {
	t.Helper()
	if got, want := markedAt.ReplaceAllString(got, `"marked_at": ""`), markedAt.ReplaceAllString(want, `"marked_at": ""`); got != want {
		t.Errorf("the outside program printed\n%s\nand niwa reap --verdict-only --json printed\n%s", got, want)
	}
}

// The outside program's verdict, asked under the instance's lock, is what the
// command prints when nobody holds it.
func TestOutsideProgramVerdict(t *testing.T) {
	const (
		kept    = "verdict keep\nreached true\nanswer held\ngone false\nout of time \nreason "
		removed = "verdict reap\nreached true\nanswer removed\ngone false\nout of time \n"
	)
	for _, c := range []struct {
		name    string
		session func(*fixturews.Workspace) fixturews.Session
		before  func(*testing.T, *fixturews.Workspace)
		fields  string
		exact   bool
	}{
		{"an instance niwa keeps", func(w *fixturews.Workspace) fixturews.Session { return w.Running }, nil, kept, true},
		{"an instance the over command answers for", func(w *fixturews.Workspace) fixturews.Session { return w.Stopped }, nil, removed, false},
		{"an instance whose session was deleted", func(w *fixturews.Workspace) fixturews.Session { return w.OtherSession },
			func(t *testing.T, w *fixturews.Workspace) {
				must(t, os.RemoveAll(filepath.Dir(w.JobPath(w.OtherSession))))
			}, removed, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := judged(t)
			if c.before != nil {
				c.before(t, p.w)
			}
			s := c.session(p.w)
			want := p.verdict(t, s)
			if want.exit != 0 {
				t.Fatalf("the command gave %+v", want)
			}
			got, fields, warnings := p.asked(t, "-lock", s.Dir, "-verdict", s.Dir)
			sameVerdict(t, got.stdout, want.stdout)
			if c.exact && got.stdout != want.stdout {
				t.Error("the two documents aren't the same bytes")
			}
			if !strings.HasPrefix(fields, "instance "+s.Instance+"\n"+c.fields) {
				t.Errorf("the verdict's fields are\n%s\nwant them to start with\n%s", fields, c.fields)
			}
			if warnings != want.stderr {
				t.Errorf("the result's Warnings are %q, and the command's standard error is %q", warnings, want.stderr)
			}
		})
	}
}

// Both write the version of niwa they were built from, in the same words.
func TestOutsideProgramStatesNiwasVersion(t *testing.T) {
	p := judged(t)
	got, _, _ := p.asked(t, "-verdict", p.w.Stopped.Dir)
	want := p.verdict(t, p.w.Stopped)
	version := fmt.Sprintf("%q: %q", "niwa", strings.TrimPrefix(modserve.Version, "v"))
	if !strings.Contains(got.stdout, version) || !strings.Contains(want.stdout, version) {
		t.Errorf("want %s in the mark of both\n%s\n%s", version, got.stdout, want.stdout)
	}
}

// Asked without a lock while another holder has it, both answer the same.
func TestOutsideProgramVerdictOfAHeldInstance(t *testing.T) {
	p := judged(t)
	for _, s := range []fixturews.Session{p.w.Running, p.w.Stopped, p.w.OtherSession} {
		h := p.hold(t, s, "another-program")
		want := p.verdict(t, s)
		got, fields, warnings := p.asked(t, "-verdict", s.Dir)
		if want.exit != 0 || got.stdout != want.stdout || warnings != want.stderr {
			t.Errorf("%s: the outside program gave %+v with the warnings %q, and the command %+v", s.Instance, got, warnings, want)
		}
		if !strings.Contains(fields, "\nreason lock could-not-check: ") {
			t.Errorf("%s: the fields are\n%s\nwant the lock as the reason", s.Instance, fields)
		}
		// Where an over command is configured the read tries the lock itself,
		// and its warning names the holder.
		if !strings.Contains(want.stdout+want.stderr, h.line) {
			t.Errorf("%s: the command doesn't name the holder %q: %+v", s.Instance, h.line, want)
		}
		h.release(t)
	}
}

// With a damaged session record beside them, an instance no readable record
// names can't be checked, and one that has a record is judged as before.
func TestOutsideProgramVerdictBesideADamagedRecord(t *testing.T) {
	p := judged(t)
	before, _, _ := p.asked(t, "-verdict", p.w.Stopped.Dir)
	unnamed := fixturews.Session{Instance: "fixture-unnamed", Root: p.w.Root}
	unnamed.Dir = p.w.AddInstance(t, p.w.Root, unnamed.Instance)
	record := p.w.DamageRecord(t, p.w.Root)

	named, _, _ := p.asked(t, "-verdict", p.w.Stopped.Dir)
	sameVerdict(t, named.stdout, before.stdout)
	sameVerdict(t, named.stdout, p.verdict(t, p.w.Stopped).stdout)

	got, fields, _ := p.asked(t, "-verdict", unnamed.Dir)
	sameVerdict(t, got.stdout, p.verdict(t, unnamed).stdout)
	if !strings.Contains(fields, "\nanswer could-not-check\n") || !strings.Contains(fields, filepath.Base(record)) {
		t.Errorf("the fields are\n%s\nwant could-not-check, naming %s", fields, filepath.Base(record))
	}
}

// Removal settings niwa can't use are an error in both, and the library's
// error says what is wrong with them.
func TestOutsideProgramVerdictWithInvalidSettings(t *testing.T) {
	p := judged(t)
	p.w.Configure(t, "[session.removal]\ntrim_after = \"soon\"\n")
	s := p.w.Stopped
	want, got := p.verdict(t, s), p.program(t, "-verdict", s.Dir)
	if want.exit == 0 || want.stdout != "" || got.exit != 1 || got.stdout != "" ||
		!strings.HasPrefix(got.stderr, "failed: ") || !strings.Contains(got.stderr, "trim_after") {
		t.Errorf("the command gave %+v and the outside program %+v, want an error and no document from both", want, got)
	}
}

// Neither call takes any other path for an instance, and neither starts a
// program or makes a lock file before it says so.
func TestOutsideProgramRefusesAPathThatIsNoInstancesRoot(t *testing.T) {
	p := judged(t)
	log := recordPrograms(t, p.w)
	must(t, os.Mkdir(filepath.Join(p.w.Stopped.Dir, "inside"), 0o755))
	for what, path := range map[string]string{
		"relative":           filepath.Join(filepath.Base(p.w.Root), p.w.Stopped.Instance),
		"inside an instance": filepath.Join(p.w.Stopped.Dir, "inside"),
		"a workspace's root": p.w.Root,
		"nothing there":      filepath.Join(p.w.Root, "absent"),
	} {
		for _, call := range []string{"-verdict", "-lock"} {
			got := p.program(t, call, path)
			if got.exit != 1 || got.stdout != "" || !strings.HasPrefix(got.stderr, "not-instance-root: ") {
				t.Errorf("%s %s: got %+v, want the reason not-instance-root", what, call, got)
			}
		}
	}
	if ran := log(); len(ran) != 0 {
		t.Errorf("the refusals started %q", ran)
	}
	if _, err := os.Lstat(filepath.Join(p.w.Home, ".niwa")); !os.IsNotExist(err) {
		t.Errorf("the refusals left something in niwa's own directory: %v", err)
	}

	worker := p.w.AddWorker(t)
	link := filepath.Join(filepath.Dir(p.w.Root), "link")
	must(t, os.Symlink(p.w.Root, link))
	h := p.hold(t, fixturews.Session{Dir: filepath.Join(link, worker.Instance)}, "through-a-link")
	defer h.release(t)
	if r := run(t, p.w.Root, niwaEnv(p.w), p.niwa, "resume", worker.Instance); r.exit == 0 || !strings.Contains(r.stderr, h.line) {
		t.Errorf("with the lock taken through a link, niwa resume gave %+v", r)
	}
}

// holding is an outside program that holds an instance's lock.
type holding struct {
	cmd   *exec.Cmd
	stdin interface{ Close() error }
	line  string // the holder line it wrote
}

// hold starts the outside program, holding the lock on s's instance.
func (p pair) hold(t *testing.T, s fixturews.Session, name string) *holding {
	t.Helper()
	cmd := exec.Command(p.outside, "-lock", s.Dir, "-holder", name, "-hold")
	cmd.Env = p.w.Env()
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("the outside program said %q (%v), want that it holds the lock", line, err)
	}
	return &holding{cmd: cmd, stdin: in, line: fmt.Sprintf("%s (pid %d)", name, cmd.Process.Pid)}
}

// release has the program release the lock and waits for it to end.
func (h *holding) release(t *testing.T) {
	t.Helper()
	must(t, h.stdin.Close())
	must(t, h.cmd.Wait())
}

func (h *holding) kill(t *testing.T) {
	t.Helper()
	must(t, h.cmd.Process.Kill())
	_ = h.cmd.Wait()
}

// While niwa resume holds the instance, the outside program can't.
func TestOutsideProgramIsRefusedWhileNiwaResumeHolds(t *testing.T) {
	p := judged(t)
	s := p.w.AddWorker(t)
	launched, release := p.w.StayOnLaunch(t, s)
	resume := exec.Command(p.niwa, "resume", s.ID)
	resume.Dir, resume.Env = p.w.Root, niwaEnv(p.w)
	var out bytes.Buffer
	resume.Stdout, resume.Stderr = &out, &out
	must(t, resume.Start())
	defer func() {
		release()
		_ = resume.Wait()
	}()
	launched()
	want := result{stderr: fmt.Sprintf("niwa resume (pid %d)\n", resume.Process.Pid), exit: exitHeld}
	if got := p.program(t, "-lock", s.Dir); got != want {
		t.Errorf("got %+v, want %+v\nniwa resume printed\n%s", got, want, out.String())
	}
}

// exitHeld is the outside program's exit status when the lock is held.
const exitHeld = 3

// atTerminal runs a program from w's root with a terminal of its own as its
// standard input, since niwa destroy runs for a person at one. Its outputs go
// to files, so they stay apart.
func atTerminal(t *testing.T, w *fixturews.Workspace, bin string, args ...string) result {
	t.Helper()
	needsTerminal(t)
	dir := t.TempDir()
	out, errs := filepath.Join(dir, "stdout"), filepath.Join(dir, "stderr")
	line := "exec '" + strings.Join(append([]string{bin}, args...), "' '") + "' >'" + out + "' 2>'" + errs + "'"
	command := scripted(line)
	r := run(t, w.Root, niwaEnv(w), command[0], command[1:]...)
	return result{stdout: string(contents(t, out)), stderr: string(contents(t, errs)), exit: r.exit}
}

// While the outside program holds an instance, niwa's commands and a second
// copy of the program are refused by its name, and go ahead once it is done.
func TestOutsideProgramHoldsAnInstance(t *testing.T) {
	p := judged(t)
	s := p.w.AddWorker(t)
	_, release := p.w.StayOnLaunch(t, s)
	release() // so a launch ends at once
	niwa := func(args ...string) result { return atTerminal(t, p.w, p.niwa, args...) }
	resume, destroy := []string{"resume", s.ID}, []string{"destroy", s.Instance, "--force"}
	refused := func(h *holding) {
		t.Helper()
		for _, args := range [][]string{resume, destroy, destroy[:2]} {
			if r := niwa(args...); r.exit == 0 || !strings.Contains(r.stderr, h.line) {
				t.Errorf("niwa %s gave %+v, want it refused, naming %s", strings.Join(args, " "), r, h.line)
			}
		}
		if _, err := os.Stat(s.Dir); err != nil {
			t.Fatalf("the instance is gone: %v", err)
		}
		if r, want := p.program(t, "-lock", s.Dir), (result{stderr: h.line + "\n", exit: exitHeld}); r != want {
			t.Errorf("a second copy gave %+v, want %+v", r, want)
		}
	}

	h := p.hold(t, s, "session-host")
	refused(h)
	h.release(t)
	if r := niwa(resume...); r.exit != 0 {
		t.Errorf("once the lock was released, niwa resume gave %+v", r)
	}

	h = p.hold(t, s, "session-host")
	refused(h)
	h.kill(t)
	if r := niwa(destroy...); r.exit != 0 {
		t.Errorf("once the holder was killed, niwa destroy gave %+v", r)
	}
	if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
		t.Errorf("niwa destroy left the instance: %v", err)
	}
}

// The watcher a real niwa resume starts is gone once the fixture is: the test
// keeps the watcher's lock file open, and the lock is free afterwards.
func TestTheWatcherAResumeStartsEndsWithTheFixture(t *testing.T) {
	var lock *os.File
	t.Run("the resume", func(t *testing.T) {
		p := judged(t)
		s := p.w.AddWorker(t)
		_, release := p.w.StayOnLaunch(t, s)
		release() // so the launch ends at once
		r := run(t, p.w.Root, niwaEnv(p.w), p.niwa, "resume", s.ID)
		if r.exit != 0 {
			t.Fatalf("niwa resume gave %+v", r)
		}
		path := hostdir.ObserverLockPath(p.w.Home)
		for range 600 {
			held, _, err := filelock.ProbeFileLock(path)
			must(t, err)
			if held {
				lock, err = os.Open(path)
				must(t, err)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("niwa resume started no session watcher: %+v", r)
	})
	if lock == nil {
		return
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Errorf("the watcher outlived the fixture: %v", err)
	}
}

// recordPrograms puts a wrapper in front of every program on w's PATH that
// notes its name and arguments and then runs it. The function it returns gives
// the notes so far.
func recordPrograms(t *testing.T, w *fixturews.Workspace) func() []string {
	t.Helper()
	base := filepath.Dir(w.Home)
	bin, real, log := filepath.Join(base, "bin"), filepath.Join(base, "real"), filepath.Join(base, "programs.log")
	must(t, os.Rename(bin, real))
	must(t, os.Mkdir(bin, 0o755))
	for _, dir := range []string{real, "/usr/bin", "/bin"} {
		entries, err := os.ReadDir(dir)
		must(t, err)
		for _, e := range entries {
			wrapper := filepath.Join(bin, e.Name())
			info, err := os.Stat(filepath.Join(dir, e.Name()))
			if _, there := os.Lstat(wrapper); there == nil || err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
				continue
			}
			body := fmt.Sprintf("#!/bin/sh\necho \"%s $*\" >> '%s'\nexec '%s' \"$@\"\n", e.Name(), log, filepath.Join(dir, e.Name()))
			must(t, os.WriteFile(wrapper, []byte(body), 0o755))
		}
	}
	return func() []string {
		data, err := os.ReadFile(log)
		if os.IsNotExist(err) {
			return nil
		}
		must(t, err)
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

// changing is what differs between two runs of one read: process ids, the
// names of temporary files, and the lock file, whose name is a hash of a path
// that holds the fixture's own temporary directory.
var changing = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`i-[0-9a-f]{32}\.lock`), "i-<path>.lock"},
	{regexp.MustCompile(`w-[0-9a-f]{32}`), "w-<path>"},
	{regexp.MustCompile(`scratch/[0-9a-f]{16}`), "scratch/<random>"},
	{regexp.MustCompile(`\b\d{4,}\b`), "<n>"},
}

func steady(s string, w *fixturews.Workspace) string {
	s = strings.ReplaceAll(s, filepath.Dir(w.Root), "<base>")
	for _, c := range changing {
		s = c.re.ReplaceAllString(s, c.with)
	}
	return s
}

// tree is every file and directory under w's workspaces and home, with its
// mode, its modification time and what it holds.
func tree(t *testing.T, w *fixturews.Workspace) map[string]string {
	t.Helper()
	held := map[string]string{}
	for _, dir := range []string{w.Home, w.Root, w.Other} {
		must(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			entry := info.Mode().String()
			if info.Mode().IsRegular() {
				entry += info.ModTime().String() + string(contents(t, path))
			}
			held[path] = entry
			return nil
		}))
	}
	return held
}

// changes is each path that differs between two trees, and how.
func changes(before, after map[string]string, w *fixturews.Workspace) []string {
	var found []string
	for path := range maps.Keys(after) {
		if old, there := before[path]; !there {
			found = append(found, "created "+path)
		} else if old != after[path] {
			found = append(found, "changed "+path)
		}
	}
	for path := range maps.Keys(before) {
		if _, there := after[path]; !there {
			found = append(found, "removed "+path)
		}
	}
	for i := range found {
		found[i] = steady(found[i], w)
	}
	slices.Sort(found)
	return found
}

// The library's verdict starts the programs the command starts, with the same
// arguments, and leaves the same files.
func TestOutsideProgramVerdictDoesWhatTheCommandDoes(t *testing.T) {
	type record struct{ programs, files []string }
	read := func(ask func(*testing.T, pair) result) record {
		p := judged(t)
		p.w.AddRepository(t, p.w.Stopped)
		log := recordPrograms(t, p.w)
		// The over command tries the instance's lock itself.
		p.w.SetOver(t, fmt.Sprintf(`'%s' -lock "$NIWA_REMOVE_PATH" -holder over-command 2>/dev/null; echo "over command: lock attempt exited $?" >> '%s'; exit 0`,
			p.outside, filepath.Join(filepath.Dir(p.w.Home), "programs.log")))
		before := tree(t, p.w)
		if r := ask(t, p); r.exit != 0 || !strings.Contains(r.stdout, `"answer": "over"`) {
			t.Fatalf("the read gave %+v, want an over answer in it", r)
		}
		rec := record{files: changes(before, tree(t, p.w), p.w)}
		for _, line := range log() {
			rec.programs = append(rec.programs, steady(line, p.w))
		}
		// Checks run beside each other, so their programs start in any order.
		slices.Sort(rec.programs)
		return rec
	}
	want := read(func(t *testing.T, p pair) result { return p.verdict(t, p.w.Stopped) })
	got := read(func(t *testing.T, p pair) result { return p.program(t, "-verdict", p.w.Stopped.Dir) })
	if !slices.Equal(got.programs, want.programs) {
		t.Errorf("the outside program started\n%s\n\nand the command\n%s", strings.Join(got.programs, "\n"), strings.Join(want.programs, "\n"))
	}
	if !slices.Equal(got.files, want.files) {
		t.Errorf("the outside program left\n%s\n\nand the command\n%s", strings.Join(got.files, "\n"), strings.Join(want.files, "\n"))
	}
	if !slices.Contains(want.programs, fmt.Sprintf("over command: lock attempt exited %d", exitHeld)) {
		t.Errorf("the over command didn't run, or its lock attempt wasn't refused:\n%s", strings.Join(want.programs, "\n"))
	}
	if !slices.ContainsFunc(want.programs, func(p string) bool { return strings.HasPrefix(p, "git ") }) {
		t.Errorf("no git call was recorded:\n%s", strings.Join(want.programs, "\n"))
	}
}

// The variables that make niwa's functional build run a command mean nothing
// to a program that uses the library, whatever tag it is built with.
func TestOutsideProgramAnswersNoTestHook(t *testing.T) {
	p := judged(t)
	tagged := filepath.Join(t.TempDir(), "tagged")
	_, err := prepared(t).Go(t.Context(), nil, "build", "-tags", "niwa_functional", "-o", tagged, ".")
	must(t, err)
	p.w.AddRepository(t, p.w.Stopped)
	planted := filepath.Join(t.TempDir(), "planted")
	hooks := []string{"NIWA_TEST_REMOVAL_PLANT_CMD=touch " + planted, "NIWA_TEST_REMOVAL_PLANT_AT=" + testhook.StageRule}

	got := run(t, p.w.Root, append(p.w.Env(), hooks...), tagged, "-verdict", p.w.Stopped.Dir)
	if _, err := os.Stat(planted); !os.IsNotExist(err) {
		t.Errorf("the outside program ran the planted command: %v", err)
	}
	if plain := p.program(t, "-verdict", p.w.Stopped.Dir); got.exit != 0 || got.stderr != "" {
		t.Errorf("the outside program gave %+v", got)
	} else {
		sameVerdict(t, got.stdout, plain.stdout)
	}
	run(t, p.w.Root, append(niwaEnv(p.w), hooks...), p.niwa, "reap", "--verdict-only", "--json", p.w.Stopped.Instance)
	if _, err := os.Stat(planted); err != nil {
		t.Errorf("niwa's functional build didn't run the planted command: %v", err)
	}
}

// What a child prints reaches the caller only cleaned.
func TestOutsideProgramCleansWhatAChildPrints(t *testing.T) {
	const token = "ghp_0123456789abcdefghijklmnopqrstuvwxyz"
	for name, configure := range map[string]func(*fixturews.Workspace){
		"over command": func(w *fixturews.Workspace) {
			w.SetOver(t, `printf '\033[31mchild says `+token+`\n' | tee /dev/stderr; exit 0`)
		},
		"pre-removal command": func(w *fixturews.Workspace) {
			w.Configure(t, fmt.Sprintf("[session.before_remove]\ncommand = %q\n", `printf '\033[31mchild says `+token+`\n' >&2; exit 1`))
		},
	} {
		p := judged(t)
		configure(p.w)
		got, fields, warnings := p.asked(t, "-verdict", p.w.Stopped.Dir)
		if !strings.Contains(got.stdout, "child says") {
			t.Fatalf("%s: the document doesn't hold what the child printed:\n%s", name, got.stdout)
		}
		for what, text := range map[string]string{"document": got.stdout, "fields": fields, "warnings": warnings} {
			if strings.Contains(text, token) || strings.Contains(text, "\x1b") || strings.Contains(text, `\u001b`) {
				t.Errorf("%s: the %s hold what the child printed as it was: %q", name, what, text)
			}
		}
		if !json.Valid([]byte(got.stdout)) {
			t.Errorf("%s: standard output holds more than the document:\n%s", name, got.stdout)
		}
	}
}
