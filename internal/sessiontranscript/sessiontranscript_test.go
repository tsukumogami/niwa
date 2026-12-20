package sessiontranscript

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
)

const testSession = "11111111-2222-4333-8444-555555555555"

// fixture is a Claude Code directory and one instance beside it.
type fixture struct {
	t        *testing.T
	claude   string
	instance string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, claude: filepath.Join(dir, "claude"), instance: filepath.Join(dir, "ws", "rs+work")}
	f.mkdir(f.instance)
	f.mkdir(filepath.Join(f.claude, "projects"))
	return f
}

func (f *fixture) mkdir(dir string) {
	f.t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
}

// worktree makes a worktree directory inside the instance.
func (f *fixture) worktree(name string) string {
	wt := filepath.Join(f.instance, ".niwa", "worktrees", name)
	f.mkdir(wt)
	return wt
}

// path is where a session working in dir has its transcript.
func (f *fixture) path(dir string) string {
	return filepath.Join(f.claude, "projects", claudeconfig.EncodeProjectDir(dir), testSession+".jsonl")
}

// turn is one transcript line, written at minute min.
func turn(cwd string, min int) string {
	b, _ := json.Marshal(map[string]any{
		"type": "user", "cwd": cwd,
		"timestamp": time.Date(2026, 3, 1, 10, min, 0, 0, time.UTC).Format(time.RFC3339),
	})
	return string(b)
}

// write puts lines in the transcript of the folder dir stands for.
func (f *fixture) write(dir string, lines ...string) string {
	f.t.Helper()
	p := f.path(dir)
	f.mkdir(filepath.Dir(p))
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) touch(path string, min int) {
	f.t.Helper()
	at := time.Date(2026, 3, 1, 10, min, 0, 0, time.UTC)
	if err := os.Chtimes(path, at, at); err != nil {
		f.t.Fatal(err)
	}
}

// job writes the session's job state.
func (f *fixture) job(fields map[string]any) {
	f.t.Helper()
	doc := map[string]any{"sessionId": testSession}
	for k, v := range fields {
		doc[k] = v
	}
	b, err := json.Marshal(doc)
	if err != nil {
		f.t.Fatal(err)
	}
	dir := filepath.Join(f.claude, "jobs", testSession[:8])
	f.mkdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), b, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) find(deep bool) (Found, error) {
	return Find(Query{ClaudeDir: f.claude, Instance: f.instance, SessionID: testSession, Deep: deep})
}

// wantFound checks both modes, or Deep alone when cheap is false.
func (f *fixture) wantFound(cheap bool, want Found) {
	f.t.Helper()
	for _, deep := range []bool{true, false} {
		if !deep && !cheap {
			continue
		}
		got, err := f.find(deep)
		if err != nil || got != want {
			f.t.Errorf("Find(deep %v) = %+v, %v, want %+v", deep, got, err, want)
		}
	}
}

func (f *fixture) wantMissing(rejected ...string) *NotFoundError {
	f.t.Helper()
	_, err := f.find(true)
	var missing *NotFoundError
	if !errors.As(err, &missing) || !errors.Is(err, fs.ErrNotExist) {
		f.t.Fatalf("Find = %v, want a NotFoundError", err)
	}
	var got []string
	for _, r := range missing.Rejected {
		got = append(got, r.Path)
		if !strings.Contains(err.Error(), r.Path) {
			f.t.Errorf("%q doesn't name the file it didn't take, %s", err, r.Path)
		}
	}
	if strings.Join(got, "\n") != strings.Join(rejected, "\n") {
		f.t.Errorf("rejected %q, want %q", got, rejected)
	}
	root := filepath.Dir(f.path(f.instance))
	if !strings.Contains(err.Error(), root) {
		f.t.Errorf("%q doesn't name %s, where niwa looked", err, root)
	}
	return missing
}

func TestFindAtInstanceRoot(t *testing.T) {
	f := newFixture(t)
	p := f.write(f.instance, turn(f.instance, 1))
	f.wantFound(true, Found{Path: p, Dir: f.instance})
}

