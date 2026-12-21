package gate

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// A glob word's quoted characters are escaped only in the pattern the gate
// expands (Command.Patterns and a redirect target). Every other reader gets
// the word's plain value, as the shell hands it on: sed reads its script and
// its e flag from it, and a value a shell or a loop globs a second time
// (bash -c '... $1' x WORD, for f in WORD; do ... $f) is globbed again
// with its quotes gone. Each line is decided as on main.
func TestGlobWordValueStaysPlain(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, "", allAuthorities...)
	const sedExec = "unresolved (sed-exec)"
	const gateOwn = "gate-write: a write to the gate's own files"
	for _, tc := range []struct{ cmd, verdict, reason string }{
		{`sed 's!/a'?'/!b!e' f`, VerdictDeny, sedExec},
		{`sed s'!'/a?/'!'b'!'e f`, VerdictDeny, sedExec},
		{`sed s\!/a?/\!b\!e f`, VerdictDeny, sedExec},
		{`sed 's]/a'*'/]b]e' f`, VerdictDeny, sedExec},
		{`sed -e 's!/a'?'/!b!e' f`, VerdictDeny, sedExec},
		// The ' ends the quoting: the script is s/a?/b\/e/, one
		// substitution with no e flag.
		{`sed s/a?/b'\'/e/ f`, VerdictNone, ""},
		{`bash -c 'rm -f .claude/$1' x 'settings'?json'*'`, VerdictDeny, gateOwn},
		{`sh -c 'rm -f .claude/$1' x settings?json'*'`, VerdictDeny, gateOwn},
		{`bash -c 'rm -f $1' x .claude/settings?json'*'`, VerdictDeny, gateOwn},
		{`bash -c 'rm -f $@' x .claude/settings?json'*'`, VerdictDeny, gateOwn},
		{`bash -c 'cp a .claude/$1' x s'*'?`, VerdictDeny, gateOwn},
		{`for f in .claude/settings?json'*'; do rm -f $f; done`, VerdictDeny, gateOwn},
		{`parallel rm -f {} ::: .claude/settings?json'*'`, VerdictDeny, gateOwn},
		{`parallel -q rm -f {} ::: .claude/settings?json'*'`, VerdictDeny, gateOwn},
		{`parallel 'rm -f {}' ::: .claude/settings?json'*'`, VerdictDeny, gateOwn},
	} {
		in := classifyIn(tc.cmd, Floor(), inst)
		in.Operations = append(in.Operations, gateWrites(tc.cmd, inst, env)...)
		v := Decide(in, Floor(), binder(b), "default")
		if v.Verdict != tc.verdict || !strings.HasPrefix(v.Reason, tc.reason) {
			t.Errorf("%s: %s %s %q, want %s %q", tc.cmd, v.Verdict, v.Rule, v.Reason, tc.verdict, tc.reason)
		}
	}
}
