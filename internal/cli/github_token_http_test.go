package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
)

// sentRequests answers every request 404 without opening a connection, and
// keeps the scheme and host of each one that carried a token.
type sentRequests struct {
	mu   sync.Mutex
	with []string
}

func (s *sentRequests) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Authorization") != "" {
		s.mu.Lock()
		s.with = append(s.with, r.URL.Scheme+"://"+r.URL.Host)
		s.mu.Unlock()
	}
	return &http.Response{
		StatusCode: http.StatusNotFound, Status: "404 Not Found",
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r,
	}, nil
}

// TestAMistypedAPIURLSendsNoToken reproduces #1688: with NIWA_GITHUB_API_URL
// set to an http address, a command that asks GitHub something must refuse,
// naming the variable, before a request carries the token there.
func TestAMistypedAPIURLSendsNoToken(t *testing.T) {
	for name, run := range map[string]func(*cobra.Command, []string) error{
		"source inspect":    runSourceInspect,
		"config set global": runConfigSetGlobal,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("GITHUB_TOKEN", "made-up-token")
			t.Setenv("NIWA_GITHUB_API_URL", "http://ghe.example/api/v3")
			sent := &sentRequests{}
			real := http.DefaultTransport
			http.DefaultTransport = sent
			t.Cleanup(func() { http.DefaultTransport = real })

			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.Flags().Bool("json", false, "")
			err := run(cmd, []string{"tools/app"})

			if len(sent.with) > 0 {
				t.Errorf("niwa %s sends the token unencrypted, with no message: %d requests to %s", name, len(sent.with), sent.with[0])
			}
			if err == nil || !strings.Contains(err.Error(), "NIWA_GITHUB_API_URL") {
				t.Errorf("niwa %s didn't refuse naming NIWA_GITHUB_API_URL: %v", name, err)
			}
		})
	}
}
