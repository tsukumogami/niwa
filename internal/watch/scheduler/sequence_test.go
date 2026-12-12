package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

const userLines = "MAILTO=me\n# my own job\n*/10 * * * * /usr/bin/backup  --keep  \n"

func TestCronArmKeepsOtherLinesAndBacksUp(t *testing.T) {
	guardRealBinaries(t)
	spec := testSpec(t)
	ct := &fakeCrontab{content: userLines, exists: true}
	d := Cron{Runner: &fakeRunner{t: t, handler: ct.handle}}
	if err := d.Arm(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ct.content, userLines) {
		t.Errorf("lines outside the block changed:\n%s", ct.content)
	}
	if !strings.Contains(ct.content, CronBeginMarker(spec.ID)+"\n") || !strings.HasSuffix(ct.content, CronEndMarker(spec.ID)+"\n") {
		t.Errorf("no block:\n%s", ct.content)
	}
	bak := CrontabBackupPath(spec.Home, spec.Key)
	data, err := os.ReadFile(bak)
	if err != nil || string(data) != userLines {
		t.Errorf("crontab.bak = %q, %v", data, err)
	}
	if info, _ := os.Stat(bak); info.Mode().Perm() != 0o600 {
		t.Errorf("crontab.bak mode %o", info.Mode().Perm())
	}
	// Arming again replaces the block, not appends a second one.
	if err := d.Arm(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if strings.Count(ct.content, CronBeginMarker(spec.ID)) != 1 {
		t.Errorf("re-arm duplicated the block:\n%s", ct.content)
	}
	if err := d.Disarm(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if ct.content != userLines {
		t.Errorf("disarm left %q, want the user's lines byte for byte", ct.content)
	}
}

func TestCronNoCrontabIsEmpty(t *testing.T) {
	guardRealBinaries(t)
	spec := testSpec(t)
	ct := &fakeCrontab{}
	d := Cron{Runner: &fakeRunner{t: t, handler: ct.handle}}
	if err := d.Arm(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ct.content, CronBeginMarker(spec.ID)) {
		t.Errorf("crontab %q", ct.content)
	}
}

func TestCronListFailureChangesNothing(t *testing.T) {
	guardRealBinaries(t)
	spec := testSpec(t)
	ct := &fakeCrontab{content: userLines, exists: true, listFail: true}
	d := Cron{Runner: &fakeRunner{t: t, handler: ct.handle}}
	for _, op := range []func(context.Context, Spec) error{d.Arm, d.Disarm} {
		err := op(context.Background(), spec)
		if !errors.Is(err, ErrCrontabUnreadable) {
			t.Errorf("got %v, want ErrCrontabUnreadable", err)
		}
	}
	if ct.writes != 0 {
		t.Errorf("wrote the crontab %d times after a failed read", ct.writes)
	}
	if _, err := os.Stat(CrontabBackupPath(spec.Home, spec.Key)); err == nil {
		t.Error("saved a backup after a failed read")
	}
}

func TestCronRefusesBrokenMarkers(t *testing.T) {
	id := "myws-01234567"
	begin, end := CronBeginMarker(id), CronEndMarker(id)
	for _, content := range []string{
		userLines + begin + "\n* * * * * x\n",
		userLines + end + "\n",
		begin + "\n" + end + "\n" + begin + "\n" + end + "\n",
	} {
		if _, err := replaceBlock(content, id, ""); err == nil {
			t.Errorf("accepted %q", content)
		}
	}
	// Another schedule's block and a file with no final newline are kept.
	other := CronBeginMarker("other-89abcdef") + "\nx\n" + CronEndMarker("other-89abcdef") + "\n"
	got, err := replaceBlock(other+"tail", id, begin+"\n"+end+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if got != other+"tail\n"+begin+"\n"+end+"\n" {
		t.Errorf("got %q", got)
	}
}

func TestListCronBlocks(t *testing.T) {
	spec := testSpec(t)
	r, err := Cron{}.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	blocks := ListCronBlocks(userLines + r.CrontabBlock)
	if len(blocks) != 1 || blocks[0].ID != spec.ID || blocks[0].Key != spec.Key {
		t.Errorf("blocks %+v", blocks)
	}
}

// TestCronLogStaysPrivate runs the crontab line's log-creating step under a
// wide umask after a rotation moved watch.log away: the new log is 0600.
func TestCronLogStaysPrivate(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	spec := testSpec(t)
	root := t.TempDir()
	if err := EnsureLog(spec.Home, spec.Key); err != nil {
		t.Fatal(err)
	}
	log := LogPath(spec.Home, spec.Key)
	if info, _ := os.Stat(log); info.Mode().Perm() != 0o600 {
		t.Fatalf("install's log mode %o", info.Mode().Perm())
	}
	if err := os.WriteFile(log, make([]byte, watch.WatchLogMax+1), 0o600); err != nil {
		t.Fatal(err)
	}
	// RotateWatchLog keys on the root; place the log where it looks.
	wlog := watch.WatchLogPath(spec.Home, root)
	if err := os.MkdirAll(filepath.Dir(wlog), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(log, wlog); err != nil {
		t.Fatal(err)
	}
	if rotated, err := watch.RotateWatchLog(spec.Home, root); err != nil || !rotated {
		t.Fatalf("rotate: %v %v", rotated, err)
	}
	cmd := exec.Command("sh", "-c", "umask 022; (umask 077; : >> '"+wlog+"') && echo pass >> '"+wlog+"'")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	info, err := os.Stat(wlog)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("log after rotation: %v %v, want 0600", info.Mode().Perm(), err)
	}
	if !strings.Contains(cronCommand(Spec{Home: spec.Home, Key: spec.Key, Root: "/r", NiwaPath: "/n"}), "(umask 077; : >> '") {
		t.Error("the crontab line no longer creates the log at 0600")
	}
}

// fakeDriver records the sequence the installer and remover run.
type fakeDriver struct {
	name     watch.ScheduleDriver
	steps    []string
	onProve  func()
	failLoad error
}

func (d *fakeDriver) Name() watch.ScheduleDriver                 { return d.name }
func (d *fakeDriver) Render(Spec) (Rendered, error)              { return Rendered{}, nil }
func (d *fakeDriver) State(context.Context, Spec) (State, error) { return State{}, nil }
func (d *fakeDriver) LogHint(Spec) string                        { return "" }
func (d *fakeDriver) Load(context.Context, Spec) error {
	d.steps = append(d.steps, "load")
	return d.failLoad
}
func (d *fakeDriver) Prove(context.Context, Spec) error {
	d.steps = append(d.steps, "prove")
	if d.onProve != nil {
		d.onProve()
	}
	return nil
}
func (d *fakeDriver) Arm(context.Context, Spec) error {
	d.steps = append(d.steps, "arm")
	return nil
}
func (d *fakeDriver) Disarm(context.Context, Spec) error {
	d.steps = append(d.steps, "disarm")
	return nil
}
func (d *fakeDriver) Unload(context.Context, Spec) error {
	d.steps = append(d.steps, "unload")
	return nil
}

func plantRecordFiles(t *testing.T, spec Spec) {
	t.Helper()
	if err := ensureKeyDir(spec.Home, spec.Key); err != nil {
		t.Fatal(err)
	}
	for _, p := range RecordFiles(spec.Home, spec.Key) {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInstallerOutcomes(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name      string
		status    *watch.PassStatus
		verdict   Verdict
		wantErr   bool
		wantSteps string
	}{
		{"ok", &watch.PassStatus{LastStart: start, Outcome: watch.OutcomeOK}, VerdictOK, false, "load prove arm"},
		{"waiting", &watch.PassStatus{LastStart: start.Add(time.Second), Outcome: watch.OutcomeWaiting}, VerdictWaiting, false, "load prove arm"},
		{"failed", &watch.PassStatus{LastStart: start, Outcome: watch.OutcomeFailed, Error: "preflight: gh moved"}, VerdictFailed, true, "load prove unload"},
		{"stale record", &watch.PassStatus{LastStart: start.Add(-time.Second), Outcome: watch.OutcomeFailed}, VerdictNone, false, "load prove arm"},
		{"none", nil, VerdictNone, false, "load prove arm"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec := testSpec(t)
			plantRecordFiles(t, spec)
			clock := &fakeClock{now: start}
			d := &fakeDriver{name: watch.DriverCron}
			in := Installer{Driver: d, Clock: clock, ReadStatus: func() (*watch.PassStatus, error) { return c.status, nil }}
			res, err := in.Install(context.Background(), spec)
			if (err != nil) != c.wantErr {
				t.Fatalf("err %v", err)
			}
			if res.Verdict != c.verdict {
				t.Errorf("verdict %s, want %s", res.Verdict, c.verdict)
			}
			if got := strings.Join(d.steps, " "); got != c.wantSteps {
				t.Errorf("steps %q, want %q", got, c.wantSteps)
			}
			if c.verdict == VerdictNone && clock.now.Sub(start) < ProofWait {
				t.Errorf("gave up after %s", clock.now.Sub(start))
			}
			_, statErr := os.Stat(RecordFiles(spec.Home, spec.Key)[0])
			if c.wantErr != os.IsNotExist(statErr) {
				t.Errorf("record present after %s: %v", c.name, statErr)
			}
			if c.wantErr && !strings.Contains(err.Error(), "gh moved") {
				t.Errorf("error %q doesn't carry the pass's error", err)
			}
		})
	}
}

// TestInstallRollbackSystemd fails a proof on the systemd driver: the units,
// the record and the record files are gone, and daemon-reload ran.
func TestInstallRollbackSystemd(t *testing.T) {
	guardRealBinaries(t)
	spec := testSpec(t)
	plantRecordFiles(t, spec)
	r := &fakeRunner{t: t, handler: func(Command) (Result, error) { return Result{}, nil }}
	start := time.Now()
	in := Installer{
		Driver: Systemd{Runner: r},
		Clock:  &fakeClock{now: start},
		ReadStatus: func() (*watch.PassStatus, error) {
			return &watch.PassStatus{LastStart: start, Outcome: watch.OutcomeFailed}, nil
		},
	}
	if _, err := in.Install(context.Background(), spec); err == nil {
		t.Fatal("a failed proof installed")
	}
	for _, p := range append(RecordFiles(spec.Home, spec.Key), SystemdServicePath(spec.Home, spec.ID), SystemdTimerPath(spec.Home, spec.ID)) {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind", p)
		}
	}
	got := strings.Join(r.lines(), "\n")
	for _, want := range []string{
		"systemctl --user daemon-reload",
		"systemctl --user start --no-block niwa-watch-myws-01234567.service",
		"systemctl --user disable --now niwa-watch-myws-01234567.timer",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("ran:\n%s\nwant %s", got, want)
		}
	}
	if strings.Contains(got, "enable --now") {
		t.Error("armed after a failed proof")
	}
}

// TestInstallRollbackCron fails a proof on cron: the crontab is as it was
// and the record files are gone.
func TestInstallRollbackCron(t *testing.T) {
	guardRealBinaries(t)
	spec := testSpec(t)
	plantRecordFiles(t, spec)
	ct := &fakeCrontab{content: userLines, exists: true}
	r := &fakeRunner{t: t, handler: ct.handle}
	start := time.Now()
	in := Installer{
		Driver: Cron{Runner: r},
		Clock:  &fakeClock{now: start},
		ReadStatus: func() (*watch.PassStatus, error) {
			return &watch.PassStatus{LastStart: start, Outcome: watch.OutcomeFailed}, nil
		},
	}
	if _, err := in.Install(context.Background(), spec); err == nil {
		t.Fatal("a failed proof installed")
	}
	if ct.content != userLines || ct.writes != 0 {
		t.Errorf("crontab %q after %d writes", ct.content, ct.writes)
	}
	if len(r.started) != 1 || r.started[0].Name != "env" || r.started[0].Args[0] != "-i" {
		t.Errorf("proof ran %+v", r.started)
	}
	for _, p := range RecordFiles(spec.Home, spec.Key) {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind", p)
		}
	}
}

