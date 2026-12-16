package claudeconfig

import (
	"os"
	"path/filepath"
	"testing"
)

var osGetenv = os.Getenv

func envWith(v string) func(string) string {
	return func(name string) string {
		if name == EnvVar {
			return v
		}
		return ""
	}
}

func TestDir(t *testing.T) {
	cases := []struct {
		name, home, config, want string
	}{
		{"unset", "/home/dan", "", "/home/dan/.claude"},
		{"blank", "/home/dan", "  ", "/home/dan/.claude"},
		{"set", "/home/dan", "/srv/claude", "/srv/claude"},
		{"set and cleaned", "/home/dan", "/srv/claude/", "/srv/claude"},
		{"set with no home", "", "/srv/claude", "/srv/claude"},
		{"neither", "", "", ""},
		{"relative", "/home/dan", "rel/claude", "/home/dan/.claude"},
		{"dot relative", "/home/dan", "./claude", "/home/dan/.claude"},
		{"tilde", "/home/dan", "~/.claude-work", "/home/dan/.claude"},
		{"relative with no home", "", "rel/claude", ""},
	}
	for _, c := range cases {
		if got := Dir(c.home, envWith(c.config)); got != c.want {
			t.Errorf("%s: Dir(%q) with %q = %q, want %q", c.name, c.home, c.config, got, c.want)
		}
	}
	if got := Dir("/home/dan", nil); got != "/home/dan/.claude" {
		t.Errorf("Dir with no environment = %q", got)
	}
}

// Dir reads the variable through os.Getenv the way production callers pass
// it, set and unset.
func TestDirFromProcessEnvironment(t *testing.T) {
	home := t.TempDir()
	config := t.TempDir()

	t.Setenv(EnvVar, "")
	if got, want := Dir(home, osGetenv), filepath.Join(home, ".claude"); got != want {
		t.Errorf("unset: Dir = %q, want %q", got, want)
	}
	t.Setenv(EnvVar, config)
	if got := Dir(home, osGetenv); got != config {
		t.Errorf("set: Dir = %q, want %q", got, config)
	}
	t.Setenv(EnvVar, "relative")
	if got, want := Dir(home, osGetenv), filepath.Join(home, ".claude"); got != want {
		t.Errorf("relative: Dir = %q, want %q", got, want)
	}
}

func TestIgnoredRelative(t *testing.T) {
	cases := []struct {
		config string
		want   bool
	}{
		{"", false},
		{"  ", false},
		{"/srv/claude", false},
		{"rel/claude", true},
		{"./claude", true},
		{"~/.claude-work", true},
	}
	for _, c := range cases {
		if got := IgnoredRelative(envWith(c.config)); got != c.want {
			t.Errorf("IgnoredRelative(%q) = %v, want %v", c.config, got, c.want)
		}
	}
	if IgnoredRelative(nil) {
		t.Error("IgnoredRelative(nil) = true, want false")
	}
}

func TestEncodeProjectDirEmpiricalCases(t *testing.T) {
	// These are the cases the round 2 transcript-failure-modes agent
	// empirically verified against claude v2.1.138.
	cases := []struct{ in, want string }{
		{"/tmp/claude-resume-test", "-tmp-claude-resume-test"},
		{"/tmp/cr.dotted/sub_dir", "-tmp-cr-dotted-sub-dir"},
		{"/tmp/cr space/test", "-tmp-cr-space-test"},
		{"/tmp/cr@upper-CASE+plus/x", "-tmp-cr-upper-CASE-plus-x"},
		{"a", "a"},
		{"", ""},
	}
	for _, c := range cases {
		if got := EncodeProjectDir(c.in); got != c.want {
			t.Errorf("EncodeProjectDir(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestProjectDir(t *testing.T) {
	if got, want := ProjectDir("/srv/claude", "/tmp/wt/repo"), "/srv/claude/projects/-tmp-wt-repo"; got != want {
		t.Errorf("ProjectDir = %q, want %q", got, want)
	}
	if got := ProjectDir("", "/tmp/wt/repo"); got != "" {
		t.Errorf("ProjectDir with no directory = %q, want empty", got)
	}
}
