package envtext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/testfault"
)

// A marked context gets an error that says what went wrong and holds nothing of
// the one it stands for, which it still answers errors.Is as. Another context
// gets the error itself.
func TestErrorLeavesOutWhatItStandsFor(t *testing.T) {
	asked := func(op string, err error) error {
		return fmt.Errorf("asking: %w", &url.Error{Op: op, URL: "https://planted-host/planted-path", Err: err})
	}
	planted := errors.New("planted-reason")
	dial := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4321}, Err: syscall.ECONNREFUSED}
	for _, c := range []struct {
		err  error
		is   error
		says string
	}{
		{asked("Get", context.Canceled), context.Canceled, "given up"},
		{asked("Get", context.DeadlineExceeded), context.DeadlineExceeded, "too long"},
		{asked("Get", dial), syscall.ECONNREFUSED, "connection refused"},
		{asked("Get", &net.OpError{Op: "proxyconnect", Net: "tcp", Err: dial}), syscall.ECONNREFUSED, "HTTP_PROXY or HTTPS_PROXY"},
		{asked("Get", errors.New(`invalid proxy address "planted": planted`)), nil, "HTTP_PROXY or HTTPS_PROXY"},
		{asked("Get", &net.DNSError{Err: "planted", Name: "planted-host", Server: "127.0.0.1:53"}), nil, "looked up"},
		{asked("Get", io.EOF), io.EOF, "ended early"},
		{asked("parse", planted), planted, "isn't a URL"},
		{asked("Get", planted), planted, "failed"},
	} {
		if got := Error(context.Background(), c.err, "apart"); got != c.err {
			t.Errorf("without the mark %v became %v", c.err, got)
		}
		got := Error(childoutput.Apart(context.Background()), c.err, "asking the server")
		data, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		shown := fmt.Sprintf("%v %+v %#v %q %s", got, got, got, got, data)
		if strings.Contains(shown, "planted") || strings.Contains(shown, "127.0.0.1") {
			t.Errorf("%v shows as %s", c.err, shown)
		}
		if !strings.HasPrefix(got.Error(), "asking the server: ") || !strings.Contains(got.Error(), c.says) {
			t.Errorf("%v became %q, want %q in it", c.err, got, c.says)
		}
		if c.is != nil && !errors.Is(got, c.is) || errors.Is(got, io.ErrClosedPipe) {
			t.Errorf("%q answers errors.Is wrongly", got)
		}
		if errors.Unwrap(got) != nil {
			t.Errorf("%q unwraps to %v", got, errors.Unwrap(got))
		}
	}
	if err := Error(childoutput.Apart(context.Background()), nil, "apart"); err != nil {
		t.Errorf("no error became %v", err)
	}
}

type answer func(*http.Request) (*http.Response, error)

func (f answer) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type broken struct{ err error }

func (b broken) Read([]byte) (int, error) { return 0, b.err }

// An answer that breaks off gives an error that names no address either.
func TestDoLeavesTheAddressOutOfTheAnswer(t *testing.T) {
	read := func(ctx context.Context, broke error) error {
		client := &http.Client{Transport: answer(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(broken{broke})}, nil
		})}
		req, err := NewRequest(ctx, "the server", http.MethodGet, "https://planted-host/", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := Do(client, req, "the server")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
		return err
	}
	broke := &net.OpError{Op: "read", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4321}, Err: syscall.ECONNRESET}
	if err := read(context.Background(), broke); err != error(broke) {
		t.Errorf("without the mark the error is %v", err)
	}
	apart := childoutput.Apart(context.Background())
	if err := read(apart, broke); err == nil || err.Error() != "the answer of the server: connection reset by peer" || !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("the error is %v", err)
	}
	if err := read(apart, io.ErrUnexpectedEOF); err != io.ErrUnexpectedEOF {
		t.Errorf("an answer cut short gives %v", err)
	}
}

// What NIWA_TEST_FAULT asks for is an error with the variable's text in it.
func TestFaultLeavesOutTheVariablesText(t *testing.T) {
	t.Setenv("NIWA_TEST_FAULT", "error:planted@here")
	err := fmt.Errorf("a step: %w", testfault.Maybe("here"))
	if got := Fault(context.Background(), err); got != err || got.Error() != `a step: testfault: planted (label="here")` {
		t.Errorf("without the mark it's %v", got)
	}
	apart := childoutput.Apart(context.Background())
	if got := Fault(apart, err); got.Error() != "NIWA_TEST_FAULT asks for a failure at here" {
		t.Errorf("it's %v", got)
	}
	if other := errors.New("another"); Fault(apart, other) != other || Fault(apart, nil) != nil {
		t.Error("an error that isn't the variable's changed")
	}
}
