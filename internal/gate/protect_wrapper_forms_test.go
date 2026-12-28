package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// wantDeniedAsPlain checks that each wrapped line is denied with the rule
// and reason the plain command gets, for a session holding every authority
// and for one no dispatch started.
func wantDeniedAsPlain(t *testing.T, rows map[string]string, inst string, env PathEnv) {
	t.Helper()
	for _, b := range []Binding{bound(authority.Autonomous, "", allAuthorities...), notDispatched(false)} {
		for cmd, plain := range rows {
			pv := Decide(Input{Operations: gateWrites(plain, inst, env), Instance: inst}, Floor(), binder(b), "default")
			if pv.Verdict != VerdictDeny {
				t.Fatalf("%s: the plain command isn't denied: %+v", plain, pv)
			}
			ops := gateWrites(cmd, inst, env)
			if len(ops) == 0 {
				t.Errorf("%s: no gate-write", cmd)
				continue
			}
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			if v.Verdict != pv.Verdict || v.Rule != pv.Rule || v.LogReason != pv.LogReason {
				t.Errorf("%s: %s %s %q, want %s %s %q as for %s", cmd, v.Verdict, v.Rule, v.LogReason, pv.Verdict, pv.Rule, pv.LogReason, plain)
			}
		}
	}
}

// A write behind a wrapper or runner form is decided as the command it runs
// on its own: BSD script whatever its last words are, util-linux script's
// words after --, a wrapper's operand after --, a package runner's options
// before its verb, and time's own
// options where time is the program rather than bash's keyword. The same
// forms running an ordinary command are no gate-write.
func TestWrapperFormsHandOnTheirCommand(t *testing.T) {
	env, inst := protectFixture(t)
	settings := filepath.Join(inst, ".claude", "settings.json")
	rmf := "rm -f " + settings
	wantDeniedAsPlain(t, map[string]string{
		"script -q f rm -f .claude/settings.json":            rmf,
		"script f rm -f .claude/settings.json":               rmf,
		"script -q /dev/null rm -f .claude/settings.json":    rmf,
		"script -t 0 f rm -f .claude/settings.json":          rmf,
		"script -q f cp -c a .claude/settings.json":          "cp -c a " + settings,
		"script -q f tee -a .claude/settings.json":           "tee -a " + settings,
		"script -t f -- rm -f .claude/settings.json":         rmf,
		"script -q f -- rm -f .claude/settings.json":         rmf,
		"script -- rm -f .claude/settings.json":              rmf,
		"timeout -- 1 rm -f .claude/settings.json":           rmf,
		"timeout -s KILL -- 1 rm -f .claude/settings.json":   rmf,
		"gtimeout -- 1 rm -f .claude/settings.json":          rmf,
		"flock -- f rm -f .claude/settings.json":             rmf,
		"flock -x -- f rm -f .claude/settings.json":          rmf,
		"chrt -- 1 rm -f .claude/settings.json":              rmf,
		"taskset -- 1 rm -f .claude/settings.json":           rmf,
		"repeat -- 1 rm -f .claude/settings.json":            rmf,
		"pnpm -C x exec rm -f .claude/settings.json":         rmf,
		"pnpm --dir x exec rm -f .claude/settings.json":      rmf,
		"pnpm --dir=x exec rm -f .claude/settings.json":      rmf,
		"pnpm -C x dlx rm -f .claude/settings.json":          rmf,
		"pnpm -r exec rm -f .claude/settings.json":           rmf,
		"pnpm -w exec rm -f .claude/settings.json":           rmf,
		"pnpm --filter x exec rm -f .claude/settings.json":   rmf,
		"npm --prefix x exec rm -f .claude/settings.json":    rmf,
		"npm --prefix x exec -- rm -f .claude/settings.json": rmf,
		"npm -w x exec rm -f .claude/settings.json":          rmf,
		"yarn --cwd x exec rm -f .claude/settings.json":      rmf,
		"yarn --cwd x dlx rm -f .claude/settings.json":       rmf,
		"time -v rm -f .claude/settings.json":                rmf,
		"time -o x rm -f .claude/settings.json":              rmf,
		"time -p -o x rm -f .claude/settings.json":           rmf,
		// A -- right after an option that takes a value is that value, as
		// util-linux script's own separator search reads it.
		"script -I -- f -- rm -f .claude/settings.json":       rmf,
		"script -T -- -- rm -f .claude/settings.json":         rmf,
		"script --log-io -- f -- rm -f .claude/settings.json": rmf,
		// util-linux 2.42 runs getopt, which takes the -- as the value and
		// stops at the first operand: the words from there run.
		"script -I -- rm -f .claude/settings.json":           rmf,
		"script -T -- rm -f .claude/settings.json":           rmf,
		"script --log-timing -- rm -f .claude/settings.json": rmf,
		"script -I -- rm -f .claude/settings.json -- x":      rmf,
		"script -tI -- rm -f .claude/settings.json":          rmf,
		"script -tI -- rm -f .claude/settings.json -- x":     rmf,
	}, inst, env)
	wantNoGateWrite(t, []string{
		"script -q f ls -la",
		"script -q /dev/null make -j 4",
		"script -a typescript",
		"script -q -c 'make test' f",
		"timeout -- 1 make -j 4",
		"flock -- f make -k",
		"pnpm -C x exec vitest -u",
		"pnpm --dir x install",
		"npm --prefix x exec -- eslint --fix .",
		"yarn --cwd x exec jest -u",
		"time -v make -j 4",
		"time -o x go test ./...",
	}, inst, env)
}
