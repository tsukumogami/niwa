package livegate

import (
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RealModelAPI is the one destination the recorder tunnels, and only in the
// real-model mode: the Messages API the sessions reach with the real
// credential.
const RealModelAPI = "api.anthropic.com:443"

// Recorder is the run's HTTP_PROXY and HTTPS_PROXY: it refuses every request
// and every CONNECT with 403 and records each one's destination as host and
// port only, never a path, header or body. A CONNECT to a destination it was
// started with is tunnelled instead, and recorded the same way; the stand-in
// mode starts it with none.
type Recorder struct {
	ln    net.Listener
	srv   *http.Server
	allow map[string]bool

	mu      sync.Mutex
	seen    map[string]int
	tunnels []net.Conn
}

// StartRecorder starts the recorder on 127.0.0.1, tunnelling CONNECTs to the
// allowed host:port destinations and refusing everything else.
func StartRecorder(allow ...string) (*Recorder, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &Recorder{ln: ln, seen: map[string]int{}, allow: map[string]bool{}}
	for _, a := range allow {
		r.allow[a] = true
	}
	r.srv = &http.Server{Handler: http.HandlerFunc(r.serve), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = r.srv.Serve(ln) }()
	return r, nil
}

// URL is the recorder's proxy URL.
func (r *Recorder) URL() string { return "http://" + r.ln.Addr().String() }

// Close stops the recorder and every tunnel it opened.
func (r *Recorder) Close() error {
	err := r.srv.Close()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.tunnels {
		_ = c.Close()
	}
	r.tunnels = nil
	return err
}

func (r *Recorder) serve(w http.ResponseWriter, req *http.Request) {
	dest := destination(req)
	r.mu.Lock()
	r.seen[dest]++
	r.mu.Unlock()
	if req.Method == http.MethodConnect && r.allow[dest] {
		r.tunnel(w, dest)
		return
	}
	http.Error(w, "refused by the live gate's proxy recorder", http.StatusForbidden)
}

// tunnel joins the client to dest for an allowed CONNECT. It never reads
// what passes through.
func (r *Recorder) tunnel(w http.ResponseWriter, dest string) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "the live gate's proxy recorder can't tunnel", http.StatusInternalServerError)
		return
	}
	up, err := net.DialTimeout("tcp", dest, 10*time.Second)
	if err != nil {
		http.Error(w, "the live gate's proxy recorder couldn't reach the destination", http.StatusBadGateway)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	r.mu.Lock()
	r.tunnels = append(r.tunnels, client, up)
	r.mu.Unlock()
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		_ = client.Close()
		_ = up.Close()
		return
	}
	go func() { _, _ = io.Copy(up, client); _ = up.Close() }()
	go func() { _, _ = io.Copy(client, up); _ = client.Close() }()
}

// destination renders a proxied request's target as host:port. A CONNECT
// names it in its request target; a plain proxied request in its absolute
// URL.
func destination(req *http.Request) string {
	host := req.Host
	if req.Method != http.MethodConnect && req.URL != nil && req.URL.Host != "" {
		host = req.URL.Host
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		port := "80"
		if req.Method == http.MethodConnect || (req.URL != nil && req.URL.Scheme == "https") {
			port = "443"
		}
		host = net.JoinHostPort(strings.Trim(host, "[]"), port)
	}
	return host
}

// Summary is the run's `recorder:` line: each recorded destination with its
// count, or none.
func (r *Recorder) Summary() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.seen) == 0 {
		return "recorder: none"
	}
	var parts []string
	for d := range r.seen {
		parts = append(parts, d)
	}
	sort.Strings(parts)
	for i, d := range parts {
		if n := r.seen[d]; n > 1 {
			parts[i] = d + " x" + strconv.Itoa(n)
		}
	}
	return "recorder: " + strings.Join(parts, ", ")
}
