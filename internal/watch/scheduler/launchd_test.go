package scheduler

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

const testUID = 501

// fakeLaunchctl answers launchctl bootstrap, bootout and print, keeping
// whether the agent is loaded. onBootstrap runs when bootstrap arrives.
type fakeLaunchctl struct {
	t           *testing.T
	loaded      bool
	onBootstrap func(c Command)
}

func (l *fakeLaunchctl) handle(c Command) (Result, error) {
	if c.Name != "launchctl" || len(c.Args) == 0 {
		l.t.Errorf("fake launchctl got %s", c.String())
		return Result{ExitCode: 127}, nil
	}
	switch c.Args[0] {
	case "bootstrap":
		if l.onBootstrap != nil {
			l.onBootstrap(c)
		}
		l.loaded = true
		return Result{}, nil
	case "bootout":
		if !l.loaded {
			return Result{ExitCode: 3, Stderr: []byte("Boot-out failed: 3: No such process\n")}, nil
		}
		l.loaded = false
		return Result{}, nil
	case "print":
		if l.loaded {
			return Result{Stdout: []byte("state = running\n")}, nil
		}
		return Result{ExitCode: 113, Stderr: []byte("Could not find service\n")}, nil
	}
	l.t.Errorf("fake launchctl got %s", c.String())
	return Result{ExitCode: 127}, nil
}

func newLaunchd(t *testing.T) (Launchd, *fakeRunner, *fakeLaunchctl) {
	t.Helper()
	guardRealBinaries(t)
	lc := &fakeLaunchctl{t: t}
	r := &fakeRunner{t: t, handler: lc.handle}
	return Launchd{Runner: r, UID: testUID}, r, lc
}

func TestLaunchdRenderGolden(t *testing.T) {
	spec := testSpec(t)
	spec.Root = `/work/my ws <a & b> "q" --x`
	spec.NiwaPath = "/opt/tools&co/niwa"
	spec.Env = append(spec.Env, EnvVar{Name: "NO_PROXY", Value: `<local>,a&b,'q'`})
	r, err := Launchd{UID: testUID}.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Files) != 1 {
		t.Fatalf("got %d files, want the plist", len(r.Files))
	}
	f := r.Files[0]
	if f.Mode != 0o644 {
		t.Errorf("plist mode %o, want 0644", f.Mode)
	}
	if f.Path != filepath.Join(spec.Home, "Library", "LaunchAgents", "dev.niwa.watch.myws-01234567.plist") {
		t.Errorf("plist path %s", f.Path)
	}
	golden(t, "launchd.plist", spec.Home, string(f.Content))
	if bytes.Contains(f.Content, []byte("KeepAlive")) {
		t.Error("the plist carries KeepAlive")
	}
	if r.LogPath != LogPath(spec.Home, spec.Key) || r.LogHint != r.LogPath {
		t.Errorf("log %q hint %q", r.LogPath, r.LogHint)
	}
	want := "launchctl bootstrap gui/501 " + f.Path
	if len(r.Commands) != 1 || r.Commands[0].String() != shellQuoteAll(want) {
		t.Errorf("commands %v", r.Commands)
	}

	// The plist parses as XML, and every value reads back exactly.
	var strs []string
	dec := xml.NewDecoder(bytes.NewReader(f.Content))
	inString := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("the plist isn't well-formed XML: %v", err)
		}
		switch tk := tok.(type) {
		case xml.StartElement:
			inString = tk.Name.Local == "string"
		case xml.EndElement:
			inString = false
		case xml.CharData:
			if inString {
				strs = append(strs, string(tk))
			}
		}
	}
	joined := strings.Join(strs, "\n")
	for _, v := range []string{spec.Root, spec.NiwaPath, `<local>,a&b,'q'`, "--scheduled", LogPath(spec.Home, spec.Key)} {
		if !strings.Contains(joined, v) {
			t.Errorf("value %q doesn't read back from the plist", v)
		}
	}
}

// shellQuoteAll renders a command line the way Command.String does.
func shellQuoteAll(line string) string {
	parts := strings.Fields(line)
	c := Command{Name: parts[0], Args: parts[1:]}
	return c.String()
}

