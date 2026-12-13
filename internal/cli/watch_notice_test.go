package cli

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// The failure notice the root hook prints once a workspace with a watch
// schedule installed has three or more failed passes in a row.

const noticeErrPrefix = "niwa watch: resolving GitHub login"

// noticeWorkspace is a home and a workspace root of their own.
func noticeWorkspace(t *testing.T) (home, root string) {
	t.Helper()
	home = t.TempDir()
	root = t.TempDir()
	writeTestFile(t, filepath.Join(root, ".niwa", "workspace.toml"), "[workspace]\nname = \"ws\"\n")
	return home, root
}

// installNoticeSchedule writes an install record for root directly, as
// `niwa watch schedule install` would.
func installNoticeSchedule(t *testing.T, home, root string) {
	t.Helper()
	rec := watch.ScheduleRecord{
		Schema:          watch.ScheduleSchemaVersion,
		ID:              "ws-0123abcd",
		Root:            root,
		Driver:          watch.DriverSystemd,
		IntervalSeconds: 300,
		NiwaPath:        "/usr/local/bin/niwa",
		NiwaVersion:     "test",
		InstalledAt:     time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := watch.SaveScheduleRecord(home, root, rec); err != nil {
		t.Fatal(err)
	}
}

var noticeStreakStart = time.Date(2026, 12, 2, 3, 4, 5, 0, time.UTC)

// recordNoticePasses folds outcomes into root's outcome record, the i-th pass
// starting i minutes after noticeStreakStart.
func recordNoticePasses(t *testing.T, home, root string, errText string, outcomes ...watch.PassOutcome) {
	t.Helper()
	prev, _ := watch.LoadPassStatus(home, root)
	n := 0
	if prev != nil {
		n = int(prev.LastStart.Sub(noticeStreakStart)/time.Minute) + 1
	}
	for i, o := range outcomes {
		start := noticeStreakStart.Add(time.Duration(n+i) * time.Minute)
		r := watch.PassResult{Start: start, End: start.Add(time.Second), Outcome: o}
		if o != watch.OutcomeOK {
			r.Err = errors.New(errText)
		}
		if err := watch.RecordPass(home, root, r); err != nil {
			t.Fatal(err)
		}
	}
}

func noticeOutput(home, cwd string) string {
	var b bytes.Buffer
	printWatchFailureNotice(&b, home, cwd)
	return b.String()
}

func failures(n int) []watch.PassOutcome {
	out := make([]watch.PassOutcome, n)
	for i := range out {
		out[i] = watch.OutcomeFailed
	}
	return out
}

func TestWatchFailureNotice_Threshold(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 5} {
		home, root := noticeWorkspace(t)
		installNoticeSchedule(t, home, root)
		recordNoticePasses(t, home, root, "boom", watch.OutcomeOK)
		recordNoticePasses(t, home, root, "boom", failures(n)...)
		got := noticeOutput(home, root)
		if n < 3 {
			if got != "" {
				t.Errorf("%d failures printed %q, want nothing", n, got)
			}
			continue
		}
		want := "niwa: watch has failed " + string(rune('0'+n)) +
			" passes in a row since 2026-12-02T03:05:05Z: boom\n"
		if got != want {
			t.Errorf("%d failures printed %q, want %q", n, got, want)
		}
	}
}

func TestWatchFailureNotice_FromSubdirectory(t *testing.T) {
	home, root := noticeWorkspace(t)
	installNoticeSchedule(t, home, root)
	recordNoticePasses(t, home, root, "boom", failures(3)...)
	sub := filepath.Join(root, "inst", "repo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := noticeOutput(home, sub); !strings.HasPrefix(got, "niwa: watch has failed 3 passes in a row since ") {
		t.Errorf("a command in a subdirectory printed %q", got)
	}
}

