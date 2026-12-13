package ntfy

import (
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// standIn is a local TLS server standing in for an ntfy server. It keeps
// every request it was sent.
type standIn struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []recorded
	ca   string
}

type recorded struct {
	path    string
	headers http.Header
	body    string
}

func newStandIn(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *standIn {
	t.Helper()
	s := &standIn{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, recorded{path: r.URL.Path, headers: r.Header.Clone(), body: string(body)})
		s.mu.Unlock()
		if handler != nil {
			handler(w, r)
		}
	}))
	t.Cleanup(s.Close)
	s.ca = filepath.Join(t.TempDir(), "ca.pem")
	pemData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	if err := os.WriteFile(s.ca, pemData, 0o600); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *standIn) requests() []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recorded(nil), s.reqs...)
}

func (s *standIn) route() Route {
	return Route{URL: s.URL + "/niwa-topic", CAFile: s.ca}
}

func TestSendDelivers(t *testing.T) {
	s := newStandIn(t, nil)
	r := s.route()
	r.Token = "tk_abc"
	r.Priority = 4
	out := Send(context.Background(), r, Message{Title: "niwa: proj waits", Body: "Session aaaaaaaa is waiting."})
	if out != Delivered {
		t.Fatalf("Send = %q, want delivered", out)
	}
	reqs := s.requests()
	if len(reqs) != 1 {
		t.Fatalf("server got %d requests", len(reqs))
	}
	got := reqs[0]
	if got.path != "/niwa-topic" || got.body != "Session aaaaaaaa is waiting." {
		t.Errorf("request = %+v", got)
	}
	if got.headers.Get("Title") != "niwa: proj waits" || got.headers.Get("Priority") != "4" || got.headers.Get("Authorization") != "Bearer tk_abc" {
		t.Errorf("headers = %v", got.headers)
	}
}

func TestSendWithNoTokenOrPrioritySendsNeitherHeader(t *testing.T) {
	s := newStandIn(t, nil)
	if out := Send(context.Background(), s.route(), Message{Body: "b"}); out != Delivered {
		t.Fatalf("Send = %q", out)
	}
	h := s.requests()[0].headers
	if h.Get("Authorization") != "" || h.Get("Priority") != "" || h.Get("Title") != "" {
		t.Errorf("headers = %v", h)
	}
}

func TestSendRefusesARedirect(t *testing.T) {
	s := newStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/niwa-topic" {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}
	})
	if out := Send(context.Background(), s.route(), Message{Body: "b"}); out != Refused {
		t.Fatalf("Send = %q, want refused", out)
	}
	if n := len(s.requests()); n != 1 {
		t.Errorf("the redirect was followed: %d requests", n)
	}
}

func TestSendReadsAnErrorStatusAsRefused(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
		s := newStandIn(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
		if out := Send(context.Background(), s.route(), Message{Body: "b"}); out != Refused {
			t.Errorf("status %d: Send = %q, want refused", code, out)
		}
	}
}

func TestSendTimesOut(t *testing.T) {
	release := make(chan struct{})
	s := newStandIn(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if out := Send(ctx, s.route(), Message{Body: "b"}); out != TimedOut {
		t.Fatalf("Send = %q, want timed-out", out)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Send took %v past its deadline", d)
	}
}

func TestSendToAClosedPortIsUnreachable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	if out := Send(context.Background(), Route{URL: "https://" + addr + "/t"}, Message{Body: "b"}); out != Unreachable {
		t.Fatalf("Send = %q, want unreachable", out)
	}
}

func TestSendWithAnUntrustedCertificateIsUnreachable(t *testing.T) {
	s := newStandIn(t, nil)
	r := s.route()
	r.CAFile = ""
	if out := Send(context.Background(), r, Message{Body: "b"}); out != Unreachable {
		t.Fatalf("Send = %q, want unreachable", out)
	}
	if n := len(s.requests()); n != 0 {
		t.Errorf("an untrusted server got %d requests", n)
	}
}

func TestSendTrustsACertificateDirectory(t *testing.T) {
	s := newStandIn(t, nil)
	r := s.route()
	r.CADir, r.CAFile = filepath.Dir(s.ca), ""
	if out := Send(context.Background(), r, Message{Body: "b"}); out != Delivered {
		t.Fatalf("Send = %q, want delivered", out)
	}
}

// TestSendGoesThroughTheProxy points the route at a proxy that refuses
// every request, so a send that reaches it fails, and one NO_PROXY exempts
// goes straight to the server.
func TestSendGoesThroughTheProxy(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	s := newStandIn(t, nil)
	r := s.route()
	r.HTTPSProxy = proxy.URL
	// The stand-in is on loopback, which is always reached directly, so the
	// route names it by a name only the proxy would know.
	u, _ := url.Parse(s.URL)
	r.URL = "https://ntfy.example.test:" + u.Port() + "/niwa-topic"
	if out := Send(context.Background(), r, Message{Body: "b"}); out == Delivered {
		t.Fatal("a send through a refusing proxy was delivered")
	}
	mu.Lock()
	got := hits
	mu.Unlock()
	if got != 1 {
		t.Fatalf("the proxy got %d requests, want 1", got)
	}
	if n := len(s.requests()); n != 0 {
		t.Errorf("the server got %d requests past the proxy", n)
	}
}

func TestBypassProxy(t *testing.T) {
	for _, c := range []struct {
		target, noProxy string
		want            bool
	}{
		{"https://ntfy.sh/t", "", false},
		{"https://ntfy.sh/t", "*", true},
		{"https://ntfy.sh/t", "ntfy.sh", true},
		{"https://push.ntfy.sh/t", "ntfy.sh", true},
		{"https://push.ntfy.sh/t", ".ntfy.sh", true},
		{"https://ntfy.sh/t", ".ntfy.sh", true},
		{"https://notntfy.sh/t", "ntfy.sh", false},
		{"https://ntfy.sh/t", "other.example, ntfy.sh", true},
		{"https://ntfy.sh/t", "ntfy.sh:8443", false},
		{"https://ntfy.sh:8443/t", "ntfy.sh:8443", true},
		{"https://10.1.2.3/t", "10.0.0.0/8", true},
		{"https://11.1.2.3/t", "10.0.0.0/8", false},
		{"https://localhost/t", "", true},
		{"https://127.0.0.1:9/t", "", true},
	} {
		u, _ := url.Parse(c.target)
		if got := bypassProxy(u, c.noProxy); got != c.want {
			t.Errorf("bypassProxy(%s, %q) = %v, want %v", c.target, c.noProxy, got, c.want)
		}
	}
}
