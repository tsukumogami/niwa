package shellops

import (
	"strings"
	"testing"
)

// $PWD and ${PWD}, quoted or not, in a redirect target or an operand of a
// command that writes, read as the directory the walker follows, so the
// write is recorded as the path the shell writes.
func TestPWDReadInWriteTargets(t *testing.T) {
	for _, tc := range []struct{ cmd, want string }{
		{`rm -f "$PWD"/.claude/settings.json`, "/work/.claude/settings.json"},
		{`rm -f "$PWD/.claude/settings.json"`, "/work/.claude/settings.json"},
		{`rm -f ${PWD}/.claude/settings.json`, "/work/.claude/settings.json"},
		{`rm -f "${PWD}"/a`, "/work/a"},
		{`rm -f $PWD/a`, "/work/a"},
		{`echo x > "$PWD"/a`, "/work/a"},
		{`echo x >> "${PWD}/a"`, "/work/a"},
		{`echo x 2> $PWD/a`, "/work/a"},
		{`echo x | tee "$PWD"/a`, "/work/a"},
		{`cp x "$PWD"/a`, "/work/a"},
		{`sed -i s/a/b/ "$PWD"/a`, "/work/a"},
		{`cd sub && rm -f "$PWD"/a`, "/work/sub/a"},
		{`cd /else && echo x > "$PWD"/a`, "/else/a"},
	} {
		r := Classify(tc.cmd, tildeOptions())
		if !writePaths(r)[tc.want] {
			t.Errorf("%s: writes %+v, want %s", tc.cmd, r.Writes, tc.want)
		}
	}
}

// A glob through $PWD is recorded with $PWD read, for the gate to expand: a
// command's operand as a write target, a redirect's in RedirectGlobs.
func TestPWDGlobsInWriteTargets(t *testing.T) {
	r := Classify(`rm -f $PWD/.claude/*/*/*.sh`, tildeOptions())
	if !writePaths(r)["/work/.claude/*/*/*.sh"] {
		t.Errorf("rm glob: writes %+v, want /work/.claude/*/*/*.sh", r.Writes)
	}
	r = Classify(`echo x > "$PWD"/.claude/*.json`, tildeOptions())
	found := false
	for _, w := range r.RedirectGlobs {
		found = found || w.Path == "/work/.claude/*.json"
	}
	if !found {
		t.Errorf("redirect glob: %+v, want /work/.claude/*.json", r.RedirectGlobs)
	}
}

// Where the shell's PWD may not be the directory the walker follows, $PWD
// stays a run-time value: the line assigned PWD (then the value assigned is
// read, as for any variable), moved somewhere the walker doesn't follow,
// sourced a file, ran run-time eval text or wrote a name it can't see, or
// the word is in a function body. $OLDPWD is never read.
func TestPWDNotRead(t *testing.T) {
	for _, tc := range []struct{ cmd, not string }{
		{`PWD=/x; rm -f "$PWD"/a`, "/work/a"},
		{`cd "$X" && rm -f "$PWD"/a`, "/work/a"},
		{`source ./env.sh; rm -f "$PWD"/a`, "/work/a"},
		{`eval "$Y"; rm -f "$PWD"/a`, "/work/a"},
		{`export "PWD=/y"; rm -f "$PWD"/a`, "/work/a"},
		{`f() { rm -f "$PWD"/a; }; f`, "/work/a"},
		{`rm -f "$OLDPWD"/a`, "/work/a"},
		{`cd sub && rm -f "$OLDPWD"/a`, "/work/a"},
	} {
		r := Classify(tc.cmd, tildeOptions())
		if writePaths(r)[tc.not] {
			t.Errorf("%s: writes %+v, want no write to %s", tc.cmd, r.Writes, tc.not)
		}
	}
	if r := Classify(`PWD=/x; rm -f "$PWD"/a`, tildeOptions()); !writePaths(r)["/x/a"] {
		t.Errorf("PWD=/x: writes %+v, want the assigned value read", r.Writes)
	}
}

// Where the directory isn't followed but PWD still holds the shell's,
// "$PWD"/a is read as the relative ./a, the write the shell makes there; a
// PWD the line assigned a value it can't know leaves it unread.
func TestPWDReadRelative(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		read bool
	}{
		{`cd "$X" && rm -f "$PWD"/a`, true},
		{`source ./env.sh; echo x > "${PWD}"/a`, true},
		{`f() { rm -f "$PWD"/a; }; f`, true},
		{`cd "$X" && bash -c 'rm -f "$PWD"/a'`, true},
		{`trap 'echo x > "$PWD/a"' EXIT`, true},
		{`g() { cd "$X"; }; g; rm -f "$PWD"/a`, true},
		{`PWD=$Y; cd "$X"; rm -f "$PWD"/a`, false},
		{`g() { PWD=$Y; }; g; rm -f "$PWD"/a`, false},
		{`g() { :; }; PWD=/x g; rm -f "$PWD"/a`, false},
		{`cd "$X" && rm -f "$PWD"x/a`, false},
	} {
		r := Classify(tc.cmd, tildeOptions())
		if got := writePaths(r)["./a"]; got != tc.read {
			t.Errorf("%s: writes %+v, want ./a recorded %v", tc.cmd, r.Writes, tc.read)
		}
	}
}

// $PWD is read only where a path is written: elsewhere the word is a
// run-time value as before, so reading it adds a write target and changes
// nothing else.
func TestPWDOnlyAddsWrites(t *testing.T) {
	r := Classify(`ls "$PWD"/.claude`, tildeOptions())
	if len(r.Writes) != 0 {
		t.Errorf("ls: writes %+v, want none", r.Writes)
	}
	r = Classify(`rm -f "$PWD"/a`, tildeOptions())
	for _, c := range r.Commands {
		for _, a := range c.Argv {
			if strings.HasPrefix(a, "/work") {
				t.Errorf("rm's argv %q: $PWD read into the command, want it run-time", c.Argv)
			}
		}
	}
}
