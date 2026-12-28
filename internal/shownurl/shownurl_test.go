package shownurl

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The login, the query and the fragment aren't in the text; the rest is.
func TestShow(t *testing.T) {
	for raw, want := range map[string]string{
		"https://app:made-up-pw@host/o/r.git":             "https://host/o/r.git",
		"https://made-up-token@host/r":                    "https://host/r",
		"https://made-up-token:@host/r":                   "https://host/r",
		"https://:made-up-pw@host/r":                      "https://host/r",
		"https://@host/r":                                 "https://host/r",
		"HTTPS://made-up-token@host/r":                    "HTTPS://host/r",
		"http://app:made-up-pw@host:8080/r":               "http://host:8080/r",
		"git://app:made-up-pw@host/r":                     "git://host/r",
		"ftp://app@host/r":                                "ftp://host/r",
		"https::https://app:made-up-pw@host/r":            "https::https://host/r",
		"https://app:one@made-up@host/r":                  "https://host/r",
		"https://app:made:up:pw@host/r":                   "https://host/r",
		"https://app:made%2Fup%40pw%zz%@host/r":           "https://host/r",
		"https://app:made%00up@host/r":                    "https://host/r",
		"https://app:made-up-pw@[::1]:8443/r":             "https://[::1]:8443/r",
		"https://app:made-up-pw@host":                     "https://host",
		"https://app:made-up-pw@host?token=made-up":       "https://host",
		"https://host/r?access_token=made-up-token":       "https://host/r",
		"https://host/r#made-up-token":                    "https://host/r",
		"https://app:made-up-pw@host/r?a=b@c#d":           "https://host/r",
		"ssh://deploy@host/r":                             "ssh://deploy@host/r",
		"ssh://deploy:made-up-pw@host:22/r":               "ssh://deploy@host:22/r",
		"git+ssh://deploy:made-up-pw@host/r":              "git+ssh://deploy@host/r",
		"ssh://deploy%3Amade-up-pw@host/r":                "ssh://host/r",
		"ssh://:made-up-pw@host/r":                        "ssh://host/r",
		"git@host:o/r.git":                                "git@host:o/r.git",
		"git@host:o/r@v1":                                 "git@host:o/r@v1",
		"deploy:made-up-pw@host:o/r":                      "deploy@host:o/r",
		"deploy:one@made-up:pw@host:o/r":                  "deploy@host:o/r",
		"git@host:o/r?token=made-up":                      "git@host:o/r",
		"git@:o/r.git?token=made-up":                      "git@:o/r.git",
		"made-up-token@host/o/r":                          "host/o/r",
		"app:made-up-pw@host/o/r":                         "host/o/r",
		"host/o/r?token=made-up":                          "host/o/r",
		"org/repo?token=made-up":                          "org/repo",
		"org/repo#made-up":                                "org/repo",
		"org/repo@v1?token=made-up":                       "org/repo@v1",
		"made-up-token@host/org/repo@v1":                  "host/org/repo@v1",
		"app:made-up-pw@host:org/repo@v1":                 "app@host:org/repo@v1",
		"//host/r?token=made-up":                          "//host/r",
		"ht_tps://host/r?token=made-up#x":                 "ht_tps://host/r",
		"file://app:made-up-pw@host/some/folder":          "file://host/some/folder",
		"vault://made-up-token@team/key?required=made-up": "vault://team/key",
	} {
		if got, ok := Show(raw); !ok || got != want {
			t.Errorf("Show(%q) = %q, %v; want %q", raw, got, ok, want)
		}
	}
}

func TestShowReturnsAPlainURLByteForByte(t *testing.T) {
	for _, raw := range []string{
		"https://github.com/org/repo.git",
		"https://github.com/org/repo@v1",
		"https://host:8443/o/r%20s",
		"https://[2001:db8::1]:8443/o/r@v1",
		"HTTP://Host/",
		"git://host/r",
		"ssh://host:22/r",
		"git@github.com:org/repo.git",
		"git@:org/repo.git",
		"host:o/r",
		"org/repo",
		"org/repo:some/folder@v1",
		"org/repo@v1:x",
		"org/repo@fix#1",
		"github.com/org/repo",
		"onlyone",
		" org/repo",
		"org/repo\t",
		"/some/folder@x?y#z",
		"./some/folder",
		"../a:b@c/d",
		"file:///some/folder?x#y",
		"",
	} {
		if got, ok := Show(raw); !ok || got != raw {
			t.Errorf("Show(%q) = %q, %v; want it as it is", raw, got, ok)
		}
	}
}

