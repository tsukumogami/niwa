package infisical

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/tsukumogami/niwa/internal/envtext"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/vault"
)

// defaultAPIURL is the Infisical cloud API endpoint used when the
// credential entry does not specify api_url.
const defaultAPIURL = "https://app.infisical.com/api"

// apiURLEnvOverride is the test/CI override variable, mirroring the
// proven NIWA_GITHUB_API_URL pattern in internal/github/client.go.
const apiURLEnvOverride = "NIWA_INFISICAL_API_URL"

// universalAuthPath is the API path for machine-identity login.
const universalAuthPath = "/v1/auth/universal-auth/login"

// Authenticate obtains a short-lived JWT from Infisical's universal-auth
// endpoint using machine-identity credentials from a ProviderAuthEntry.
// Returns the JWT string on success.
//
// The entry must contain:
//   - "client_id" (string, required)
//   - "client_secret" (string, required)
//   - "api_url" (string, optional -- defaults to "https://app.infisical.com/api")
//
// The JWT is registered on the context's redactor before it is returned, so
// before any child is given it.
//
// Uses net/http + encoding/json (stdlib, R20 compliant). The
// client_secret is sent in the HTTP POST body, NEVER on subprocess
// argv (R21). Errors are scrubbed via secret.Errorf.
func Authenticate(ctx context.Context, entry map[string]any) (string, error) {
	clientID, ok := entry["client_id"].(string)
	if !ok || clientID == "" {
		return "", fmt.Errorf("infisical auth: credential entry missing required field \"client_id\"")
	}

	clientSecret, ok := entry["client_secret"].(string)
	if !ok || clientSecret == "" {
		return "", fmt.Errorf("infisical auth: credential entry missing required field \"client_secret\"")
	}

	// Register client_secret on the context's redactor so all
	// downstream errors scrub it automatically.
	if r := secret.RedactorFrom(ctx); r != nil {
		r.Register([]byte(clientSecret))
	}

	configVal, _ := entry["api_url"].(string)
	apiURL := resolveAPIURL(configVal)

	token, err := authenticateHTTP(ctx, apiURL, clientID, clientSecret)
	if err != nil {
		return "", err
	}
	if r := secret.RedactorFrom(ctx); r != nil {
		r.Register([]byte(token))
	}
	return token, nil
}

// resolveAPIURL implements the single api_url precedence rule shared
// by Authenticate and every management.go call: an explicit
// config-declared value wins; otherwise the NIWA_INFISICAL_API_URL
// environment override (mirroring the proven NIWA_GITHUB_API_URL
// pattern in internal/github/client.go, intended primarily for tests
// against infisicalFakeServer); otherwise the Infisical cloud default.
//
// Consolidating this into one function (rather than letting
// Authenticate and management.go each read entry["api_url"] /
// os.Getenv independently) is what makes "exactly one precedence
// rule in the package" true rather than aspirational.
func resolveAPIURL(configVal string) string {
	if configVal != "" {
		return configVal
	}
	if envVal := os.Getenv(apiURLEnvOverride); envVal != "" {
		return envVal
	}
	return defaultAPIURL
}

// ResolveAPIURL is the exported form of resolveAPIURL, for callers
// outside this package that need the same precedence ahead of any
// bearer-carrying call -- currently the onboard wizard's entry-time
// api_url gate (internal/onboard/wizard.go), which must resolve the
// api_url before Detect's first privileged call, using whatever
// [vault.provider] api_url the workspace config declares (empty when
// not yet loaded).
func ResolveAPIURL(configVal string) string {
	return resolveAPIURL(configVal)
}

// shownAPIURL is apiURL as a message shows it: the built-in default as it is,
// the environment override by the variable's name, and an address from a
// configuration without its login and query.
func shownAPIURL(apiURL string) string {
	switch apiURL {
	case defaultAPIURL:
		return apiURL
	case os.Getenv(apiURLEnvOverride):
		return "the address in " + apiURLEnvOverride
	}
	return shownurl.Or(apiURL, "the configured api_url")
}

// quotedAPIURL is shownAPIURL as what follows "api_url" in a message.
func quotedAPIURL(apiURL string) string {
	if apiURL != defaultAPIURL && apiURL == os.Getenv(apiURLEnvOverride) {
		return "in " + apiURLEnvOverride
	}
	if shown, ok := shownurl.Show(apiURL); ok && parses(apiURL) {
		return fmt.Sprintf("%q", shown)
	}
	return "in the configuration"
}

// parses reports whether apiURL can be read as a URL.
func parses(apiURL string) bool {
	_, err := url.Parse(apiURL)
	return err == nil
}

// requestError is err, from making or sending a request to apiURL. A *url.Error's
// text repeats the whole URL, so it's kept only for the built-in address and for
// a configured one with no login, query or fragment. Any other address is taken
// out of it, and what the *url.Error wraps stays in the chain. One from parsing
// wraps a part of the URL, so nothing of it is ever kept.
func requestError(apiURL string, err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	if ue.Op == "parse" {
		name := "the configured api_url"
		if apiURL == os.Getenv(apiURLEnvOverride) {
			name = shownAPIURL(apiURL)
		}
		return fmt.Errorf("%s can't be read as a URL", name)
	}
	if shownAPIURL(apiURL) == apiURL {
		return err
	}
	return fmt.Errorf("reaching %s: %w", shownAPIURL(apiURL), ue.Err)
}

