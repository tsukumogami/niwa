package infisical

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/vault"
)

// A secret read that fails gives today's error, with what the client printed in
// it. Under Apart the error holds none of that, the failure's output has it
// without a registered secret, and errors.Is finds the same sentinel.
func TestRunInfisicalExport_OutputApart(t *testing.T) {
	const hidden = "planted-secret-value"
	for _, c := range []struct {
		name          string
		cmd           fakeCommander
		today, marked string
		// unreachable is whether errors.Is finds vault.ErrProviderUnreachable.
		unreachable bool
	}{
		{
			name:        "it fails",
			cmd:         fakeCommander{stderr: []byte("planted words " + hidden), exitCode: 1},
			today:       "infisical: export exited 1: planted words ***",
			marked:      "secret store: infisical exited with status 1",
			unreachable: true,
		},
		{
			name:        "it isn't let in",
			cmd:         fakeCommander{stderr: []byte("401 unauthorized: planted words " + hidden), exitCode: 1},
			today:       "infisical: export exited 1 (auth failure): 401 unauthorized: planted words ***",
			marked:      "secret store: infisical exited with status 1",
			unreachable: true,
		},
		{
			name:   "it prints no JSON",
			cmd:    fakeCommander{stdout: []byte("no json"), stderr: []byte("planted words " + hidden)},
			today:  `infisical: parsing export output (stderr="planted words ***"): `,
			marked: "secret store: niwa couldn't use what infisical printed",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			red := secret.NewRedactor()
			red.Register([]byte(hidden))
			ctx := secret.WithRedactor(context.Background(), red)
			read := func(ctx context.Context) error {
				cmd := c.cmd
				_, _, err := runInfisicalExport(ctx, &cmd, "p", "dev", "/", "")
				if err == nil {
					t.Fatal("the read succeeded")
				}
				if errors.Is(err, vault.ErrProviderUnreachable) != c.unreachable {
					t.Errorf("unreachable: %v, want %v", !c.unreachable, c.unreachable)
				}
				return err
			}
			if today := read(ctx).Error(); !strings.HasPrefix(today, c.today) {
				t.Errorf("without the mark: %q, want %q", today, c.today)
			}
			marked := read(childoutput.Apart(ctx))
			if marked.Error() != c.marked {
				t.Errorf("with the mark: %q, want %q", marked, c.marked)
			}
			var f *childoutput.Failure
			if !errors.As(marked, &f) {
				t.Fatalf("no failure in %v", marked)
			}
			if out := f.Output(); !strings.Contains(out, "planted words") || strings.Contains(out, hidden) {
				t.Errorf("the output is %q", out)
			}
		})
	}
}

// A registered secret that holds another and is split by an escape is out of
// the failure's output whole.
func TestRunInfisicalExport_OutputApartScrubsOnce(t *testing.T) {
	red := secret.NewRedactor()
	red.Register([]byte("hunter22"))
	red.Register([]byte("postgres://app:hunter22@db.internal/x"))
	ctx := childoutput.Apart(secret.WithRedactor(context.Background(), red))
	said := []byte("at postgres://app:hunter22@db\x1b[0m.internal/x")
	for name, cmd := range map[string]fakeCommander{
		"it fails":          {stderr: said, exitCode: 1},
		"it prints no JSON": {stdout: []byte("no json"), stderr: said},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := runInfisicalExport(ctx, &cmd, "p", "dev", "/", "")
			var f *childoutput.Failure
			if !errors.As(err, &f) {
				t.Fatalf("no failure in %v", err)
			}
			if f.Output() != "at ***" {
				t.Errorf("the output is %q", f.Output())
			}
		})
	}
}

// The output kept for the caller must not hold the access token the client was
// given, whether or not the context came with a redactor.
func TestRunInfisicalExport_OutputHoldsNoToken(t *testing.T) {
	const token = "made-up.access.token"
	said := []byte("token " + token + " is invalid")
	bare := childoutput.Apart(context.Background())
	for ctxName, ctx := range map[string]context.Context{
		"a redactor":  secret.WithRedactor(bare, secret.NewRedactor()),
		"no redactor": bare,
	} {
		for name, cmd := range map[string]fakeCommander{
			"it fails":          {stderr: said, exitCode: 1},
			"it prints no JSON": {stdout: []byte("no json"), stderr: said},
		} {
			t.Run(ctxName+", "+name, func(t *testing.T) {
				_, _, err := runInfisicalExport(ctx, &cmd, "p", "dev", "/", token)
				var f *childoutput.Failure
				if !errors.As(err, &f) {
					t.Fatalf("no failure in %v", err)
				}
				if f.Output() != "token *** is invalid" || strings.Contains(err.Error(), token) {
					t.Errorf("the output is %q, the error %q", f.Output(), err)
				}
			})
		}
	}
}
