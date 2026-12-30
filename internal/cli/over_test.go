package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removal/removaltest"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const overSessionID = "55555555-5555-5555-5555-555555555555"

// overFixture is a workspace root with one instance whose instance.json
// records a creation time, a home of its own for the ledger, and a jobs
// directory.
type overFixture struct {
	root, home, jobsDir, inst string
	ledger                    removal.LedgerStore
}

func newOverFixture(t *testing.T) overFixture {
	t.Helper()
	base := canonicalTempDir(t)
	f := overFixture{
		root:    filepath.Join(base, "ws"),
		home:    filepath.Join(base, "home"),
		jobsDir: filepath.Join(base, "jobs"),
	}
	for _, d := range []string{f.home, f.jobsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	makeSessionsDir(t, f.jobsDir)
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"test-ws\"\n")
	f.inst = f.makeInstance(t, "test-ws-over")
	f.ledger = removal.NewLedgerStore(f.home, f.root)
	t.Setenv("HOME", f.home)
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return f.home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })
	prevWait := removalpass.OverKillWait
	removalpass.OverKillWait = 300 * time.Millisecond
	t.Cleanup(func() { removalpass.OverKillWait = prevWait })
	return f
}

func (f overFixture) makeInstance(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(f.root, name)
	state := &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion,
		InstanceName:  name,
		Root:          dir,
		Created:       time.Now().Add(-time.Hour).UTC(),
		Repos:         map[string]workspace.RepoState{},
	}
	if err := workspace.SaveState(dir, state); err != nil {
		t.Fatal(err)
	}
	return dir
}

// seam is an over seam for command with a fixed branch reading.
func (f overFixture) seam(command string) *removalpass.OverSeam {
	return &removalpass.OverSeam{
		WorkspaceRoot: f.root,
		Cfg:           config.SessionOverConfig{Command: command, Timeout: "5s"},
		Ledger:        f.ledger,
		Branches: func(context.Context, string) ([]removal.BasisBranch, error) {
			return []removal.BasisBranch{{Repo: "tools/app", Name: "main", Head: strings.Repeat("c", 40)}}, nil
		},
		Version: "test",
	}
}

func (f overFixture) markPath() string { return filepath.Join(f.inst, ".niwa", removal.MarkName) }

func (f overFixture) mark() removal.MarkState {
	return removal.ReadMark(f.ledger, f.inst, time.Now().Add(time.Minute), nil)
}

func (f overFixture) noMark(t *testing.T) {
	t.Helper()
	if _, err := os.Lstat(f.markPath()); !os.IsNotExist(err) {
		t.Errorf("a mark exists: %v", err)
	}
	l, err := f.ledger.Load(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Records[removal.MarkName]; ok {
		t.Error("the ledger has an entry for a mark")
	}
}

func TestOverSeam_ExitZeroWritesTheMarkAndItsEntry(t *testing.T) {
	f := newOverFixture(t)
	r := f.seam("echo all merged; exit 0").Act(context.Background(), f.inst, []string{overSessionID, "not an id"})
	if r.Answer != removalpass.OverYes || r.Exit != 0 || !r.MarkWritten || r.Reason != "all merged" {
		t.Fatalf("result = %+v", r)
	}
	st := f.mark()
	if st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q", st.Kind, st.Reason)
	}
	m := st.Mark
	if m.MarkedBy.Writer != removal.WriterOver || m.MarkedBy.Niwa != "test" || m.InstanceName != "test-ws-over" {
		t.Errorf("mark = %+v", m)
	}
	if len(m.Basis.Sessions) != 1 || m.Basis.Sessions[0] != overSessionID || len(m.Basis.Branches) != 1 {
		t.Errorf("basis = %+v", m.Basis)
	}
	if st.Entry == nil || st.Entry.Writer != removal.WriterOver {
		t.Errorf("entry = %+v", st.Entry)
	}
}

func TestOverSeam_ExitOneIsNotOverWithItsReason(t *testing.T) {
	f := newOverFixture(t)
	r := f.seam("echo first; echo 'pull request open'; echo; exit 1").Act(context.Background(), f.inst, nil)
	if r.Answer != removalpass.OverNo || r.Exit != 1 || r.Reason != "pull request open" || r.MarkWritten {
		t.Fatalf("result = %+v", r)
	}
	f.noMark(t)
}

func TestOverSeam_ReasonIsScrubbedAndCut(t *testing.T) {
	f := newOverFixture(t)
	r := f.seam(`printf 'x\033[31m%0300d\n' 0; exit 1`).Act(context.Background(), f.inst, nil)
	if len(r.Reason) > removalpass.MaxOverReasonChars || strings.ContainsRune(r.Reason, 0x1b) {
		t.Errorf("reason %q isn't scrubbed and cut", r.Reason)
	}
}

