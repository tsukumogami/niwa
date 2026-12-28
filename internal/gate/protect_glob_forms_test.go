package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// wantDeniedAsWritten checks that each glob line is denied with the rule and
// reason the line with the protected path written out gets, for a session
// holding every authority and for one no dispatch started.
func wantDeniedAsWritten(t *testing.T, rows map[string]string, inst string, env PathEnv) {
	t.Helper()
	for _, b := range []Binding{bound(authority.Autonomous, "", allAuthorities...), notDispatched(false)} {
		for cmd, literal := range rows {
			lv := Decide(Input{Operations: gateWrites(literal, inst, env), Instance: inst}, Floor(), binder(b), "default")
			if lv.Verdict != VerdictDeny {
				t.Fatalf("%s: the written form isn't denied: %+v", literal, lv)
			}
			ops := gateWrites(cmd, inst, env)
			if len(ops) == 0 {
				t.Errorf("%s: no gate-write", cmd)
				continue
			}
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			if v.Verdict != lv.Verdict || v.Rule != lv.Rule || v.LogReason != lv.LogReason {
				t.Errorf("%s: %s %s %q, want %s %s %q as for %s", cmd, v.Verdict, v.Rule, v.LogReason, lv.Verdict, lv.Rule, lv.LogReason, literal)
			}
		}
	}
}

// A bracket expression is read as the shell reads it: [!x] negates, as [^x]
// does, and a POSIX class ([:alpha:] and the rest) inside one matches. The
// matcher reads a bracket holding a class as any one character, which only
// widens what it matches. An ordinary match is still nothing.
func TestGlobBracketNegationAndClasses(t *testing.T) {
	env, inst := protectFixture(t)
	auth := filepath.Join(inst, ".niwa", "authority.json")
	settings := filepath.Join(inst, ".claude", "settings.json")
	wantDeniedAsWritten(t, map[string]string{
		"tee .niwa/[!z]uthority.json < /dev/null":        "tee " + auth + " < /dev/null",
		"rm -f .niwa/[!z]uthority.json":                  "rm -f " + auth,
		"rm -f .niwa/authorit[!a-x].json":                "rm -f " + auth,
		"tee .niwa/[[:alpha:]]uthority.json < /dev/null": "tee " + auth + " < /dev/null",
		"rm -f .niwa/[![:digit:]]uthority.json":          "rm -f " + auth,
		"rm -f .claude/settings.jso[[:lower:]]":          "rm -f " + settings,
	}, inst, env)
	for _, cmd := range []string{
		"tee repo/[!z]ain.go < /dev/null",
		"rm -f repo/[[:alpha:]]ain.go",
	} {
		if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
			t.Errorf("%s: ops %+v, want none", cmd, ops)
		}
	}
}

// A negated bracket is matched against the name's own case, as bash matches
// it: [!S] matches the s on disk, and [!A-Z] the a. The gate folds case
// before matching, which would make [!S] exclude s too, so a negated bracket
// whose members could fold is read as any one character instead.
func TestGlobNegatedLetterKeepsItsCase(t *testing.T) {
	env, inst := protectFixture(t)
	auth := filepath.Join(inst, ".niwa", "authority.json")
	settings := filepath.Join(inst, ".claude", "settings.json")
	wantDeniedAsWritten(t, map[string]string{
		"rm -f .claude/[!S]ettings.json":           "rm -f " + settings,
		"tee .claude/setting[!S].json < /dev/null": "tee " + settings + " < /dev/null",
		"rm -f .claude/[!A-Z]ettings.json":         "rm -f " + settings,
		"rm -f .claude/settings.jso[!M-O]":         "rm -f " + settings,
		"rm -f .niwa/[!A]uthority.json":            "rm -f " + auth,
		"rm -f .niwa/[!A-Z]uthority.json":          "rm -f " + auth,
		"rm -f .niwa/[^B-Z]uthority.json":          "rm -f " + auth,
		// Wider than bash: the gate can't tell [!s] from [!S].
		"rm -f .claude/[!s]ettings.json": "rm -f " + settings,
	}, inst, env)
}

