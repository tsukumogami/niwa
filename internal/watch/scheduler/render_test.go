package scheduler

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// golden compares got with testdata/name, rewriting it under -update. The
// test home directory varies, so it is replaced with $HOME first.
func golden(t *testing.T, name, home, got string) {
	t.Helper()
	got = strings.ReplaceAll(got, home, "$HOME")
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s (run with -update to create it): %v", path, err)
	}
	if got != string(want) {
		t.Errorf("%s differs from the golden file:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestSystemdRenderGolden(t *testing.T) {
	spec := testSpec(t)
	spec.Root = "/work/my ws %h $HOME"
	spec.NiwaPath = `/opt/my "tools"/niwa`
	spec.Env = append(spec.Env, EnvVar{Name: "NO_PROXY", Value: `a\b,%c,$d`})
	r, err := Systemd{}.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Files) != 2 {
		t.Fatalf("got %d files, want the service and the timer", len(r.Files))
	}
	for _, f := range r.Files {
		if f.Mode != 0o644 {
			t.Errorf("%s mode %o, want 0644", f.Path, f.Mode)
		}
	}
	golden(t, "systemd.service", spec.Home, string(r.Files[0].Content))
	golden(t, "systemd.timer", spec.Home, string(r.Files[1].Content))
	if !strings.HasSuffix(r.Files[0].Path, ".config/systemd/user/niwa-watch-myws-01234567.service") {
		t.Errorf("service path %s", r.Files[0].Path)
	}
	svc := string(r.Files[0].Content)
	for _, banned := range []string{"TimeoutStartSec", "RuntimeMaxSec", "Restart="} {
		if strings.Contains(svc, banned) {
			t.Errorf("the service carries %s", banned)
		}
	}
	if strings.Contains(string(r.Files[1].Content), "Persistent=") {
		t.Error("the timer carries Persistent=")
	}
}

func TestCronRenderGolden(t *testing.T) {
	spec := testSpec(t)
	r, err := Cron{}.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Files) != 0 {
		t.Errorf("cron renders %d files, want none", len(r.Files))
	}
	golden(t, "cron.block", spec.Home, r.CrontabBlock)
}

func TestSystemdQuote(t *testing.T) {
	cases := []struct {
		in             string
		dollar         bool
		want           string
		wantEnvironVal string
	}{
		{in: "/a b/niwa", dollar: true, want: `"/a b/niwa"`},
		{in: `/a"b/niwa`, dollar: true, want: `"/a\"b/niwa"`},
		{in: `/a'b/niwa`, dollar: true, want: `"/a'b/niwa"`},
		{in: `/a\b/niwa`, dollar: true, want: `"/a\\b/niwa"`},
		{in: "/a%h/niwa", dollar: true, want: `"/a%%h/niwa"`},
		{in: "/a$HOME/niwa", dollar: true, want: `"/a$$HOME/niwa"`},
		{in: "LANG=a$b%c", dollar: false, want: `"LANG=a$b%%c"`},
		{in: `X=a "b" \c`, dollar: false, want: `"X=a \"b\" \\c"`},
	}
	for _, c := range cases {
		if got := systemdQuote(c.in, c.dollar); got != c.want {
			t.Errorf("systemdQuote(%q, %v) = %s, want %s", c.in, c.dollar, got, c.want)
		}
	}
	if got := systemdPath("/a b/%h/$x"); got != "/a b/%%h/$x" {
		t.Errorf("systemdPath = %s", got)
	}
}

