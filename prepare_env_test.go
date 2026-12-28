package niwa_test

import (
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// fromGitHub has the fixture's configuration be a copy niwa keeps of a
// repository on GitHub, so a create asks GitHub for a newer one.
func (w *launchFixture) fromGitHub(t *testing.T) {
	t.Helper()
	must(t, workspace.WriteProvenance(filepath.Join(w.root, ".niwa"), workspace.Provenance{
		SourceURL: "example/config", Host: "github.com", Owner: "example", Repo: "config",
		ResolvedCommit: strings.Repeat("1", 40), FetchedAt: time.Now(), FetchMechanism: "github-tarball",
	}))
}

// ofAnOrganization has the fixture's workspace hold the repositories of an
// organization, which a create asks GitHub for.
func (w *launchFixture) ofAnOrganization(t *testing.T) {
	t.Helper()
	w.write(t, "work/.niwa/workspace.toml", w.workspace()+"\n[[sources]]\norg = \"example\"\n", 0o644)
}

// withAStore has the fixture's workspace take a secret from a store that niwa
// logs in to.
func (w *launchFixture) withAStore(t *testing.T) {
	t.Helper()
	w.write(t, "work/.niwa/workspace.toml", w.workspace()+"\n[vault.provider]\nkind = \"infisical\"\nproject = \"a-project\"\n\n[env.secrets]\nSTORED = \"vault://STORED\"\n", 0o644)
	w.write(t, "home/.config/niwa/provider-auth.toml", "[[providers]]\nkind = \"infisical\"\nproject = \"a-project\"\nclient_id = \"an-id\"\nclient_secret = \"a-secret\"\n", 0o600)
	w.write(t, "bin/infisical", "#!/bin/sh\nprintf '[]\\n'\n", 0o755)
}

// Whatever a variable holds, nothing the call gives shows it or a piece of it:
// not the error, a warning or the failure of a step. Where the call can't use
// the value, the message names the variable. Each planted value has the word in
// each of its parts, so a part that is cut, quoted or escaped still shows it; an
// address of this machine is looked for by its host and its port.
//
// The guard is off, so that it hides no message that shows one, and on again for
// a few of the cases.
func TestPrepareInstanceShowsNoVariablesValue(t *testing.T) {
	fileRemotes(t)
	hangsUp, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer hangsUp.Close()
	go func() {
		for {
			c, err := hangsUp.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	// It repeats the address it was asked for, as a store does.
	repeats := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, "nothing at %s", r.URL)
	}))
	defer repeats.Close()
	nobody, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	must(t, nobody.Close())
	const at = "/planted-path/planted%20part"
	pieces := []string{"plant", "127.0.0.1"}
	for _, a := range []string{hangsUp.Addr().String(), repeats.Listener.Addr().String(), nobody.Addr().String()} {
		_, port, _ := net.SplitHostPort(a)
		pieces = append(pieces, ":"+port)
	}

	checkout, err := os.Getwd()
	must(t, err)

	type plant = map[string]string
	planted := map[string]bool{}
	together := plant{"PATH": "planted-programs:/planted-folder/programs"}
	for name, p := range plantedIn {
		if p.value != "" {
			together[name] = p.value
		}
	}
	alone := func(name string) plant { return plant{name: "planted-" + strings.ToLower(name)} }
	for _, c := range []struct {
		name  string
		plant plant
		says  string
		setup func(*launchFixture, *testing.T)
	}{
		{"all the call goes on with", together, "no git remotes", nil},
		{"those of git that it can't read", plant{"GIT_CONFIG_NOSYSTEM": "planted-bool", "GIT_CONFIG_PARAMETERS": "planted parameters"}, "git", nil},
		{"a repository for git", plant{"GIT_DIR": "planted-git", "GIT_COMMON_DIR": "planted-common", "GIT_WORK_TREE": "planted-tree"}, "", nil},
		{"HOME", plant{"HOME": "planted-home/planted%20part"}, "HOME", nil},
		{"XDG_CONFIG_HOME", plant{"XDG_CONFIG_HOME": "~/planted-config"}, "XDG_CONFIG_HOME", nil},
		{"CLAUDE_CONFIG_DIR", plant{"CLAUDE_CONFIG_DIR": "~/planted-claude"}, "CLAUDE_CONFIG_DIR", nil},
		{"CODEX_HOME", plant{"CODEX_HOME": "planted-codex/planted%20part"}, "CODEX_HOME", nil},
		{"NIWA_CALLER_KEY", alone("NIWA_CALLER_KEY"), "NIWA_CALLER_KEY", nil},
		{"CLAUDECODE", alone("CLAUDECODE"), "CLAUDECODE", nil},
		{"CLAUDE_CODE_ENTRYPOINT", alone("CLAUDE_CODE_ENTRYPOINT"), "CLAUDE_CODE_ENTRYPOINT", nil},
		{"CLAUDE_CODE_SESSION_ID", alone("CLAUDE_CODE_SESSION_ID"), "CLAUDE_CODE_SESSION_ID", nil},
		{"CLAUDE_JOB_DIR", alone("CLAUDE_JOB_DIR"), "CLAUDE_JOB_DIR", nil},
		{"CODEX_THREAD_ID", alone("CODEX_THREAD_ID"), "CODEX_THREAD_ID", nil},
		{"a PATH without Claude Code", plant{"PATH": "planted-programs:/planted-folder/programs"}, "PATH", func(w *launchFixture, t *testing.T) {
			must(t, os.Remove(filepath.Join(w.bin, "claude")))
		}},
		{"TMPDIR", plant{"TMPDIR": "planted-tmp/planted%20part"}, "TMPDIR", func(w *launchFixture, t *testing.T) { w.refreshed(t, w.workspace()) }},

		{"an address for GitHub that niwa refuses", plant{"NIWA_GITHUB_API_URL": "https://planted-user:planted-pass@planted-host" + at}, "NIWA_GITHUB_API_URL", (*launchFixture).ofAnOrganization},
		{"an organization's repositories", plant{"NIWA_GITHUB_API_URL": "https://" + hangsUp.Addr().String() + at}, "NIWA_GITHUB_API_URL", (*launchFixture).ofAnOrganization},
		{"the configuration's newest commit", plant{"NIWA_GITHUB_API_URL": "https://" + hangsUp.Addr().String() + at}, "NIWA_GITHUB_API_URL", (*launchFixture).fromGitHub},

		{"a store's address that is a word", plant{"NIWA_INFISICAL_API_URL": "planted-url"}, "NIWA_INFISICAL_API_URL", (*launchFixture).withAStore},
		{"a store's address that doesn't parse", plant{"NIWA_INFISICAL_API_URL": "https://planted-host:planted-port" + at}, "NIWA_INFISICAL_API_URL", (*launchFixture).withAStore},
		{"a store that isn't there", plant{"NIWA_INFISICAL_API_URL": "http://" + nobody.Addr().String() + at}, "NIWA_INFISICAL_API_URL", (*launchFixture).withAStore},
		{"a store that repeats its address", plant{"NIWA_INFISICAL_API_URL": repeats.URL + at}, "HTTP 404", (*launchFixture).withAStore},

		{"a fault in asking for the newest commit", plant{"NIWA_TEST_FAULT": "error:planted-fault@head-commit"}, "NIWA_TEST_FAULT", (*launchFixture).fromGitHub},
		{"a fault in getting the configuration", plant{"NIWA_TEST_FAULT": "error:planted-fault@fetch-fallback"}, "NIWA_TEST_FAULT", func(w *launchFixture, t *testing.T) { w.refreshed(t, w.workspace()) }},
		{"a fault in replacing the configuration", plant{"NIWA_TEST_FAULT": "error:planted-fault@snapshot-swap"}, "NIWA_TEST_FAULT", func(w *launchFixture, t *testing.T) { w.refreshed(t, w.workspace()) }},
	} {
		for name := range c.plant {
			planted[name] = true
		}
		with := func(t *testing.T, guard bool) {
			if !guard {
				defer niwa.GuardOff()()
			}
			w, opts := prepareHere(t)
			if c.setup != nil {
				c.setup(w, t)
			}
			t.TempDir()     // the first one is made in TMPDIR
			t.Chdir(w.base) // git makes a folder where a relative path says
			for name, value := range c.plant {
				if name == "PATH" {
					value += ":" + os.Getenv(name)
				}
				must(t, os.Setenv(name, value))
			}
			opts.Env = os.Environ()
			var inst *niwa.PreparedInstance
			var err error
			silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), opts) })
			t.Chdir(checkout)
			said := ""
			if inst != nil {
				leavesOut(t, inst, pieces...)
				said = strings.Join(inst.Warnings, "\n")
				for _, f := range inst.StepFailures {
					leavesOut(t, f, pieces...)
					said += "\n" + f.Error()
				}
			}
			if err != nil {
				reasonOf(t, err)
				eachError(err, func(e error) { leavesOut(t, e, pieces...) })
				said += "\n" + err.Error()
			}
			if !strings.Contains(said, c.says) {
				t.Errorf("nothing says %q:\n%s", c.says, said)
			}
		}
		t.Run(c.name, func(t *testing.T) { with(t, false) })
		if slices.Contains([]string{"all the call goes on with", "an organization's repositories", "a store's address that is a word", "a store that repeats its address"}, c.name) {
			t.Run(c.name+", with the guard", func(t *testing.T) { with(t, true) })
		}
	}

	// net/http reads these once in a process and asks no proxy for an address
	// of this machine, so each case is a process of its own that means to ask
	// GitHub. Its proxy is nobody, so nothing leaves this machine.
	proxy := "http://planted-user:planted-pass@" + nobody.Addr().String() + at
	for _, c := range []struct {
		name  string
		plant plant
	}{
		{"proxies in capitals that don't parse", plant{"HTTPS_PROXY": "https://planted-host:planted-port" + at, "HTTP_PROXY": "planted proxy", "NO_PROXY": "planted-host", "ALL_PROXY": proxy}},
		{"proxies that aren't there", plant{"https_proxy": proxy, "http_proxy": proxy, "no_proxy": "planted-host", "all_proxy": proxy}},
	} {
		for name := range c.plant {
			planted[name] = true
		}
		t.Run(c.name, func(t *testing.T) {
			w, opts := prepareHere(t)
			w.ofAnOrganization(t)
			env := slices.Clone(opts.Env)
			for name, value := range c.plant {
				env = append(env, name+"="+value)
			}
			r := run(t, w.root, env, testProgram(t), prepareArg, w.root, w.niwa, noGuard)
			if said := r.stdout + r.stderr; !strings.Contains(said, "HTTP_PROXY or HTTPS_PROXY") {
				t.Errorf("nothing names the variables:\n%s", said)
			}
			leavesOut(t, r.stdout+r.stderr, pieces...)
		})
	}

	for _, name := range slices.Sorted(maps.Keys(plantedIn)) {
		if !planted[name] {
			t.Errorf("no case plants a value in %s", name)
		}
	}
}
