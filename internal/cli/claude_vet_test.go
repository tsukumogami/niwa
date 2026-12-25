package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The pass lists Claude Code's sessions for every unit with a mapped Claude
// session. A test that doesn't stand in for the listing gets one that lists
// nothing, the answer Claude Code gives once every session is deleted, so no
// test reaches a claude binary through it. A test that wants the real lister
// sets it explicitly, as before.
//
// Nor does a test wait as long as a real removal does for a job directory
// claude rm left; a test about the wait sets it itself.
func init() {
	removalpass.JobDirLeftWait = 20 * time.Millisecond
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return nil, nil }
}

// vetHome points HOME at a fresh directory with ~/.claude/jobs/<id> in it,
// every directory 0700, holding a state file and scratch/out, and clears
// CLAUDE_CONFIG_DIR. It returns the home, the jobs root and the job
// directory.
func vetHome(t *testing.T, id string) (home, jobs, jobDir string) {
	t.Helper()
	home = canonicalTempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	jobs = filepath.Join(home, ".claude", "jobs")
	jobDir = filepath.Join(jobs, id)
	if err := os.MkdirAll(filepath.Join(jobDir, "scratch"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(home, ".claude"), jobs, jobDir, filepath.Join(jobDir, "scratch")} {
		if err := os.Chmod(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(jobDir, "state.json"), filepath.Join(jobDir, "scratch", "out")} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, jobs, jobDir
}

// sessionJobDir creates the job directory of the session Claude Code lists
// under short, 0700, under the jobs root the test's HOME and
// CLAUDE_CONFIG_DIR give, as Claude Code keeps one for every listed
// session. destroy vets it before it passes the session to claude rm.
func sessionJobDir(t *testing.T, short string) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := removal.ResolveJobsRoot(os.LookupEnv, home)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(jobs, short)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{jobs, dir} {
		if err := os.Chmod(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// innerLink replaces jobDir/scratch/out with a link to a directory outside
// the home holding a marker file, and returns the link's path and the
// marker's.
func innerLink(t *testing.T, jobDir string) (link, marker string) {
	t.Helper()
	outside := filepath.Join(canonicalTempDir(t), "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	marker = filepath.Join(outside, "marker")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(jobDir, "scratch", "out")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	return link, marker
}

// loggingClaude puts on PATH, alone, a claude that appends "<cwd>|<args>"
// to a log for every call, prints out and exits with code. It returns the
// log's path.
func loggingClaude(t *testing.T, out string, code int) string {
	t.Helper()
	dir := canonicalTempDir(t)
	log := filepath.Join(dir, "claude.log")
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s|%%s\\n' \"$(pwd)\" \"$*\" >> '%s'\nprintf '%%s\\n' '%s' >&2\nexit %d\n", log, out, code)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return log
}

// names reports whether printed text names path as niwa prints it: through
// removal.ScrubEvidence, which can redact a test directory's random part.
func names(text, path string) bool {
	return strings.Contains(text, path) || strings.Contains(text, removal.ScrubEvidence(path, 400))
}

func claudeLog(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestDecodeClaudeRowsIsStrict(t *testing.T) {
	for _, bad := range []string{"", "null", "{}", "[null]", "[1]", `["x"]`, "[] []", "[]x", `[{"id":1}]`, `[{"pid":"x"}]`} {
		if rows, err := removalpass.DecodeClaudeRows([]byte(bad)); err == nil {
			t.Errorf("decoded %q as %+v", bad, rows)
		}
	}
	rows, err := removalpass.DecodeClaudeRows([]byte(" [] \n"))
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("an empty listing: %+v %v", rows, err)
	}
	rows, err = removalpass.DecodeClaudeRows([]byte(`[{"id":"abcdef12","sessionId":"s","kind":"background","state":"done"}]`))
	if err != nil || len(rows) != 1 || rows[0].ID != "abcdef12" {
		t.Fatalf("a listing with fields niwa doesn't read: %+v %v", rows, err)
	}
}

func TestRealRemoveClaudeSessionRefusesWithoutItsCheckedDirectory(t *testing.T) {
	log := loggingClaude(t, "", 0)
	if _, err := removalpass.RealRemoveClaudeSession(context.Background(), "abcdef12"); err == nil {
		t.Fatal("claude rm ran with no checked directory to run from")
	}
	if got := claudeLog(t, log); got != nil {
		t.Fatalf("claude ran: %q", got)
	}
}

// abcdefSID is the full session id of the session Claude Code lists as
// abcdef12.
const abcdefSID = "abcdef12-0000-4000-8000-000000000000"

// listedForRemoval stands in for the listing removalpass.RealRemoveClaudeSession takes
// right before claude rm: it returns rows, or err, and fails the test when
// the call carries no checked directory.
func listedForRemoval(t *testing.T, err error, rows ...removalpass.ClaudeSessionRow) {
	t.Helper()
	prev := removalpass.ListClaudeSessionsFunc
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if removalpass.ClaudeCallsFrom(ctx) == nil {
			t.Error("the sessions were listed without the checked directory")
		}
		return rows, err
	}
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
}

func TestRealRemoveClaudeSessionVetsThenRunsFromTheScratchDirectory(t *testing.T) {
	home, _, jobDir := vetHome(t, "abcdef12")
	listedForRemoval(t, nil, removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID})
	log := loggingClaude(t, "removed", 0)
	root := canonicalTempDir(t)
	cc := newClaudeCalls(root)
	defer cc.Close()
	ctx := removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID)

	// This claude deletes nothing, so the job directory is reported left.
	var left *removalpass.JobDirLeftError
	if _, err := removalpass.RealRemoveClaudeSession(ctx, "abcdef12"); !errors.As(err, &left) || left.Dir != jobDir {
		t.Fatalf("claude rm on a clean job directory: %v; want only %s left", err, jobDir)
	}
	calls := claudeLog(t, log)
	if len(calls) != 1 {
		t.Fatalf("claude calls %q; want one", calls)
	}
	cwd, args, _ := strings.Cut(calls[0], "|")
	if args != "rm abcdef12" {
		t.Errorf("claude was passed %q", args)
	}
	if !strings.HasPrefix(cwd, filepath.Join(home, ".niwa")+string(filepath.Separator)) || filepath.Base(cwd) != "claude" || !strings.Contains(cwd, string(filepath.Separator)+"scratch"+string(filepath.Separator)) {
		t.Errorf("claude ran from %s; want the scratch claude directory", cwd)
	}

	link, marker := innerLink(t, jobDir)
	_, err := removalpass.RealRemoveClaudeSession(ctx, "abcdef12")
	if err == nil || !strings.Contains(err.Error(), link) {
		t.Fatalf("claude rm with a link in the job directory: %v; want the link named", err)
	}
	if got := claudeLog(t, log); len(got) != 1 {
		t.Fatalf("claude ran after a failing vet: %q", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the link's target changed: %v", err)
	}
}

func TestRealRemoveClaudeSessionReportsClaudesMessage(t *testing.T) {
	vetHome(t, "abcdef12")
	listedForRemoval(t, nil, removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID})
	loggingClaude(t, "error: the worktree of the session holds changes", 1)
	cc := newClaudeCalls(canonicalTempDir(t))
	defer cc.Close()
	_, err := removalpass.RealRemoveClaudeSession(removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID), "abcdef12")
	if err == nil || !strings.Contains(err.Error(), "the worktree of the session holds changes") {
		t.Fatalf("a failing claude rm: %v; want Claude Code's message", err)
	}
}

func TestRealRemoveClaudeSessionRefusesAnInvalidConfigDirectory(t *testing.T) {
	vetHome(t, "abcdef12")
	log := loggingClaude(t, "", 0)
	// A trailing separator isn't here: it names the same directory and is
	// accepted (niwa#983). A repeated one inside the path still isn't.
	for _, v := range []string{"relative/cfg", "/tmp/../cfg", "/tmp//cfg", "~/cfg"} {
		t.Setenv("CLAUDE_CONFIG_DIR", v)
		cc := newClaudeCalls(canonicalTempDir(t))
		_, err := removalpass.RealRemoveClaudeSession(removalpass.WithClaudeCalls(context.Background(), cc), "abcdef12")
		cc.Close()
		if err == nil || !strings.Contains(err.Error(), "CLAUDE_CONFIG_DIR") {
			t.Errorf("CLAUDE_CONFIG_DIR=%q: %v; want the variable named", v, err)
		}
	}
	if got := claudeLog(t, log); got != nil {
		t.Fatalf("claude ran: %q", got)
	}
}

// Right before claude rm, removalpass.RealRemoveClaudeSession lists the sessions again:
// a session that now reads running, one the listing no longer holds, one
// listed twice under its id, and a listing that can't be read each refuse,
// with no claude call, though the job directory is clean.
func TestRealRemoveClaudeSessionChecksTheListingAgainRightBeforeClaudeRm(t *testing.T) {
	stopped := removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID}
	running := stopped
	running.PID = 4242
	resumed := stopped
	resumed.Status = "busy"
	other := removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: "abcdef12-1111-4111-8111-111111111111"}
	cases := []struct {
		name string
		rows []removalpass.ClaudeSessionRow
		err  error
		want string
	}{
		{"a live pid", []removalpass.ClaudeSessionRow{running}, nil, "still running"},
		{"a status", []removalpass.ClaudeSessionRow{resumed}, nil, "still running"},
		{"gone from the listing", nil, nil, "no longer lists"},
		{"listed twice under its id", []removalpass.ClaudeSessionRow{stopped, other}, nil, "more than one session"},
		{"a listing that fails", nil, errors.New("claude agents: exit status 2"), "could not be listed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vetHome(t, "abcdef12")
			listedForRemoval(t, tc.err, tc.rows...)
			log := loggingClaude(t, "removed", 0)
			cc := newClaudeCalls(canonicalTempDir(t))
			defer cc.Close()
			_, err := removalpass.RealRemoveClaudeSession(removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID), "abcdef12")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v; want it to say %q", err, tc.want)
			}
			if got := claudeLog(t, log); got != nil {
				t.Fatalf("claude ran: %q", got)
			}
		})
	}
}