// A transcript at the root whose lines name no directory is accepted: niwa
// started the session there.
func TestFindAtRootWithoutRecord(t *testing.T) {
	f := newFixture(t)
	p := f.write(f.instance, `{"type":"summary"}`)
	f.wantFound(true, Found{Path: p, Dir: f.instance})
}

// A worker can work in a worktree with its transcript still at the root.
func TestFindUnmovedTranscriptOfWorktreeWorker(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	p := f.write(f.instance, turn(f.instance, 1), turn(wt, 2))
	f.job(map[string]any{"cwd": f.instance, "worktreePath": wt})
	f.wantFound(true, Found{Path: p, Dir: f.instance})
}

func TestFindInWorktree(t *testing.T) {
	for _, c := range []struct {
		name  string
		job   func(wt, path string) map[string]any
		cheap bool
	}{
		{"job state names the directory", func(wt, _ string) map[string]any { return map[string]any{"cwd": wt} }, true},
		{"job state names the file", func(_, p string) map[string]any { return map[string]any{"linkScanPath": p} }, true},
		{"job state stale", func(wt, _ string) map[string]any { return map[string]any{"cwd": filepath.Dir(wt)} }, false},
		{"job state of other types", func(string, string) map[string]any { return map[string]any{"cwd": 3, "linkScanPath": true} }, false},
		{"no job state", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			wt := f.worktree("niwa-a")
			// The last line's directory needn't be the folder's.
			p := f.write(wt, turn(f.instance, 1), turn(wt, 2), turn(filepath.Join(wt, "internal"), 3))
			if c.job != nil {
				f.job(c.job(wt, p))
			}
			f.wantFound(c.cheap, Found{Path: p, Dir: wt})
		})
	}
}

// The directory is read from the middle of a long transcript when its ends
// don't name it.
func TestFindReadsLongTranscript(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	pad := strings.Repeat(turn(f.instance, 1)+"\n", 2*windowBytes/len(turn(f.instance, 1)))
	p := f.write(wt, pad+turn(wt, 2)+"\n"+pad)
	f.wantFound(false, Found{Path: p, Dir: wt})
}

// With a file in two folders the one with the latest turn is the current one,
// whatever the modification times and the job state say.
func TestFindTwoFilesTakesLatestTurn(t *testing.T) {
	for _, c := range []struct {
		name           string
		rootMin, wtMin int
		wantRoot       bool
	}{{"worktree later", 1, 2, false}, {"root later", 3, 2, true}} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			wt := f.worktree("niwa-a")
			atRoot := f.write(f.instance, turn(f.instance, c.rootMin))
			atWt := f.write(wt, turn(wt, c.wtMin))
			want, older := Found{Path: atWt, Dir: wt}, atRoot
			jobCwd := f.instance
			if c.wantRoot {
				want, older, jobCwd = Found{Path: atRoot, Dir: f.instance}, atWt, wt
			}
			f.touch(want.Path, 1)
			f.touch(older, 30)
			f.job(map[string]any{"cwd": jobCwd, "worktreePath": wt})
			f.wantFound(true, want)
		})
	}
}

// A side chain's turn isn't the session's own, so it doesn't make a file the
// current one.
func TestFindTwoFilesIgnoresSidechain(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	f.write(f.instance, turn(f.instance, 1), strings.Replace(turn(f.instance, 9), "{", `{"isSidechain":true,`, 1))
	p := f.write(wt, turn(wt, 2))
	f.wantFound(false, Found{Path: p, Dir: wt})
}

func TestFindTwoFilesWithoutTurnTimes(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	line := func(cwd string) string { return `{"type":"user","cwd":"` + cwd + `"}` }
	atRoot, atWt := f.write(f.instance, line(f.instance)), f.write(wt, line(wt))
	f.touch(atRoot, 1)
	f.touch(atWt, 2)
	f.wantFound(false, Found{Path: atWt, Dir: wt})
	f.touch(atRoot, 2)
	f.wantFound(false, Found{Path: atRoot, Dir: f.instance})
	f.job(map[string]any{"cwd": wt})
	f.wantFound(true, Found{Path: atWt, Dir: wt})
}