// An @ that can only be a part of a path, a slug or git's short form stays, and
// any other one leaves a text that can't be taken apart.
func TestShowTellsARefFromTheEndOfALogin(t *testing.T) {
	for _, raw := range []string{
		"org/repo@v1",
		"org/repo@release/v1.2",
		"org/repo@v1:.niwa",
		"org/repo:sub/path@ref",
		"org/repo:.niwa@v1",
		"org/repo:sub path/a#b@ref",
		"org/repo:sub/a#b",
		"host/org/repo@ref",
		"host.example/org/repo:sub/path@ref",
		"host/group/sub.group/re_po-1@ref",
		"~user/repo@ref",
		"some/folder@x",
		".niwa/folder@x",
		"/some/folder@x",
		"/some//folder:y@x/z@w",
		"./folder@x",
		"../folder:y@x/z",
		"~/folder@x",
		"git@host:org/repo@v1",
		"git@host:/some/folder@x",
		"//host/share",
		"https://host/@scope/repo",
		"https://host/org/repo@v1",
		"https://host/org/repo:sub",
		"file:///some/folder:y@x/z",
	} {
		if got, ok := Show(raw); !ok || got != raw {
			t.Errorf("Show(%q) = %q, %v; want it as it is", raw, got, ok)
		}
	}
	for _, raw := range []string{
		" https://app:made-up-pw@host/o/r",
		"\thttps://made-up-token@host/o/r",
		"\"https://app:made-up-pw@host/o/r\"",
		"'https://made-up-token@host/o/r'",
		"<https://made-up-token@host/o/r>",
		"url=https://made-up-token@host/o/r",
		"ssh:/app:made-up-pw@host/r",
		"ssh:/made-up-token@host/r",
		"https//app:made-up-pw@host/o/r",
		"https//made-up-token@host/o/r",
		"https;//made-up-token@host/o/r",
		"://made-up-token@host/r",
		"//made-up-token@host/r",
		"//app:made-up-pw@host/r",
		"ht_tps://made-up-token@host/r",
		"ht_tps://app:made-up-pw@host/r",
		"/https://made-up-token@host/r",
		"app:made/up-pw@host/r",
		"made/up:one:two@host/r",
		"made/up@one@host/r",
		"made/up?pw@host/r",
		"made up/pw@host/r",
		"app@mail.example:made-up-pw@host/r",
		"file://#made-up-pw@host/r",
		"git@host:made-up@x/r",
		"\"ext::ssh made-up-token\"",
		"git@:app:made-up-pw@host/org/repo",
		"git@:made-up-token@host/org/repo",
		"git@:app:made-up/org",
		"https://host/https://app:made-up-pw@host/o/r",
		"https://host/https:/made-up-token@host/o/r",
		"https://host/app:made-up-pw@host/o/r",
		"ssh://git@host/ssh://app:made-up-pw@host/o/r",
		"file:///some/https://made-up-token@host/o/r",
	} {
		if shown, ok := Show(raw); ok || shown != "" {
			t.Errorf("Show(%q) = %q, %v; want no text", raw, shown, ok)
		}
	}
}

