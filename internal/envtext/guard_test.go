package envtext

import (
	"encoding/json"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
)

func inside(s string) string { return s[1 : len(s)-1] }

func asJSON(t *testing.T, s string) string {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return inside(string(data))
}

// The guard takes an address and each part of it, in each form a message can
// have it, and leaves the variable's name.
func TestGuardTakesAnAddress(t *testing.T) {
	const (
		name    = "NIWA_GITHUB_API_URL"
		address = "https://A-User:pass word<1>@Some-Host.internal:8443/a-path/with%20part?a=query"
	)
	g := NewGuard([]string{name + "=" + address})
	for _, piece := range []string{
		address,
		"https://A-User:pass word<1>@Some-Host.internal:8443",
		"https://Some-Host.internal:8443/a-path/with%20part?a=query",
		"https://Some-Host.internal:8443",
		"https://Some-Host.internal",
		"Some-Host.internal:8443",
		"Some-Host.internal",
		"A-User:pass word<1>",
		"A-User",
		"pass word<1>",
		"/a-path/with%20part",
		"/a-path/with part",
		"a=query",
	} {
		for how, written := range map[string]string{
			"itself":             piece,
			"lower case":         strings.ToLower(piece),
			"quoted":             inside(strconv.Quote(piece)),
			"for a query":        url.QueryEscape(piece),
			"for a query, lower": strings.ToLower(url.QueryEscape(piece)),
			"for a path":         url.PathEscape(piece),
			"as JSON":            asJSON(t, piece),
			"as JSON, lower":     strings.ToLower(asJSON(t, piece)),
		} {
			got := g.Text("asking " + written + ": it failed")
			// A login goes with its host as one or as the two they are.
			for _, shown := range []string{"user", "pass", "host", "internal", "path", "query", "8443"} {
				if strings.Contains(strings.ToLower(got), shown) {
					t.Errorf("%s, %s: %q", piece, how, got)
					break
				}
			}
			if !strings.HasPrefix(got, "asking ") || !strings.HasSuffix(got, ": it failed") || !strings.Contains(got, name) {
				t.Errorf("%s, %s: the text around it changed: %q", piece, how, got)
			}
		}
	}
}