func TestXMLComment(t *testing.T) {
	for in, want := range map[string]string{
		"a--b":  "a-&#45;b",
		"a---b": "a-&#45;-b",
		"-->":   "-&#45;>",
		"a-b":   "a-b",
	} {
		if got := xmlComment(in); got != want {
			t.Errorf("xmlComment(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(xmlComment(in), "--") {
			t.Errorf("xmlComment(%q) holds --", in)
		}
	}
}

func TestLaunchdRefusesControlCharacters(t *testing.T) {
	for _, mutate := range []func(*Spec){
		func(s *Spec) { s.Root = "/work/a\nb" },
		func(s *Spec) { s.Env = []EnvVar{{Name: "LANG", Value: "C\x00"}} },
	} {
		spec := testSpec(t)
		mutate(&spec)
		if _, err := (Launchd{}).Render(spec); err == nil {
			t.Errorf("launchd rendered %+v", spec)
		}
	}
}

// TestLaunchdLoadCreatesLogBeforeBootstrap checks that watch.log exists at
// 0600 and the plist at 0644 by the time bootstrap runs, so launchd's
// StandardOutPath opens a private file that is already there.
func TestLaunchdLoadCreatesLogBeforeBootstrap(t *testing.T) {
	d, r, lc := newLaunchd(t)
	spec := testSpec(t)
	sawBootstrap := false
	lc.onBootstrap = func(c Command) {
		sawBootstrap = true
		info, err := os.Lstat(LogPath(spec.Home, spec.Key))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			t.Errorf("watch.log at bootstrap: %v %v, want a 0600 file", info, err)
		}
		info, err = os.Stat(LaunchdPlistPath(spec.Home, spec.ID))
		if err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("plist at bootstrap: %v %v, want 0644", info, err)
		}
		if strings.Join(c.Args, " ") != "bootstrap gui/501 "+LaunchdPlistPath(spec.Home, spec.ID) {
			t.Errorf("bootstrap args %v", c.Args)
		}
	}
	if err := d.Load(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if !sawBootstrap {
		t.Fatalf("no bootstrap: %v", r.lines())
	}
	r.calls = nil
	if err := d.Prove(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if err := d.Arm(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if err := d.Disarm(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 0 || len(r.started) != 0 {
		t.Errorf("prove, arm or disarm ran %v %v", r.lines(), r.started)
	}
}

func TestLaunchdInstallOutcomes(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name       string
		status     *watch.PassStatus
		verdict    Verdict
		wantErr    bool
		wantLoaded bool
	}{
		{"ok", &watch.PassStatus{LastStart: start, Outcome: watch.OutcomeOK}, VerdictOK, false, true},
		{"waiting", &watch.PassStatus{LastStart: start, Outcome: watch.OutcomeWaiting}, VerdictWaiting, false, true},
		{"failed", &watch.PassStatus{LastStart: start, Outcome: watch.OutcomeFailed, Error: "preflight: gh moved"}, VerdictFailed, true, false},
		// A record an earlier pass left behind, failed or not, never counts.
		{"stale record", &watch.PassStatus{LastStart: start.Add(-time.Second), Outcome: watch.OutcomeFailed}, VerdictNone, false, true},
		{"none", nil, VerdictNone, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, r, lc := newLaunchd(t)
			spec := testSpec(t)
			plantRecordFiles(t, spec)
			clock := &fakeClock{now: start}
			in := Installer{Driver: d, Clock: clock, ReadStatus: func() (*watch.PassStatus, error) { return c.status, nil }}
			res, err := in.Install(context.Background(), spec)
			if (err != nil) != c.wantErr {
				t.Fatalf("err %v", err)
			}
			if res.Verdict != c.verdict {
				t.Errorf("verdict %s, want %s", res.Verdict, c.verdict)
			}
			if c.verdict == VerdictNone && clock.now.Sub(start) < ProofWait {
				t.Errorf("gave up after %s", clock.now.Sub(start))
			}
			if lc.loaded != c.wantLoaded {
				t.Errorf("loaded %v, want %v; ran %v", lc.loaded, c.wantLoaded, r.lines())
			}
			_, plistErr := os.Lstat(LaunchdPlistPath(spec.Home, spec.ID))
			if c.wantLoaded == os.IsNotExist(plistErr) {
				t.Errorf("plist present %v, want %v", plistErr == nil, c.wantLoaded)
			}
			got := strings.Join(r.lines(), "\n")
			if strings.Count(got, "bootstrap") != 1 {
				t.Errorf("ran:\n%s\nwant one bootstrap", got)
			}
			if c.wantErr {
				if !strings.Contains(got, "launchctl bootout gui/501/dev.niwa.watch.myws-01234567") {
					t.Errorf("a failed proof didn't boot the agent out:\n%s", got)
				}
				for _, p := range RecordFiles(spec.Home, spec.Key) {
					if _, err := os.Lstat(p); !os.IsNotExist(err) {
						t.Errorf("%s left behind", p)
					}
				}
			} else if strings.Contains(got, "bootout") {
				t.Errorf("booted out after %s:\n%s", c.name, got)
			}
			if len(r.started) != 0 {
				t.Errorf("started %v; launchd's own RunAtLoad runs the proof", r.started)
			}
		})
	}
}

// TestLaunchdRemoveBootsOutUnderLock checks that remove takes the pass lock
// before it boots the agent out, then deletes the plist.
func TestLaunchdRemoveBootsOutUnderLock(t *testing.T) {
	d, r, lc := newLaunchd(t)
	spec := testSpec(t)
	plantRecordFiles(t, spec)
	if err := d.Load(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	r.calls = nil
	var order []string
	locked := false
	r.handler = func(c Command) (Result, error) {
		if len(c.Args) > 0 && c.Args[0] == "bootout" && !locked {
			t.Error("bootout ran without the pass lock")
		}
		order = append(order, c.Args[0])
		return lc.handle(c)
	}
	rm := Remover{Driver: d, Clock: &fakeClock{}, Lock: func() (func(), error) {
		order = append(order, "lock")
		locked = true
		return func() { locked = false; order = append(order, "release") }, nil
	}}
	if err := rm.Remove(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(order, " "); got != "lock print bootout release" {
		t.Errorf("order %q", got)
	}
	if lc.loaded {
		t.Error("the agent is still loaded")
	}
	if _, err := os.Lstat(LaunchdPlistPath(spec.Home, spec.ID)); !os.IsNotExist(err) {
		t.Error("the plist survived")
	}
	// A second remove finds nothing loaded and nothing to delete.
	order = nil
	if err := rm.Remove(context.Background(), spec); err != nil {
		t.Errorf("second remove: %v", err)
	}
	if strings.Contains(strings.Join(order, " "), "bootout") {
		t.Errorf("second remove ran %v", order)
	}
}

func TestLaunchdUnloadLeavesSymlinkAndRefusesBadID(t *testing.T) {
	d, _, _ := newLaunchd(t)
	spec := testSpec(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(LaunchdAgentDir(spec.Home), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := LaunchdPlistPath(spec.Home, spec.ID)
	if err := os.Symlink(victim, plist); err != nil {
		t.Fatal(err)
	}
	err := d.Unload(context.Background(), spec)
	var nr *NotRegularError
	if !errors.As(err, &nr) || nr.Path != plist {
		t.Errorf("err %v, want the symlink left alone", err)
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Error("followed the symlink")
	}
	for _, bad := range []string{"../../x", "A", strings.Repeat("a", 50)} {
		s := spec
		s.ID = bad
		if err := d.Unload(context.Background(), s); err == nil {
			t.Errorf("unloaded id %q", bad)
		}
	}
}

func TestLaunchdState(t *testing.T) {
	d, _, lc := newLaunchd(t)
	spec := testSpec(t)
	st, err := d.State(context.Background(), spec)
	if err != nil || st.Installed || st.Armed {
		t.Errorf("before install: %+v %v", st, err)
	}
	if err := d.Load(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	st, _ = d.State(context.Background(), spec)
	if !st.Installed || !st.Armed || !strings.Contains(st.Detail, "loaded") {
		t.Errorf("after load: %+v", st)
	}
	lc.loaded = false
	st, _ = d.State(context.Background(), spec)
	if !st.Installed || st.Armed || !strings.Contains(st.Detail, "not loaded") {
		t.Errorf("booted out: %+v", st)
	}
}

func TestFindUnitsLaunchd(t *testing.T) {
	guardRealBinaries(t)
	spec := testSpec(t)
	r, err := Launchd{UID: testUID}.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	dir := LaunchdAgentDir(spec.Home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.Files[0].Path, r.Files[0].Content, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dev.niwa.watch.Bad_ID.plist", "dev.niwa.watch.other-1.plist.bak", "com.example.agent.plist"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ct := &fakeCrontab{}
	units := FindUnits(context.Background(), spec.Home, &fakeRunner{t: t, handler: ct.handle})
	if len(units) != 1 {
		t.Fatalf("units %+v, want the one valid plist", units)
	}
	u := units[0]
	if u.ID != spec.ID || u.Driver != watch.DriverLaunchd || u.Key != spec.Key || u.Path != r.Files[0].Path {
		t.Errorf("unit %+v", u)
	}

	files := FindUnitFiles(spec.Home, spec.ID)
	if len(files) != 1 || files[0].Driver != watch.DriverLaunchd || files[0].Key != spec.Key {
		t.Errorf("unit files %+v", files)
	}
	if got := FindUnitFiles(spec.Home, "other-01234567"); len(got) != 0 {
		t.Errorf("unit files for another id %+v", got)
	}
	if got := FindUnitFiles(spec.Home, "../x"); got != nil {
		t.Errorf("unit files for a bad id %+v", got)
	}
}
