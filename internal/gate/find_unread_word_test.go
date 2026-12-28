package gate

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestFindUnreadWordReason: a find counts as a write when a word the gate
// can't read may be -delete, and the refusal says which word that is and
// what lifts it. It gives the word's place and never its text, since the
// verdict log keeps reasons and holds no command text. A find that writes
// whatever that word is keeps the general reason.
func TestFindUnreadWordReason(t *testing.T) {
	env, inst := protectFixture(t)
	holder := bound(authority.Autonomous, "", allAuthorities...)
	decide := func(cmd string) Verdict {
		t.Helper()
		ops := gateWrites(cmd, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			return Verdict{}
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "default")
		wantVerdict(t, cmd, v, VerdictDeny)
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
		}
		if len(v.Reason) >= MaxReason {
			t.Errorf("%s: a reason of %d bytes, want under %d", cmd, len(v.Reason), MaxReason)
		}
		return v
	}
	reason := func(cmd string) string { return decide(cmd).Reason }
	const quote, runTime = "quote or escape it", "quoting doesn't lift"
	for _, tc := range []struct{ cmd, word, want string }{
		// Unquoted: quoting it makes it the word it looks like.
		{"find . ( -name zzsecret -o -name b.sh ) -size +0", "word 2 after find", quote},
		{"find . -size +0 zz*", "word 4 after find", quote},
		{"find . zz*", "word 2 after find", quote},
		{"find .claude ( -name zzsecret -o -name b.sh )", "word 2 after find", quote},
		// Known only at run time: quoted, it may still be -delete.
		{"find . $zzsecret", "word 2 after find", runTime},
		{`find . "$zzsecret"`, "word 2 after find", runTime},
		{"find . -name x $(zzsecret)", "word 4 after find", runTime},
		{"find -L . -type f $zzsecret -print", "word 5 after find", runTime},
		{"find $zzsecret . $zzsecret", "word 3 after find", runTime},
		{"find . $zzsecret*", "word 2 after find", runTime},
		// The first such word is the one named.
		{"find . -name x $zzsecret zz*", "word 4 after find", runTime},
	} {
		got := reason(tc.cmd)
		if !strings.Contains(got, tc.word) || !strings.Contains(got, tc.want) || !strings.Contains(got, "-delete") {
			t.Errorf("%s: reason %q, want %q and %q", tc.cmd, got, tc.word, tc.want)
		}
		if strings.Contains(got, "zz") {
			t.Errorf("%s: reason %q holds the command's text", tc.cmd, got)
		}
	}
	// It says what kind of character stops the word being read, as a place
	// is hard to count to in a long line.
	for _, tc := range []struct{ cmd, want string }{
		{"find . ( -name zza -o -name zzb )", "an unquoted parenthesis"},
		{"find . -size +0 zz*", "an unquoted *"},
		{"find . zz?", "an unquoted ?"},
		{"find . zz[ab]", "an unquoted ["},
		{`find . 'zz*'[ab]`, "an unquoted ["},
		{`find . zz\?*`, "an unquoted *"},
		{`find . "zz("?`, "an unquoted ?"},
		{"find . ~zzuser", "an unquoted ~"},
		{"find . $zzsecret", "known only when the line runs"},
		{"find . $(zzsecret)", "known only when the line runs"},
		{"find . $zzsecret*", "known only when the line runs"},
	} {
		if got := reason(tc.cmd); !strings.Contains(got, tc.want) || strings.Contains(got, "zz") {
			t.Errorf("%s: reason %q, want %q and none of the command's text", tc.cmd, got, tc.want)
		}
	}
	// A write whatever the unread word is, and no unread word at all.
	for _, cmd := range []string{
		"find . -name '*.pyc' -delete",
		"find . $X -delete",
		"find . -delete $X",
		"find . $X -exec rm {} ';'",
		"rm -rf .",
	} {
		if got := decide(cmd).LogReason; got != logText(holdsReason(&shellops.Operation{Holds: ".claude"})) {
			t.Errorf("%s: reason %q, want the enclosing directory's", cmd, got)
		}
	}
	// What the refusal says to do lifts it.
	for _, cmd := range []string{
		"find . '(' -name a.sh -o -name b.sh ')' -size +0",
		`find . \( -name a.sh -o -name b.sh \) -size +0`,
		"find . -type f -print",
	} {
		if ops := gateWrites(cmd, inst, env); len(ops) > 0 {
			t.Errorf("%s: gate-write %v, want none", cmd, ops)
		}
	}
}
