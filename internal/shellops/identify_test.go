package shellops

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFileIdentifyUsesProcessPath checks the no-argument form reads the
// process's PATH and working directory.
func TestFileIdentifyUsesProcessPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "gh"), filepath.Join(dir, "hub")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Chdir(dir)
	for word, want := range map[string]string{"hub": "gh", "./hub": "gh", "tool": ""} {
		if got, _ := FileIdentify(word); got != want {
			t.Errorf("FileIdentify(%q) = %q, want %q", word, got, want)
		}
	}
}

// TestFileIdentify builds a PATH holding a fake gh and git, then names other
// files that are, or aren't, those programs.
func TestFileIdentify(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	other := filepath.Join(dir, "other")
	for _, d := range []string{bin, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, body string) {
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "gh"), "#!/bin/sh\necho gh\n")
	write(filepath.Join(bin, "git"), "#!/bin/sh\necho git\n")
	if err := os.Symlink(filepath.Join(bin, "gh"), filepath.Join(other, "hub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(bin, "git"), filepath.Join(other, "g")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(other, "copy"), "#!/bin/sh\necho gh\n")
	write(filepath.Join(other, "tool"), "#!/bin/sh\necho tool\n")

	id := NewFileIdentify(bin+string(os.PathListSeparator)+other, dir)
	cases := []struct{ word, want string }{
		{"gh", "gh"},
		{"git", "git"},
		{"hub", "gh"},                      // a symlink to gh, found on PATH
		{"g", "git"},                       // a hard link to git
		{"./other/hub", "gh"},              // a relative path, against cwd
		{filepath.Join(other, "g"), "git"}, // an absolute path
		{"copy", ""},                       // a copy is another file
		{"tool", ""},
		{"missing", ""},
		{"other", ""},   // not on PATH; a relative word without a slash
		{"./other", ""}, // a directory
		{"g" + NonLiteral, ""},
		{"", ""},
	}
	for _, tc := range cases {
		got, stub := id(tc.word)
		if got != tc.want {
			t.Errorf("identify %q: got %q, want %q", tc.word, got, tc.want)
		}
		if stub {
			t.Errorf("identify %q: read as a file of several tools, and it's one tool's", tc.word)
		}
	}

	// With Identify set, a renamed gh is read as gh.
	r := Classify("hub pr merge 12", Options{Identify: id})
	if got := summary(r); got != "pr-merge" {
		t.Errorf("hub pr merge 12 with Identify: got %q, want pr-merge", got)
	}

	// An empty PATH identifies nothing.
	if got, _ := NewFileIdentify("", dir)("gh"); got != "" {
		t.Errorf("empty PATH: got %q", got)
	}
}
