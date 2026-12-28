// Package envtext keeps the value of an environment variable out of a message.
//
// niwa's commands quote a variable they can't use, and an error from Go's
// libraries quotes what it was given: the address a request goes to, or the
// folder for temporary files. The person who set the variable reads that. A
// program that uses niwa as a library may log the message or send it somewhere,
// and it was promised one without a value. Such a caller marks its context with
// childoutput.Apart: a message then names the variable and what is wrong with
// it. Without the mark every text is the one niwa's commands print, in which a
// URL is shown as shownurl writes it.
package envtext

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/testfault"
)

// Text returns today, the text niwa's commands print, unless ctx carries
// childoutput.Apart's mark: then it returns apart, which holds no value.
func Text(ctx context.Context, today, apart string) string {
	if childoutput.IsApart(ctx) {
		return apart
	}
	return today
}

// apartError is an error whose message leaves out what the one it stands for
// says. It answers errors.Is as that one does. It doesn't unwrap to it, and
// holds it in a function value, so nothing that prints, encodes or walks the
// error shows it.
type apartError struct {
	message string
	is      func(error) bool
}

func (e *apartError) Error() string        { return e.message }
func (e *apartError) Is(target error) bool { return e.is(target) }

// Error is Text for an error. The reason today holds follows apart, in words
// that name no address and no folder.
func Error(ctx context.Context, today error, apart string) error {
	if today == nil || !childoutput.IsApart(ctx) {
		return today
	}
	return &apartError{
		message: apart + ": " + reason(today),
		is:      func(target error) bool { return errors.Is(today, target) },
	}
}

// Fault is Error for an error that holds what NIWA_TEST_FAULT asked for, and
// returns any other error as it is.
func Fault(ctx context.Context, err error) error {
	var f *testfault.Fault
	if !childoutput.IsApart(ctx) || !errors.As(err, &f) {
		return err
	}
	return &apartError{
		message: "NIWA_TEST_FAULT asks for a failure at " + f.Label,
		is:      func(target error) bool { return errors.Is(err, target) },
	}
}

// Set returns the first of names that is set to something, or "". A name in a
// message can come from such a variable's value.
func Set(names ...string) string {
	for _, name := range names {
		if os.Getenv(name) != "" {
			return name
		}
	}
	return ""
}

// NewRequest is http.NewRequestWithContext for an address a variable can
// name. server is what a message calls the server.
func NewRequest(ctx context.Context, server, method, address string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	return req, Error(ctx, err, "the address of "+server)
}

// Do is client.Do with an error, and a response whose body gives errors, that
// name neither the address of the server nor that of a proxy. server is what a
// message calls the server.
func Do(client *http.Client, req *http.Request, server string) (*http.Response, error) {
	resp, err := client.Do(req)
	ctx := req.Context()
	if err != nil {
		return resp, Error(ctx, err, "a request to "+server)
	}
	if childoutput.IsApart(ctx) {
		resp.Body = &body{resp.Body, ctx, server}
	}
	return resp, nil
}

// body is a response's body whose errors name no address: one that arises
// while it's read can name both ends of the connection.
type body struct {
	io.ReadCloser
	ctx    context.Context
	server string
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	// A reader of the body compares these two directly, and they say nothing.
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		err = Error(b.ctx, err, "the answer of "+b.server)
	}
	return n, err
}

// reason is what err says went wrong, in words that hold nothing err was made
// with.
func reason(err error) string {
	var (
		op      *net.OpError
		dns     *net.DNSError
		cert    *tls.CertificateVerificationError
		asked   *url.Error
		timeout interface{ Timeout() bool }
		errno   syscall.Errno
	)
	proxy := errors.As(err, &op) && op.Op == "proxyconnect"
	if errors.As(err, &asked) && asked.Err != nil {
		said := asked.Err.Error()
		// net/http has no type for these.
		proxy = proxy || strings.HasPrefix(said, "invalid proxy address") || strings.HasPrefix(said, "socks connect")
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "it was given up"
	case proxy:
		return "the proxy HTTP_PROXY or HTTPS_PROXY names can't be used"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "it took too long"
	case errors.As(err, &dns):
		return "its name can't be looked up"
	case errors.As(err, &cert):
		return "its certificate can't be verified"
	case errors.As(err, &errno):
		return errno.Error()
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "the connection ended early"
	case asked != nil && asked.Op == "parse":
		return "it isn't a URL niwa can use"
	}
	return "it failed"
}
