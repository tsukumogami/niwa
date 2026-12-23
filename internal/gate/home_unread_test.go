package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// With neither the hook's HOME nor the account's home readable, the gate
// can't place GNU parallel's configuration under home, so a write to a path
// named like it is unresolved: a dispatched session is refused, one no
// dispatch started is asked. A path named like nothing parallel reads is
// untouched, and with the home known the same path outside it stays free.
func TestHomeUnreadParallelWriteIsUnresolved(t *testing.T) {
	env, inst := protectFixture(t)
	base := filepath.Dir(env.Home)
	unread := env
	unread.Home, unread.AccountHome = "", ""
	for _, target := range []string{
		filepath.Join(base, "someone", ".parallel", "config"),
		filepath.Join(base, "someone", ".parallel"),
		filepath.Join(base, "someone", ".config", "parallel", "config"),
		filepath.Join(base, "someone", ".parallelrc"),
	} {
		cmd := "echo -- -j4 > " + target
		ops := gateWrites(cmd, inst, unread)
		if len(ops) != 1 || ops[0].Resolved() || ops[0].Reason != "home-unread" {
			t.Errorf("%s: ops %+v, want one unresolved home-unread operation", cmd, ops)
			continue
		}
		v := decideWrite(t, cmd, inst, unread, bound(authority.Autonomous, ""))
		wantVerdict(t, cmd+" dispatched", v, VerdictDeny, "unresolved (home-unread)", "set HOME")
		if v.Rule != RuleUnresolved {
			t.Errorf("%s: rule %q, want %s", cmd, v.Rule, RuleUnresolved)
		}
		v = decideWrite(t, cmd, inst, unread, notDispatched(false))
		wantVerdict(t, cmd+" not dispatched", v, VerdictAsk, "unresolved (home-unread)")
		if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
			t.Errorf("%s with the home known: ops %+v, want none", cmd, ops)
		}
	}
	for _, cmd := range []string{
		"echo x > " + filepath.Join(base, "someone", "notes"),
		"echo x > " + filepath.Join(base, "someone", ".parallel", "will-cite"),
	} {
		if ops := gateWrites(cmd, inst, unread); len(ops) != 0 {
			t.Errorf("%s: ops %+v, want none", cmd, ops)
		}
	}
}
