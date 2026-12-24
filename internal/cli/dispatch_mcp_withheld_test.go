package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/launchplan"
)

// Under a capped share the launch disables every server the instance
// approves that the share withholds. The disabled list carries only names the
// launch name pattern accepts, and at most launchplan.MaxMCPServers of them, so a
// withheld server outside either bound can't be disabled there. Such a
// dispatch is refused rather than launched with that server approvable.

// approveServers makes every instance the fakes provision approve the given
// servers, which may include names [mcp.servers] declares but the launch
// pattern refuses.
func approveServers(t *testing.T, names []string) {
	t.Helper()
	inner := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, base, namePrefix, sep string, n int) (provisionResult, error) {
		res, err := inner(ctx, root, base, namePrefix, sep, n)
		if err == nil {
			setRecordedMCPServers(t, res.Path, names)
		}
		return res, err
	}
}

// manyServers returns n names that pass the launch pattern, numbered from x0.
func manyServers(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("x%d", i)
	}
	return names
}

// withheldCases are the instance approvals whose withheld servers the
// disabled list can't all carry when the share holds s1 alone: one name
// outside the pattern, two of them, and more withheld names than the list
// holds. want lists the servers the refusal must name.
var withheldCases = []struct {
	name     string
	approved []string
	want     []string
}{
	{"pattern", []string{"s1", "s2", "bad.name"}, []string{"bad.name"}},
	{"two outside the pattern", []string{"s1", "bad.name", "s2", "also bad"}, []string{"bad.name", "also bad"}},
	{"count", append([]string{"s1"}, manyServers(launchplan.MaxMCPServers+2)...), []string{fmt.Sprintf("x%d", launchplan.MaxMCPServers), fmt.Sprintf("x%d", launchplan.MaxMCPServers+1)}},
}

// requireUndisableableRefusal asserts a capped dispatch was refused before
// launch because withheld servers couldn't be disabled, that the refusal
// names every one of them, and that the rollback destroyed the instance it
// provisioned.
func requireUndisableableRefusal(t *testing.T, f *dispatchFakes, pass []string, want []string, stderr string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("withheld servers %q get no disabled entry: the capped dispatch launched (passthrough %q)\n%s", want, pass, stderr)
	}
	msg := err.Error()
	for _, name := range want {
		if !strings.Contains(msg, strconv.Quote(name)) {
			t.Errorf("refusal %q does not name withheld server %q", msg, name)
		}
	}
	if !strings.Contains(msg, "capped dispatch is refused") {
		t.Errorf("refusal %q does not say the capped dispatch is refused", msg)
	}
	if f.launchCalled != 0 {
		t.Errorf("the refused dispatch launched %d times", f.launchCalled)
	}
	if f.destroyCalled != 1 || f.destroyedPath != f.instancePath {
		t.Errorf("the rollback destroyed %d instances (last %q), want the provisioned %q", f.destroyCalled, f.destroyedPath, f.instancePath)
	}
}

// A dispatch narrowed by --mcp-server whose withheld servers the disabled
// list can't carry is refused.
func TestDispatchMCPShare_UndisableableWithheldRefusesFlagCap(t *testing.T) {
	for _, tc := range withheldCases {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			plainTerminalEnv(t)
			_, f := authorityWorkspace(t, twoServerWorkspace, "")
			approveServers(t, tc.approved)
			var pass []string
			captureLaunchPassthrough(f, &pass)
			dispatchMCPServers = []string{"s1"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			requireUndisableableRefusal(t, f, pass, tc.want, stderr, err)
			if tc.name == "pattern" && err != nil {
				// The refusal authority-grants.md quotes.
				want := `niwa: error: this dispatch's share caps its tool servers (s1 from flag), but the launch can't disable the withheld servers "bad.name" (name must match ^[A-Za-z0-9_-]{1,64}$), so the instance's own settings could approve them; the capped dispatch is refused`
				if err.Error() != want {
					t.Errorf("refusal = %q\nwant      %q", err.Error(), want)
				}
			}
		})
	}
}

// A child capped by its dispatcher's share is refused the same way, on every
// route to the dispatcher.
func TestDispatchMCPShare_UndisableableWithheldRefusesDispatcherCap(t *testing.T) {
	for _, tc := range withheldCases {
		for _, route := range levelCapRoutes {
			t.Run(tc.name+"/"+route.name, func(t *testing.T) {
				f, pass := serverDispatcherWith(t, serverDispatcherRecord(t, []string{"s1"}), route)
				approveServers(t, tc.approved)
				_, stderr, err := runDispatchCmd(t, "do a thing")
				requireUndisableableRefusal(t, f, *pass, tc.want, stderr, err)
			})
		}
	}
}

// The warning for a held server left out of the approval fires only on an
// uncapped dispatch. Under a cap every held server is in the record's share,
// and a share holds only names the launch pattern accepts and at most as many
// as one launch list carries, so the approval keeps all of them. A dispatcher
// record holding a name outside the pattern can't be used at all.
func TestDispatchMCPShare_CappedHeldServersAllFitTheApproval(t *testing.T) {
	if authority.MaxMCPServers > launchplan.MaxMCPServers {
		t.Fatalf("a share holds up to %d servers, but a launch list carries %d", authority.MaxMCPServers, launchplan.MaxMCPServers)
	}
	rec := authority.Record{MCPServers: manyServers(authority.MaxMCPServers), MCPServersSource: authority.LayerFlag}
	approved := append(manyServers(authority.MaxMCPServers+2), "bad.name")
	held, _ := shareMCPApproval(approved, rec)
	if kept, dropped := launchplan.FilterMCPServerNames(held); len(dropped) != 0 || len(kept) != authority.MaxMCPServers {
		t.Errorf("a capped launch left held servers %q out of the approval", dropped)
	}
	for _, name := range []string{"bad.name", "also bad", strings.Repeat("a", 65)} {
		if authority.ValidMCPServerName(name) || authority.MCPServerNamePattern.MatchString(name) {
			t.Errorf("%q is accepted by the record or the launch pattern", name)
		}
	}

	resetParentFrom(t)
	plainTerminalEnv(t)
	f, _ := serverDispatcherWith(t, serverDispatcherRecord(t, []string{"s1", "bad.name"}), levelCapRoutes[0])
	approveServers(t, []string{"s1", "s2", "bad.name"})
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil || !strings.Contains(err.Error(), "authority record is malformed") || f.launchCalled != 0 {
		t.Errorf("a dispatcher holding an out-of-pattern server: err %v, launched %d\n%s", err, f.launchCalled, stderr)
	}
}

// An operator's dispatch with no dispatcher and no --mcp-server withholds
// nothing, so a name outside the pattern keeps today's warning and the
// dispatch launches with the names the approval can carry.
func TestDispatchMCPShare_UncappedOutOfPatternWarns(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	approveServers(t, []string{"s1", "s2", "bad.name"})
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("an uncapped dispatch with an out-of-pattern server was refused: %v\n%s", err, stderr)
	}
	requireLaunchedShare(t, pass, []string{"s1", "s2"}, nil)
	if !strings.Contains(stderr, `MCP server "bad.name" left out of the launch approval`) || f.launchCalled != 1 || f.destroyCalled != 0 {
		t.Errorf("launched %d, destroyed %d; stderr:\n%s", f.launchCalled, f.destroyCalled, stderr)
	}
}