// ValidateAPIURL checks a resolved api_url against the two-rule
// supply-chain guard Decision 4 requires, run at wizard entry right
// after resolveAPIURL and before any bearer-carrying call.
//
// Rule 1 (unconditional hard reject): a non-https scheme -- including
// a malformed URL that fails to parse -- is rejected in every mode,
// before any request is built. There is no override for this rule;
// "warn and proceed" would be silent acceptance in a scripted run.
//
// Rule 2 (flagged, not rejected here): a well-formed https URL that
// differs from the Infisical cloud default is returned with
// nonDefault=true. This function does not itself gate on that flag --
// it hands the decision to the caller, which is the entry-time gate
// (onboard.CheckAPIURL: an interactive confirm, or --accept-api-url /
// exit 2 in a non-TTY run). R14 permits a workspace to declare a
// non-default api_url for a self-hosted instance; this function's job
// is only to make that declaration visible and scheme-checked, never
// to forbid it.
func ValidateAPIURL(apiURL string) (nonDefault bool, err error) {
	u, err := url.Parse(apiURL)
	if err != nil {
		// err repeats the URL.
		return false, secret.Errorf("infisical: api_url %s is not a valid URL", quotedAPIURL(apiURL))
	}
	if u.Scheme != "https" {
		if apiURL == os.Getenv(apiURLEnvOverride) {
			return false, secret.Errorf("infisical: api_url %s must use https", quotedAPIURL(apiURL))
		}
		scheme := "no scheme"
		if name, _, found := strings.Cut(shownurl.Source(apiURL), "://"); found {
			scheme = fmt.Sprintf("scheme %q", name)
		}
		return false, secret.Errorf("infisical: api_url %s must use https (got %s)", quotedAPIURL(apiURL), scheme)
	}
	return apiURL != defaultAPIURL, nil
}

// loginServer is what a message calls the server at apiURL when it may not
// hold a variable's value.
func loginServer(apiURL string) string {
	switch apiURL {
	case defaultAPIURL:
		return defaultAPIURL
	case os.Getenv(apiURLEnvOverride):
		return "the server " + apiURLEnvOverride + " names"
	}
	return "the server api_url names"
}

// ShownDomain is what a message says for a store's API domain, as
// vault.NormalizeIdentity gives it, when it may not hold a variable's value.
// niwa's own default and a domain from the workspace's configuration are no
// variable's.
func ShownDomain(domain string) string {
	of := func(address string) string {
		return vault.NormalizeIdentity(vault.Identity{APIDomain: address}).APIDomain
	}
	if value := os.Getenv(apiURLEnvOverride); value != "" && domain == of(value) && domain != of(defaultAPIURL) {
		return "the server " + apiURLEnvOverride + " names"
	}
	return domain
}

// authenticateHTTP performs the HTTP POST to the universal-auth login
// endpoint. Separated from Authenticate for testability (callers can
// override the HTTP client via a custom transport on the context, or
// tests can provide an httptest.Server URL as apiURL).
//
// The request, including reading the response body, runs under
// callBound(loginTimeout). The bound lives on this request's context
// rather than on the shared HTTPClient, so the interactive onboarding
// calls that share the client stay unbounded. A timeout is an
// ordinary login error and deliberately does not wrap
// vault.ErrProviderUnreachable: the provider-auth layer treats any
// login error as fatal, so provisioning stops as it does for an HTTP
// 500, rather than quietly carrying on without the machine identity.
func authenticateHTTP(ctx context.Context, apiURL, clientID, clientSecret string) (string, error) {
	bound := callBound(loginTimeout)
	callCtx, cancel := withCallDeadline(ctx, bound)
	defer cancel()
	server := loginServer(apiURL)
	timedOut := func() error {
		return secret.Errorf("infisical: universal-auth login to %s timed out after %s",
			envtext.Text(ctx, shownAPIURL(apiURL), server), bound)
	}

	body, err := json.Marshal(map[string]string{
		"clientId":     clientID,
		"clientSecret": clientSecret,
	})
	if err != nil {
		return "", secret.Errorf("infisical auth: marshalling request: %w", err)
	}

	req, err := envtext.NewRequest(callCtx, server, http.MethodPost, apiURL+universalAuthPath, bytes.NewReader(body))
	if err != nil {
		return "", secret.Errorf("infisical auth: creating request: %w", requestError(apiURL, err))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := envtext.Do(HTTPClient, req, server)
	if err != nil {
		if callTimedOut(callCtx, err) {
			return "", timedOut()
		}
		return "", secret.Errorf("infisical auth: HTTP POST failed: %w", requestError(apiURL, err))
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		if callTimedOut(callCtx, err) {
			return "", timedOut()
		}
		return "", secret.Errorf("infisical auth: reading response body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		// Scrub response body -- Infisical may echo credentials in error payloads.
		// It may echo the address too, whose path a variable can hold.
		scrubbed := envtext.Text(ctx, scrubCtx(ctx, string(respBody)), "its answer isn't shown")
		return "", secret.Errorf(
			"infisical auth: universal-auth login returned HTTP %d: %s",
			resp.StatusCode, scrubbed,
		)
	}

	var result struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", secret.Errorf("infisical auth: parsing response JSON: %w", err)
	}
	if result.AccessToken == "" {
		return "", secret.Errorf("infisical auth: response missing accessToken field")
	}

	return result.AccessToken, nil
}
