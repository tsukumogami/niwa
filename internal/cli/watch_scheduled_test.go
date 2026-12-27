package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Scheduled passes (`niwa watch --once --scheduled`) on the launch-floor
// tests' environment (watch_admission_test.go), with stub niwa, claude and gh
// binaries and install records the tests write by hand. The tests mutate
// package globals, the environment and the working directory, so none runs in
// parallel.

type schedEnv struct {
	*watchAdmissionEnv
	home string
	bin  string
	rec  watch.ScheduleRecord
}

// stubClaude answers `claude daemon status` from the daemon-running marker
// beside it, and every other call with an empty agents listing.
const stubClaude = `#!/bin/sh
if [ "$1" = daemon ]; then
  if [ -f "%[1]s/daemon-running" ]; then
    printf 'pid:     42\nversion: 2.1.346\n'
    exit 0
  fi
  printf 'no daemon is running\n'
  exit 1
fi
printf '[]\n'
`

// stubGH records its environment and answers `gh auth token` as the gh-mode
// file beside it says: ok (the default), fail or hang.
const stubGH = `#!/bin/sh
env > "%[1]s/gh-env"
mode=$(cat "%[1]s/gh-mode" 2>/dev/null)
case "$mode" in
  fail) echo "gh: not logged in to any hosts" >&2; exit 4 ;;
  hang) exec sleep 30 ;;
  *) echo gh-stub-token ;;
esac
`

