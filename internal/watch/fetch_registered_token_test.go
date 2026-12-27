package watch

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// FetchPRHead registers the token and the login the header carries. Every other
// byte of what git printed stays in the error.
func TestFetchRegistersItsToken(t *testing.T) {
	const token = "made-up-fetch-token"
	const setup = `#!/bin/sh
[ "$1" = init ] && exit 0
plain=` + token + `
login=${GIT_CONFIG_VALUE_0#Authorization: Basic }
`
	for name, c := range map[string]struct{ script, want string }{
		"plain":   {`printf 'remote: \033[1m%s\033[0m\n' "$plain"`, "remote: \x1b[1m***\x1b[0m\n"},
		"encoded": {`printf 'header: Authorization: Basic %s\r\n' "$login" >&2`, "header: Authorization: Basic ***\r\n"},
		"both":    {`echo "$plain $login"`, "*** ***\n"},
		"plain, split by a carriage return": {
			`rest=${plain#????????}; printf 'at %s\r%s\n' "${plain%"$rest"}" "$rest"`, "at ***\n",
		},
		"encoded, split by an escape sequence": {
			`rest=${login#????????}; printf 'at %s\033[0m%s\n' "${login%"$rest"}" "$rest" >&2`, "at ***\n",
		},
		"not printed": {`printf 'fatal: \033[1mno\033[0m\r\n'`, "fatal: \x1b[1mno\x1b[0m\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "git"), []byte(setup+c.script+"\nexit 9\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			err := FetchPRHead(context.Background(), "https://example.test/r.git", "abcdef1234", filepath.Join(t.TempDir(), "checkout"), token)
			if err == nil {
				t.Fatal("the fetch succeeded")
			}
			if want := "fetch: git fetch abcdef1234: exit status 9: " + c.want; err.Error() != want {
				t.Errorf("the error is %q, want %q", err, want)
			}
		})
	}
}
