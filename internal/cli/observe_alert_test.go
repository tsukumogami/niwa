package cli

import (
	"bytes"
	"context"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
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
	return runAlertSetPriority(t, stdin, include, withhold, 0)
}

func runAlertSetPriority(t *testing.T, stdin string, include, withhold bool, priority int) (string, error) {
	t.Helper()
	for _, k := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
	prevI, prevW, prevP := observeAlertInclude, observeAlertWithhold, observeAlertPriority
	observeAlertInclude, observeAlertWithhold, observeAlertPriority = include, withhold, priority
	defer func() { observeAlertInclude, observeAlertWithhold, observeAlertPriority = prevI, prevW, prevP }()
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

// ntfyStandIn is a local TLS server answering every POST with status, and
// the route pointing at it.
func ntfyStandIn(t *testing.T, status int) (observe.AlertRoute, *int) {
	t.Helper()
	posts := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return observe.AlertRoute{Kind: observe.AlertKindNtfy, URL: srv.URL + "/topic-q9z", Token: "tk_q9z", CAFile: ca}, &posts
}

func runAlertTest(t *testing.T) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := observeAlertTestCmd.RunE(cmd, nil)
	return out.String(), err
}

func TestAlertTestReportsTheOutcome(t *testing.T) {
	for _, c := range []struct {
		status int
		want   string
	}{{http.StatusOK, "delivered"}, {http.StatusForbidden, "refused"}, {http.StatusInternalServerError, "refused"}} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		r, posts := ntfyStandIn(t, c.status)
		if err := observe.WriteAlertRoute(home, r); err != nil {
			t.Fatal(err)
		}
		out, err := runAlertTest(t)
		text := out
		if err != nil {
			text += err.Error()
		}
		if (err == nil) != (c.want == "delivered") || !strings.Contains(text, c.want) {
			t.Errorf("status %d: %q, %v; want %s", c.status, out, err, c.want)
		}
		if *posts != 1 {
			t.Errorf("status %d: the server got %d posts", c.status, *posts)
		}
		if strings.Contains(text, "q9z") {
			t.Errorf("the output names the route: %q", text)
		}
	}
}

func TestAlertTestOnAnUnreachableRouteNamesNoURL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	if err := observe.WriteAlertRoute(home, observe.AlertRoute{Kind: observe.AlertKindNtfy, URL: "https://" + addr + "/topic-q9z", Token: "tk_q9z"}); err != nil {
		t.Fatal(err)
	}
	out, err := runAlertTest(t)
	if err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("alert test = %q, %v; want unreachable", out, err)
	}
	if strings.Contains(out+err.Error(), "q9z") || strings.Contains(out+err.Error(), addr) {
		t.Errorf("the output names the route: %q %v", out, err)
	}
}

// TestABadRouteFileIsCredentialMissing holds every route file the strict
// read refuses to credential-missing, with nothing sent.
func TestABadRouteFileIsCredentialMissing(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, path string){
		"missing": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
		"symlink": func(t *testing.T, path string) {
			if err := os.Rename(path, path+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".real", path); err != nil {
				t.Fatal(err)
			}
		},
		"group readable": func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o640); err != nil {
				t.Fatal(err)
			}
		},
		"other readable": func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o604); err != nil {
				t.Fatal(err)
			}
		},
		"too large": func(t *testing.T, path string) {
			if err := os.WriteFile(path, bytes.Repeat([]byte(" "), 64<<10), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			r, posts := ntfyStandIn(t, http.StatusOK)
			if err := observe.WriteAlertRoute(home, r); err != nil {
				t.Fatal(err)
			}
			spoil(t, hostdir.ObserverAlertRoutePath(home))
			if f := observerSend(home)(context.Background(), observe.Alert{Body: "b"}); f != observe.FaultCredentialMissing {
				t.Errorf("send = %q, want credential-missing", f)
			}
			if *posts != 0 {
				t.Errorf("the server got %d posts", *posts)
			}
		})
	}
}

func TestAlertSetStoresTheProxy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stubSpawn(t, func(string) error { return nil })
	var out bytes.Buffer
	prevI, prevW := observeAlertInclude, observeAlertWithhold
	observeAlertInclude, observeAlertWithhold = true, false
	t.Cleanup(func() { observeAlertInclude, observeAlertWithhold = prevI, prevW })
	for _, k := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "https_proxy", "no_proxy"} {
		t.Setenv(k, "")
	}
	t.Setenv("HTTPS_PROXY", "http://proxy.internal:3128")
	t.Setenv("NO_PROXY", "localhost")
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(testTopic + "\n"))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if err := observeAlertSetCmd.RunE(cmd, nil); err != nil {
		t.Fatal(err)
	}
	r, err := observe.ReadAlertRoute(home)
	if err != nil {
		t.Fatal(err)
	}
	if r.HTTPSProxy != "http://proxy.internal:3128" || r.NoProxy != "localhost" {
		t.Errorf("route = %+v", r)
	}
}