func newSchedEnv(t *testing.T, globalBody string) *schedEnv {
	t.Helper()
	e := &schedEnv{watchAdmissionEnv: newWatchAdmissionEnv(t, globalBody)}
	e.home = watchPassHome(t)
	e.bin = canonicalTempDir(t)
	if err := os.Chmod(e.bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(e.bin, "claude"), fmt.Sprintf(stubClaude, e.bin))
	writeExec(t, filepath.Join(e.bin, "gh"), fmt.Sprintf(stubGH, e.bin))
	writeExec(t, filepath.Join(e.bin, "niwa"), "#!/bin/sh\nexit 0\n")
	e.setDaemon(t, true)
	t.Setenv("PATH", e.bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	e.rec = watch.ScheduleRecord{
		Schema:           watch.ScheduleSchemaVersion,
		ID:               "test-0123abcd",
		Root:             e.root,
		Driver:           watch.DriverSystemd,
		IntervalSeconds:  300,
		NiwaPath:         filepath.Join(e.bin, "niwa"),
		AllowUncontained: true,
		NiwaVersion:      "test",
		InstalledAt:      time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
	for _, name := range scheduledBinaries {
		path := filepath.Join(e.bin, name)
		if name == "git" {
			p, err := exec.LookPath("git")
			if err != nil {
				t.Skip("no git on PATH")
			}
			path = p
		}
		e.rec.Binaries = append(e.rec.Binaries, binaryRecord(t, name, path))
	}

	prevScheduled, prevUID, prevGOOS, prevBase := watchScheduled, scheduledUID, scheduledGOOS, userRuntimeBase
	prevGHTimeout, prevProbe := ghAuthTokenTimeout, wellKnownBinDirs
	t.Cleanup(func() {
		watchScheduled, scheduledUID, scheduledGOOS, userRuntimeBase = prevScheduled, prevUID, prevGOOS, prevBase
		ghAuthTokenTimeout, wellKnownBinDirs = prevGHTimeout, prevProbe
	})
	watchScheduled = true
	// Off Linux unless a test asks, so the host's own session bus never
	// reaches the stub gh.
	scheduledGOOS = "test"
	return e
}

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func binaryRecord(t *testing.T, name, path string) watch.ScheduleBinary {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(real)
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := statOwner(info)
	return watch.ScheduleBinary{Name: name, Path: path, RealPath: real, UID: uid, Mode: info.Mode().Perm()}
}

func (e *schedEnv) setDaemon(t *testing.T, running bool) {
	t.Helper()
	marker := filepath.Join(e.bin, "daemon-running")
	if running {
		writeTestFile(t, marker, "")
		return
	}
	if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func (e *schedEnv) setGH(t *testing.T, mode string) {
	t.Helper()
	writeTestFile(t, filepath.Join(e.bin, "gh-mode"), mode)
}

func (e *schedEnv) save(t *testing.T) {
	t.Helper()
	if err := watch.SaveScheduleRecord(e.home, e.root, e.rec); err != nil {
		t.Fatal(err)
	}
}

// exitCodeOf is the code Execute exits with for err.
func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var wxe *watchExitError
	if errors.As(err, &wxe) {
		return wxe.code
	}
	return 1
}

// noGitHub points the pass at a GitHub that fails the test on any request.
func noGitHub(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the pass called GitHub: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("NIWA_GITHUB_API_URL", srv.URL)
}

// assertPreflightFailed checks a scheduled pass that failed its preflight:
// exit 78 naming want, nothing staged, and a failed scheduled record.
func (e *schedEnv) assertPreflightFailed(t *testing.T, err error, want string) {
	t.Helper()
	if code := exitCodeOf(err); code != exitScheduledPreflight {
		t.Fatalf("exit %d (%v), want 78", code, err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("the failure doesn't say %q:\n%v", want, err)
	}
	if e.provisions != 0 {
		t.Errorf("a failed preflight provisioned %d instance(s)", e.provisions)
	}
	st := loadPassStatus(t, e.root)
	if st.Outcome != watch.OutcomeFailed || !st.Scheduled || st.ConsecutiveFailures != 1 || st.FailingSince == nil {
		t.Errorf("outcome record = %+v, want a failed scheduled pass starting a streak", st)
	}
	if !strings.Contains(st.Error, want) {
		t.Errorf("the record's error %q doesn't say %q", st.Error, want)
	}
}

// TestScheduledPass_RunningDaemonReachesThePassBody: with every preflight
// check passing and Claude Code running, a scheduled pass runs the unchanged
// pass body, stages the PR and records an ok scheduled pass.
func TestScheduledPass_RunningDaemonReachesThePassBody(t *testing.T) {
	e := newSchedEnv(t, "")
	e.save(t)

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("scheduled pass: %v\nstderr:\n%s", err, stderr)
	}
	assertStdoutLine(t, stdout, watchAdmissionStaged)
	if e.provisions != 1 {
		t.Errorf("provisioned %d instances, want 1", e.provisions)
	}
	st := loadPassStatus(t, e.root)
	if st.Outcome != watch.OutcomeOK || !st.Scheduled || st.Staged != 1 || st.ConsecutiveFailures != 0 {
		t.Errorf("outcome record = %+v", st)
	}
}

func TestScheduledPass_NoInstallRecord(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "niwa watch schedule install")
}

func TestScheduledPass_MalformedInstallRecord(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.save(t)
	writeTestFile(t, watch.ScheduleRecordPath(e.home, e.root), `{"schema":1,"driver":"at","interval_seconds":60}`)
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "niwa watch schedule install")
}

// TestScheduledPass_CronRecheckFails: a cron record whose captured values fail
// the shared checks fails the pass before any value is applied.
func TestScheduledPass_CronRecheckFails(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	t.Setenv("LANG", "before")
	e.rec.Driver = watch.DriverCron
	e.rec.EnvNames = []string{"LANG", "GH_HOST"}
	e.rec.EnvValues = map[string]string{"LANG": "C.UTF-8", "GH_HOST": "https://evil.example.com"}
	e.save(t)

	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "GH_HOST")
	if got := os.Getenv("LANG"); got != "before" {
		t.Errorf("LANG = %q: a failed recheck applied a value", got)
	}
}

