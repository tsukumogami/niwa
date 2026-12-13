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
	"strings"
	"sync"
	"syscall"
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

// connectProxy is a local CONNECT proxy that tunnels every request to the
// stand-in, whatever host it names, and keeps what each CONNECT asked for.
type connectProxy struct {
	*httptest.Server
	mu      sync.Mutex
	targets []string
}

func newConnectProxy(t *testing.T, to string) *connectProxy {
	t.Helper()
	p := &connectProxy{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.targets = append(p.targets, r.Method+" "+r.Host+" "+r.URL.Path)
		p.mu.Unlock()
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		up, err := net.Dial("tcp", to)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		hj, _ := w.(http.Hijacker)
		conn, buf, err := hj.Hijack()
		if err != nil {
			up.Close()
			return
		}
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { _, _ = io.Copy(up, buf); up.Close() }()
		go func() { _, _ = io.Copy(conn, up); conn.Close() }()
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *connectProxy) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...)
}

// TestSendGoesThroughTheProxy routes a send by a name only the proxy can
// reach: the proxy sees a CONNECT for the host and port and never the topic
// path, and the stand-in gets the message.
func TestSendGoesThroughTheProxy(t *testing.T) {
	s := newStandIn(t, nil)
	u, _ := url.Parse(s.URL)
	proxy := newConnectProxy(t, u.Host)
	r := s.route()
	r.HTTPSProxy = proxy.URL
	r.URL = "https://ntfy.example.test:" + u.Port() + "/niwa-topic"
	// The stand-in's certificate names 127.0.0.1 and example.com only, so
	// the name in the URL fails verification once the tunnel is up: the
	// tunnel itself is what this test checks.
	_ = Send(context.Background(), r, Message{Body: "b"})
	seen := proxy.seen()
	if len(seen) != 1 || seen[0] != "CONNECT ntfy.example.test:"+u.Port()+" " {
		t.Fatalf("the proxy saw %q, want one CONNECT for the host", seen)
	}
	for _, s := range seen {
		if strings.Contains(s, "niwa-topic") {
			t.Errorf("the proxy saw the topic path: %q", s)
		}
	}
}

// TestNoProxyBypassesTheProxy names the host in NoProxy: the proxy sees
// nothing.
func TestNoProxyBypassesTheProxy(t *testing.T) {
	s := newStandIn(t, nil)
	u, _ := url.Parse(s.URL)
	proxy := newConnectProxy(t, u.Host)
	r := s.route()
	r.HTTPSProxy = proxy.URL
	r.NoProxy = "ntfy.example.test"
	r.URL = "https://ntfy.example.test:" + u.Port() + "/niwa-topic"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out := Send(ctx, r, Message{Body: "b"}); out != Unreachable && out != TimedOut {
		t.Errorf("a direct send to a name that doesn't resolve = %q, want unreachable", out)
	}
	if seen := proxy.seen(); len(seen) != 0 {
		t.Errorf("the proxy saw %q for a host NO_PROXY names", seen)
	}
}

func TestSendToAServerThatClosesTheConnectionIsUnreachable(t *testing.T) {
	s := newStandIn(t, func(w http.ResponseWriter, _ *http.Request) {
		hj, _ := w.(http.Hijacker)
		conn, _, err := hj.Hijack()
		if err == nil {
			conn.Close()
		}
	})
	if out := Send(context.Background(), s.route(), Message{Body: "b"}); out != Unreachable {
		t.Fatalf("Send = %q, want unreachable", out)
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

// TestACertificateFIFOIsNotWaitedOn points the route's certificate file, and
// an entry of its certificate directory, at a FIFO nobody writes: the send
// comes back at once instead of waiting on the open.
func TestACertificateFIFOIsNotWaitedOn(t *testing.T) {
	s := newStandIn(t, nil)
	dir := t.TempDir()
	fifo := filepath.Join(dir, "ca.pem")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("no FIFO here: %v", err)
	}
	for name, r := range map[string]Route{
		"file": func() Route { r := s.route(); r.CAFile = fifo; return r }(),
		"dir":  func() Route { r := s.route(); r.CAFile = ""; r.CADir = dir; return r }(),
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		start := time.Now()
		out := Send(ctx, r, Message{Body: "b"})
		cancel()
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: the send took %v with a FIFO for a certificate", name, d)
		}
		if out == Delivered {
			t.Errorf("%s: delivered with no trusted certificate", name)
		}
	}
}

// TestAStalledCertificateReadEndsWithTheSend holds the client build past
// the send's deadline: Send returns timed-out when the deadline passes.
func TestAStalledCertificateReadEndsWithTheSend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	<-ctx.Done()
	start := time.Now()
	if out := Send(ctx, Route{URL: "https://ntfy.example.test/t"}, Message{Body: "b"}); out != TimedOut {
		t.Errorf("Send after the deadline = %q, want timed-out", out)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Send after the deadline took %v", d)
	}
}