func TestOverSeam_OtherExitIsUnknown(t *testing.T) {
	f := newOverFixture(t)
	for _, tc := range []struct {
		command string
		exit    int
	}{{"exit 3", 3}, {"exit 2", 2}, {"kill -9 $$", -1}} {
		r := f.seam(tc.command).Act(context.Background(), f.inst, nil)
		if r.Answer != removalpass.OverUnknown || r.Exit != tc.exit || r.Note == "" || r.MarkWritten {
			t.Errorf("%s: result = %+v", tc.command, r)
		}
	}
	f.noMark(t)

	s := f.seam("exit 0")
	prev := removalpass.OnReapShell
	removalpass.OnReapShell = filepath.Join(t.TempDir(), "no-such-shell")
	t.Cleanup(func() { removalpass.OnReapShell = prev })
	r := s.Act(context.Background(), f.inst, nil)
	if r.Answer != removalpass.OverUnknown || !strings.Contains(r.Note, "could not start") {
		t.Errorf("a command that can't start: %+v", r)
	}
	f.noMark(t)
}

// selfMarkCommand writes a mark of its own, dated now, as a mark-writing
// over command would.
const selfMarkCommand = `printf '{"schema":"niwa.retire/v1","marked_at":"%s"}' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$NIWA_REMOVE_PATH/.niwa/retired.json"`

func TestOverSeam_ACommandsOwnMarkIsRemovedUnlessOver(t *testing.T) {
	f := newOverFixture(t)
	r := f.seam(selfMarkCommand+"; exit 1").Act(context.Background(), f.inst, nil)
	if r.Answer != removalpass.OverNo || !r.RemovedMark {
		t.Fatalf("result = %+v", r)
	}
	f.noMark(t)

	// An earlier mark is left: only one dated since the call began goes.
	writeTestFile(t, f.markPath(), `{"schema":"niwa.retire/v1","marked_at":"2020-01-01T00:00:00Z"}`)
	r = f.seam("exit 1").Act(context.Background(), f.inst, nil)
	if r.RemovedMark {
		t.Error("an earlier mark was removed")
	}
	if _, err := os.Lstat(f.markPath()); err != nil {
		t.Errorf("the earlier mark is gone: %v", err)
	}
	if st := f.mark(); st.Kind != removal.MarkNone {
		t.Errorf("a hand-written mark reads %s %q", st.Kind, st.Reason)
	}

	// Over overwrites a mark the command wrote with niwa's own.
	if err := os.Remove(f.markPath()); err != nil {
		t.Fatal(err)
	}
	r = f.seam(selfMarkCommand+"; exit 0").Act(context.Background(), f.inst, nil)
	if !r.MarkWritten {
		t.Fatalf("result = %+v", r)
	}
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Errorf("mark = %s %q", st.Kind, st.Reason)
	}
}

