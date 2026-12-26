package watch

import (
	"strings"
	"testing"
)

func mustLaunchDigest(t *testing.T, opts []string) string {
	t.Helper()
	d, err := LaunchOptionsDigest(opts)
	if err != nil {
		t.Fatalf("LaunchOptionsDigest(%q): %v", opts, err)
	}
	if !ValidLaunchOptionsDigest(d) {
		t.Fatalf("LaunchOptionsDigest(%q) = %q, not a valid digest", opts, d)
	}
	return d
}

// "--x v" and "--x=v" digest alike, and a --settings document whose keys come
// back in another order, or with other spacing, digests as the same document.
func TestLaunchOptionsDigestCanonicalForm(t *testing.T) {
	base := mustLaunchDigest(t, []string{"--strict-mcp-config", "--settings", `{"env":{"A":"1","B":"2"},"sandbox":{"network":{"strictAllowlist":true}}}`})
	same := [][]string{
		{"--strict-mcp-config", `--settings={"env":{"A":"1","B":"2"},"sandbox":{"network":{"strictAllowlist":true}}}`},
		{"--strict-mcp-config", "--settings", `{ "sandbox": {"network": {"strictAllowlist": true}}, "env": {"B": "2", "A": "1"} }`},
		// The model and the name are left out, as the drift check leaves them.
		{"--name", "watch_acme_widget_7", "--strict-mcp-config", "--model", "opus", "--settings", `{"env":{"B":"2","A":"1"},"sandbox":{"network":{"strictAllowlist":true}}}`},
		{"--model=sonnet", "--strict-mcp-config", "--settings", `{"env":{"A":"1","B":"2"},"sandbox":{"network":{"strictAllowlist":true}}}`, "--name=renamed"},
	}
	for _, opts := range same {
		if got := mustLaunchDigest(t, opts); got != base {
			t.Errorf("LaunchOptionsDigest(%q) = %s, want %s", opts, got, base)
		}
	}
	differ := [][]string{
		{"--settings", `{"env":{"A":"1","B":"2"},"sandbox":{"network":{"strictAllowlist":true}}}`},
		{"--strict-mcp-config", "--settings", `{"env":{"A":"1","B":"3"},"sandbox":{"network":{"strictAllowlist":true}}}`},
		{"--settings", `{"env":{"A":"1","B":"2"},"sandbox":{"network":{"strictAllowlist":true}}}`, "--strict-mcp-config"},
		{"--strict-mcp-config", "--settings", `{"env":{"A":"1","B":"2"},"sandbox":{"network":{"strictAllowlist":true}}}`, "--add-dir=/"},
		{"--strict-mcp-config", "--settings", `{"env":{"A":"1","B":"2"},"sandbox":{"network":{"strictAllowlist":true}}}`, "--permission-mode=bypassPermissions"},
	}
	for _, opts := range differ {
		if got := mustLaunchDigest(t, opts); got == base {
			t.Errorf("LaunchOptionsDigest(%q) = the base digest, want another", opts)
		}
	}
	// A settings file's path is taken as it is, in either form.
	path := mustLaunchDigest(t, []string{"--settings", "/h/one.json"})
	if mustLaunchDigest(t, []string{"--settings=/h/one.json"}) != path || mustLaunchDigest(t, []string{"--settings", "/h/two.json"}) == path {
		t.Error("a --settings path isn't digested by its text")
	}
	// A flag saved with an empty value isn't the flag saved with none.
	if mustLaunchDigest(t, []string{"--verbose"}) == mustLaunchDigest(t, []string{"--verbose="}) {
		t.Error("--verbose and --verbose= digest alike")
	}
}

// What the digest can't read is an error, and the error quotes no value.
func TestLaunchOptionsDigestRefusals(t *testing.T) {
	const secret = "secret-value-7f3a"
	for _, opts := range [][]string{
		{"positional"},
		{"--settings"},
		{"--settings", "not json " + secret},
		{"--settings", `{"env":{"K":"` + secret + `"}} {}`},
		{"--x=" + secret + "\x00"},
	} {
		d, err := LaunchOptionsDigest(opts)
		if err == nil {
			t.Errorf("LaunchOptionsDigest(%q) = %q, want an error", opts, d)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the error for %q quotes the value: %v", opts, err)
		}
	}
}

func TestValidLaunchOptionsDigest(t *testing.T) {
	good := mustLaunchDigest(t, nil)
	for _, d := range []string{"", "sha256:", "sha1:" + strings.Repeat("a", 64), "sha256:" + strings.Repeat("A", 64), good + "0"} {
		if ValidLaunchOptionsDigest(d) {
			t.Errorf("ValidLaunchOptionsDigest(%q) = true", d)
		}
	}
}