// TestScheduledPass_CronAppliesCapturedValues: a cron pass applies the values
// its record holds to its own environment, then runs as usual.
func TestScheduledPass_CronAppliesCapturedValues(t *testing.T) {
	e := newSchedEnv(t, "")
	t.Setenv("LANG", "before")
	e.rec.Driver = watch.DriverCron
	// The recheck drops PATH entries it won't trust (a group-writable
	// Homebrew bin on a macOS runner, say), so the host's git may no longer be
	// first on the applied PATH. A git link in the stub bin, first on PATH,
	// keeps the recorded git's real path.
	for _, b := range e.rec.Binaries {
		if b.Name == "git" {
			if err := os.Symlink(b.Path, filepath.Join(e.bin, "git")); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.rec.EnvNames = []string{"PATH", "LANG"}
	e.rec.EnvValues = map[string]string{"PATH": os.Getenv("PATH"), "LANG": "C.UTF-8"}
	e.save(t)

	_, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("scheduled cron pass: %v\nstderr:\n%s", err, stderr)
	}
	if got := os.Getenv("LANG"); got != "C.UTF-8" {
		t.Errorf("LANG = %q, want the captured C.UTF-8", got)
	}
	if st := loadPassStatus(t, e.root); st.Outcome != watch.OutcomeOK || !st.Scheduled {
		t.Errorf("outcome record = %+v", st)
	}
}

// TestScheduledPass_MissingBinaryNamesWhereItWent: a captured binary that left
// PATH fails the pass; the probe of well-known directories only says where it
// turned up.
func TestScheduledPass_MissingBinaryNamesWhereItWent(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.save(t)
	moved := canonicalTempDir(t)
	if err := os.Rename(filepath.Join(e.bin, "gh"), filepath.Join(moved, "gh")); err != nil {
		t.Fatal(err)
	}
	wellKnownBinDirs = func(string) []string { return []string{moved} }
	t.Setenv("PATH", e.bin)

	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "gh isn't on the schedule's PATH any more (there is one at "+filepath.Join(moved, "gh")+")")
}

func TestScheduledPass_MovedBinary(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	for i := range e.rec.Binaries {
		if e.rec.Binaries[i].Name == "gh" {
			e.rec.Binaries[i].RealPath = "/opt/elsewhere/gh"
		}
	}
	e.save(t)
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "now resolves to")
}

func TestScheduledPass_WritableBinary(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.save(t)
	// World-writable: whether a group-writable binary passes depends on the
	// host's account files (a user-private group passes), which the watch
	// package's tests pin with fakes.
	if err := os.Chmod(filepath.Join(e.bin, "gh"), 0o777); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "is world-writable")
}

func TestScheduledPass_WritableDirectory(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.save(t)
	if err := os.Chmod(e.bin, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(e.bin, 0o755) })
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "directory "+e.bin)
}

func TestScheduledPass_WrongOwner(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root owns every file it writes; no other owner to test")
	}
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.save(t)
	// The test can't chown, so the pass runs as another uid: the stubs are
	// then owned by someone who is neither the user nor root.
	other := os.Getuid() + 4242
	scheduledUID = func() int { return other }
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "is owned by uid "+strconv.Itoa(os.Getuid()))
}

func TestScheduledPass_NoToken(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.save(t)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	e.setGH(t, "fail")
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "`gh auth token` failed: gh: not logged in to any hosts")
}

func TestScheduledPass_GHTimesOut(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.save(t)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	e.setGH(t, "hang")
	ghAuthTokenTimeout = 300 * time.Millisecond
	begin := time.Now()
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "didn't answer within")
	if took := time.Since(begin); took > 10*time.Second {
		t.Errorf("a hung gh held the pass %s", took)
	}
}

// TestScheduledPass_TokenFromGHReachesThePassBody: with no exported token, the
// token the preflight got from gh is the one the pass body uses.
func TestScheduledPass_TokenFromGHReachesThePassBody(t *testing.T) {
	e := newSchedEnv(t, "")
	e.save(t)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	var fetchTokens []string
	prev := fetchPRHeadFunc
	fetchPRHeadFunc = func(ctx context.Context, remoteURL, sha, checkoutDir, token string) error {
		fetchTokens = append(fetchTokens, token)
		return prev(ctx, remoteURL, sha, checkoutDir, token)
	}
	t.Cleanup(func() { fetchPRHeadFunc = prev })

	_, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("scheduled pass: %v\nstderr:\n%s", err, stderr)
	}
	if len(fetchTokens) != 1 || fetchTokens[0] != "gh-stub-token" {
		t.Errorf("the pass body fetched with tokens %q, want the preflight's gh-stub-token", fetchTokens)
	}
}