// The other forms of a value, and which variable a message then names.
func TestGuardTakesEachVariable(t *testing.T) {
	type env []string
	for _, c := range []struct {
		name       string
		env        env
		text, want string
	}{
		{"a credential", env{"GH_TOKEN=a-secret-token"}, `refused "a-secret-token"`, `refused "GH_TOKEN"`},
		{"a credential in a URL", env{"GH_TOKEN=a-secret-token"}, "https://a-secret-token@github.com/a/b", "https://GH_TOKEN@github.com/a/b"},
		{"the first of two that hold it", env{"GITHUB_TOKEN=a-secret-token", "GH_TOKEN=a-secret-token"}, "a-secret-token", "GH_TOKEN"},
		{"two values of one", env{"GH_TOKEN=a-secret-token", "GH_TOKEN=another-token"}, "a-secret-token another-token", "GH_TOKEN GH_TOKEN"},
		{"a host by itself", env{"GH_HOST=git.example"}, "git.example/a/b, git@git.example:a/b", "GH_HOST/a/b, git@GH_HOST:a/b"},
		{"a bare word", env{"NIWA_INFISICAL_API_URL=not-an-address"}, `Post "not-an-address/v1"`, `Post "NIWA_INFISICAL_API_URL/v1"`},
		{"a port that isn't one", env{"HTTPS_PROXY=http://proxy.example:a-port/"}, `"proxy.example:a-port" proxy.example`, `"HTTPS_PROXY" HTTPS_PROXY`},
		{"a short host", env{"HTTP_PROXY=http://proxy:3128"}, "the proxy at http://proxy:3128 or proxy:3128", "the proxy at HTTP_PROXY or HTTP_PROXY"},
		{"a password with a slash", env{"all_proxy=http://me:one/word@proxy.example:1"}, "proxy.example, me:one/word", "all_proxy, all_proxy"},
		{"hosts that need no proxy", env{"NO_PROXY=.one.example, two.example:80"}, "one.example and two.example", "NO_PROXY and NO_PROXY"},
		{"a key of git's", env{"GIT_CONFIG_KEY_3=url.https://git.example/base-path/.insteadOf", "GIT_CONFIG_VALUE_3=short-form:"}, "https://git.example/base-path/a from short-form:a", "GIT_CONFIG_KEY_3a from GIT_CONFIG_VALUE_3a"},
		{"a proxy of git's", env{"GIT_CONFIG_KEY_0=http.proxy", "GIT_CONFIG_VALUE_0=http://proxy.example:1"}, "proxy.example", "GIT_CONFIG_VALUE_0"},
		{"a header of git's", env{"GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic c2VjcmV0"}, "Basic c2VjcmV0", "Basic GIT_CONFIG_VALUE_0"},
		{"git's parameters", env{`GIT_CONFIG_PARAMETERS='http.proxy'='http://it'\''s.example' 'http.https://old.example/.proxy=http://proxy.example'`}, "it's.example old.example proxy.example", "GIT_CONFIG_PARAMETERS GIT_CONFIG_PARAMETERS GIT_CONFIG_PARAMETERS"},
		{"after an escaped character", env{"GH_HOST=git.example"}, `"\ngit.example" %2Fgit.example \u003cgit.example`, `"\nGH_HOST" %2FGH_HOST \u003cGH_HOST`},
		{"as only Go quotes it", env{"GH_TOKEN=a-pässwörd\a"}, `"a-pässwörd\a" "a-p\u00e4ssw\u00f6rd\a"`, `"GH_TOKEN" "GH_TOKEN"`},
		{"in another address", env{"GH_HOST=git.example"}, "https://other.example/git.example/x", "https://other.example/GH_HOST/x"},
	} {
		if got := NewGuard(c.env).Text(c.text); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// What isn't a value, or can't be told from what a message is about, stays byte
// for byte.
func TestGuardLeavesTheRest(t *testing.T) {
	folder := t.TempDir() // one the machine has
	for _, c := range []struct{ name, env, text string }{
		{"a folder in a path", "GH_HOST=git.example", `/work/git.example/app, "/work/git.example", ~/git.example, file:///work/git.example`},
		{"a folder with the address's path in it", "NIWA_GITHUB_API_URL=https://git.example/base-path", "/work/base-path/app"},
		{"a folder that is the address's path", "NIWA_GITHUB_API_URL=https://git.example" + folder, folder + "/app"},
		{"a folder git is told of", "GIT_CONFIG_PARAMETERS='url./work/repos/.insteadOf'='x:' 'http.sslCAInfo'='/work/ca.pem'", "/work/repos/a: /work/ca.pem"},
		{"a longer word", "GH_TOKEN=secret", "secrets, asecret, secret_name, secret2"},
		{"a longer word in capitals", "GH_HOST=planted", "PLANTED, Planted, plantedly"},
		{"a switch", "GH_TOKEN=enabled", "it is enabled"},
		{"a number", "GH_TOKEN=1234567", "after 1234567 bytes"},
		{"a short word", "GH_HOST=vault", "the vault provider"},
		{"GitHub", "GH_HOST=github.com", "https://github.com/a/b"},
		{"GitHub's API", "NIWA_GITHUB_API_URL=https://api.github.com/", "https://api.github.com/orgs, api.github.com"},
		{"Infisical", "NIWA_INFISICAL_API_URL=https://app.infisical.com/api", "https://app.infisical.com/api, https://app.infisical.com"},
		{"GitHub in git's configuration", "GIT_CONFIG_PARAMETERS='url.https://github.com/.insteadOf'='git@github.com:'", "https://github.com/a git@github.com:a"},
		{"a variable that is neither", "NIWA_WORKTREE_REPO=a-repository", "a-repository"},
		{"nothing", "GH_TOKEN=", "a text"},
	} {
		if got := NewGuard([]string{c.env}).Text(c.text); got != c.text {
			t.Errorf("%s: %q became %q", c.name, c.text, got)
		}
	}
	if got := (Guard{}).Text("a text"); got != "a text" {
		t.Errorf("no guard gave %q", got)
	}
}

// Each variable the guard is for is taken.
func TestGuardKnowsItsVariables(t *testing.T) {
	for _, v := range guarded {
		if got := NewGuard([]string{v.name + "=held-by-it"}).Text("held-by-it"); got != v.name {
			t.Errorf("%s: %q", v.name, got)
		}
	}
	if _, err := os.Stat("/a-path"); err == nil {
		t.Error("this machine has the folder these tests take for an address's path")
	}
}