// pgidGone waits for the process group pgid to have no process left.
func pgidGone(pgid int) bool {
	for range 100 {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestOverSeam_DeadlineKillsTheGroupAndLeavesNoMark(t *testing.T) {
	f := newOverFixture(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	// The shell ignores SIGTERM, so only the SIGKILL that follows ends it,
	// and a background child is left for the group kill.
	command := fmt.Sprintf(`echo $$ > '%s'; %s; trap '' TERM; sleep 30 & sleep 30`, pidFile, selfMarkCommand)
	s := f.seam(command)
	s.Cfg.Timeout = "300ms"
	start := time.Now()
	r := s.Act(context.Background(), f.inst, nil)
	if r.Answer != removalpass.OverUnknown || !strings.Contains(r.Note, "timed out") {
		t.Fatalf("result = %+v", r)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the run took %s", took)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pgid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pgid <= 0 || !pgidGone(pgid) {
		t.Errorf("a process of group %d is still running", pgid)
	}
	f.noMark(t)
}

func TestOverSeam_DeadlineIsCappedByThePass(t *testing.T) {
	f := newOverFixture(t)
	s := f.seam("exit 0")
	s.Deadline = time.Now().Add(-time.Second)
	r := s.Act(context.Background(), f.inst, nil)
	if r.Answer != removalpass.OverUnknown || !r.AskedAt.IsZero() || !strings.Contains(r.Note, "time ran out") {
		t.Errorf("result = %+v", r)
	}
	f.noMark(t)
}

func TestOverSeam_FixedEnvironmentAndEmptyStdin(t *testing.T) {
	f := newOverFixture(t)
	dir := t.TempDir()
	envOut := filepath.Join(dir, "env.txt")
	cwdOut := filepath.Join(dir, "cwd.txt")
	stdinOut := filepath.Join(dir, "stdin.txt")
	t.Setenv("LISTED_MARK", "listed-fake")
	t.Setenv("UNRELATED_MARK", "unrelated-fake")
	t.Setenv("NIWA_VERSION", "9.9.9") // niwa's own version replaces it
	s := f.seam(fmt.Sprintf(`env > '%s'; pwd -P > '%s'; cat > '%s'; exit 1`, envOut, cwdOut, stdinOut))
	s.Cfg.Env = []string{"LISTED_MARK", "UNSET_LISTED_MARK"}
	other := "66666666-6666-6666-6666-666666666666"
	s.Act(context.Background(), f.inst, []string{overSessionID, other})

	data, err := os.ReadFile(envOut)
	if err != nil {
		t.Fatalf("the command did not run: %v", err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		got[k] = v
	}
	for _, shellOwn := range []string{"PWD", "SHLVL", "_", "OLDPWD"} {
		delete(got, shellOwn)
	}
	want := map[string]string{
		"PATH":             os.Getenv("PATH"),
		"HOME":             os.Getenv("HOME"),
		"NIWA_REMOVE_PATH": f.inst,
		"NIWA_SESSION_IDS": overSessionID + " " + other,
		"NIWA_VERSION":     enginebase.Version(),
		"LISTED_MARK":      "listed-fake",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
		delete(got, k)
	}
	if len(got) != 0 {
		t.Errorf("unexpected variables reached the command: %v", got)
	}
	cwd, _ := os.ReadFile(cwdOut)
	if strings.TrimSpace(string(cwd)) != f.root {
		t.Errorf("working directory = %q, want %q", strings.TrimSpace(string(cwd)), f.root)
	}
	if in, _ := os.ReadFile(stdinOut); len(in) != 0 {
		t.Errorf("stdin carried %q, want end of file", in)
	}
}

// The ask form returns the mark an over answer would write, and writes
// neither the mark nor its entry.
func TestOverSeam_AskWritesNothing(t *testing.T) {
	f := newOverFixture(t)
	r := f.seam(selfMarkCommand+"; exit 0").Ask(context.Background(), f.inst, []string{overSessionID})
	if r.Answer != removalpass.OverYes || r.Mark == nil || r.MarkWritten {
		t.Fatalf("result = %+v", r)
	}
	if r.Mark.Schema != removal.MarkSchema || r.Mark.MarkedBy.Writer != removal.WriterOver {
		t.Errorf("mark = %+v", r.Mark)
	}
	f.noMark(t)
}

// --- the pass's ask step ---

// overPass is an overFixture whose instance is a mapped ephemeral unit with
// a stopped Claude session and a workspace [session.over] command that logs
// each run and exits with the status in a file.
type overPass struct {
	overFixture
	log, status string
}

func newOverPass(t *testing.T, state, tempo string) overPass {
	t.Helper()
	f := overPass{overFixture: newOverFixture(t)}
	dir := t.TempDir()
	f.log = filepath.Join(dir, "over.log")
	f.status = filepath.Join(dir, "status")
	f.setStatus(t, 1)
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile), fmt.Sprintf(
		"[workspace]\nname = \"test-ws\"\n\n[session.over]\ncommand = %q\n",
		fmt.Sprintf(`echo "$NIWA_REMOVE_PATH" >> '%s'; echo not yet; exit "$(cat '%s')"`, f.log, f.status)))
	mapEphemeral(t, f.root, overSessionID, f.inst, true)
	writeTestFile(t, filepath.Join(f.jobsDir, overSessionID, "state.json"),
		fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":%q,"tempo":%q}`, overSessionID, state, tempo))
	stubDestroyAll(t)
	captureReapStderr(t)
	return f
}

func (f overPass) setStatus(t *testing.T, code int) {
	t.Helper()
	writeTestFile(t, f.status, strconv.Itoa(code))
}

func (f overPass) asked() int {
	b, err := os.ReadFile(f.log)
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\n")
}

func (f overPass) run(t *testing.T) removalpass.PassResult {
	t.Helper()
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestPassOver_AsksAStoppedUnmarkedUnitAndMarksItOnOver(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	f.setStatus(t, 0)
	res := f.run(t)
	if f.asked() != 1 || len(res.Over) != 1 {
		t.Fatalf("asked %d times, results %+v", f.asked(), res.Over)
	}
	o := res.Over[0]
	if !o.Asked || o.Answer != "over" || o.Exit != 0 || o.Mark != removal.MarkValid || o.AskedAt.IsZero() {
		t.Errorf("result = %+v", o)
	}
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Errorf("mark = %s %q", st.Kind, st.Reason)
	}
	// The marked unit is still kept as today: nothing is removed.
	if res.Reaped != 0 {
		t.Errorf("reaped %d", res.Reaped)
	}
	if _, err := os.Lstat(f.inst); err != nil {
		t.Errorf("the instance is gone: %v", err)
	}

	// A unit with a valid mark is never asked again.
	res = f.run(t)
	if f.asked() != 1 {
		t.Errorf("a validly marked unit was asked again (%d runs)", f.asked())
	}
	if len(res.Over) != 1 || res.Over[0].Asked || res.Over[0].Mark != removal.MarkValid {
		t.Errorf("second pass = %+v", res.Over)
	}
}

func TestPassOver_AsksAgainAfterNotOver(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	res := f.run(t)
	if len(res.Over) != 1 || res.Over[0].Answer != "not_over" || res.Over[0].Reason != "not yet" || res.Over[0].Exit != 1 {
		t.Fatalf("results %+v", res.Over)
	}
	f.run(t)
	if f.asked() != 2 {
		t.Errorf("asked %d times over two passes, want 2", f.asked())
	}
	f.noMark(t)
}

// A mark deleted by hand leaves the unit unmarked, and it is asked again.
func TestPassOver_ARemovedMarkIsAskedAgain(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	f.setStatus(t, 0)
	f.run(t)
	if err := os.Remove(f.markPath()); err != nil {
		t.Fatal(err)
	}
	f.setStatus(t, 1)
	res := f.run(t)
	if f.asked() != 2 || len(res.Over) != 1 || !res.Over[0].Asked {
		t.Errorf("asked %d times, results %+v", f.asked(), res.Over)
	}
}

// Activity in the session after the mark voids it, and the unit is asked
// again; the voided file stays until the next answer.
func TestPassOver_ActivityAfterTheMarkVoidsIt(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	f.setStatus(t, 0)
	f.run(t)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(f.jobsDir, overSessionID, "state.json"), later, later); err != nil {
		t.Fatal(err)
	}
	f.setStatus(t, 3)
	res := f.run(t)
	if f.asked() != 2 || len(res.Over) != 1 {
		t.Fatalf("asked %d, results %+v", f.asked(), res.Over)
	}
	o := res.Over[0]
	if !o.Asked || o.Answer != "unknown" || o.Mark != removal.MarkVoided || !strings.Contains(o.VoidedReason, "mark voided") {
		t.Errorf("result = %+v", o)
	}
	if _, err := os.Lstat(f.markPath()); err != nil {
		t.Errorf("the voided mark was removed: %v", err)
	}
}

func TestPassOver_SkipsADispatchRetainHeldUnit(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	f.setStatus(t, 0)
	writeTestFile(t, filepath.Join(f.inst, removal.DispatchRetainMarker), "keep it\n")
	res := f.run(t)
	if f.asked() != 0 {
		t.Errorf("a held unit was asked")
	}
	if len(res.Over) != 1 || res.Over[0].Asked || !strings.Contains(res.Over[0].Skipped, removal.DispatchRetainMarker) {
		t.Errorf("results %+v", res.Over)
	}
	f.noMark(t)
}

// A held instance lock asks nothing and removes no mark.
func TestPassOver_HeldInstanceLockAsksNothing(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	f.setStatus(t, 0)
	planted := `{"schema":"niwa.retire/v1","marked_at":"` + time.Now().UTC().Add(time.Second).Format(time.RFC3339) + `"}`
	writeTestFile(t, f.markPath(), planted)
	prev := instancelock.TryFunc
	instancelock.TryFunc = func(string, string) (func(), error) { return nil, workspace.ErrLockHeld }
	t.Cleanup(func() { instancelock.TryFunc = prev })

	res := f.run(t)
	if f.asked() != 0 {
		t.Errorf("asked under a held lock")
	}
	if len(res.Over) != 1 || res.Over[0].Asked || !strings.Contains(res.Over[0].Skipped, "another command or program") {
		t.Errorf("results %+v", res.Over)
	}
	if b, err := os.ReadFile(f.markPath()); err != nil || string(b) != planted {
		t.Errorf("the mark was touched: %q %v", b, err)
	}
}

// A working session, or one whose job entry is gone, is not a stopped unit;
// and with no [session.over] nothing is asked at all.
func TestPassOver_AsksOnlyStoppedUnitsAndOnlyWhenConfigured(t *testing.T) {
	for _, tc := range []struct{ state, tempo string }{{"working", "idle"}, {"done", "active"}} {
		t.Run(tc.state+"/"+tc.tempo, func(t *testing.T) {
			f := newOverPass(t, tc.state, tc.tempo)
			if res := f.run(t); len(res.Over) != 0 || f.asked() != 0 {
				t.Errorf("asked %d, results %+v", f.asked(), res.Over)
			}
		})
	}
	// With no command nothing is asked; the stopped unit is still read and
	// recorded, its answer no command.
	t.Run("not configured", func(t *testing.T) {
		f := newOverPass(t, "done", "idle")
		writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"test-ws\"\n")
		res := f.run(t)
		if f.asked() != 0 || len(res.Over) != 1 || res.Over[0].Asked || res.Over[0].Answer != removalpass.OverAnswerNoCommand {
			t.Errorf("asked %d, results %+v", f.asked(), res.Over)
		}
		f.noMark(t)
	})
}

func TestSelectStoppedUnits(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	units, err := removalpass.SelectStoppedUnits(f.root, f.jobsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 1 || units[0].InstancePath != f.inst || units[0].SessionID != overSessionID ||
		len(units[0].Sessions) != 1 || units[0].LastActivity.IsZero() {
		t.Fatalf("units = %+v", units)
	}
	// A non-ephemeral mapping is never a stopped unit.
	mapEphemeral(t, f.root, overSessionID, f.inst, false)
	if units, _ := removalpass.SelectStoppedUnits(f.root, f.jobsDir); len(units) != 0 {
		t.Errorf("a non-ephemeral instance was selected: %+v", units)
	}
}

// The ledger goes with an instance the pass removes.
func TestPass_ReapRemovesTheInstancesLedger(t *testing.T) {
	f := newPassFixture(t)
	home := canonicalTempDir(t)
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })
	ledger := removal.NewLedgerStore(home, f.root)
	st, err := workspace.LoadState(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	st.Created = time.Now().UTC()
	if err := workspace.SaveState(f.inst, st); err != nil {
		t.Fatal(err)
	}
	if err := ledger.WriteRecord(f.inst, "unit.json", []byte("{}"), removal.WriterPass, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Only the entry matters here: the record itself would be a file the
	// outside check keeps.
	if err := os.Remove(filepath.Join(f.inst, ".niwa", "unit.json")); err != nil {
		t.Fatal(err)
	}
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil || res.Reaped != 1 {
		t.Fatalf("reaped %d, %v\n%s", res.Reaped, err, f.stderr.String())
	}
	l, err := ledger.Load(f.inst)
	if err == nil && len(l.Records) != 0 {
		t.Errorf("the reaped instance's ledger survived: %+v", l)
	}
	if _, err := os.Lstat(filepath.Join(ledger.Dir, filepath.Base(f.inst)+".json")); !os.IsNotExist(err) {
		t.Errorf("ledger file survived: %v", err)
	}
}

// An over answer for an instance holding a .git entry in another letter case
// writes no mark: the clone there isn't read, so the mark's basis can't be
// told. The note is the entry's own reason, with nothing about retire.
func TestPassOver_AGitEntryInAnotherCaseGetsNoMark(t *testing.T) {
	f := newOverPass(t, "done", "idle")
	f.setStatus(t, 0)
	clone := filepath.Join(f.inst, "tools", "app")
	passGit(t, f.root, "init", "-q", "-b", "main", clone)
	removaltest.RespellGit(t, clone)

	res := f.run(t)
	if f.asked() != 1 || len(res.Over) != 1 {
		t.Fatalf("asked %d times, results %+v", f.asked(), res.Over)
	}
	o := res.Over[0]
	want := "the branches could not be read: git entry not spelled .git: tools/app/.GIT (rename it to .git, or remove it if it isn't a repository)"
	if !o.Asked || o.Answer != "over" || o.Mark != removal.MarkNone || o.Note != want {
		t.Errorf("result = %+v; want it over with no mark and the note %q", o, want)
	}
	f.noMark(t)
	// niwa list's line for the unit names the entry too.
	rec := removalpass.BuildUnitRecord(removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Over: &o}, nil, time.Time{}, nil, time.Now())
	lines := unitStateLines(removal.UnitRead{Kind: removal.UnitValid, Record: &rec}, time.Now())
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "over, but not marked: "+want) {
		t.Errorf("list lines = %q; want one ending in the note", lines)
	}
}