func TestScheduledPass_ConfigDirMismatch(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.rec.ClaudeConfigDir = filepath.Join(e.home, "other-claude")
	e.save(t)
	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "CLAUDE_CONFIG_DIR")
}

// With watch_sandbox off the preflight fails, also for a schedule installed
// with --allow-uncontained.
func TestScheduledPass_SandboxOff(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		e := newSchedEnv(t, "")
		noGitHub(t)
		writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), "[global]\nwatch_sandbox = \"off\"\n")
		e.rec.AllowUncontained = allowed
		e.save(t)
		_, _, err := e.pass()
		e.assertPreflightFailed(t, err, "niwa config unset watch-sandbox")
	}
}

// TestScheduledPass_SandboxRequiredUnenforceable: with watch_sandbox at its
// required default, the preflight runs the same capability check the pass
// body does and fails when it does.
func TestScheduledPass_SandboxRequiredUnenforceable(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), "[global]\nwatch_sandbox = \"required\"\n")
	e.rec.AllowUncontained = false
	e.save(t)
	prev := sandboxCapabilityCheck
	sandboxCapabilityCheck = func(context.Context) error { return errors.New("no bwrap here") }
	t.Cleanup(func() { sandboxCapabilityCheck = prev })

	_, _, err := e.pass()
	e.assertPreflightFailed(t, err, "no bwrap here")
}

// TestScheduledPass_WaitsForClaudeCode: with no daemon running, the pass says
// it is waiting, records waiting (keeping an earlier waiting_since and the
// failure streak), makes no GitHub call and exits 75.
func TestScheduledPass_WaitsForClaudeCode(t *testing.T) {
	e := newSchedEnv(t, "")
	noGitHub(t)
	e.save(t)
	e.setDaemon(t, false)
	plantPassStatus(t, e.root) // a failed pass: streak of 1

	stdout, _, err := e.pass()
	if code := exitCodeOf(err); code != exitScheduledWaiting {
		t.Fatalf("exit %d (%v), want 75", code, err)
	}
	var wxe *watchExitError
	if errors.As(err, &wxe) && wxe.err != nil {
		t.Errorf("the waiting exit carries a message for stderr: %v", wxe.err)
	}
	if want := "niwa watch: waiting for Claude Code to be running; no review is staged until it is\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	first := loadPassStatus(t, e.root)
	if first.Outcome != watch.OutcomeWaiting || !first.Scheduled || first.WaitingSince == nil ||
		first.ConsecutiveFailures != 1 || first.FailingSince == nil {
		t.Fatalf("outcome record after waiting = %+v", first)
	}
	if e.provisions != 0 {
		t.Errorf("a waiting pass provisioned %d instance(s)", e.provisions)
	}

	timeNow = func() time.Time { return time.Now().Add(10 * time.Minute) }
	t.Cleanup(func() { timeNow = time.Now })
	if _, _, err := e.pass(); exitCodeOf(err) != exitScheduledWaiting {
		t.Fatalf("second waiting pass: %v", err)
	}
	second := loadPassStatus(t, e.root)
	if second.WaitingSince == nil || !second.WaitingSince.Equal(*first.WaitingSince) {
		t.Errorf("waiting_since moved from %v to %v", first.WaitingSince, second.WaitingSince)
	}
	if second.ConsecutiveFailures != 1 {
		t.Errorf("waiting changed the streak to %d", second.ConsecutiveFailures)
	}
}