// The vet finds the job directory by the full session id, the id the rule
// walks, not the short id claude rm takes: with only a group-writable
// directory under the full id, both the vet before the first removal step
// and the one inside removalpass.RealRemoveClaudeSession check the full id's and keep,
// with no claude call.
func TestTheVetFindsTheJobDirectoryByTheFullSessionID(t *testing.T) {
	_, jobs, short := vetHome(t, "abcdef12")
	if err := os.RemoveAll(short); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(jobs, abcdefSID)
	if err := os.Mkdir(full, 0o700); err != nil {
		t.Fatal(err)
	}
	openChainAbove(t, full)
	if err := os.Chmod(full, 0o757); err != nil {
		t.Fatal(err)
	}
	row := removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID}
	listedForRemoval(t, nil, row)
	log := loggingClaude(t, "removed", 0)
	cc := newClaudeCalls(canonicalTempDir(t))
	defer cc.Close()
	ctx := removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID)

	if err := removalpass.VetBeforeRemoval(ctx, cc, []removalpass.ClaudeSessionRow{row}); err == nil || !names(err.Error(), full) {
		t.Fatalf("the vet before removal: %v; want %s named", err, full)
	}
	if _, err := removalpass.RealRemoveClaudeSession(ctx, "abcdef12"); err == nil || !names(err.Error(), full) {
		t.Fatalf("realRemoveClaudeSession: %v; want %s named", err, full)
	}
	if got := claudeLog(t, log); got != nil {
		t.Fatalf("claude ran: %q", got)
	}
}