func TestFindRemovedWorktree(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	p := f.write(wt, turn(wt, 1))
	f.job(map[string]any{"cwd": wt})
	if err := os.Remove(wt); err != nil {
		t.Fatal(err)
	}
	f.wantFound(true, Found{Path: p, Dir: wt, DirGone: true})
	// A link put in its place isn't the directory the folder is named for.
	if err := os.Symlink(f.instance, wt); err != nil {
		t.Fatal(err)
	}
	f.wantFound(true, Found{Path: p, Dir: wt, DirGone: true})
}

// A removed instance is the caller's to judge.
func TestFindRemovedInstance(t *testing.T) {
	f := newFixture(t)
	p := f.write(f.instance, turn(f.instance, 1))
	if err := os.Remove(f.instance); err != nil {
		t.Fatal(err)
	}
	f.wantFound(true, Found{Path: p, Dir: f.instance})
}

func TestFindMissing(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	f.job(map[string]any{"cwd": wt})
	// Another session's file doesn't count.
	other := f.write(wt, turn(wt, 1))
	if err := os.Rename(other, filepath.Join(filepath.Dir(other), "99999999-2222-4333-8444-555555555555.jsonl")); err != nil {
		t.Fatal(err)
	}
	missing := f.wantMissing()
	if want := filepath.Dir(f.path(wt)); !strings.Contains(missing.Error(), want) {
		t.Errorf("%q doesn't name %s, where niwa looked", missing, want)
	}
}

// Another instance's file isn't accepted, whatever its folder's name or the
// job state say.
func TestFindRejectsAnotherInstance(t *testing.T) {
	t.Run("name starts the same", func(t *testing.T) {
		f := newFixture(t)
		other := f.instance + "-2"
		f.mkdir(other)
		f.wantMissing(f.write(other, turn(other, 1)))
	})
	t.Run("same folder", func(t *testing.T) {
		f := newFixture(t)
		// "+" and "-" both encode to "-".
		other := filepath.Join(filepath.Dir(f.instance), "rs-work")
		f.wantMissing(f.write(f.instance, turn(other, 1)))
		if f.path(other) != f.path(f.instance) {
			t.Fatal("the two directories should share a folder")
		}
	})
	t.Run("job state names it", func(t *testing.T) {
		f := newFixture(t)
		other := filepath.Join(filepath.Dir(f.instance), "elsewhere")
		p := f.write(other, turn(other, 1))
		f.job(map[string]any{"cwd": other, "linkScanPath": p})
		f.wantMissing(p)
	})
	t.Run("nothing names its directory", func(t *testing.T) {
		f := newFixture(t)
		f.wantMissing(f.write(f.worktree("niwa-a"), `{"type":"summary"}`))
	})
	t.Run("directory links outside", func(t *testing.T) {
		f := newFixture(t)
		out := filepath.Join(filepath.Dir(f.instance), "outside")
		f.mkdir(out)
		link := filepath.Join(f.instance, "link")
		if err := os.Symlink(out, link); err != nil {
			t.Fatal(err)
		}
		f.wantMissing(f.write(link, turn(link, 1)))
	})
}

// A rejected file doesn't hide the worker's own, even when it is newer.
func TestFindPassesOverAnotherInstancesFile(t *testing.T) {
	f := newFixture(t)
	other := f.instance + "-2"
	f.mkdir(other)
	f.write(other, turn(other, 9))
	p := f.write(f.instance, turn(f.instance, 1))
	f.wantFound(true, Found{Path: p, Dir: f.instance})
}

