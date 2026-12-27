package infisical

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tsukumogami/niwa/internal/secret"
)

const madeUpToken = "made-up.access.token"

// Authenticate registers the token it returns with the context's redactor.
func TestLoginRegistersItsToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"accessToken": madeUpToken})
	}))
	defer srv.Close()

	red := secret.NewRedactor()
	token, err := Authenticate(secret.WithRedactor(context.Background(), red), loginEntry(srv.URL))
	if err != nil || token != madeUpToken {
		t.Fatalf("Authenticate = %q, %v", token, err)
	}
	if got := red.Scrub("bearer " + madeUpToken); got != "bearer ***" {
		t.Errorf("the redactor gives %q", got)
	}
}

// runInfisicalExport registers the token it hands the client, whether or not the
// context comes with a redactor. Every other byte of the error stays.
func TestExportRegistersItsToken(t *testing.T) {
	const setup = probeAnswersAtOnce + `
token=$` + mintedTokenEnvVar + `
rest=${token#????????}
start=${token%"$rest"}
`
	for name, c := range map[string]struct{ script, want string }{
		"whole": {
			`printf 'at \033[1m%s\033[0m.\n' "$token" | tee /dev/stderr; exit 3`,
			"infisical: export exited 3: at \x1b[1m***\x1b[0m.",
		},
		"split by a carriage return": {
			`printf 'at %s\r%s.\r\n' "$start" "$rest" | tee /dev/stderr; exit 3`,
			"infisical: export exited 3: at ***.",
		},
		"split by an escape sequence": {
			`printf 'at %s\033[0m%s.\n' "$start" "$rest" | tee /dev/stderr; exit 3`,
			"infisical: export exited 3: at ***.",
		},
		"in a refused login": {
			`printf '401 unauthorized: %s\r%s\n' "$start" "$rest" | tee /dev/stderr; exit 1`,
			"infisical: export exited 1 (auth failure): 401 unauthorized: ***: vault: provider unreachable",
		},
		"beside output that is no JSON": {
			`printf 'at %s\r%s\n' "$start" "$rest" | tee /dev/stderr`,
			`infisical: parsing export output (stderr="at ***"): json: unexpected top-level token (want '{' or '[')`,
		},
		"as a key": {
			`printf '{"%s": 1}' "$token"`,
			`infisical: parsing export output (stderr=""): json: value for key "***" is not a string (got float64)`,
		},
		"as a key, split by an escape sequence": {
			`printf '{"%s\\u001b[0m%s": 1}' "$start" "$rest"`,
			`infisical: parsing export output (stderr=""): json: value for key "***" is not a string (got float64)`,
		},
		"not printed": {
			`printf 'at \033[1mhome\033[0m\r.\n' | tee /dev/stderr; exit 3`,
			"infisical: export exited 3: at \x1b[1mhome\x1b[0m\r.",
		},
	} {
		client := stubCommander{path: writeInfisicalStub(t, setup+c.script)}
		for ctxName, ctx := range map[string]context.Context{
			"a redactor":  secret.WithRedactor(context.Background(), secret.NewRedactor()),
			"no redactor": context.Background(),
		} {
			t.Run(name+", "+ctxName, func(t *testing.T) {
				_, _, err := runInfisicalExport(ctx, client, "p", "dev", "/", madeUpToken)
				if err == nil {
					t.Fatal("the export succeeded")
				}
				if err.Error() != c.want {
					t.Errorf("the error is %q, want %q", err, c.want)
				}
			})
		}
	}
}