// Claude Code writes the job directory under the short id. With a link in
// it and an empty directory under the full id beside it, which anything
// running as the person can make, both vets keep, naming the jobs root,
// with no claude call, rather than pass the empty directory while claude rm
// deletes the short id's.
func TestTheVetRefusesAFullIDDirectoryBesideTheShortIDOne(t *testing.T) {
	_, jobs, short := vetHome(t, "abcdef12")
	_, marker := innerLink(t, short)
	decoy := filepath.Join(jobs, abcdefSID)
	if err := os.Mkdir(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	row := removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID}
	listedForRemoval(t, nil, row)
	log := loggingClaude(t, "removed", 0)
	cc := newClaudeCalls(canonicalTempDir(t))
	defer cc.Close()
	ctx := removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID)

	want := "more than one job directory in " + jobs
	if err := removalpass.VetBeforeRemoval(ctx, cc, []removalpass.ClaudeSessionRow{row}); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("the vet before removal: %v; want %q", err, want)
	}
	if _, err := removalpass.RealRemoveClaudeSession(ctx, "abcdef12"); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("realRemoveClaudeSession: %v; want %q", err, want)
	}
	if got := claudeLog(t, log); got != nil {
		t.Fatalf("claude ran: %q", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the link's target changed: %v", err)
	}
}

