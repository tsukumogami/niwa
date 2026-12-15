package removal

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
)

// TestResolveJobsRoot_AgreesWithClaudeConfigDirOnTrailingSeparators pins that
// the observer's two readers -- transcripts through claudeconfig.Dir, job
// entries through ResolveJobsRoot -- accept the same value with a trailing
// separator and name the same directory from it.
func TestResolveJobsRoot_AgreesWithClaudeConfigDirOnTrailingSeparators(t *testing.T) {
	for _, v := range []string{"/srv/claude/", "/srv/claude//", "/srv/claude"} {
		lookup := func(name string) (string, bool) { return v, name == ConfigDirVar }
		getenv := func(name string) string {
			if name == claudeconfig.EnvVar {
				return v
			}
			return ""
		}
		jobs, err := ResolveJobsRoot(lookup, "/home/p")
		if err != nil {
			t.Fatalf("ResolveJobsRoot(%q) refused: %v", v, err)
		}
		dir := claudeconfig.Dir("/home/p", getenv)
		if dir != "/srv/claude" {
			t.Fatalf("claudeconfig.Dir(%q) = %q, want /srv/claude", v, dir)
		}
		if jobs != filepath.Join(dir, "jobs") {
			t.Errorf("for %q the jobs root %q isn't under the config dir %q", v, jobs, dir)
		}
	}
}

func TestResolveJobsRoot(t *testing.T) {
	env := func(v string, set bool) func(string) (string, bool) {
		return func(name string) (string, bool) {
			if name != ConfigDirVar {
				t.Fatalf("looked up %q", name)
			}
			return v, set
		}
	}
	for _, tc := range []struct {
		name    string
		value   string
		set     bool
		home    string
		want    string
		wantErr bool
	}{
		{name: "unset", home: "/home/p", want: "/home/p/.claude/jobs"},
		{name: "empty", set: true, home: "/home/p", want: "/home/p/.claude/jobs"},
		{name: "absolute and clean", value: "/cfg/claude", set: true, home: "/home/p", want: "/cfg/claude/jobs"},
		{name: "tilde in the middle is not expanded", value: "/cfg/~/claude", set: true, home: "/home/p", want: "/cfg/~/claude/jobs"},
		{name: "relative", value: "cfg/claude", set: true, home: "/home/p", wantErr: true},
		{name: "dot relative", value: "./cfg", set: true, home: "/home/p", wantErr: true},
		{name: "leading tilde", value: "~/cfg", set: true, home: "/home/p", wantErr: true},
		{name: "dot dot", value: "/cfg/../claude", set: true, home: "/home/p", wantErr: true},
		{name: "dot", value: "/cfg/./claude", set: true, home: "/home/p", wantErr: true},
		{name: "repeated separator", value: "/cfg//claude", set: true, home: "/home/p", wantErr: true},
		{name: "trailing separator", value: "/cfg/claude/", set: true, home: "/home/p", want: "/cfg/claude/jobs"},
		{name: "repeated trailing separators", value: "/cfg/claude//", set: true, home: "/home/p", want: "/cfg/claude/jobs"},
		{name: "root with a trailing separator", value: "//", set: true, home: "/home/p", want: "/jobs"},
		{name: "repeated separator before a trailing one", value: "/cfg//claude/", set: true, home: "/home/p", wantErr: true},
		{name: "dot dot before a trailing separator", value: "/cfg/../claude/", set: true, home: "/home/p", wantErr: true},
		{name: "no home", home: "", wantErr: true},
		{name: "relative home", home: "home/p", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveJobsRoot(env(tc.value, tc.set), tc.home)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ResolveJobsRoot gave %q; want an error", got)
				}
				if tc.set && !strings.Contains(err.Error(), ConfigDirVar) {
					t.Fatalf("error %q doesn't name %s", err, ConfigDirVar)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ResolveJobsRoot = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