func TestMarketplace(t *testing.T) {
	for raw, want := range map[string]string{
		"org/repo": "org/repo",
		"repo:tools/.claude-plugin/marketplace.json":   "repo:tools/.claude-plugin/marketplace.json",
		"repo:tools/sub@x/marketplace.json":            "repo:tools/sub@x/marketplace.json",
		"app:made-up-pw@host/repo":                     "host/repo",
		"made-up-token@host/repo":                      "host/repo",
		"repo:https://app:made-up-pw@host/o/r":         "repo:https://host/o/r",
		"repo:app:made-up-pw@host/o/r":                 "repo:host/o/r",
		"repo:made-up-token@host":                      "repo:<name>/<path>",
		"repo:x/app:made-up-pw@host/y":                 "repo:<name>/<path>",
		"https://host/https://app:made-up-pw@host/o/r": ConfiguredSource,
	} {
		if got := Marketplace(raw); got != want {
			t.Errorf("Marketplace(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestRepo(t *testing.T) {
	for name, want := range map[string]string{
		"repo":                "org/repo",
		"repo?token=made-up":  "org/repo",
		"repo#made-up":        "org/repo",
		"repo?a=made-up@host": "the configured repository",
	} {
		if got := Repo("org", name); got != want {
			t.Errorf("Repo(%q) = %q, want %q", name, got, want)
		}
	}
}

// A text that can't be taken apart is named, and nothing of it is shown.
func TestOrNamesWhatCannotBeTakenApart(t *testing.T) {
	for _, raw := range []string{
		"https://github.com:org/repo@v1",
		"https://app:made/up-pw@host/r",
		"https://app:made?up-pw@host/r",
		"https://app:made-up-pw@",
		"https:///made-up-token@host/r",
		"https://made-up\ntoken@host/r",
		"https://made-up-token@ho st/r",
		"https://made-up-token@[::1/r",
		"https://made-up-token@[::1]x/r",
		"https://host/\xff",
		"https:made-up-token@host/r",
		"https:/made-up-token@host/r",
		"ext::ssh -i made-up-token host",
		"made-up-token@host",
		"app:made-up-pw@host",
		"a@made-up:b@host:o/r",
		"made-up\x00token@host/r",
	} {
		if shown, ok := Show(raw); ok || shown != "" {
			t.Errorf("Show(%q) = %q, %v; want no text", raw, shown, ok)
		}
		if got := Or(raw, "origin"); got != "origin" {
			t.Errorf("Or(%q) = %q, want the name", raw, got)
		}
		if got := Source(raw); got != ConfiguredSource {
			t.Errorf("Source(%q) = %q, want %q", raw, got, ConfiguredSource)
		}
	}
}

func TestHost(t *testing.T) {
	for host, want := range map[string]string{
		"":                                "",
		"host:8443":                       "host:8443",
		"app:made-up-pw@host":             "host",
		"file:///some/folder":             "file:///some/folder",
		"file://app:made-up-pw@host/some": "file://host/some",
	} {
		if got := Host(host); got != want {
			t.Errorf("Host(%q) = %q, want %q", host, got, want)
		}
	}
}

// readable are the forms in which a text's "made-up-pw@" isn't the end of a
// login that has to go.
var readable = []*regexp.Regexp{
	// A path.
	regexp.MustCompile(`^(/|\./|\.\./|~/)`),
	// A slug with a ref, after a login or not.
	regexp.MustCompile(`^([^/]*@)?[\pL\p{Nd}._~+-]+(/[\pL\p{Nd}._~+-]+)+(:[^@:]*)?@[^@]*$`),
	// Git's short form, with an account's name or a path. Without a host only the
	// account's name is one.
	regexp.MustCompile(`^[^/:@]*made-up-pw@[^/:@]*:`),
	regexp.MustCompile(`^[^/]*@[^/:@]+:([\pL\p{Nd}._~+-]+/|/|\./|\.\./|~/)`),
	// A URL's path.
	regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.:-]*://[^/?#]*/[^:]*@`),
	regexp.MustCompile(`(?i)^[a-z0-9+.:-]*file://[^/?#]*/`),
	// An account's name over ssh.
	regexp.MustCompile(`(?i)^([a-z][a-z0-9+.-]*::)*(ssh|git\+ssh|ssh\+git)://[^/?#:]*@`),
}

func FuzzShow(f *testing.F) {
	for _, before := range []string{
		"https://app:", "https://", "HTTPS://", " https://app:", "\"https://", "ht_tps://", "ssh:/app:", "ssh://", "ssh://app:",
		"https//app:", "https:/", "https:", "//", "://", "/", "./", "app:", "", "org/", "org/repo:", "host/org/", "app@host:",
		"app@host:org/", "a@b:c/d:", "https::https://", "file://app:", "app:one/", "x@", "git@:", "git@:app:", "https://host/", "https://host?",
	} {
		f.Add(before, "host/o/r")
		f.Add(before, "host:o/r")
		f.Add(before, "host/o@x?y#z")
		f.Add(before, ":o/r")
	}
	f.Fuzz(func(t *testing.T, before, after string) {
		if strings.Contains(before+after, "made-up") {
			t.Skip()
		}
		raw := before + "made-up-pw@" + after
		shown, ok := Show(raw)
		if !ok && shown != "" {
			t.Errorf("Show(%q) gives %q beside false", raw, shown)
		}
		if strings.Contains(shown, "made-up") && !slices.ContainsFunc(readable, func(form *regexp.Regexp) bool { return form.MatchString(raw) }) {
			t.Errorf("Show(%q) = %q", raw, shown)
		}
		// What follows a login's @ in a URL is the host, whatever the login holds.
		if strings.ContainsAny(before, "/?#") || strings.Contains(after, "@") {
			return
		}
		if shown, ok := Show("https://" + before + "made-up-pw@" + after); ok && shown != "https://"+cutQuery(after) {
			t.Errorf("shown as %q", shown)
		}
	})
}
