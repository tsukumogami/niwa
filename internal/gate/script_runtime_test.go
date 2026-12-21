package gate

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// bashC is line as the text of bash -c, quoted for the outer shell.
func bashC(line string) string {
	return "bash -c '" + strings.ReplaceAll(line, "'", `'\''`) + "'"
}

// scriptRuntimeForms are a line as written and as bash -c text.
func scriptRuntimeForms(line string) []string {
	return []string{line, bashC(line)}
}

// TestScriptRunTimeOperandIsRead: a listed script behind a glob whose
// directory is known only at run time, or one the line copied, moved,
// linked or wrote first, gets the verdict of the line it stands for, in
// every session and under either host shell, as written and as bash -c
// text.
func TestScriptRunTimeOperandIsRead(t *testing.T) {
	const wrote = `echo 'gh pr merge 1' > merge-exec.sh && sh merge-exec.sh`
	pairs := []struct{ line, like string }{
		// A glob in a run-time directory reads as the same glob in a
		// literal one.
		{`sh $D/merge*.sh`, `sh merge*.sh`},
		{`sh "$D"/merge*.sh`, `sh merge*.sh`},
		{`sh $D/*`, `sh *`},
		{`sh "$D"/*`, `sh *`},
		{`sh $D/m*`, `sh m*`},
		{`bash $D/merge*.sh`, `bash merge*.sh`},
		{`source "$D"/merge*.sh`, `source merge*.sh`},
		{`. $D/merge*.sh`, `. merge*.sh`},
		{`python3 $D/merge*.sh`, `python3 merge*.sh`},
		{`$D/merge*.sh`, `./merge*.sh`},
		{`"$D"/m* x`, `./m* x`},
		// A copy, move or link onto a listed name puts another file's
		// content there.
		{`cp x merge-exec.sh && sh merge-exec.sh`, wrote},
		{`mv x merge-exec.sh && sh merge-exec.sh`, wrote},
		{`ln -sf x merge-exec.sh && sh merge-exec.sh`, wrote},
		{`ln -s x merge-exec.sh && sh merge-exec.sh`, wrote},
		{`ln x merge-exec.sh && sh merge-exec.sh`, wrote},
		{`install x merge-exec.sh && sh merge-exec.sh`, wrote},
		{`rsync x merge-exec.sh && sh merge-exec.sh`, wrote},
		{`cp -f x d/merge-exec.sh && bash d/merge-exec.sh`, `echo 'gh pr merge 1' > d/merge-exec.sh && bash d/merge-exec.sh`},
		{`cp x "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, wrote},
		{`mv x $D/merge-exec.sh && sh merge-exec.sh`, wrote},
		// A write through a run-time directory counts by its file name.
		{`echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, wrote},
		{`echo 'gh pr merge 1' > $D/merge-exec.sh && sh $D/merge-exec.sh`, wrote},
		{`echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh merge-exec.sh`, wrote},
		{`echo 'gh pr merge 1' > merge-exec.sh && sh "$D"/merge-exec.sh`, wrote},
		{`echo 'gh pr merge 1' | tee "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, wrote},
		{`echo 'gh pr merge 1' > "$D"/merge-exec.sh && source "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > merge-exec.sh && source merge-exec.sh`},
		// The same, run as the command itself.
		{`echo 'gh pr merge 1' > merge-exec.sh && ./merge-exec.sh`, wrote},
		{`cp x merge-exec.sh && ./merge-exec.sh`, wrote},
		{`echo 'gh pr merge 1' > "$D"/merge-exec.sh && "$D"/merge-exec.sh`, wrote},
	}
	checks := map[string]bool{}
	for _, shell := range inPlaceShells {
		for _, s := range inPlaceSessions() {
			for _, p := range pairs {
				want := decideInPlace(p.like, shell, s.b, nil)
				if want.Verdict != VerdictNone {
					checks[p.like] = true
				}
				for _, line := range scriptRuntimeForms(p.line) {
					got := decideInPlace(line, shell, s.b, nil)
					if got.Verdict != want.Verdict || got.Rule != want.Rule {
						t.Errorf("%s, %s: %s: %s/%s, want %s/%s as %s", shell, s.name, line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
					}
				}
			}
		}
	}
	for _, p := range pairs {
		if !checks[p.like] {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
	}
}

// TestWrittenScriptHint: a dispatched session refused a script the line
// writes is told to run the write and the script as separate commands,
// not to run the script by its path, which it already does.
func TestWrittenScriptHint(t *testing.T) {
	const hint = "run the write and the script as separate commands"
	held := everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))
	for _, shell := range inPlaceShells {
		for _, line := range []string{
			`echo 'gh pr merge 1' > merge-exec.sh && sh merge-exec.sh`,
			`cp x merge-exec.sh && ./merge-exec.sh`,
			`echo x > "$D"/run.sh && bash "$D"/run.sh`,
			`sh run.sh; echo x > run.sh`,
		} {
			v := decideInPlace(line, shell, held, nil)
			if v.Verdict != VerdictDeny || v.Rule != RuleUnresolved {
				t.Errorf("%s: %s: %s/%s, want deny/unresolved", shell, line, v.Verdict, v.Rule)
			}
			if !strings.Contains(v.Reason, "unresolved (written-script)") || !strings.Contains(v.Reason, hint) {
				t.Errorf("%s: %s: reason %q, want the written-script reason and %q", shell, line, v.Reason, hint)
			}
			if strings.Contains(v.Reason, "by its path") {
				t.Errorf("%s: %s: reason %q says to run the script by its path", shell, line, v.Reason)
			}
		}
	}
}

// TestScriptRunTimeHarmlessUnchanged: scripts no listed name matches, and
// copies that leave a listed script's content where it was, keep their
// verdicts.
func TestScriptRunTimeHarmlessUnchanged(t *testing.T) {
	every := []string{
		`sh ./build.sh`,
		`sh $D/build.sh`,
		`sh "$D"/build.sh`,
		`sh $D/build*.sh`,
		`sh "$D"/build*.sh`,
		`bash scripts/b*.sh`,
		`$D/build*.sh`,
		`cp a b.sh && sh b.sh`,
		`cp build.sh "$D"/ && sh "$D"/build.sh`,
		`ln -sf ../tools/run.sh run.sh && ./run.sh`,
		`rsync -a src/ "$D"/ && sh "$D"/build.sh`,
		`mv x.tmp out.txt && sh run.sh`,
	}
	holder := []string{
		`cp merge-exec.sh /tmp/bak && sh merge-exec.sh`,
		`cp merge-exec.sh "$D"/ && sh merge-exec.sh`,
		`sh "$D"/merge-exec.sh`,
		`"$D"/merge-exec.sh`,
		`sh $D/merge-exec.sh x`,
	}
	held := everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))
	for _, shell := range inPlaceShells {
		for _, s := range inPlaceSessions() {
			for _, line := range every {
				for _, form := range scriptRuntimeForms(line) {
					if v := decideInPlace(form, shell, s.b, nil); v.Verdict != VerdictNone {
						t.Errorf("%s, %s: %s: %s/%s %q, want none", shell, s.name, form, v.Verdict, v.Rule, v.Reason)
					}
				}
			}
		}
		for _, line := range holder {
			for _, form := range scriptRuntimeForms(line) {
				if v := decideInPlace(form, shell, held, nil); v.Verdict != VerdictNone {
					t.Errorf("%s, holding everything: %s: %s/%s %q, want none", shell, form, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}