// On a volume that folds case, the macOS default, a short-id directory
// renamed to differ from the short id only in case, holding a link, beside
// an empty directory under the full id: the vet's name match counts only
// the full id's, but claude rm abcdef12 would resolve to the renamed one.
// Both vets keep, naming the path claude rm acts on, with no claude call.
func TestTheVetRefusesACaseOnlyRenamedShortIDDirectory(t *testing.T) {
	_, jobs, short := vetHome(t, "abcdef12")
	probe := filepath.Join(jobs, "CaseProbe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, foldErr := os.Lstat(filepath.Join(jobs, "caseprobe"))
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	if foldErr != nil {
		// There, a short-id directory differing only in case is a different
		// path, which claude rm given the short id doesn't reach.
		notSpelledHere(t, foldErr)
	}
	renamed := filepath.Join(jobs, "ABCDEF12")
	if err := os.Rename(short, renamed); err != nil {
		t.Fatal(err)
	}
	_, marker := innerLink(t, renamed)
	decoy := filepath.Join(jobs, abcdefSID)
	if err := os.Mkdir(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	row := removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID}
	listedForRemoval(t, nil, row)
	log := loggingClaude(t, "removed", 0)
	cc := newClaudeCalls(canonicalTempDir(t))
	defer cc.Close()
	ctx := removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID)

	const want = "isn't the job directory the vet checked"
	if err := removalpass.VetBeforeRemoval(ctx, cc, []removalpass.ClaudeSessionRow{row}); err == nil || !strings.Contains(err.Error(), want) || !names(err.Error(), short) {
		t.Fatalf("the vet before removal: %v; want %s named", err, short)
	}
	if _, err := removalpass.RealRemoveClaudeSession(ctx, "abcdef12"); err == nil || !strings.Contains(err.Error(), want) || !names(err.Error(), short) {
		t.Fatalf("realRemoveClaudeSession: %v; want %s named", err, short)
	}
	if got := claudeLog(t, log); got != nil {
		t.Fatalf("claude ran: %q", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the link's target changed: %v", err)
	}
}

// Right before claude rm, the fresh row listed under the short id must
// carry the full session id the caller chose; a row under another full id,
// and a call that names no full id, refuse with no claude call, though the
// job directory is clean.
func TestRealRemoveClaudeSessionConfirmsTheFullSessionID(t *testing.T) {
	other := removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: "abcdef12-1111-4111-8111-111111111111"}
	cases := []struct {
		name    string
		rows    []removalpass.ClaudeSessionRow
		withSID bool
		want    string
	}{
		{"listed under another full id", []removalpass.ClaudeSessionRow{other}, true, "under full id " + other.SessionID},
		{"no full id named", []removalpass.ClaudeSessionRow{{ID: "abcdef12", SessionID: abcdefSID}}, false, "no full session id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vetHome(t, "abcdef12")
			listedForRemoval(t, nil, tc.rows...)
			log := loggingClaude(t, "removed", 0)
			cc := newClaudeCalls(canonicalTempDir(t))
			defer cc.Close()
			ctx := removalpass.WithClaudeCalls(context.Background(), cc)
			if tc.withSID {
				ctx = removalpass.WithRemovalSession(ctx, abcdefSID)
			}
			_, err := removalpass.RealRemoveClaudeSession(ctx, "abcdef12")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v; want it to say %q", err, tc.want)
			}
			if got := claudeLog(t, log); got != nil {
				t.Fatalf("claude ran: %q", got)
			}
		})
	}
}

func TestClaudeCallsVetKeepsWhenItsContextEnds(t *testing.T) {
	vetHome(t, "abcdef12")
	cc := newClaudeCalls(canonicalTempDir(t))
	defer cc.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cc.Vet(ctx, "abcdef12", "abcdef12"); err == nil || !strings.Contains(err.Error(), "ran out of time") {
		t.Fatalf("a vet under an ended context: %v", err)
	}
	// Its own bound is ten seconds, whatever the caller's.
	if removalpass.ClaudeVetTimeout != 10*time.Second {
		t.Fatalf("the vet's own bound is %s", removalpass.ClaudeVetTimeout)
	}
}

