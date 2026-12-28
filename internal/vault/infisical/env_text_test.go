package infisical

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/vault"
)

// Each way a login fails says what niwa's commands print, and with
// childoutput's mark it names the variable the address came from and shows no
// part of it.
func TestLoginErrorsKeepTheAddressApart(t *testing.T) {
	t.Setenv(testTimeoutEnv, "")
	echoes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, "nothing at %s", r.URL.Path)
	}))
	defer echoes.Close()
	entry := map[string]any{"client_id": "an-id", "client_secret": "a-secret"}
	check := func(t *testing.T, value, today, apart string) {
		t.Helper()
		t.Setenv(apiURLEnvOverride, value)
		if _, err := Authenticate(t.Context(), entry); err == nil || err.Error() != today {
			t.Errorf("without the mark it's\n%v, want\n%s", err, today)
		}
		_, err := Authenticate(childoutput.Apart(t.Context()), entry)
		if err == nil || !strings.Contains(err.Error(), apart) {
			t.Errorf("it is %v, want %q in it", err, apart)
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if text := fmt.Sprintf("%v %+v", e, e); strings.Contains(text, value) || strings.Contains(text, "planted") {
				t.Errorf("it shows the address: %s", text)
			}
		}
	}
	const names = "the server NIWA_INFISICAL_API_URL names"
	check(t, "planted-url", `infisical auth: HTTP POST failed: reaching the address in NIWA_INFISICAL_API_URL: unsupported protocol scheme ""`, names)
	check(t, "https://planted:planted", "infisical auth: creating request: the address in NIWA_INFISICAL_API_URL can't be read as a URL", names)
	check(t, echoes.URL+"/planted-path", "infisical auth: universal-auth login returned HTTP 404: nothing at /planted-path/v1/auth/universal-auth/login", "HTTP 404")

	quietOverride(t, "200ms")
	silent := silentServer(t).URL
	check(t, silent, "infisical: universal-auth login to the address in NIWA_INFISICAL_API_URL timed out after 200ms", names)
}

// An export that is skipped names its store for niwa's commands, and with
// childoutput's mark it names the variable the address came from. niwa's own
// address and one from the workspace's configuration are no variable's.
func TestASkippedExportKeepsTheAddressApart(t *testing.T) {
	t.Setenv(tokenEnvVar, "")
	const names = "the server NIWA_INFISICAL_API_URL names"
	for _, c := range []struct{ value, configured, today, apart string }{
		{"https://Planted:planted@Planted-Host.internal/planted-path", "", "https://planted-host.internal", names},
		{"Planted-Word", "", "planted-word", names},
		{"https://app.infisical.com/planted", "", "https://app.infisical.com", "https://app.infisical.com"},
		{"", "", "https://app.infisical.com", "https://app.infisical.com"},
		{"https://planted-host", "https://configured.example/api", "https://configured.example", "https://configured.example"},
	} {
		t.Setenv(apiURLEnvOverride, c.value)
		extra := vault.ProviderConfig{}
		if c.configured != "" {
			extra["api_url"] = c.configured
		}
		for _, way := range []struct {
			ctx  context.Context
			says string
		}{{t.Context(), c.today}, {childoutput.Apart(t.Context()), c.apart}} {
			ctx := vault.WithRunState(way.ctx)
			p := openScript(t, &scriptCommander{exportStderr: stderrNoValidSession, exportCode: 1, probeStdout: probeNoSessions}, extra)
			if _, _, err := p.Resolve(ctx, vault.Ref{Path: "a", Key: "K"}); err == nil {
				t.Fatal("the export didn't fail")
			}
			_, _, err := p.Resolve(ctx, vault.Ref{Path: "b", Key: "K"})
			want := "infisical: export for " + way.says + " skipped: an earlier call in this run was logged out or expired"
			if err == nil || err.Error() != want {
				t.Errorf("with %q: %v, want %s", c.value, err, want)
			}
			if !errors.Is(err, vault.ErrProviderUnreachable) {
				t.Errorf("with %q: %v isn't an unreachable provider", c.value, err)
			}
			// The key of the stored values is the address either way.
			if id, _ := p.StoreIdentity(vault.Ref{Key: "K"}); id.APIDomain != c.today {
				t.Errorf("with %q: the values are kept under %q, want %q", c.value, id.APIDomain, c.today)
			}
		}
	}
}
