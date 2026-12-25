package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A missing configuration file met by another reason to keep, or to run a
// command without something it lists.

// TestDestroy_ConfigGoesWithAnOptionalSecretMissing: both removal commands
// list an optional secret nothing gives a value, and the file goes. The
// missing file decides: the check keeps the instance for it, a forced destroy
// only warns about the on-reap command, and neither looks a secret up.
func TestDestroy_ConfigGoesWithAnOptionalSecretMissing(t *testing.T) {
	f, log := goneConfigFixture(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	onReapLog := filepath.Join(t.TempDir(), "on-reap.log")
	// The first line belongs to the before_remove table the fixture ends with.
	f.appendConfig(t, fmt.Sprintf(`optional_secrets = ["SPARE_KEY"]

[session.on_reap]
command = %q
optional_secrets = ["SPARE_KEY"]

[env.secrets.optional]
SPARE_KEY = "a key some machines don't have"
`, "echo ran >> '"+onReapLog+"'"))
	lookups, resolve := 0, removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		lookups++
		return resolve(ctx, req)
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = resolve })
	away, putBack := configAside(t, f.root)
	chdirTo(t, f.root)
	destroy := func(force bool) (string, error) {
		stderr := quietDestroyCmd()
		setDestroyFlags(t, force, false, "")
		err := runDestroy(destroyCmd, []string{askedUnit})
		out := stderr.String()
		if err != nil {
			out += err.Error()
		}
		return out, err
	}
	neverLookedUp := func(out string) {
		t.Helper()
		if lookups != 0 || strings.Contains(out, "SPARE_KEY") {
			t.Errorf("%d secret lookups with no configuration to list one:\n%s", lookups, out)
		}
	}

	fired := configGoesAtListing(t, away)
	out, err := destroy(false)
	if !*fired {
		t.Fatalf("the configuration never went: %v", err)
	}
	if err == nil || !unitOnDisk(f.root, askedUnit) {
		t.Fatalf("%s (%v)", allowedUnasked, err)
	}
	wantMissingReason(t, f.root, out)
	neverLookedUp(out)
	if _, serr := os.Stat(log); serr == nil {
		t.Error("the command ran with no configuration to declare it")
	}

	// With the file back the same destroy does look the secret up.
	putBack()
	if out, err = destroy(false); err == nil || !unitOnDisk(f.root, askedUnit) {
		t.Fatalf("destroy with the file back = %v; want the instance kept\n%s", err, out)
	}
	if lookups == 0 {
		t.Fatalf("the declared secret was never looked up, so this test shows nothing:\n%s", out)
	}

	lookups = 0
	fired = configGoesAtListing(t, away)
	out, err = destroy(true)
	if !*fired {
		t.Fatalf("the configuration never went the second time: %v", err)
	}
	if err != nil || unitOnDisk(f.root, askedUnit) {
		t.Fatalf("destroy --force = %v; want the instance gone\n%s", err, out)
	}
	if !strings.Contains(out, "could not read [session.on_reap]") || !strings.Contains(out, "a niwa reap runs the command once the file is back") {
		t.Errorf("no warning about the on-reap command:\n%s", out)
	}
	neverLookedUp(out)
	if _, serr := os.Stat(onReapLog); serr == nil {
		t.Error("the on-reap command ran with no configuration to declare it")
	}
	if !mappingExists(t, f.root, "00000001-7777-4777-8777-777777777777") {
		t.Error("the session's record went, so the reap the warning promises has nothing to run for")
	}
}

// TestDestroy_LateWorkWhileTheConfigIsMissing: a file arrives in an instance
// the command allows, together with the configuration going, before the check
// and after it. Either way nothing is deleted, the on-reap step isn't reached,
// so no later run is spoken of, and once both are put right the same command
// lets the instance go.
func TestDestroy_LateWorkWhileTheConfigIsMissing(t *testing.T) {
	for _, afterTheCheck := range []bool{false, true} {
		t.Run(fmt.Sprintf("after the check %v", afterTheCheck), func(t *testing.T) {
			f, _ := goneConfigFixture(t)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			f.appendConfig(t, "\n[session.on_reap]\ncommand = \"true\"\n")
			inst := filepath.Join(f.root, freeUnit)
			late := filepath.Join(inst, "loose.txt")
			away, putBack := configAside(t, f.root)
			both := func() {
				away()
				if err := os.WriteFile(late, []byte("late\n"), 0o644); err != nil {
					t.Error(err)
				}
			}
			var fired *bool
			if afterTheCheck {
				fired = new(bool)
				prev := removalpass.AtFlipFunc
				removalpass.AtFlipFunc = func(string) {
					if !*fired {
						*fired = true
						both()
					}
				}
				t.Cleanup(func() { removalpass.AtFlipFunc = prev })
			} else {
				fired = configGoesAtListing(t, both)
			}
			chdirTo(t, f.root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, false, false, "")

			err := runDestroy(destroyCmd, []string{freeUnit})
			if !*fired {
				t.Fatalf("nothing arrived: %v", err)
			}
			if err == nil {
				t.Fatalf("destroy went ahead\n%s", stderr.String())
			}
			out := stderr.String() + err.Error()
			for _, path := range []string{late, filepath.Join(inst, "tools", "app", ".git", "HEAD")} {
				if _, serr := os.Stat(path); serr != nil {
					t.Errorf("the kept instance isn't whole: %v", serr)
				}
			}
			if st, serr := workspace.LoadState(inst); serr != nil || !st.IsReady() {
				t.Errorf("the kept instance's marker isn't back to ready (%v)", serr)
			}
			if !mappingExists(t, f.root, "00000002-7777-4777-8777-777777777777") {
				t.Error("the kept instance's session record is gone")
			}
			if afterTheCheck {
				if !strings.Contains(out, "loose.txt") {
					t.Errorf("the refusal doesn't name what arrived:\n%s", out)
				}
			} else {
				wantMissingReason(t, f.root, out)
			}
			for _, promise := range []string{"on-reap", "niwa reap", "later reap", "once the file is back"} {
				if strings.Contains(out, promise) {
					t.Errorf("a refusal that removed nothing speaks of a later run (%q):\n%s", promise, out)
				}
			}

			putBack()
			if err := os.Remove(late); err != nil {
				t.Fatal(err)
			}
			if err := runDestroy(destroyCmd, []string{freeUnit}); err != nil || unitOnDisk(f.root, freeUnit) {
				t.Errorf("destroy with both put right = %v; want the instance gone\n%s", err, stderr.String())
			}
		})
	}
}
