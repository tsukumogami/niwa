package infisical

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
)

// Each way a login fails says what it always did, and with childoutput's mark
// it names the variable the address came from and shows no part of it.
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
	check(t, "planted-url", `infisical auth: HTTP POST failed: Post "planted-url/v1/auth/universal-auth/login": unsupported protocol scheme ""`, names)
	check(t, "https://planted:planted", `infisical auth: creating request: parse "https://planted:planted/v1/auth/universal-auth/login": invalid port ":planted" after host`, names)
	check(t, echoes.URL+"/planted-path", "infisical auth: universal-auth login returned HTTP 404: nothing at /planted-path/v1/auth/universal-auth/login", "HTTP 404")

	quietOverride(t, "200ms")
	silent := silentServer(t).URL
	check(t, silent, "infisical: universal-auth login to "+silent+" timed out after 200ms", names)
}
