package niwa_test

import (
	"bytes"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tsukumogami/niwa"
)

// A server that counts who connects and answers nobody.
func countingServer(t *testing.T) (address string, connections *atomic.Int64) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = l.Close() })
	connections = new(atomic.Int64)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			_ = c.Close()
		}
	}()
	return l.Addr().String(), connections
}

// The person's GitHub token goes to the server NIWA_GITHUB_API_URL names, so
// prepare refuses an address the commands refuse, before it asks the server
// anything. The workspace lists an organization, so a prepare that isn't
// refused does ask, as the last case shows.
func TestPrepare_RefusesAGitHubAddressTheCommandsRefuse(t *testing.T) {
	for _, c := range []struct {
		name, address string
		inEnv         bool
		reason        string
	}{
		{"a password", "https://planted-user:planted-other@HOST/planted-path", true, "github-api-url-invalid"},
		{"a query", "https://HOST/planted-path?planted-other", true, "github-api-url-invalid"},
		{"plain http to another machine", "http://planted-host.example/planted-path", true, "github-api-url-invalid"},
		{"no address", "planted-other", true, "github-api-url-invalid"},
		// niwa sends its requests where the process's own variable says.
		{"one that Env leaves out", "https://planted-user:planted-other@HOST", false, "github-api-url-invalid"},
		{"one the commands accept", "https://HOST/planted-path", true, "failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			w.write(t, "work/.niwa/workspace.toml", w.workspace()+"\n[[sources]]\norg = \"example\"\n", 0o644)
			host, connections := countingServer(t)
			t.Setenv("GITHUB_TOKEN", "planted-token")
			t.Setenv("NIWA_GITHUB_API_URL", strings.ReplaceAll(c.address, "HOST", host))
			o := w.options()
			if !c.inEnv {
				o.Env = slices.DeleteFunc(o.Env, func(kv string) bool { return strings.HasPrefix(kv, "NIWA_GITHUB_API_URL=") })
			}
			before := w.files(t)
			inst, err := niwa.PrepareInstance(t.Context(), o)
			if inst != nil || err == nil {
				t.Fatalf("prepare accepted it: %v", inst)
			}
			if reason := reasonOf(t, "PrepareInstance", err); reason != c.reason {
				t.Errorf("the reason is %s, want %s: %v", reason, c.reason, err)
			}
			if c.reason == "failed" {
				if connections.Load() == 0 {
					t.Error("nobody asked the server, so the refusals above prove nothing")
				}
				return
			}
			if n := connections.Load(); n != 0 {
				t.Errorf("a refused prepare connected to the server %d times", n)
			}
			if !strings.Contains(err.Error(), "NIWA_GITHUB_API_URL") || strings.Contains(err.Error(), "planted") || strings.Contains(err.Error(), host) {
				t.Errorf("the message has to name the variable and hold nothing of its value: %v", err)
			}
			if after := w.files(t); !maps.EqualFunc(before, after, func(a, b fileState) bool { return a.mode == b.mode && bytes.Equal(a.data, b.data) }) {
				t.Errorf("the refusal wrote something: %v before, %v after", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
			}
		})
	}
}

// The address is refused with prepare's other refusals, and not only where the
// create builds its client: without Claude Code no create is ever reached.
func TestPrepare_RefusesAGitHubAddressBeforeTheCreate(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	must(t, os.Remove(filepath.Join(w.bin, "claude")))
	t.Setenv("NIWA_GITHUB_API_URL", "http://planted-host.example")
	inst, err := niwa.PrepareInstance(t.Context(), w.options())
	if inst != nil || err == nil {
		t.Fatalf("prepare accepted it: %v", inst)
	}
	if reason := reasonOf(t, "PrepareInstance", err); reason != "github-api-url-invalid" {
		t.Errorf("the reason is %s, want github-api-url-invalid: %v", reason, err)
	}
}