func TestRemoverSequenceAndSymlink(t *testing.T) {
	spec := testSpec(t)
	plantRecordFiles(t, spec)
	bak := CrontabBackupPath(spec.Home, spec.Key)
	if err := os.WriteFile(bak, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A symlink planted in place of watch.log points at a file outside.
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := LogPath(spec.Home, spec.Key)
	os.Remove(logPath)
	if err := os.Symlink(victim, logPath); err != nil {
		t.Fatal(err)
	}
	d := &fakeDriver{name: watch.DriverCron}
	var order []string
	rm := Remover{Driver: d, Clock: &fakeClock{}, Lock: func() (func(), error) {
		order = append(order, "lock after "+strings.Join(d.steps, ","))
		return func() { order = append(order, "release") }, nil
	}}
	err := rm.Remove(context.Background(), spec)
	var nr *NotRegularError
	if !errors.As(err, &nr) || nr.Path != logPath {
		t.Errorf("err %v, want the symlink left alone", err)
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Error("followed the symlink")
	}
	if _, err := os.Lstat(logPath); err != nil {
		t.Error("deleted the symlink")
	}
	if strings.Join(d.steps, " ") != "disarm unload" || order[0] != "lock after disarm" || order[1] != "release" {
		t.Errorf("steps %v, lock %v", d.steps, order)
	}
	if _, err := os.Stat(bak); err != nil {
		t.Error("removed crontab.bak")
	}
	if _, err := os.Stat(RecordFiles(spec.Home, spec.Key)[0]); !os.IsNotExist(err) {
		t.Error("kept the record")
	}
}

func TestRemoverLockTimeout(t *testing.T) {
	spec := testSpec(t)
	plantRecordFiles(t, spec)
	home := t.TempDir()
	root := "/work/ws"
	release, err := watch.TakePassLock(home, root, 4242, time.Now())
	if err != nil {
		t.Skipf("no pass lock here: %v", err)
	}
	defer release()
	// Another process holds the lock in real use; a second fd lock in this
	// process fails the same way on flock, so the wait times out.
	d := &fakeDriver{name: watch.DriverCron}
	clock := &fakeClock{now: time.Now()}
	rm := Remover{Driver: d, Clock: clock, Lock: KeyLocker(home, KeyFor(root), time.Now)}
	err = rm.Remove(context.Background(), spec)
	var lt *LockTimeoutError
	if !errors.As(err, &lt) {
		t.Fatalf("err %v, want a lock timeout", err)
	}
	if !strings.Contains(lt.Holder, "4242") {
		t.Errorf("holder %q doesn't name the running pass", lt.Holder)
	}
	if strings.Join(d.steps, " ") != "disarm" {
		t.Errorf("steps %v, want only the disarm", d.steps)
	}
	if _, err := os.Stat(RecordFiles(spec.Home, spec.Key)[0]); err != nil {
		t.Error("removed the record without the lock")
	}
	if clock.now.Sub(time.Now()) < LockWait-time.Second {
		t.Errorf("waited only %s", clock.now.Sub(time.Now()))
	}
}

func TestSystemdRemoveRunsDaemonReload(t *testing.T) {
	guardRealBinaries(t)
	spec := testSpec(t)
	r := &fakeRunner{t: t, handler: func(Command) (Result, error) { return Result{}, nil }}
	d := Systemd{Runner: r}
	if err := d.Load(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{SystemdServicePath(spec.Home, spec.ID), SystemdTimerPath(spec.Home, spec.ID)} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("%s: %v", p, err)
		}
	}
	r.calls = nil
	rm := Remover{Driver: d, Clock: &fakeClock{}}
	if err := rm.Remove(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	got := r.lines()
	if got[0] != "systemctl --user disable --now niwa-watch-myws-01234567.timer" || got[len(got)-1] != "systemctl --user daemon-reload" {
		t.Errorf("ran %v", got)
	}
	for _, l := range got {
		if strings.Contains(l, ".service") {
			t.Errorf("remove touched the service: %s", l)
		}
	}
}