func TestSystemdRefusesRootItCantCarry(t *testing.T) {
	for _, root := range []string{"/work/ws ", `/work/ws\`, "/work/ws\t"} {
		spec := testSpec(t)
		spec.Root = root
		if _, err := (Systemd{}).Render(spec); err == nil {
			t.Errorf("root %q rendered", root)
		}
	}
}

func TestRenderRefusesControlCharacters(t *testing.T) {
	for _, mutate := range []func(*Spec){
		func(s *Spec) { s.Root = "/work/a\nb" },
		func(s *Spec) { s.NiwaPath = "/bin/ni\x1bwa" },
		func(s *Spec) { s.Env = []EnvVar{{Name: "LANG", Value: "C\r\nExecStart=/bin/evil"}} },
	} {
		spec := testSpec(t)
		mutate(&spec)
		if _, err := (Systemd{}).Render(spec); err == nil {
			t.Errorf("systemd rendered %+v", spec)
		}
		if _, err := (Cron{}).Render(spec); err == nil {
			t.Errorf("cron rendered %+v", spec)
		}
	}
}

// A root, niwa path or home directory with an invisible character is refused
// showing its code point, never the character, and saying what lifts it. The
// zero-width joiner, ordinary in many folder names, renders.
func TestRenderInvisibleCharacterInAPath(t *testing.T) {
	for what, set := range map[string]func(*Spec, string){
		"the workspace root": func(s *Spec, p string) { s.Root = p },
		"the niwa path":      func(s *Spec, p string) { s.NiwaPath = p },
		"the home directory": func(s *Spec, p string) { s.Home = p },
	} {
		for _, d := range []Driver{Systemd{}, Cron{}} {
			spec := testSpec(t)
			set(&spec, "/work/a\u202eb")
			_, err := d.Render(spec)
			if err == nil {
				t.Errorf("%s with U+202E rendered", what)
				continue
			}
			msg := err.Error()
			for _, want := range []string{what, "/work/a<U+202E>b", "rename", "then install again"} {
				if !strings.Contains(msg, want) {
					t.Errorf("%s: %+q doesn't say %q", what, msg, want)
				}
			}
			if strings.ContainsRune(msg, '\u202e') {
				t.Errorf("%s: %+q carries the raw character", what, msg)
			}

			spec = testSpec(t)
			set(&spec, "/work/a\u200db")
			if _, err := d.Render(spec); err != nil {
				t.Errorf("%s with a zero-width joiner: %v", what, err)
			}
		}
	}
}

func TestCronRefusesQuoteAndPercent(t *testing.T) {
	for _, mutate := range []func(*Spec){
		func(s *Spec) { s.Root = "/work/it's" },
		func(s *Spec) { s.Root = "/work/100%" },
		func(s *Spec) { s.NiwaPath = "/opt/it's/niwa" },
		func(s *Spec) { s.NiwaPath = "/opt/%/niwa" },
	} {
		spec := testSpec(t)
		mutate(&spec)
		if _, err := (Cron{}).Render(spec); err == nil {
			t.Errorf("cron rendered root %q niwa %q", spec.Root, spec.NiwaPath)
		}
	}
}

// TestRenderCarriesNoSecret plants secret-shaped values in the environment
// the caller hands Render: none may reach a unit or a block. Capture never
// hands one over, but Render must not write what it isn't given either way:
// the env it writes is exactly spec.Env.
func TestRenderCarriesNoSecret(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_secretvalue1")
	t.Setenv("MY_API_KEY", "secretvalue2")
	spec := testSpec(t)
	for _, d := range []Driver{Systemd{}, Cron{}, Launchd{}} {
		r, err := d.Render(spec)
		if err != nil {
			t.Fatal(err)
		}
		all := r.CrontabBlock
		for _, f := range r.Files {
			all += string(f.Content)
		}
		for _, secret := range []string{"ghp_secretvalue1", "secretvalue2"} {
			if strings.Contains(all, secret) {
				t.Errorf("%s rendered a secret value", d.Name())
			}
		}
	}
}

func TestID(t *testing.T) {
	cases := []struct{ name, key, want string }{
		{"MyWS", testKey, "myws-01234567"},
		{"my_ws.v2", testKey, "my-ws-v2-01234567"},
		{strings.Repeat("a", 60), testKey, strings.Repeat("a", 40) + "-01234567"},
		{"Ünï", testKey, "-n--01234567"},
	}
	for _, c := range cases {
		got := ID(c.name, c.key)
		if got != c.want {
			t.Errorf("ID(%q) = %q, want %q", c.name, got, c.want)
		}
		if !ValidID(got) || len(got) > MaxIDLen {
			t.Errorf("ID(%q) = %q is not valid", c.name, got)
		}
	}
	if IDName("", "/work/Base Dir") != "Base Dir" || IDName("reg", "/x") != "reg" {
		t.Error("IDName doesn't fall back to the root's base name")
	}
	for _, bad := range []string{"", "../x", "A", strings.Repeat("a", 50), "a/b"} {
		if ValidID(bad) {
			t.Errorf("ValidID(%q) = true", bad)
		}
	}
}

func TestCheckInterval(t *testing.T) {
	ok := []struct {
		d      time.Duration
		driver watch.ScheduleDriver
	}{
		{5 * time.Minute, watch.DriverCron},
		{2 * time.Minute, watch.DriverCron},
		{30 * time.Minute, watch.DriverCron},
		{2 * time.Hour, watch.DriverCron},
		{24 * time.Hour, watch.DriverCron},
		{7 * time.Minute, watch.DriverSystemd},
		{90 * time.Second * 2, watch.DriverSystemd},
	}
	for _, c := range ok {
		if err := CheckInterval(c.d, c.driver); err != nil {
			t.Errorf("CheckInterval(%s, %s): %v", c.d, c.driver, err)
		}
	}
	bad := []struct {
		d      time.Duration
		driver watch.ScheduleDriver
		names  []string
	}{
		{time.Minute, watch.DriverSystemd, nil},
		{25 * time.Hour, watch.DriverSystemd, nil},
		{7 * time.Minute, watch.DriverCron, []string{"6m", "10m"}},
		{5*time.Hour + 0, watch.DriverCron, []string{"4h", "6h"}},
		{90 * time.Second * 3, watch.DriverCron, nil},
	}
	for _, c := range bad {
		err := CheckInterval(c.d, c.driver)
		if err == nil {
			t.Errorf("CheckInterval(%s, %s) accepted", c.d, c.driver)
			continue
		}
		for _, n := range c.names {
			if !strings.Contains(err.Error(), n) {
				t.Errorf("CheckInterval(%s) = %q, want it to name %s", c.d, err, n)
			}
		}
	}
}

func TestRecordFilesMatchWatchPaths(t *testing.T) {
	home := t.TempDir()
	root := "/work/ws"
	key := KeyFor(root)
	files := RecordFiles(home, key)
	want := []string{
		watch.ScheduleRecordPath(home, root),
		watch.WatchLogPath(home, root),
		watch.WatchLogPath(home, root) + ".1",
		filepath.Join(KeyDir(home, key), watch.PassStatusName),
	}
	for i := range want {
		if files[i] != want[i] {
			t.Errorf("RecordFiles[%d] = %s, want %s", i, files[i], want[i])
		}
	}
}

func TestProbe(t *testing.T) {
	guardRealBinaries(t)
	r := &fakeRunner{t: t}
	if d, err := Probe(context.Background(), "darwin", r); err != nil || d.Name() != watch.DriverLaunchd {
		t.Errorf("darwin probe: %v %v", d, err)
	}
	if len(r.calls) != 0 {
		t.Errorf("darwin probe ran %v", r.lines())
	}
	if _, err := Probe(context.Background(), "windows", r); err == nil {
		t.Error("windows probe gave a driver")
	}
	for _, name := range []watch.ScheduleDriver{watch.DriverLaunchd, watch.DriverSystemd, watch.DriverCron} {
		if d, err := ForRecord(name, r); err != nil || d.Name() != name {
			t.Errorf("ForRecord(%s) = %v %v", name, d, err)
		}
	}
	r.handler = func(Command) (Result, error) { return Result{}, nil }
	if d, _ := Probe(context.Background(), "linux", r); d.Name() != watch.DriverSystemd {
		t.Errorf("answering user manager gave %s", d.Name())
	}
	r.handler = func(Command) (Result, error) { return Result{ExitCode: 1}, nil }
	if d, _ := Probe(context.Background(), "linux", r); d.Name() != watch.DriverCron {
		t.Errorf("silent user manager gave %s", d.Name())
	}
}