func TestFindUnreadable(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	f.job(map[string]any{"cwd": wt})
	p := f.path(wt)
	f.mkdir(filepath.Dir(p))
	// A symlink fails the open whoever runs the test, root included.
	if err := os.Symlink(filepath.Join(wt, "elsewhere"), p); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		_, err := f.find(true)
		var unreadable *UnreadableError
		if !errors.As(err, &unreadable) || unreadable.Path != p || unreadable.AtRoot || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Find = %v, want an UnreadableError for %s that isn't fs.ErrNotExist", err, p)
		}
	}
	check()

	// An older readable copy isn't taken in its place; a newer one is.
	atRoot := f.write(f.instance, turn(f.instance, 1))
	f.touch(atRoot, 1)
	check()
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(atRoot, later, later); err != nil {
		t.Fatal(err)
	}
	f.wantFound(true, Found{Path: atRoot, Dir: f.instance})
}

func TestFindUnreadableAtRoot(t *testing.T) {
	f := newFixture(t)
	f.mkdir(f.path(f.instance))
	_, err := f.find(true)
	var unreadable *UnreadableError
	if !errors.As(err, &unreadable) || !unreadable.AtRoot {
		t.Errorf("Find = %v, want an UnreadableError at the root", err)
	}
}

// A folder that can't be opened is not a missing transcript, and an older
// copy isn't taken when the job state says the transcript is in it.
func TestFindClosedFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads any folder")
	}
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	f.job(map[string]any{"cwd": wt})
	folder := filepath.Dir(f.write(wt, turn(wt, 2)))
	f.write(f.instance, turn(f.instance, 1))
	if err := os.Chmod(folder, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(folder, 0o700) })
	_, err := f.find(true)
	var unreadable *UnreadableError
	if !errors.As(err, &unreadable) {
		t.Errorf("Find = %v, want an UnreadableError", err)
	}
}

// With the project folders unlistable, a transcript elsewhere can't be ruled
// out, so nothing is reported missing; one at the root is still found.
func TestFindUnlistableProjects(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root lists any folder")
	}
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	f.write(wt, turn(wt, 1))
	projects := filepath.Join(f.claude, "projects")
	if err := os.Chmod(projects, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(projects, 0o700) })
	_, err := f.find(true)
	var unreadable *UnreadableError
	if !errors.As(err, &unreadable) || unreadable.Path != projects {
		t.Errorf("Find = %v, want an UnreadableError for %s", err, projects)
	}
	p := f.write(f.instance, turn(f.instance, 2))
	f.wantFound(true, Found{Path: p, Dir: f.instance})
}

// A resumed session's transcript has its new id and its job state the old one.
func TestFindJobID(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("niwa-a")
	f.job(map[string]any{"cwd": wt})
	const running = "99999999-2222-4333-8444-555555555555"
	p := filepath.Join(filepath.Dir(f.write(wt, turn(wt, 1))), running+".jsonl")
	if err := os.Rename(f.path(wt), p); err != nil {
		t.Fatal(err)
	}
	got, err := Find(Query{ClaudeDir: f.claude, Instance: f.instance, SessionID: running, JobID: testSession})
	if want := (Found{Path: p, Dir: wt}); err != nil || got != want {
		t.Errorf("Find = %+v, %v, want %+v", got, err, want)
	}
}

// An instance reached through a symlink keeps the name the caller gave it.
func TestFindThroughSymlinkedInstance(t *testing.T) {
	f := newFixture(t)
	p := f.write(f.instance, turn(f.instance, 1))
	link := filepath.Join(filepath.Dir(f.instance), "alias")
	if err := os.Symlink(f.instance, link); err != nil {
		t.Fatal(err)
	}
	f.instance = link
	f.wantFound(true, Found{Path: p, Dir: link})
}

func TestFindRefusesBadQuery(t *testing.T) {
	for _, q := range []Query{
		{ClaudeDir: "/c", Instance: "rel", SessionID: testSession},
		{Instance: "/i", SessionID: testSession},
		{ClaudeDir: "/c", Instance: "/i"},
		{ClaudeDir: "/c", Instance: "/i", SessionID: "../x"},
		{ClaudeDir: "/c", Instance: "/i", SessionID: ".."},
	} {
		if _, err := Find(q); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Find(%+v) = %v, want an error that isn't fs.ErrNotExist", q, err)
		}
	}
}
