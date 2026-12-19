package shellops

import (
	"path"
	"strings"
	"testing"
)

func tildeOptions() Options {
	return Options{
		Cwd:  "/work",
		Home: "/home/me",
		HomeOf: func(name string) (string, bool) {
			switch name {
			case "me":
				return "/home/me", true
			case "root":
				return "/var/root", true
			}
			return "", false
		},
	}
}

func writePaths(r Result) map[string]bool {
	out := map[string]bool{}
	for _, w := range r.Writes {
		p := w.Path
		if w.Dir != "" && !path.IsAbs(p) {
			p = path.Join(w.Dir, p)
		}
		out[p] = true
	}
	return out
}

// TestTildeExpandsInWriteTargets pins the expansion of a leading ~ and
// ~name in redirect targets, write operands and cd targets.
func TestTildeExpandsInWriteTargets(t *testing.T) {
	for _, tc := range []struct{ cmd, want string }{
		{"echo x >~/a", "/home/me/a"},
		{"echo x > ~/a", "/home/me/a"},
		{"echo x >>~/a/b", "/home/me/a/b"},
		{"echo x 2>~/a", "/home/me/a"},
		{"echo x >~", "/home/me"},
		{"echo x >~me/a", "/home/me/a"},
		{"echo x >~root/a", "/var/root/a"},
		{"echo x | tee ~/a", "/home/me/a"},
		{"cp x ~/a", "/home/me/a"},
		{"cd ~/d && echo x > a", "/home/me/d/a"},
		{"cd && echo x > a", "/home/me/a"},
		{"cd ~ && echo x > a", "/home/me/a"},
	} {
		r := Classify(tc.cmd, tildeOptions())
		if !writePaths(r)[tc.want] {
			t.Errorf("%s: writes %+v, want %s", tc.cmd, r.Writes, tc.want)
		}
		if r.Unresolved() {
			t.Errorf("%s: unresolved %+v", tc.cmd, r.Operations)
		}
	}
}

// TestTildeNotExpanded pins the words the shell doesn't expand: a quoted or
// escaped tilde, and one that isn't the word's first character.
func TestTildeNotExpanded(t *testing.T) {
	for _, tc := range []struct{ cmd, want string }{
		{`echo x > "~/a"`, "/work/~/a"},
		{`echo x > '~/a'`, "/work/~/a"},
		{`echo x > \~/a`, "/work/~/a"},
		{"echo x > a~/b", "/work/a~/b"},
	} {
		r := Classify(tc.cmd, tildeOptions())
		if !writePaths(r)[tc.want] {
			t.Errorf("%s: writes %+v, want %s", tc.cmd, r.Writes, tc.want)
		}
		if r.Unresolved() {
			t.Errorf("%s: unresolved %+v", tc.cmd, r.Operations)
		}
	}
}

// TestTildeUnknownIsUnresolved pins the tildes that can't be expanded, as a
// write target: an unknown name, ~-, ~N, a quoted character in the prefix, a
// prefix running into another part, and an empty Home. ~+ is the current
// directory, and the same words outside a write are read as written.
func TestTildeUnknownIsUnresolved(t *testing.T) {
	if r := Classify("echo x >~+/a", tildeOptions()); r.Unresolved() || !writePaths(r)["/work/a"] {
		t.Errorf("echo x >~+/a: unresolved=%v writes %+v, want a write to /work/a", r.Unresolved(), r.Writes)
	}
	for _, cmd := range []string{"echo ~nobody/a", "cat ~-/a", "ls ~1"} {
		if r := Classify(cmd, tildeOptions()); r.Unresolved() {
			t.Errorf("%s: unresolved, want the word read as written", cmd)
		}
	}
	for _, cmd := range []string{
		"echo x >~nobody/a",
		"cp x ~nobody/a",
		"echo x >~-/a",
		"echo x >~1/a",
		`echo x >~ro\ot/a`,
		`echo x >~"root"/a`,
		"echo x >~$U/a",
	} {
		r := Classify(cmd, tildeOptions())
		if !r.Unresolved() {
			t.Errorf("%s: resolved, want unresolved (writes %+v)", cmd, r.Writes)
		}
		for p := range writePaths(r) {
			if strings.HasPrefix(p, "/home/") || strings.HasPrefix(p, "/var/") {
				t.Errorf("%s: recorded expanded write %s", cmd, p)
			}
		}
	}
	o := tildeOptions()
	o.Home = ""
	if r := Classify("echo x >~/a", o); !r.Unresolved() {
		t.Errorf("an empty Home: resolved, want unresolved")
	}
}

// TestTildeOffWithoutHomeOf pins that a caller passing no HomeOf keeps the
// tilde unexpanded and gets no unresolved operation for it, and that a bare
// cd forgets the directory.
func TestTildeOffWithoutHomeOf(t *testing.T) {
	r := Classify("echo x >~/a", Options{Cwd: "/work"})
	if r.Unresolved() || writePaths(r)["/home/me/a"] {
		t.Errorf("without HomeOf: %+v %+v", r.Writes, r.Operations)
	}
	r = Classify("cd && echo x > a", Options{Cwd: "/work"})
	for _, w := range r.Writes {
		if w.Path == "a" && w.Dir == "/work" {
			t.Errorf("a bare cd kept the directory: %+v", w)
		}
	}
}
