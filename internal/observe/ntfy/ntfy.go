// Package ntfy sends one alert to an ntfy topic: an HTTPS POST of plain
// text with Title and Priority headers and an optional bearer token. It
// follows no redirect, reads no response body, and reduces every failure to
// one of four outcomes before anyone can log it, so error text, which can
// hold the topic URL, never leaves this package.
//
// The connection's trusted certificates and proxy come from the Route, never
// from the process environment: the session watcher runs with a fixed,
// narrow environment, and the command that set the route copied these
// settings into the route file.
package ntfy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Route is where and how to send.
type Route struct {
	// URL is the topic URL, https only.
	URL string
	// Token is an optional access token, sent as a bearer token.
	Token string
	// Priority is the ntfy priority, 1 to 5; 0 leaves the server's default.
	Priority int
	// CAFile and CADir name certificates trusted beside the system's.
	CAFile, CADir string
	// HTTPSProxy is the proxy to reach the server through, and NoProxy the
	// hosts reached directly, with the meaning Go gives HTTPS_PROXY and
	// NO_PROXY.
	HTTPSProxy, NoProxy string
}

// Message is one alert.
type Message struct {
	Title string
	Body  string
}

// Outcome is how a send went.
type Outcome string

const (
	// Delivered means the server answered 2xx.
	Delivered Outcome = ""
	// Unreachable means no answer could be had: the name didn't resolve, the
	// connection or TLS failed, or the connection closed before an answer.
	Unreachable Outcome = "unreachable"
	// Refused means the server answered with anything but 2xx, a redirect
	// included.
	Refused Outcome = "refused"
	// TimedOut means the context's deadline passed first.
	TimedOut Outcome = "timed-out"
)

// caMax bounds one certificate file read.
const caMax = 1 << 20

// Send posts m to r under ctx's deadline.
func Send(ctx context.Context, r Route, m Message) Outcome {
	client, err := newClientWithin(ctx, r)
	if err != nil {
		if ctx.Err() != nil {
			return TimedOut
		}
		return Unreachable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader([]byte(m.Body)))
	if err != nil {
		return Unreachable
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if m.Title != "" {
		req.Header.Set("Title", m.Title)
	}
	if r.Priority >= 1 && r.Priority <= 5 {
		req.Header.Set("Priority", fmt.Sprint(r.Priority))
	}
	if r.Token != "" {
		req.Header.Set("Authorization", "Bearer "+r.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil || isTimeout(err) {
			return TimedOut
		}
		return Unreachable
	}
	// The body is closed unread: nothing the server says is used.
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Refused
	}
	return Delivered
}

// isTimeout reports whether err is a timeout.
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// newClientWithin builds the client under ctx: the certificate reads run
// aside, so a directory on a stalled mount holds up only that reading and
// never the send past its deadline.
func newClientWithin(ctx context.Context, r Route) (*http.Client, error) {
	type built struct {
		c   *http.Client
		err error
	}
	done := make(chan built, 1)
	go func() {
		c, err := newClient(r)
		done <- built{c, err}
	}()
	select {
	case b := <-done:
		return b.c, b.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// newClient builds a client for one send: no redirects, no kept-alive
// connections, roots from the system plus r's certificates, and r's proxy.
func newClient(r Route) (*http.Client, error) {
	pool, err := rootPool(r.CAFile, r.CADir)
	if err != nil {
		return nil, err
	}
	proxy, err := proxyFunc(r.HTTPSProxy, r.NoProxy)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:             proxy,
			TLSClientConfig:   &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// rootPool is the system's trusted certificates plus every certificate in
// caFile and in the files of caDir. With neither, it is nil, which crypto/tls
// reads as the system pool.
func rootPool(caFile, caDir string) (*x509.CertPool, error) {
	if caFile == "" && caDir == "" {
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	var files []string
	if caFile != "" {
		files = append(files, caFile)
	}
	if caDir != "" {
		for _, dir := range filepath.SplitList(caDir) {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.Type().IsRegular() || e.Type()&os.ModeSymlink != 0 {
					files = append(files, filepath.Join(dir, e.Name()))
				}
			}
		}
	}
	added := false
	for _, f := range files {
		data, err := readBounded(f)
		if err != nil {
			continue
		}
		if pool.AppendCertsFromPEM(data) {
			added = true
		}
	}
	if !added && caFile != "" {
		return nil, errors.New("the certificate file holds no certificate")
	}
	return pool, nil
}

// readBounded reads at most caMax bytes of path, which must be a regular
// file. It opens without blocking, so a FIFO or a device standing where a
// certificate should be is refused instead of waited on.
func readBounded(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, caMax+1))
	if err != nil {
		return nil, err
	}
	if len(data) > caMax {
		return nil, errors.New("too large")
	}
	return data, nil
}

// proxyFunc is the transport's proxy choice: none when httpsProxy is empty,
// else httpsProxy for every host noProxy doesn't name.
func proxyFunc(httpsProxy, noProxy string) (func(*http.Request) (*url.URL, error), error) {
	if httpsProxy == "" {
		return nil, nil
	}
	u, err := url.Parse(httpsProxy)
	if err != nil || u.Scheme == "" || u.Host == "" {
		u, err = url.Parse("http://" + httpsProxy)
		if err != nil || u.Host == "" {
			return nil, errors.New("the proxy setting doesn't parse")
		}
	}
	return func(req *http.Request) (*url.URL, error) {
		if bypassProxy(req.URL, noProxy) {
			return nil, nil
		}
		return u, nil
	}, nil
}

// bypassProxy reports whether noProxy names target's host: "*", an exact
// host, a domain whose subdomains it covers ("example.com" or
// ".example.com"), an IP address, or a CIDR range, each optionally with a
// port that must then match too. Loopback is always reached directly.
func bypassProxy(target *url.URL, noProxy string) bool {
	host := strings.ToLower(target.Hostname())
	port := target.Port()
	if port == "" {
		port = "443"
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return true
	}
	for _, entry := range strings.Split(noProxy, ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil {
			if ip != nil && cidr.Contains(ip) {
				return true
			}
			continue
		}
		name, entryPort := entry, ""
		if h, p, err := net.SplitHostPort(entry); err == nil {
			name, entryPort = h, p
		}
		if entryPort != "" && entryPort != port {
			continue
		}
		name = strings.TrimPrefix(name, "*")
		if strings.HasPrefix(name, ".") {
			if strings.HasSuffix(host, name) || host == name[1:] {
				return true
			}
			continue
		}
		if host == name || strings.HasSuffix(host, "."+name) {
			return true
		}
	}
	return false
}
