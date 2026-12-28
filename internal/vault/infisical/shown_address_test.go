package infisical

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/secret"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// standIn makes every call end in err, with no request sent.
func standIn(t *testing.T, err error) {
	t.Helper()
	before := HTTPClient
	t.Cleanup(func() { HTTPClient = before })
	HTTPClient = &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) { return nil, err })}
}

// apiCalls are the calls that name the address they're made to.
func apiCalls(apiURL string) map[string]func() error {
	ctx, bearer := context.Background(), secret.New([]byte("made-up-bearer"), secret.Origin{})
	return map[string]func() error{
		"login":      func() error { _, err := authenticateHTTP(ctx, apiURL, "id", "s"); return err },
		"identity":   func() error { _, err := ReadIdentity(ctx, apiURL, bearer, "id"); return err },
		"mint":       func() error { _, _, err := MintClientSecret(ctx, apiURL, bearer, "id"); return err },
		"revoke":     func() error { return RevokeClientSecret(ctx, apiURL, bearer, "id", "s") },
		"secrets":    func() error { return ReadEnvironmentSecrets(ctx, apiURL, bearer, "p", "e", "/") },
		"membership": func() error { _, err := ReadProjectMembership(ctx, apiURL, bearer, "p", "id"); return err },
	}
}

func TestAPIErrorsNameTheAddressWithoutItsLogin(t *testing.T) {
	const login = "made-up-user:made-up-pw"
	cause := errors.New("no route")
	standIn(t, cause)
	for name, c := range map[string]struct {
		env, apiURL, want string
		parsed            bool
	}{
		"the variable":            {"https://" + login + "@host.invalid", "https://" + login + "@host.invalid", "failed: reaching the address in NIWA_INFISICAL_API_URL: no route", true},
		"a configured address":    {"", "https://" + login + "@host.invalid/api", "failed: reaching https://host.invalid/api: no route", true},
		"a malformed variable":    {"https://" + login + "%zz@host.invalid", "https://" + login + "%zz@host.invalid", "creating request: the address in NIWA_INFISICAL_API_URL can't be read as a URL", false},
		"a malformed port":        {"https://host.invalid:made-up-pw", "https://host.invalid:made-up-pw", "creating request: the address in NIWA_INFISICAL_API_URL can't be read as a URL", false},
		"a plain variable":        {"https://host.invalid/made-up", "https://host.invalid/made-up", "failed: reaching the address in NIWA_INFISICAL_API_URL: no route", true},
		"a variable's bad escape": {"https://host.invalid/made-up%zz", "https://host.invalid/made-up%zz", "creating request: the address in NIWA_INFISICAL_API_URL can't be read as a URL", false},
		"an api_url's bad escape": {"", "https://host.invalid/made-up%zz", "creating request: the configured api_url can't be read as a URL", false},
		"a malformed api_url key": {"", "https://made-up/pw@host.invalid:x\x7f", "creating request: the configured api_url can't be read as a URL", false},
	} {
		for call, run := range apiCalls(c.apiURL) {
			t.Run(name+"/"+call, func(t *testing.T) {
				t.Setenv(apiURLEnvOverride, c.env)
				err := run()
				if err == nil {
					t.Fatal("the call succeeded")
				}
				if !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "made-up") {
					t.Errorf("the error is %q, want %q in it and nothing of the login", err, c.want)
				}
				if errors.Is(err, cause) != c.parsed {
					t.Errorf("errors.Is finds the cause: %v, want %v", !c.parsed, c.parsed)
				}
				var ue *url.Error
				if errors.As(err, &ue) {
					t.Errorf("the error wraps %v", ue)
				}
			})
		}
	}
}

// The error of a request to a configured address with no login is the HTTP
// client's own.
func TestAPIErrorsForAPlainAddressAreTheClientsOwn(t *testing.T) {
	cause := errors.New("no route")
	standIn(t, cause)
	const plain = "https://host.invalid/api"
	for name, c := range map[string]struct{ env, apiURL string }{
		"the built-in address":             {"", defaultAPIURL},
		"the built-in one in the variable": {defaultAPIURL, defaultAPIURL},
		"a configured address":             {"", plain},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(apiURLEnvOverride, c.env)
			_, err := authenticateHTTP(context.Background(), c.apiURL, "id", "s")
			if want := `infisical auth: HTTP POST failed: Post "` + c.apiURL + universalAuthPath + `": no route`; err == nil || err.Error() != want {
				t.Errorf("the error is %v, want %q", err, want)
			}
			for call, run := range apiCalls(c.apiURL) {
				err := run()
				var ue *url.Error
				if !errors.Is(err, cause) || !errors.As(err, &ue) || !strings.HasSuffix(err.Error(), ue.Error()) {
					t.Errorf("%s: the error is %v, want the client's own text at its end", call, err)
				}
			}
		})
	}
}

func TestALoginTimeoutNamesTheVariable(t *testing.T) {
	quietOverride(t, "50ms")
	before := HTTPClient
	t.Cleanup(func() { HTTPClient = before })
	HTTPClient = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	const raw = "https://made-up-token@host.invalid"
	t.Setenv(apiURLEnvOverride, raw)
	_, err := authenticateHTTP(context.Background(), raw, "id", "s")
	if want := "infisical: universal-auth login to the address in NIWA_INFISICAL_API_URL timed out after 50ms"; err == nil || err.Error() != want {
		t.Errorf("the error is %v, want %q", err, want)
	}
}

func TestValidateAPIURLShowsNoLogin(t *testing.T) {
	const raw = "http://made-up-user:made-up-pw@host.invalid"
	for env, want := range map[string]string{
		"":  `infisical: api_url "http://host.invalid" must use https (got scheme "http")`,
		raw: `infisical: api_url in NIWA_INFISICAL_API_URL must use https`,
	} {
		t.Setenv(apiURLEnvOverride, env)
		if _, err := ValidateAPIURL(raw); err == nil || err.Error() != want {
			t.Errorf("the error is %v, want %q", err, want)
		}
	}
	for raw, want := range map[string]string{
		"made-up-user:made-up-pw@host.invalid": "infisical: api_url in the configuration must use https (got no scheme)",
		"https://host.invalid:made-up-pw":      "infisical: api_url in the configuration is not a valid URL",
		"https://made-up-pw%zz@host.invalid/a": "infisical: api_url in the configuration is not a valid URL",
		"https://host.invalid/made-up%zz":      "infisical: api_url in the configuration is not a valid URL",
	} {
		if _, err := ValidateAPIURL(raw); err == nil || err.Error() != want {
			t.Errorf("the error is %v, want %q", err, want)
		}
	}
}