func TestNewClaudeCallsMakesNoScratchDirectoryWithoutAClaudeCall(t *testing.T) {
	home, _, _ := vetHome(t, "abcdef12")
	cc := newClaudeCalls(canonicalTempDir(t))
	if err := cc.Vet(context.Background(), "abcdef12", "abcdef12"); err != nil {
		t.Fatal(err)
	}
	cc.Close()
	if _, err := os.Lstat(filepath.Join(home, ".niwa")); !os.IsNotExist(err) {
		t.Fatalf("a vet alone made %s: %v", filepath.Join(home, ".niwa"), err)
	}
}

// passRow is the listing's row for the pass fixture's session.
func passRow() removalpass.ClaudeSessionRow {
	return removalpass.ClaudeSessionRow{ID: passSessionID[:8], SessionID: passSessionID}
}

// unrelatedRow is a listing row for a session nothing in the pass fixture
// maps. A listing holding only it doesn't hold the fixture's session, so the
// session reads deleted and the pass goes on past its session steps.
func unrelatedRow() removalpass.ClaudeSessionRow {
	return removalpass.ClaudeSessionRow{ID: "99999999", SessionID: "99999999-9999-4999-8999-999999999999"}
}

// passJobDir makes the pass fixture's session's job directory, 0700, under
// its jobs root.
func passJobDir(t *testing.T, f passFixture) string {
	t.Helper()
	if err := os.Chmod(f.jobsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPassSessionStep_AListingThatFailsKeepsTheUnit(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	fake := fakeClaudeSessions{listErr: errors.New("claude agents: exit status 2")}
	installFakeClaudeSessions(t, &fake)
	keptAtActing(t, f, "Claude Code's sessions could not be listed: claude agents: exit status 2")
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
}

func TestPassSessionStep_ARunningListedSessionKeepsTheUnit(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	row := passRow()
	row.PID = 4242
	fake := fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{row}}
	installFakeClaudeSessions(t, &fake)
	keptAtActing(t, f, "Claude session "+row.ID+" is still running")
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
}

// A unit whose mapped session the listings don't hold is reaped with two
// listings, no more, each given the pass's checked directory: the session
// step's, shared by every unit, and the last session check's, the pass's
// last read before the first removal. The reap removes no Claude session.
func TestPassSessionStep_ListsTwiceAndRemovesNoSession(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	prevList, prevRemove := removalpass.ListClaudeSessionsFunc, removalpass.RemoveClaudeSessionFunc
	listCalls := 0
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		listCalls++
		if removalpass.ClaudeCallsFrom(ctx) == nil {
			t.Error("the pass listed sessions without its checked directory")
		}
		return []removalpass.ClaudeSessionRow{unrelatedRow()}, nil
	}
	var rmCalls []string
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		rmCalls = append(rmCalls, id)
		return "", nil
	}
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc, removalpass.RemoveClaudeSessionFunc = prevList, prevRemove })
	removed := realRemoval(t)

	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the unit removed\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
	}
	if len(rmCalls) != 0 {
		t.Fatalf("the reap ran claude rm: %q", rmCalls)
	}
	if listCalls != 2 {
		t.Fatalf("listed %d times; want twice: the session step's and the last session check's before the removals", listCalls)
	}
}

func TestPassSessionStep_ASessionAbsentFromTheListingGetsNoCall(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	fake := fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}}
	installFakeClaudeSessions(t, &fake)
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 {
		t.Fatalf("reaped %d; want the unit removed\nstderr:\n%s", res.Reaped, f.stderr.String())
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran for a session the listing doesn't hold: %q", fake.removed)
	}
}

// destroyVetSetup is a workspace with instances alpha and beta, alpha mapped
// to ownerSID, HOME holding ownerSID's job directory, and the listing
// faked to list the session, stopped. It returns the root, the job
// directory and the fake.
func destroyVetSetup(t *testing.T, force, wholeWorkspace bool, confirm string) (string, string, *fakeClaudeSessions) {
	t.Helper()
	_, _, jobDir := vetHome(t, ownerSID[:8])
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	mapNamedSession(t, root, ownerSID, filepath.Join(root, "alpha"), "fix-thing")
	fake := &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: ownerSID[:8], SessionID: ownerSID}}}
	installFakeClaudeSessions(t, fake)
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, force, wholeWorkspace, confirm)
	return root, jobDir, fake
}

