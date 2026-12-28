package niwa_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa"
)

// The stand-ins for the program of a secret store: one that gives a value, and
// one for each way an export fails.
const (
	storeWorks    = "#!/bin/sh\ncase \"$1\" in export) printf '[{\"key\":\"STORED\",\"value\":\"kept\"},{\"key\":\"SECOND\",\"value\":\"kept\"}]\\n' ;; *) printf '{\"sessions\":[]}\\n' ;; esac\n"
	storeLogin    = "#!/bin/sh\ncase \"$1\" in export) echo 'error: No valid login session found' >&2; exit 1 ;; *) printf '{\"sessions\":[]}\\n' ;; esac\n"
	storeNoAnswer = "#!/bin/sh\ncase \"$1\" in export) echo \"error: Get $NIWA_INFISICAL_API_URL: connection refused\" >&2; exit 1 ;; *) printf '{\"sessions\":[{\"principalType\":\"user\",\"status\":\"authenticated\",\"tokenSource\":\"keyring\",\"verification\":{\"state\":\"verified\"}}]}\\n' ;; esac\n"
	storeHangs    = "#!/bin/sh\ncase \"$1\" in export) exec sleep 60 ;; *) printf '{\"sessions\":[{\"principalType\":\"user\",\"status\":\"authenticated\",\"tokenSource\":\"keyring\",\"verification\":{\"state\":\"verified\"}}]}\\n' ;; esac\n"
)

// takesTwo has the fixture's workspace take a value from each of two folders of
// a store, so that the second export of a run is skipped when the first failed.
func (w *launchFixture) takesTwo(t *testing.T, provider string) {
	t.Helper()
	w.write(t, "work/.niwa/workspace.toml", w.workspace()+"\n[vault.provider]\nkind = \"infisical\"\nproject = \"a-project\"\n"+provider+"\n[env.secrets]\nSTORED = \"vault://STORED\"\nSECOND = \"vault://more/SECOND\"\n", 0o644)
}

// A store that can't be used is named by the variable its address came from,
// with values kept from an earlier call and with none. niwa's own address and
// one from the workspace's configuration are shown. The guard is off, so this is
// what the notices themselves say.
func TestPrepareInstanceNamesTheStoresVariable(t *testing.T) {
	fileRemotes(t)
	defer niwa.GuardOff()()
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"accessToken":"a-short-lived-token"}`)
	}))
	defer login.Close()
	const (
		address = "https://planted-user:planted-pass@Planted-Host.internal/planted-path"
		names   = "the server NIWA_INFISICAL_API_URL names)"
	)
	for _, c := range []struct {
		name, value, provider string
		fails                 string // the stand-in of the call that is looked at
		kept, locked, logsIn  bool
		says                  []string
	}{
		{name: "logged out", value: address, fails: storeLogin, says: []string{names + " could not be used"}},
		{name: "logged out, with kept values", value: address, fails: storeLogin, kept: true, says: []string{names + ": the provider is logged out or expired"}},
		{name: "a word", value: "Planted-Word", fails: storeLogin, says: []string{names}},
		{name: "unreachable", value: address, fails: storeNoAnswer, says: []string{names + " could not be used"}},
		{name: "unreachable, with kept values", value: address, fails: storeNoAnswer, kept: true, says: []string{names + ": the provider is unreachable"}},
		{name: "after a login", value: login.URL, fails: storeNoAnswer, logsIn: true, says: []string{names}},
		{name: "a lock another process has", value: address, fails: storeWorks, kept: true, locked: true, says: []string{names + " too long"}},
		{name: "niwa's own address", fails: storeLogin, says: []string{"https://app.infisical.com)"}},
		{name: "the configuration's address", value: address, provider: "api_url = \"https://configured.example/api\"\n", fails: storeLogin, says: []string{"https://configured.example)"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, opts := prepareHere(t)
			w.takesTwo(t, c.provider)
			if c.logsIn {
				w.write(t, "home/.config/niwa/provider-auth.toml", "[[providers]]\nkind = \"infisical\"\nproject = \"a-project\"\nclient_id = \"an-id\"\nclient_secret = \"a-secret\"\n", 0o600)
			}
			t.Setenv("NIWA_INFISICAL_API_URL", c.value)
			opts.Env = os.Environ()
			call := func(program string) string {
				w.write(t, "bin/infisical", program, 0o755)
				var inst *niwa.PreparedInstance
				var err error
				silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), opts) })
				must(t, err)
				leavesOut(t, inst, "plant", "Plant", "127.0.0.1")
				return strings.Join(inst.Warnings, "\n")
			}
			if c.kept {
				call(storeWorks)
			}
			if c.locked {
				w.lockStore(t)
			}
			said := call(c.fails)
			for _, want := range c.says {
				if !strings.Contains(said, want) {
					t.Errorf("nothing says %q:\n%s", want, said)
				}
			}
		})
	}

	// The wait for a store is cut short in a process of its own.
	for _, kept := range []bool{false, true} {
		t.Run(fmt.Sprintf("a store that takes too long, with values kept: %v", kept), func(t *testing.T) {
			w, opts := prepareHere(t)
			w.takesTwo(t, "")
			env := append(opts.Env, "NIWA_INFISICAL_API_URL="+address, "NIWA_TEST_VAULT_TIMEOUT=3s")
			call := func(program string) string {
				w.write(t, "bin/infisical", program, 0o755)
				r := run(t, w.root, env, testProgram(t), prepareArg, w.root, w.niwa, noGuard, noWait)
				leavesOut(t, r.stdout+r.stderr, "plant", "Plant")
				return r.stdout + r.stderr
			}
			want := names + " could not be used"
			if kept {
				call(storeWorks)
				want = names + ": the provider timed out"
			}
			if said := call(storeHangs); !strings.Contains(said, want) {
				t.Errorf("nothing says %q:\n%s", want, said)
			}
		})
	}
}

// lockStore holds the lock of every value niwa keeps for the fixture until the
// test ends, as another process does.
func (w *launchFixture) lockStore(t *testing.T) {
	t.Helper()
	locks, err := filepath.Glob(filepath.Join(w.home, ".local", "state", "niwa", "secret-cache", "*.lock"))
	must(t, err)
	if len(locks) == 0 {
		t.Fatal("the first call kept no values")
	}
	for _, path := range locks {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		must(t, err)
		t.Cleanup(func() { _ = f.Close() })
		must(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	}
}
