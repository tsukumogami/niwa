package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The zero-width joiner and non-joiner are spelling in Persian and Indic
// words and in many emoji, so a folder name may hold them: paths and the
// other captured values pass with them, and only the values that decide where
// a token goes are refused (#1619).
func TestZeroWidthJoinersPassInPathsOnly(t *testing.T) {
	for _, joiner := range []string{"\u200c", "\u200d"} {
		dir := filepath.Join(privateDir(t), "a"+joiner+"b")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := CheckNoControl("the workspace root", dir); err != nil {
			t.Errorf("CheckNoControl(%q) = %v", dir, err)
		}
		got, err := CheckScheduleEnv(map[string]string{
			"PATH":              dir + ":/usr/bin",
			"CLAUDE_CONFIG_DIR": dir,
			"LANG":              "C" + joiner,
		}, t.TempDir(), os.Getuid())
		if err != nil || got.Values["PATH"] != dir+":/usr/bin" || got.Values["CLAUDE_CONFIG_DIR"] != dir {
			t.Errorf("%+q in paths: %+v, %v; want it kept", joiner, got, err)
		}

		for name, value := range map[string]string{
			"NIWA_GITHUB_API_URL": "https://ghe.example.com/a" + joiner + "b",
			"HTTPS_PROXY":         "http://proxy" + joiner + ".example.com:3128",
			"HTTP_PROXY":          "http://proxy" + joiner + ".example.com:3128",
			"NO_PROXY":            "local" + joiner + "host",
			"GH_HOST":             "ghe" + joiner + ".example.com",
		} {
			err := CheckEndpointValue(name, value)
			if err == nil {
				t.Errorf("%s=%+q passed", name, value)
				continue
			}
			if want := map[string]string{"\u200c": "U+200C", "\u200d": "U+200D"}[joiner]; !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %q doesn't name %s", name, err, want)
			}
		}
	}
}

// A refused PATH names each entry at fault by its position and its text, with
// the character no one can see shown as its code point, and says what lifts
// it. Another path-valued variable does the same without a position.
func TestInvisibleCharacterRefusalShowsWhereItIs(t *testing.T) {
	const bidi, zwsp = "\u202e", "\u200b"
	_, err := CheckScheduleEnv(map[string]string{
		"PATH":              "/usr/bin:/opt/a" + bidi + "b:/bin:/opt/c\u200dd" + zwsp,
		"CLAUDE_CONFIG_DIR": "/home/me/x" + zwsp + "y",
	}, "", os.Getuid())
	if err == nil {
		t.Fatal("bad values passed")
	}
	msg := err.Error()
	for _, want := range []string{
		"PATH entry 2 (/opt/a<U+202E>b)",
		"PATH entry 4 (/opt/c<U+200D>d<U+200B>)",
		"rename the directory or take the entry off PATH, then install again",
		"CLAUDE_CONFIG_DIR (/home/me/x<U+200B>y)",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the error doesn't say %q:\n%+q", want, msg)
		}
	}
	if strings.Contains(msg, "entry 1 ") || strings.Contains(msg, "entry 3 ") {
		t.Errorf("the error names an entry that passes:\n%+q", msg)
	}
	if strings.ContainsAny(msg, bidi+zwsp+"\u200d") {
		t.Errorf("the error carries the raw character:\n%+q", msg)
	}
}

// An endpoint's refusal never repeats the value, which can hold a password.
func TestEndpointRefusalKeepsTheValueOut(t *testing.T) {
	err := CheckEndpointValue("HTTPS_PROXY", "http://me:hunter2@proxy.example.com\u202e")
	if err == nil || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "U+202E") {
		t.Errorf("CheckEndpointValue = %v; want the code point and not the value", err)
	}
}