func setKeepSession(t *testing.T, keep bool) {
	t.Helper()
	prev := destroyKeepSession
	destroyKeepSession = keep
	t.Cleanup(func() { destroyKeepSession = prev })
}

func TestDestroyVet_AFailingJobDirectoryStopsDestroyEvenUnderForce(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, true, false, "")
	openChainAbove(t, jobDir)
	if err := os.Chmod(jobDir, 0o777); err != nil {
		t.Fatal(err)
	}
	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") || !names(err.Error(), jobDir) {
		t.Fatalf("err = %v; want destroy stopped with %s named", err, jobDir)
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
	assertInstancesExist(t, root, "alpha", "beta")
	if !mappingExists(t, root, ownerSID) {
		t.Fatal("the session's mapping is gone")
	}
}

// TestDestroyVet_AGroupWritableJobDirectoryNamesTheFix: a job directory a
// Claude daemon under umask 0002 made (mode 775) stops destroy, and the
// refusal names the fix, the one directory's group and other write, not
// recursive. destroy changes no mode itself.
func TestDestroyVet_AGroupWritableJobDirectoryNamesTheFix(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, false, "")
	openChainAbove(t, jobDir)
	if err := os.Chmod(jobDir, 0o777); err != nil {
		t.Fatal(err)
	}
	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "writable by group or others (mode 777)") {
		t.Fatalf("err = %v; want destroy stopped on the job directory's mode", err)
	}
	if want := "chmod go-w " + jobDir + " (not recursive) and run this again"; !strings.Contains(err.Error(), want) {
		t.Errorf("refusal doesn't name the fix %q:\n%v", want, err)
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
	if info, serr := os.Lstat(jobDir); serr != nil || info.Mode().Perm() != 0o777 {
		t.Errorf("destroy changed the job directory's mode: %v (%v)", info.Mode().Perm(), serr)
	}
	assertInstancesExist(t, root, "alpha", "beta")
}

func TestDestroyVet_AnInnerLinkStopsTheWholeWorkspace(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, true, "testws")
	link, marker := innerLink(t, jobDir)
	err := runDestroy(destroyCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") || !names(err.Error(), link) {
		t.Fatalf("err = %v; want destroy --workspace stopped with %s named", err, link)
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
	assertInstancesExist(t, root, "alpha", "beta")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the link's target changed: %v", err)
	}
}

func TestDestroyVet_KeepSessionVetsNothing(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, true, false, "")
	setKeepSession(t, true)
	if err := os.Chmod(jobDir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy --keep-session: %v", err)
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
	if _, err := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Fatalf("alpha should be gone: %v", err)
	}
}

func TestDestroyVet_ACleanJobDirectoryLetsDestroyRemoveTheSession(t *testing.T) {
	root, _, fake := destroyVetSetup(t, true, false, "")
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if len(fake.removed) != 1 || fake.removed[0] != ownerSID[:8] {
		t.Fatalf("claude rm calls %q; want one for %s", fake.removed, ownerSID[:8])
	}
	if _, err := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Fatalf("alpha should be gone: %v", err)
	}
}

