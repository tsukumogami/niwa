package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// The reason a PATH entry is dropped names a chmod only when the path in it
// can be pasted as it is: quoted when a shell needs that, and left out, with
// the path shown by code point, when a character of it would not show (#1619).
func TestDroppedEntryChmodHint(t *testing.T) {
	cases := []struct {
		name, dir string
		want      func(parent string) string
	}{
		{"plain", "bin", func(p string) string { return "run `chmod o-w " + p + "/bin`" }},
		{"shell syntax", "it's $x", func(p string) string { return "run `chmod o-w '" + p + `/it'\''s $x'` + "`" }},
		{"joiner", "a\u200db", func(p string) string { return p + "/a<U+200D>b" }},
		{"wide space", "a\u3000b", func(p string) string { return p + "/a<U+3000>b" }},
		{"two spaces", "a  b", func(p string) string { return p + "/a <U+0020>b" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			parent := privateDir(t)
			dir := filepath.Join(parent, c.dir)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatal(err)
			}
			got, err := CheckScheduleEnv(map[string]string{"PATH": dir + ":/usr/bin"}, "", os.Getuid())
			if err != nil || len(got.Dropped) != 1 {
				t.Fatalf("CheckScheduleEnv = %+v, %v; want one dropped entry", got, err)
			}
			reason := got.Dropped[0].Reason
			want := c.want(parent)
			if !strings.Contains(reason, want) {
				t.Errorf("reason %+q doesn't say %q", reason, want)
			}
			if hint := strings.HasPrefix(want, "run "); strings.Contains(reason, "run `") != hint {
				t.Errorf("reason %+q: a command to paste is printed = %v, want %v", reason, !hint, hint)
			}
			if s := SanitizeErrorLine(reason); s != reason {
				t.Errorf("the sanitizer changes the reason:\n%+q\n%+q", reason, s)
			}
		})
	}
}

// CheckBinary holds the path a symlink resolves to, to the rule for the path
// it was found at, and prints neither raw.
func TestCheckBinary_ResolvedPathCharacters(t *testing.T) {
	uid := os.Getuid()
	binaryIn := func(t *testing.T, name string) (link, real string) {
		t.Helper()
		dir := filepath.Join(privateDir(t), name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		real = filepath.Join(dir, "gh")
		if err := os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		link = filepath.Join(privateDir(t), "gh")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		return link, real
	}

	link, real := binaryIn(t, "a\u202eb")
	err := CheckBinary(ScheduleBinary{Name: "gh", Path: link, RealPath: real}, link, uid)
	if err == nil {
		t.Fatal("a binary resolving to a path with a bidi mark passed")
	}
	for _, want := range []string{"gh ", "a<U+202E>b/gh", "rename", "then install again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%+q doesn't say %q", err, want)
		}
	}
	if strings.ContainsRune(err.Error(), '\u202e') {
		t.Errorf("%+q carries the raw character", err)
	}

	link, real = binaryIn(t, "a\u200db")
	if err := CheckBinary(ScheduleBinary{Name: "gh", Path: link, RealPath: real}, link, uid); err != nil {
		t.Errorf("a binary resolving to a path with a joiner: %v", err)
	}
	// The recorded path comes from a file, so it's shown safely too.
	err = CheckBinary(ScheduleBinary{Name: "gh", Path: link, RealPath: "/opt/x\u202ey/gh"}, link, uid)
	if err == nil || !strings.Contains(err.Error(), "/opt/x<U+202E>y/gh") || strings.ContainsAny(err.Error(), "\u202e\u200d") {
		t.Errorf("a moved binary: %+q; want both paths shown by code point", err)
	}
}

// A byte that isn't UTF-8 has no place in a URL or a host name, so an
// endpoint value holding one is refused. A real directory's name can hold
// one: the character check passes it, and what prints it shows the byte.
func TestInvalidUTF8(t *testing.T) {
	for name, value := range map[string]string{
		"NIWA_GITHUB_API_URL": "https://ghe.example.com/a\xffb",
		"HTTPS_PROXY":         "http://proxy.example.com:3128/\xff",
		"HTTP_PROXY":          "http://proxy.example.com:3128/\xff",
		"NO_PROXY":            "local\xffhost",
		"GH_HOST":             "ghe\xff.example.com",
	} {
		if err := CheckEndpointValue(name, value); err == nil || !strings.Contains(err.Error(), "0xff") {
			t.Errorf("%s=%q: %v; want a refusal naming the byte", name, value, err)
		}
	}
	// U+FFFD itself is a character, not a bad byte.
	if err := CheckEndpointValue("NO_PROXY", "local\ufffdhost"); err != nil {
		t.Errorf("a literal U+FFFD: %v", err)
	}

	const dir = "/no-such-dir/a\xffb"
	if err := CheckNoControl("X", dir); err != nil {
		t.Errorf("a path with a bad byte: %v", err)
	}
	for what, err := range map[string]error{
		"CheckPathValue": CheckPathValue("X", dir, "", os.Getuid()),
		"CheckBinary":    CheckBinary(ScheduleBinary{Name: "gh", RealPath: dir}, dir, os.Getuid()),
	} {
		if err == nil || !strings.Contains(err.Error(), "/no-such-dir/a<0xff>b") || !utf8.ValidString(err.Error()) {
			t.Errorf("%s = %q; want the byte shown as <0xff>", what, err)
		}
	}
}