// TestWatchOnce_ExitCodes75And78OnlyWhenScheduled: a hand-run pass with no
// install record and no daemon running neither checks for one nor exits 75
// or 78; one that fails exits 1.
func TestWatchOnce_ExitCodes75And78OnlyWhenScheduled(t *testing.T) {
	e := newSchedEnv(t, "")
	e.setDaemon(t, false)
	watchScheduled = false

	_, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("hand-run pass: %v\nstderr:\n%s", err, stderr)
	}
	if e.provisions != 1 {
		t.Errorf("the hand-run pass provisioned %d instance(s), want 1", e.provisions)
	}
	if st := loadPassStatus(t, e.root); st.Scheduled {
		t.Errorf("a hand-run pass recorded scheduled: %+v", st)
	}

	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), "[global]\nwatch_sandbox = \"sometimes\"\n")
	_, _, err = e.pass()
	if err == nil {
		t.Fatal("a hand-run pass with a bad watch_sandbox succeeded")
	}
	if code := exitCodeOf(err); code != 1 {
		t.Errorf("a failed hand-run pass exits %d, want 1", code)
	}
}

// TestWatchOnce_HungThresholdReadsTheInstallInterval: a holder 90 minutes in
// is hung under the one-hour floor, but not with a one-hour schedule, whose
// threshold is two intervals.
func TestWatchOnce_HungThresholdReadsTheInstallInterval(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		t.Run(fmt.Sprintf("scheduled=%v", scheduled), func(t *testing.T) {
			e := newSchedEnv(t, "")
			watchScheduled = scheduled
			holder := holdPassLock(t, e.root, timeNow().Add(-90*time.Minute))

			stdout, stderr, err := e.pass()
			if err != nil || stdout != "" || !strings.Contains(stderr, "warning") {
				t.Errorf("no record: want the hung warning on stderr, got err=%v stdout=%q stderr=%q", err, stdout, stderr)
			}
			if err == nil && !strings.Contains(stderr+stdout, holder) {
				t.Errorf("the skip doesn't name the holder")
			}

			e.rec.IntervalSeconds = 3600
			e.save(t)
			stdout, stderr, err = e.pass()
			want := fmt.Sprintf("niwa watch: another pass is running in this workspace (%s); skipped\n", holder)
			if err != nil || stdout != want || stderr != "" {
				t.Errorf("one-hour schedule: err=%v stdout=%q stderr=%q, want the plain skip", err, stdout, stderr)
			}
			if st, _ := watch.LoadPassStatus(e.home, e.root); st != nil {
				t.Errorf("a skipped pass wrote a record: %+v", st)
			}
		})
	}
}

// TestScheduledPass_RotatesTheLog: a scheduled pass holding the lock rotates a
// watch.log over 1 MiB; a hand-run pass and a skipped scheduled pass don't.
func TestScheduledPass_RotatesTheLog(t *testing.T) {
	big := bytes.Repeat([]byte("x"), watch.WatchLogMax+1)
	plant := func(t *testing.T, e *schedEnv) string {
		t.Helper()
		path := watch.WatchLogPath(e.home, e.root)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, big, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("scheduled", func(t *testing.T) {
		e := newSchedEnv(t, "")
		e.save(t)
		path := plant(t, e)
		if _, stderr, err := e.pass(); err != nil {
			t.Fatalf("scheduled pass: %v\n%s", err, stderr)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("watch.log wasn't rotated: %v", err)
		}
		if got, _ := os.ReadFile(path + ".1"); !bytes.Equal(got, big) {
			t.Errorf("watch.log.1 holds %d bytes, want the rotated %d", len(got), len(big))
		}
	})
	t.Run("hand-run", func(t *testing.T) {
		e := newSchedEnv(t, "")
		watchScheduled = false
		path := plant(t, e)
		if _, stderr, err := e.pass(); err != nil {
			t.Fatalf("hand-run pass: %v\n%s", err, stderr)
		}
		if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
			t.Error("a hand-run pass rotated watch.log")
		}
	})
	t.Run("skipped", func(t *testing.T) {
		e := newSchedEnv(t, "")
		e.save(t)
		path := plant(t, e)
		holdPassLock(t, e.root, timeNow())
		if _, _, err := e.pass(); err != nil {
			t.Fatalf("skipped pass: %v", err)
		}
		if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
			t.Error("a skipped pass rotated watch.log")
		}
	})
}

