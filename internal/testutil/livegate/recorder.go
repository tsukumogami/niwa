package livegate

import (
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Recorder is the run's HTTP_PROXY and HTTPS_PROXY: it refuses every request
// and every CONNECT with 403 and records each one's destination as host and
// port only, never a path, header or body.
type Recorder struct {
	ln  net.Listener
	srv *http.Server

	mu   sync.Mutex
	seen map[string]int
}

// StartRecorder starts the recorder on 127.0.0.1.
func StartRecorder() (*Recorder, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &Recorder{ln: ln, seen: map[string]int{}}
	r.srv = &http.Server{Handler: http.HandlerFunc(r.serve), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = r.srv.Serve(ln) }()
	return r, nil
}

// URL is the recorder's proxy URL.
func (r *Recorder) URL() string { return "http://" + r.ln.Addr().String() }

// Close stops the recorder.
func (r *Recorder) Close() error { return r.srv.Close() }

func (r *Recorder) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.seen[destination(req)]++
	r.mu.Unlock()
	http.Error(w, "refused by the live gate's proxy recorder", http.StatusForbidden)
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