func TestWatchFailureNotice_SanitizesError(t *testing.T) {
	home, root := noticeWorkspace(t)
	installNoticeSchedule(t, home, root)
	recordNoticePasses(t, home, root, "ok", failures(3)...)
	// Plant the raw text in the record, as a hand edit or an older writer
	// could, so the notice's own sanitizing is what's tested.
	st, err := watch.LoadPassStatus(home, root)
	if err != nil || st == nil {
		t.Fatalf("loading the record: %v", err)
	}
	st.Error = "bad \x1b[31mred\x1b]0;title\x07 creds\rhidden\nsecond line"
	if err := watch.SavePassStatus(home, root, *st); err != nil {
		t.Fatal(err)
	}
	got := noticeOutput(home, root)
	if strings.ContainsAny(got[:len(got)-1], "\x1b\r\n\x07") {
		t.Fatalf("the notice carried a control character: %q", got)
	}
	if strings.Count(got, "\n") != 1 || strings.Contains(got, "second line") || strings.Contains(got, "hidden") {
		t.Fatalf("the notice is not one first line: %q", got)
	}
	if !strings.HasSuffix(got, ": bad [31mred]0;title creds\n") {
		t.Fatalf("the notice = %q", got)
	}
}

func TestWatchFailureNotice_NoInstallRecordPrintsNothing(t *testing.T) {
	home, root := noticeWorkspace(t)
	recordNoticePasses(t, home, root, "boom", failures(4)...)
	if got := noticeOutput(home, root); got != "" {
		t.Errorf("a streak with no schedule installed printed %q", got)
	}
}