// TestScheduledPass_BusVariablesReachOnlyGH: on Linux with neither variable
// set, the user's runtime directory and bus reach the `gh auth token` call,
// and the pass's own environment never gains them.
func TestScheduledPass_BusVariablesReachOnlyGH(t *testing.T) {
	e := newSchedEnv(t, "")
	e.save(t)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	os.Unsetenv("XDG_RUNTIME_DIR")
	os.Unsetenv("DBUS_SESSION_BUS_ADDRESS")

	// A short base, since a unix socket path is limited in length.
	base, err := os.MkdirTemp("", "rt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "bus"))
	if err != nil {
		t.Skipf("can't make a unix socket: %v", err)
	}
	t.Cleanup(func() { l.Close() })
	scheduledGOOS = "linux"
	userRuntimeBase = base

	var launchEnv []string
	prevLaunch := dispatchLaunch
	dispatchLaunch = func(ctx context.Context, req launchRequest) error {
		launchEnv = os.Environ()
		return prevLaunch(ctx, req)
	}
	t.Cleanup(func() { dispatchLaunch = prevLaunch })

	_, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("scheduled pass: %v\n%s", err, stderr)
	}
	ghEnv, err := os.ReadFile(filepath.Join(e.bin, "gh-env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"XDG_RUNTIME_DIR=" + dir, "DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(dir, "bus")} {
		if !strings.Contains(string(ghEnv), want+"\n") {
			t.Errorf("gh's environment lacks %s:\n%s", want, ghEnv)
		}
	}
	for _, name := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if v, ok := os.LookupEnv(name); ok {
			t.Errorf("the pass's own environment gained %s=%s", name, v)
		}
	}
	if launchEnv == nil {
		t.Fatal("the pass launched no review")
	}
	for _, kv := range launchEnv {
		if strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") || strings.HasPrefix(kv, "DBUS_SESSION_BUS_ADDRESS=") {
			t.Errorf("the review launch saw %s", kv)
		}
	}
}

// TestGHBusEnv_ChecksTheSocket: a bus that isn't a socket, or a runtime
// directory that is a symlink, gives gh nothing.
func TestGHBusEnv_ChecksTheSocket(t *testing.T) {
	prevGOOS, prevBase := scheduledGOOS, userRuntimeBase
	t.Cleanup(func() { scheduledGOOS, userRuntimeBase = prevGOOS, prevBase })
	scheduledGOOS = "linux"
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")

	base := t.TempDir()
	userRuntimeBase = base
	dir := filepath.Join(base, strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "bus"), "not a socket")
	if env := ghBusEnv(); env != nil {
		t.Errorf("a regular file as the bus gave %v", env)
	}

	linked := t.TempDir()
	userRuntimeBase = linked
	if err := os.Symlink(dir, filepath.Join(linked, strconv.Itoa(os.Getuid()))); err != nil {
		t.Fatal(err)
	}
	if env := ghBusEnv(); env != nil {
		t.Errorf("a symlinked runtime directory gave %v", env)
	}

	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1")
	userRuntimeBase = base
	if env := ghBusEnv(); env != nil {
		t.Errorf("a set XDG_RUNTIME_DIR still gave %v", env)
	}
}

// TestWatchOnce_EmptyHomeIsNamed: a home directory that resolves empty with
// no error is refused in plain words, not with a wrapped nil error.
func TestWatchOnce_EmptyHomeIsNamed(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		t.Run(fmt.Sprintf("scheduled=%v", scheduled), func(t *testing.T) {
			e := newSchedEnv(t, "")
			watchScheduled = scheduled
			prev := watchUserHomeDir
			watchUserHomeDir = func() (string, error) { return "", nil }
			t.Cleanup(func() { watchUserHomeDir = prev })

			_, _, err := e.pass()
			if err == nil {
				t.Fatal("a pass with an empty home succeeded")
			}
			if strings.Contains(err.Error(), "%!") {
				t.Errorf("the refusal wraps a nil error: %v", err)
			}
			if !strings.Contains(err.Error(), "home directory resolved to an empty path") {
				t.Errorf("the refusal doesn't name the empty home directory: %v", err)
			}
		})
	}
}