func TestAlertRemoveDeletesTheRouteAndNamesNoURL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	spawned := 0
	stubSpawn(t, func(string) error { spawned++; return nil })
	if err := observe.WriteAlertRoute(home, observe.AlertRoute{Kind: observe.AlertKindNtfy, URL: "https://ntfy.example.test/topic-q9z", WithholdText: true}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"alert route removed", "no alert route was set"} {
		var out bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		if err := observeAlertRemoveCmd.RunE(cmd, nil); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if !strings.Contains(out.String(), want) || strings.Contains(out.String(), "q9z") {
			t.Errorf("run %d printed %q, want %q and no URL", i, out.String(), want)
		}
	}
	if observe.AlertRouteConfigured(home) {
		t.Error("the route is still set")
	}
	if spawned != 0 {
		t.Errorf("alert remove started %d watchers", spawned)
	}
}

func TestAlertSetPriority(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stubSpawn(t, func(string) error { return nil })
	for _, p := range []int{-1, 6, 9} {
		_, err := runAlertSetPriority(t, testTopic+"\n", false, true, p)
		if err == nil || !strings.Contains(err.Error(), "1 to 5") {
			t.Errorf("--priority %d: err = %v, want a refusal naming 1 to 5", p, err)
		}
		if observe.AlertRouteConfigured(home) {
			t.Fatalf("--priority %d wrote a route", p)
		}
	}
	for _, p := range []int{0, 1, 5} {
		if _, err := runAlertSetPriority(t, testTopic+"\n", false, true, p); err != nil {
			t.Fatalf("--priority %d: %v", p, err)
		}
		r, err := observe.ReadAlertRoute(home)
		if err != nil || r.Priority != p {
			t.Errorf("--priority %d stored %+v, %v", p, r, err)
		}
	}
}

// TestObserverSendRefusesTextOnceTheRouteWithholds builds an alert under a
// route that includes text, then sets the route to withhold before the send:
// the sender refuses it and the server gets nothing, while a withheld alert
// still goes.
func TestObserverSendRefusesTextOnceTheRouteWithholds(t *testing.T) {
	home := t.TempDir()
	r, posts := ntfyStandIn(t, http.StatusOK)
	if err := observe.WriteAlertRoute(home, r); err != nil {
		t.Fatal(err)
	}
	withText := observe.Alert{Title: "niwa: payroll waits", Body: "payroll waits on: rotate the key", Kind: observe.AlertFirst}
	r.WithholdText = true
	if err := observe.WriteAlertRoute(home, r); err != nil {
		t.Fatal(err)
	}
	send := observerSend(home)
	if f := send(context.Background(), withText); f != observe.FaultRouteChanged {
		t.Errorf("an alert with text under a withholding route = %q, want route-changed", f)
	}
	if *posts != 0 {
		t.Fatalf("the server got %d posts", *posts)
	}
	if f := send(context.Background(), observe.Alert{Title: "niwa: a1b2c3d4 waits", Body: "b", Kind: observe.AlertFirst, Withheld: true}); f != observe.FaultNone {
		t.Errorf("a withheld alert = %q, want delivered", f)
	}
	if *posts != 1 {
		t.Errorf("the server got %d posts, want 1", *posts)
	}
}

// A wake alert is built withheld, so the shared send delivers it under a
// route that includes text and under one that withholds it alike.
func TestObserverSendDeliversAWakeAlertUnderEitherRoute(t *testing.T) {
	for _, withhold := range []bool{false, true} {
		home := t.TempDir()
		r, posts := ntfyStandIn(t, http.StatusOK)
		r.WithholdText = withhold
		if err := observe.WriteAlertRoute(home, r); err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{observe.WakeAlertOutcomeLost, observe.WakeAlertWakeLimit, observe.WakeAlertRunningOverdue, observe.WakeAlertKeptUpOverdue, observe.WakeAlertAttachedOverdue, observe.WakeAlertAttachUnknownOverdue} {
			a, ok := observe.WakeAlert(kind, "a1b2c3d4-5555-4555-8555-555555555555", "w-3f9a1c2b7d4e", "build-1")
			if !ok {
				t.Fatalf("kind %s isn't built", kind)
			}
			if f := observerSend(home)(context.Background(), a); f != observe.FaultNone {
				t.Errorf("withhold %v, %s: send = %q, want delivered", withhold, kind, f)
			}
		}
		if *posts != 6 {
			t.Errorf("withhold %v: the server got %d posts, want 6", withhold, *posts)
		}
	}
}