func TestWatchFailureNotice_BadRecordsPrintNothing(t *testing.T) {
	cases := map[string]func(t *testing.T, home, root string){
		"install record malformed": func(t *testing.T, home, root string) {
			writeTestFile(t, watch.ScheduleRecordPath(home, root), "{not json")
		},
		"install record of another schema": func(t *testing.T, home, root string) {
			writeTestFile(t, watch.ScheduleRecordPath(home, root), `{"schema": 99}`)
		},
		"install record unreadable": func(t *testing.T, home, root string) {
			if err := os.MkdirAll(watch.ScheduleRecordPath(home, root), 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"status record malformed": func(t *testing.T, home, root string) {
			installNoticeSchedule(t, home, root)
			writeTestFile(t, watch.PassStatusPath(home, root), "{\"consecutive_failures\": 7,")
		},
		"status record of another shape": func(t *testing.T, home, root string) {
			installNoticeSchedule(t, home, root)
			writeTestFile(t, watch.PassStatusPath(home, root), `{"consecutive_failures": "seven"}`)
		},
		"status record with no streak start": func(t *testing.T, home, root string) {
			installNoticeSchedule(t, home, root)
			writeTestFile(t, watch.PassStatusPath(home, root), `{"consecutive_failures": 7, "error": "boom"}`)
		},
		"status record unreadable": func(t *testing.T, home, root string) {
			installNoticeSchedule(t, home, root)
			if err := os.MkdirAll(watch.PassStatusPath(home, root), 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"status record missing": func(t *testing.T, home, root string) {
			installNoticeSchedule(t, home, root)
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			home, root := noticeWorkspace(t)
			if strings.HasPrefix(name, "install") {
				recordNoticePasses(t, home, root, "boom", failures(3)...)
			}
			plant(t, home, root)
			if got := noticeOutput(home, root); got != "" {
				t.Errorf("printed %q, want nothing", got)
			}
		})
	}
}

func TestWatchFailureNotice_OutsideWorkspacePrintsNothing(t *testing.T) {
	home, root := noticeWorkspace(t)
	installNoticeSchedule(t, home, root)
	recordNoticePasses(t, home, root, "boom", failures(3)...)
	if got := noticeOutput(home, t.TempDir()); got != "" {
		t.Errorf("a command outside the workspace printed %q", got)
	}
	if got := noticeOutput("", root); got != "" {
		t.Errorf("a command with no home printed %q", got)
	}
}

// TestWatchFailureNotice_WaitingLeavesTheCount: a waiting pass after two
// failures keeps the count at 2 and prints nothing; a third failure prints.
func TestWatchFailureNotice_WaitingLeavesTheCount(t *testing.T) {
	home, root := noticeWorkspace(t)
	installNoticeSchedule(t, home, root)
	recordNoticePasses(t, home, root, "boom", watch.OutcomeFailed, watch.OutcomeFailed, watch.OutcomeWaiting)
	st, _ := watch.LoadPassStatus(home, root)
	if st == nil || st.ConsecutiveFailures != 2 {
		t.Fatalf("record after the waiting pass = %+v, want a count of 2", st)
	}
	if got := noticeOutput(home, root); got != "" {
		t.Errorf("two failures and a waiting pass printed %q", got)
	}
	recordNoticePasses(t, home, root, "boom", watch.OutcomeFailed)
	if got := noticeOutput(home, root); !strings.HasPrefix(got, "niwa: watch has failed 3 passes in a row since 2026-12-02T03:04:05Z: ") {
		t.Errorf("the third failure printed %q", got)
	}
}

// TestWatchFailureNotice_PassWrapperStreak drives whole `niwa watch --once`
// passes: the third failed pass makes the next command's root hook print the
// notice on stderr, and the ok pass after it clears it.
func TestWatchFailureNotice_PassWrapperStreak(t *testing.T) {
	e := newWatchAdmissionEnv(t, "")
	stubFree(t, 1<<50, nil)
	home := watchPassHome(t)
	installNoticeSchedule(t, home, e.root)
	working := os.Getenv("NIWA_GITHUB_API_URL")
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "{\"message\":\"Bad credentials\"}", http.StatusUnauthorized)
	}))
	t.Cleanup(broken.Close)
	t.Setenv("NIWA_GITHUB_API_URL", broken.URL)

	for i := 1; i <= 3; i++ {
		if _, _, err := e.pass(); err == nil {
			t.Fatalf("pass %d: want the login failure, got exit 0", i)
		}
		out := runRootHook(t, listCmd)
		if i < 3 && out != "" {
			t.Fatalf("after %d failed passes the hook printed %q", i, out)
		}
		if i == 3 {
			if !strings.HasPrefix(out, "niwa: watch has failed 3 passes in a row since ") ||
				!strings.Contains(out, ": "+noticeErrPrefix) || strings.Count(out, "\n") != 1 {
				t.Fatalf("after the third failed pass the hook printed %q", out)
			}
		}
	}

	t.Setenv("NIWA_GITHUB_API_URL", working)
	if _, stderr, err := e.pass(); err != nil {
		t.Fatalf("ok pass: %v\nstderr:\n%s", err, stderr)
	}
	if out := runRootHook(t, listCmd); out != "" {
		t.Fatalf("after the ok pass the hook printed %q", out)
	}
}

// TestWatchFailureNotice_ObserveRunSkips: the watcher's own command neither
// reaches the check nor prints, with a qualifying streak in its workspace.
func TestWatchFailureNotice_ObserveRunSkips(t *testing.T) {
	home, root := noticeWorkspace(t)
	t.Setenv("HOME", home)
	installNoticeSchedule(t, home, root)
	recordNoticePasses(t, home, root, "boom", failures(3)...)
	chdir(t, root)

	reached := 0
	prev := watchNoticeCwd
	watchNoticeCwd = func() (string, error) {
		reached++
		return prev()
	}
	t.Cleanup(func() { watchNoticeCwd = prev })

	if out := runRootHook(t, observeRunCmd); out != "" {
		t.Errorf("observe run printed %q", out)
	}
	if reached != 0 {
		t.Errorf("observe run reached the notice check %d times", reached)
	}
	// The same hook for any other command does reach it and prints.
	if out := runRootHook(t, listCmd); !strings.HasPrefix(out, "niwa: watch has failed 3 passes") {
		t.Errorf("list printed %q, want the notice", out)
	}
	if reached != 1 {
		t.Errorf("list reached the notice check %d times, want once", reached)
	}
}