// TestDestroyVet_ASystemBinaryShimLetsDestroyRemoveTheSession: a job
// directory holding a PATH shim to a system binary, tmp/bash32/sh ->
// /bin/sh, passes the vet, and destroy removes the session with no hand
// step and no --force. The vet leaves the shim and /bin/sh alone; claude rm
// (faked here) removes the link, never what it points at.
func TestDestroyVet_ASystemBinaryShimLetsDestroyRemoveTheSession(t *testing.T) {
	skipUnlessSystemShellForVet(t)
	root, jobDir, fake := destroyVetSetup(t, false, false, "")
	shimDir := filepath.Join(jobDir, "tmp", "bash32")
	if err := os.MkdirAll(shimDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(jobDir, "tmp"), shimDir} {
		if err := os.Chmod(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	shim := filepath.Join(shimDir, "sh")
	if err := os.Symlink("/bin/sh", shim); err != nil {
		t.Fatal(err)
	}
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if len(fake.removed) != 1 || fake.removed[0] != ownerSID[:8] {
		t.Fatalf("claude rm calls %q; want one for %s", fake.removed, ownerSID[:8])
	}
	if _, err := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Fatalf("alpha should be gone: %v", err)
	}
	// The job directory sits under the test's HOME, outside the destroyed
	// instance, and claude rm is faked, so the shim is still there: the vet
	// only read it.
	if _, err := os.Lstat(shim); err != nil {
		t.Fatalf("the vet disturbed the shim: %v", err)
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Fatalf("/bin/sh: %v", err)
	}
}

// skipUnlessSystemShellForVet skips a test that shims the host's real
// /bin/sh unless /bin/sh resolves to a file directly inside /bin, /sbin,
// /usr/bin or /usr/sbin, with the file and the directory both owned by uid
// 0: the only shims the job-directory vet accepts. A host where it doesn't,
// such as NixOS or a rootless container that shows files as nobody, would
// refuse the shim by design.
func skipUnlessSystemShellForVet(t *testing.T) {
	t.Helper()
	resolved, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Skipf("skipping: /bin/sh doesn't resolve on this host: %v", err)
	}
	dir := filepath.Dir(resolved)
	switch dir {
	case "/bin", "/sbin", "/usr/bin", "/usr/sbin":
	default:
		t.Skipf("skipping: /bin/sh resolves to %s, outside the system binary set", resolved)
	}
	for _, p := range []string{dir, resolved} {
		info, err := os.Lstat(p)
		if err != nil {
			t.Skipf("skipping: %s can't be read: %v", p, err)
		}
		if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
			t.Skipf("skipping: %s isn't owned by uid 0 on this host", p)
		}
	}
}

func TestDestroyVet_AnInvalidConfigDirectoryStopsDestroy(t *testing.T) {
	root, _, fake := destroyVetSetup(t, true, false, "")
	t.Setenv("CLAUDE_CONFIG_DIR", "relative/cfg")
	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "CLAUDE_CONFIG_DIR") {
		t.Fatalf("err = %v; want destroy stopped with the variable named", err)
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
	assertInstancesExist(t, root, "alpha", "beta")
}

func TestRetaskRemoveCopy_AFailingVetLeavesTheCopyWithThePathNamed(t *testing.T) {
	_, _, jobDir := vetHome(t, "cccccccc")
	link, marker := innerLink(t, jobDir)
	log := loggingClaude(t, "", 0)
	root := canonicalTempDir(t)
	inst := filepath.Join(root, "inst")
	if err := os.Mkdir(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	copyRow := removalpass.ClaudeSessionRow{ID: "cccccccc", SessionID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", Cwd: inst}
	fake := fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{copyRow}}
	installFakeClaudeSessions(t, &fake)
	removalpass.RemoveClaudeSessionFunc = removalpass.RealRemoveClaudeSession

	cc := newClaudeCalls(root)
	defer cc.Close()
	r := &retaskRun{
		ctx: removalpass.WithClaudeCalls(context.Background(), cc),
		v:   workerView{SessionID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", ShortID: "dddddddd", InstancePath: inst, Root: root},
	}
	// The wake's listing showed a pid, which has no process behind it now.
	noProcessBehindPIDs(t)
	copyRow.PID = 4242
	ok, why, _ := r.removeCopy(copyRow, map[string]bool{})
	if ok || !names(why, link) {
		t.Fatalf("removeCopy = %v, %q; want the copy left with %s named", ok, why, link)
	}
	if got := claudeLog(t, log); got != nil {
		t.Fatalf("claude ran: %q", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the link's target changed: %v", err)
	}
}

// A named pipe in a job directory keeps destroy the same way a link does.
func TestDestroyVet_ANamedPipeStopsDestroy(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, true, false, "")
	pipe := filepath.Join(jobDir, "scratch", "out")
	if err := os.Remove(pipe); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "a named pipe at ") || !names(err.Error(), pipe) {
		t.Fatalf("err = %v; want the pipe named", err)
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
	assertInstancesExist(t, root, "alpha")
}

// openChainAbove opens the two directories above a job directory (the config
// directory and the jobs root) to search, so no closed directory excuses a
// write bit on the job directory and the vet judges its mode.
func openChainAbove(t *testing.T, jobDir string) {
	t.Helper()
	for _, d := range []string{filepath.Dir(jobDir), filepath.Dir(filepath.Dir(jobDir))} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}
