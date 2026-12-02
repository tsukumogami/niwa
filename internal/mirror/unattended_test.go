package mirror

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// envOf returns name's value in env and whether it is there; the last entry
// wins, as exec takes it.
func envOf(env []string, name string) (string, bool) {
	value, found := "", false
	for _, kv := range env {
		if n, v, ok := strings.Cut(kv, "="); ok && n == name {
			value, found = v, true
		}
	}
	return value, found
}

func TestUnattendedApply_SetWinsAndUnsetRemoves(t *testing.T) {
	u := Unattended{Set: []string{"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false"}, Unset: []string{"SSH_ASKPASS"}}
	got := u.Apply([]string{"PATH=/bin", "GIT_TERMINAL_PROMPT=1", "GIT_ASKPASS=/evil", "SSH_ASKPASS=/evil", "GIT_ASKPASS=/evil2"})
	want := []string{"PATH=/bin", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false"}
	if !slices.Equal(got, want) {
		t.Fatalf("Apply = %q, want %q", got, want)
	}
}

// Every git process a mirror call starts under the mark gets the pinned
// values over whatever the parent environment held, and one started without
// the mark gets what it always got.
func TestGitRun_UnattendedPinsTheProcessEnvironment(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	home := t.TempDir()
	if err := prepareEmptyHooks(home); err != nil {
		t.Fatal(err)
	}
	setParentEnv(t, []string{"GIT_TERMINAL_PROMPT=1", "GIT_ASKPASS=/evil", "SSH_ASKPASS=/evil", "GCM_INTERACTIVE=always"})
	procs := recordGitProcs(t)
	u := Unattended{
		Set:   []string{"GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ASKPASS=/usr/bin/false"},
		Unset: []string{"SSH_ASKPASS"},
	}
	base := withEmptyHooks(context.Background(), emptyHooksDir(home))

	if _, err := gitExec(WithUnattendedGit(base, u), nil, nil, "", "version"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitExec(base, nil, nil, "", "version"); err != nil {
		t.Fatal(err)
	}
	got := procs()
	if len(got) != 2 {
		t.Fatalf("recorded %d git processes, want 2", len(got))
	}
	for name, want := range map[string]string{"GIT_TERMINAL_PROMPT": "0", "GCM_INTERACTIVE": "never", "GIT_ASKPASS": "/usr/bin/false"} {
		if v, ok := envOf(got[0].Proc, name); !ok || v != want {
			t.Errorf("marked: %s = %q (set %v), want %q", name, v, ok, want)
		}
	}
	if v, ok := envOf(got[0].Proc, "SSH_ASKPASS"); ok {
		t.Errorf("marked: SSH_ASKPASS = %q, want it removed", v)
	}
	if slices.Equal(got[0].Proc, got[1].Proc) {
		t.Error("the unmarked process got the marked environment")
	}
	for _, name := range []string{"GIT_TERMINAL_PROMPT", "GCM_INTERACTIVE", "GIT_ASKPASS", "SSH_ASKPASS"} {
		if v, _ := envOf(got[1].Proc, name); v == "/usr/bin/false" || v == "never" {
			t.Errorf("unmarked: %s = %q came from the mark", name, v)
		}
	}
}