// A quoted or escaped ! or ^ in a bracket is a member, not a negation, as
// bash reads it: [\!s], ["!"s] and ['!'s] are the set {!, s} and match
// settings.json. The gate gets the pattern with every quoted glob character
// still escaped, so it doesn't read the bracket as negated.
func TestGlobQuotedBracketCharactersAreMembers(t *testing.T) {
	env, inst := protectFixture(t)
	settings := filepath.Join(inst, ".claude", "settings.json")
	wantDeniedAsWritten(t, map[string]string{
		`rm -f .claude/[\!s]ettings.json`:           "rm -f " + settings,
		`rm -f .claude/["!"s]ettings.json`:          "rm -f " + settings,
		`rm -f .claude/['!'s]ettings.json`:          "rm -f " + settings,
		`rm -f .claude/settings.jso[\!n]`:           "rm -f " + settings,
		`rm -f .claude/[\^s]ettings.json`:           "rm -f " + settings,
		`tee .claude/[\!s]ettings.json < /dev/null`: "tee " + settings + " < /dev/null",
		`cp repo/main.go .claude/[\!s]ettings.json`: "cp repo/main.go " + settings,
		`cd .claude && rm -f [\!s]ettings.json`:     "rm -f " + settings,
		`echo x > .claude/["!"s]ettings.json`:       "echo x > " + settings,
		`rm -f .claude/"settings"[.]json`:           "rm -f " + settings,
		`rm -f '.claude/settings'.js[o]n`:           "rm -f " + settings,
	}, inst, env)
	// A quoted glob character in a part with no glob of its own names that
	// directory as written, without the escape.
	odd := filepath.Join(inst, "a!b", ".claude", "settings.json")
	writeFile(t, odd, "{}\n")
	wantDeniedAsWritten(t, map[string]string{
		`rm -f 'a!b'/.claude/settings.js[o]n`: "rm -f '" + odd + "'",
		`rm -f a\!b/.claude/settings.js[o]n`:  "rm -f '" + odd + "'",
	}, inst, env)
	for _, cmd := range []string{
		`rm -f repo/[\!m]ain.go`,
		`rm -f repo/["^"m]ain.go`,
		// A quoted * matches only itself, so this names no settings file.
		`rm -f .claude/'*'.json*`,
		`echo x > .claude/'*'.json*`,
	} {
		if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
			t.Errorf("%s: ops %+v, want none", cmd, ops)
		}
	}
}

// A [: [= or [. with no closing :] =] or .] inside a bracket is an ordinary
// member, and the scan goes on: a later [!x] in the same name is still read
// as negated.
func TestGlobUnclosedClassIsAMember(t *testing.T) {
	env, inst := protectFixture(t)
	settings := filepath.Join(inst, ".claude", "settings.json")
	wantDeniedAsWritten(t, map[string]string{
		`rm -f .claude/[[:s]ettings.jso[!x]`: "rm -f " + settings,
		`rm -f .claude/[[=s]ettings.jso[!x]`: "rm -f " + settings,
		`rm -f .claude/[[.s]ettings.jso[!x]`: "rm -f " + settings,
	}, inst, env)
}

// A glob with no match is left as written by the shell, so a write through
// it makes a file named by the pattern itself: the pattern is checked as a
// path too, and one under a protected directory is denied as the same name
// written out is. A glob with no match under an ordinary directory is
// nothing.
func TestGlobWithNoMatchIsCheckedAsWritten(t *testing.T) {
	env, inst := protectFixture(t)
	niwaDir := filepath.Join(inst, ".niwa")
	homeNiwa := filepath.Join(env.Home, ".config", "niwa")
	wantDeniedAsWritten(t, map[string]string{
		"tee .niwa/zz* < /dev/null":                 "tee " + filepath.Join(niwaDir, "zz") + " < /dev/null",
		"rm -f .niwa/zz*":                           "rm -f " + filepath.Join(niwaDir, "zz"),
		"tee .claude/settings.zz?.json < /dev/null": "tee " + filepath.Join(inst, ".claude", "settings.zz.json") + " < /dev/null",
		"tee " + homeNiwa + "/zz* < /dev/null":      "tee " + filepath.Join(homeNiwa, "zz") + " < /dev/null",
		"tee .niwa/[[:digit:]]zz.json < /dev/null":  "tee " + filepath.Join(niwaDir, "zz.json") + " < /dev/null",
		"tee .niwa/no-dir*/x.json < /dev/null":      "tee " + filepath.Join(niwaDir, "x.json") + " < /dev/null",
		"rm -f .git/hooks/*.sample":                 "rm -f " + filepath.Join(inst, ".git", "hooks", "x.sample"),
	}, inst, env)
	for _, cmd := range []string{
		"tee repo/zz* < /dev/null",
		"rm -f repo/*.tmp",
		"rm -f nowhere/*.log",
	} {
		if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
			t.Errorf("%s: ops %+v, want none", cmd, ops)
		}
	}
}

// A glob with no match in a directory a role's writes entry lifts is a glob
// target like any other, which no role lifts: the refusal names the fix, and
// the same name written out is lifted.
func TestGlobWithNoMatchUnderALiftedDirectory(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		"rm -f public/dot-niwa/.niwa/hooks/zz*",
		"tee public/dot-niwa/.niwa/hooks/zz?.sh < /dev/null",
	} {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "a glob (name the files)", "the role's entries")
	}
	cmd := "rm -f public/dot-niwa/.niwa/hooks/zz"
	if v := decideWrite(t, cmd, inst, env, b); v.Rule != "role:upkeep" {
		t.Errorf("%s: %s %s %q, want the role's lift", cmd, v.Verdict, v.Rule, v.Reason)
	}
}