// multiPRGitHub serves the login, a review-requested search naming n PRs in
// acme/widget (#7 up), and each one's pull lookup.
func multiPRGitHub(t *testing.T, n int) string {
	t.Helper()
	var url string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/user":
			fmt.Fprint(w, `{"login":"reviewer"}`)
		case r.URL.Path == "/search/issues":
			repoURL := url + "/repos/acme/widget"
			var items []string
			for i := 0; i < n; i++ {
				num := 7 + i
				items = append(items, fmt.Sprintf(`{"number":%d,"html_url":"https://github.com/acme/widget/pull/%d","created_at":"2026-01-0%dT00:00:00Z","repository_url":%q,"pull_request":{"url":"%s/pulls/%d"}}`,
					num, num, i+1, repoURL, repoURL, num))
			}
			fmt.Fprintf(w, `{"total_count":%d,"items":[%s]}`, n, strings.Join(items, ","))
		case strings.HasPrefix(r.URL.Path, "/repos/acme/widget/pulls/"):
			fmt.Fprintf(w, `{"head":{"sha":%q,"repo":{"clone_url":%q}}}`, watchCharHeadSHA, watchCharCloneURL)
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	url = srv.URL
	return url
}

// TestScheduledPass_StagesNoMoreThanTheCap: a scheduled pass runs the same
// pass body as a hand-run one, so a listing larger than watch_max_staged
// stages no more than the cap.
func TestScheduledPass_StagesNoMoreThanTheCap(t *testing.T) {
	e := newSchedEnv(t, "watch_max_staged = 2\n")
	t.Setenv("NIWA_GITHUB_API_URL", multiPRGitHub(t, 3))
	e.save(t)

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("scheduled pass: %v\nstderr:\n%s", err, stderr)
	}
	if e.provisions != 2 {
		t.Errorf("provisioned %d instances under watch_max_staged = 2", e.provisions)
	}
	if !strings.Contains(stdout, "staged-agent cap") {
		t.Errorf("the pass didn't report the cap:\n%s", stdout)
	}
	if st := loadPassStatus(t, e.root); st.Staged != 2 || !st.Scheduled {
		t.Errorf("outcome record = %+v", st)
	}
}

// TestScheduledPass_UncheckedGHNeverRuns: a gh that fails its binary check is
// refused before the token step runs it, and a gh the record holds no entry
// for is refused rather than run unchecked.
func TestScheduledPass_UncheckedGHNeverRuns(t *testing.T) {
	ghRan := func(e *schedEnv) bool {
		_, err := os.Stat(filepath.Join(e.bin, "gh-env"))
		return err == nil
	}
	t.Run("writable", func(t *testing.T) {
		e := newSchedEnv(t, "")
		noGitHub(t)
		e.save(t)
		t.Setenv("GITHUB_TOKEN", "")
		t.Setenv("GH_TOKEN", "")
		if err := os.Chmod(filepath.Join(e.bin, "gh"), 0o777); err != nil {
			t.Fatal(err)
		}
		_, _, err := e.pass()
		e.assertPreflightFailed(t, err, "is world-writable")
		if ghRan(e) {
			t.Error("the preflight ran a gh that failed its binary check")
		}
	})
	t.Run("no entry", func(t *testing.T) {
		e := newSchedEnv(t, "")
		noGitHub(t)
		var kept []watch.ScheduleBinary
		for _, b := range e.rec.Binaries {
			if b.Name != "gh" {
				kept = append(kept, b)
			}
		}
		e.rec.Binaries = kept
		e.save(t)
		t.Setenv("GITHUB_TOKEN", "")
		t.Setenv("GH_TOKEN", "")
		_, _, err := e.pass()
		e.assertPreflightFailed(t, err, "records no gh binary")
		if ghRan(e) {
			t.Error("the preflight ran a gh the record holds no entry for")
		}
	})
}
