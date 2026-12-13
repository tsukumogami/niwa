package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

const testTopic = "https://ntfy.example.test/niwa-topic-x1"

// runAlertSet runs alert set with stdin and the two text flags, with the
// shell's transport variables cleared, and returns what it printed.
func runAlertSet(t *testing.T, stdin string, include, withhold bool) (string, error) {
	t.Helper()
	for _, k := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
	prevI, prevW, prevP := observeAlertInclude, observeAlertWithhold, observeAlertPriority
	observeAlertInclude, observeAlertWithhold, observeAlertPriority = include, withhold, 0
	t.Cleanup(func() { observeAlertInclude, observeAlertWithhold, observeAlertPriority = prevI, prevW, prevP })
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := observeAlertSetCmd.RunE(cmd, nil)
	return out.String(), err
}

func TestAlertSetWritesAPrivateRouteAndStartsAWatcher(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var spawned []string
	stubSpawn(t, func(h string) error { spawned = append(spawned, h); return nil })
	out, err := runAlertSet(t, testTopic+"\ntk_token1\n", true, false)
	if err != nil {
		t.Fatalf("alert set: %v (%s)", err, out)
	}
	if strings.Contains(out, testTopic) || strings.Contains(out, "tk_token1") {
		t.Errorf("alert set printed the route: %q", out)
	}
	info, err := os.Stat(hostdir.ObserverAlertRoutePath(home))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("route mode = %04o", info.Mode().Perm())
	}
	r, err := observe.ReadAlertRoute(home)
	if err != nil {
		t.Fatal(err)
	}
	if r.URL != testTopic || r.Token != "tk_token1" || r.WithholdText {
		t.Errorf("route = %+v", r)
	}
	if len(spawned) != 1 || spawned[0] != home {
		t.Errorf("watcher starts = %v, want one for %s", spawned, home)
	}
}

func TestAlertSetRefusesWithoutATextChoice(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stubSpawn(t, func(string) error { return nil })
	for _, c := range []struct{ include, withhold bool }{{false, false}, {true, true}} {
		_, err := runAlertSet(t, testTopic+"\n", c.include, c.withhold)
		if err == nil || !strings.Contains(err.Error(), "--include-text") || !strings.Contains(err.Error(), "--withhold-text") {
			t.Errorf("%+v: err = %v, want one naming both choices", c, err)
		}
	}
	if observe.AlertRouteConfigured(home) {
		t.Error("a refused set wrote a route")
	}
}

func TestAlertSetRefusesABadURLWithoutQuotingIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stubSpawn(t, func(string) error { return nil })
	for _, in := range []string{"", "http://ntfy.example.test/topic-q9", "https://ntfy.example.test/topic-q9?x=1", "https://u:p@ntfy.example.test/topic-q9", "a\nb\nc"} {
		out, err := runAlertSet(t, in, true, false)
		if err == nil {
			t.Errorf("%q accepted", in)
			continue
		}
		if strings.Contains(err.Error()+out, "topic-q9") {
			t.Errorf("%q: the refusal quotes the URL: %v", in, err)
		}
	}
	if observe.AlertRouteConfigured(home) {
		t.Error("a refused set wrote a route")
	}
}

func TestAlertSetWarnsOfAMissingToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stubSpawn(t, func(string) error { return nil })
	out, err := runAlertSet(t, testTopic+"\n", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no access token") {
		t.Errorf("no tokenless warning: %q", out)
	}
}

func TestAlertTransportFromEnv(t *testing.T) {
	env := map[string]string{
		"SSL_CERT_FILE": "/etc/ca/extra.pem",
		"SSL_CERT_DIR":  "/etc/ca/dir",
		"https_proxy":   "http://proxy.internal:3128",
		"NO_PROXY":      "localhost,.internal",
	}
	var r observe.AlertRoute
	if err := alertTransportFromEnv(&r, func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	if r.CAFile != "/etc/ca/extra.pem" || r.CADir != "/etc/ca/dir" || r.HTTPSProxy != "http://proxy.internal:3128" || r.NoProxy != "localhost,.internal" {
		t.Errorf("route transport = %+v", r)
	}
	env = map[string]string{"SSL_CERT_FILE": "rel/ca.pem"}
	r = observe.AlertRoute{}
	if err := alertTransportFromEnv(&r, func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(r.CAFile) {
		t.Errorf("a relative certificate file stayed relative: %q", r.CAFile)
	}
}

func TestObserverSendWithNoRouteIsCredentialMissing(t *testing.T) {
	home := t.TempDir()
	if f := observerSend(home)(context.Background(), observe.Alert{Body: "b"}); f != observe.FaultCredentialMissing {
		t.Fatalf("send with no route = %q", f)
	}
}
