package functional

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
)

// ntfyFake is a local TLS server standing in for an ntfy server in the alert
// scenarios, so no scenario ever reaches a real one. It keeps every POST it
// was sent, answers each with status (200 unless a scenario changes it), and
// writes its certificate to caFile for the scenario to trust through
// SSL_CERT_FILE.
type ntfyFake struct {
	srv    *httptest.Server
	caFile string

	mu     sync.Mutex
	posts  []ntfyPost
	status int
}

// ntfyPost is one message the fake was sent.
type ntfyPost struct {
	Path, Title, Priority, Authorization, Body string
}

func newNtfyFake(dir string) (*ntfyFake, error) {
	f := &ntfyFake{status: http.StatusOK}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		f.mu.Lock()
		if r.Method == http.MethodPost {
			f.posts = append(f.posts, ntfyPost{
				Path:          r.URL.Path,
				Title:         r.Header.Get("Title"),
				Priority:      r.Header.Get("Priority"),
				Authorization: r.Header.Get("Authorization"),
				Body:          string(body),
			})
		}
		status := f.status
		f.mu.Unlock()
		w.WriteHeader(status)
	}))
	f.caFile = filepath.Join(dir, "ntfy-fake-ca.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw})
	if err := os.WriteFile(f.caFile, data, 0o600); err != nil {
		f.srv.Close()
		return nil, err
	}
	return f, nil
}

// topic is the fake's topic URL.
func (f *ntfyFake) topic() string { return f.srv.URL + "/niwa-alerts" }

func (f *ntfyFake) received() []ntfyPost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ntfyPost(nil), f.posts...)
}

func (f *ntfyFake) close() { f.srv.Close() }
