package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
)

// A dispatch's share holds tool servers: every server the workspace declares
// under [mcp.servers] when nobody narrows it, the ones --mcp-server names, or
// its dispatcher's. A child naming a server its dispatcher lacks is refused
// before anything exists, and a child naming none gets the dispatcher's, its
// launch approving only those and disabling the rest. These tests run in a
// workspace declaring s1 and s2, with every instance's state approving both.

var twoServerWorkspace = autonomousWorkspace + `
[mcp.servers.s1]
command = "s1-mcp"

[mcp.servers.s2]
command = "s2-mcp"
`

// approveBoth makes every instance the fakes provision approve s1 and s2, as
// Create records for twoServerWorkspace.
func approveBoth(t *testing.T) {
	t.Helper()
	inner := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, base, namePrefix, sep string, n int) (provisionResult, error) {
		res, err := inner(ctx, root, base, namePrefix, sep, n)
		if err == nil {
			setRecordedMCPServers(t, res.Path, []string{"s1", "s2"})
		}
		return res, err
	}
}

// launchedMCPList reads one list key of the single launch document.
func launchedMCPList(t *testing.T, passthrough []string, key string) []string {
	t.Helper()
	docs := launchSettingsDocs(t, passthrough)
	if len(docs) != 1 {
		t.Fatalf("passthrough carries %d settings documents, want one: %v", len(docs), passthrough)
	}
	raw, ok := docs[0][key]
	if !ok {
		return nil
	}
	items, isList := raw.([]any)
	if !isList {
		t.Fatalf("%s = %#v, want a JSON array", key, raw)
	}
	var names []string
	for _, it := range items {
		s, isString := it.(string)
		if !isString {
			t.Fatalf("%s holds %#v, want strings only", key, it)
		}
		names = append(names, s)
	}
	return names
}

func requireLaunchedShare(t *testing.T, pass []string, enabled, disabled []string) {
	t.Helper()
	if got := launchedMCPList(t, pass, config.EnabledMcpjsonServersKey); !slices.Equal(got, enabled) {
		t.Errorf("%s = %v, want %v", config.EnabledMcpjsonServersKey, got, enabled)
	}
	if got := launchedMCPList(t, pass, config.DisabledMcpjsonServersKey); !slices.Equal(got, disabled) {
		t.Errorf("%s = %v, want %v", config.DisabledMcpjsonServersKey, got, disabled)
	}
}

func requireRecordServers(t *testing.T, rec authority.Record, want []string, source authority.Layer) {
	t.Helper()
	if !slices.Equal(rec.MCPServers, want) || rec.MCPServersSource != source {
		t.Errorf("record servers = %v from %q, want %v from %q", rec.MCPServers, rec.MCPServersSource, want, source)
	}
}

// serverDispatcherRecord is a valid v1 record for the dispatcher, holding
// the given servers from the flag. nil writes a record from before the share
// recorded servers, which has neither key.
func serverDispatcherRecord(t *testing.T, servers []string) string {
	t.Helper()
	rec, err := authority.Resolve(authority.Policy{}, authority.Request{})
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = parentDispatchID
	rec.MCPServers, rec.MCPServersSource = servers, authority.LayerFlag
	if servers == nil {
		rec.MCPServersSource = authority.LayerUnrecorded
	}
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func serverDispatcherWith(t *testing.T, record string, route levelCapRoute) (*dispatchFakes, *[]string) {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, twoServerWorkspace, "")
	approveBoth(t)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	inst := installedInstance(t, root, "test-ws-parent", record)
	// The widest mode, so what these tests refuse is never the mode.
	recordLaunchMode(t, root, parentDispatchID, "bypassPermissions")
	route.setup(t, root, inst)
	return f, &pass
}

// A session dispatched with --mcp-server s1 reads s1 back from its record,
// and its launch approves s1 and disables s2.
func TestDispatchMCPShare_FlagNarrowsTheLaunch(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	approveBoth(t)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	dispatchMCPServers = []string{"s1"}
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	requireRecordServers(t, readRecord(t, f), []string{"s1"}, authority.LayerFlag)
	requireLaunchedShare(t, pass, []string{"s1"}, []string{"s2"})
	show := runAuthorityCmd(t, f.instancePath, "show").mustSucceed(t)
	if !strings.Contains(show.stdout, "tool servers: s1 from flag\n") {
		t.Errorf("niwa authority show in the child:\n%s", show.stdout)
	}
}

// An operator's dispatch with no dispatcher and no --mcp-server holds every
// declared server and approves what the instance approves, as before.
func TestDispatchMCPShare_ParentlessApprovesEveryServer(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	approveBoth(t)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	requireRecordServers(t, readRecord(t, f), []string{"s1", "s2"}, authority.LayerRootShare)
	requireLaunchedShare(t, pass, []string{"s1", "s2"}, nil)
}

// --mcp-server naming a server the workspace doesn't declare is refused
// before anything exists, and so is a name outside the pattern.
func TestDispatchMCPShare_UndeclaredServerRefused(t *testing.T) {
	for name, values := range map[string][]string{
		"undeclared":   {"s3"},
		"empty entry":  {"s1,"},
		"bad name":     {"has space"},
		"comma, then ": {"s1,s9"},
	} {
		t.Run(name, func(t *testing.T) {
			resetParentFrom(t)
			plainTerminalEnv(t)
			_, f := authorityWorkspace(t, twoServerWorkspace, "")
			dispatchMCPServers = values
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatalf("dispatch launched with --mcp-server %v\n%s", values, stderr)
			}
			if !strings.Contains(err.Error(), "--mcp-server") {
				t.Errorf("refusal %q does not name --mcp-server", err)
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
			}
		})
	}
}

// Under a dispatcher holding s1, by every route the grant cap takes, a child
// naming no server holds s1 from the dispatcher and its launch disables s2,
// and a child naming s2 is refused, naming the share.
func TestDispatchMCPShare_DispatcherCapsTheChild(t *testing.T) {
	for _, route := range levelCapRoutes {
		t.Run(route.name+"/inherits", func(t *testing.T) {
			f, pass := serverDispatcherWith(t, serverDispatcherRecord(t, []string{"s1"}), route)
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			requireRecordServers(t, readRecord(t, f), []string{"s1"}, authority.LayerDispatcher)
			requireLaunchedShare(t, *pass, []string{"s1"}, []string{"s2"})
		})
		t.Run(route.name+"/names a server outside the share", func(t *testing.T) {
			f, _ := serverDispatcherWith(t, serverDispatcherRecord(t, []string{"s1"}), route)
			dispatchMCPServers = []string{"s2"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatalf("a child named a server its dispatcher lacks and launched\n%s", stderr)
			}
			for _, want := range []string{"tool server s2 (requested by --mcp-server) is outside the dispatcher's share", "dispatch " + parentDispatchID} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not name %q", err, want)
				}
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
			}
		})
	}
}

// A dispatcher whose record holds no server gives its child none: the
// launch approves nothing and disables both.
func TestDispatchMCPShare_EmptyShareGivesNone(t *testing.T) {
	f, pass := serverDispatcherWith(t, serverDispatcherRecord(t, []string{}), levelCapRoutes[0])
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	requireRecordServers(t, readRecord(t, f), nil, authority.LayerDispatcher)
	requireLaunchedShare(t, *pass, nil, []string{"s1", "s2"})
}

// A dispatcher record from before the share recorded servers caps nothing:
// the child holds every declared server and may name either.
func TestDispatchMCPShare_PreChangeDispatcherCapsNothing(t *testing.T) {
	f, pass := serverDispatcherWith(t, serverDispatcherRecord(t, nil), levelCapRoutes[0])
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	requireRecordServers(t, readRecord(t, f), []string{"s1", "s2"}, authority.LayerDispatcher)
	requireLaunchedShare(t, *pass, []string{"s1", "s2"}, nil)
}

// narrowerCap holds only the servers both caps hold; a cap that caps no
// server leaves the other's.
func TestNarrowerCapIntersectsServers(t *testing.T) {
	cap := func(all bool, names ...string) *authority.DispatcherCap {
		return &authority.DispatcherCap{DispatchID: parentDispatchID, Level: authority.CapLevel(authority.Autonomous),
			MayDispatch: true, MCPServers: names, AllMCPServers: all}
	}
	for _, tc := range []struct {
		name              string
		anchored, session *authority.DispatcherCap
		want              []string
		all               bool
	}{
		{"both hold some", cap(false, "s1", "s2"), cap(false, "s2", "s3"), []string{"s2"}, false},
		{"disjoint", cap(false, "s1"), cap(false, "s2"), nil, false},
		{"anchored caps nothing", cap(true), cap(false, "s1"), []string{"s1"}, false},
		{"session caps nothing", cap(false, "s2"), cap(true), []string{"s2"}, false},
		{"neither caps", cap(true), cap(true), nil, true},
		{"anchored unset", cap(false), cap(false, "s1"), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := narrowerCap(tc.anchored, tc.session)
			names, all := got.HeldMCPServers()
			if !slices.Equal(names, tc.want) || all != tc.all {
				t.Errorf("held = %v (all %v), want %v (all %v)", names, all, tc.want, tc.all)
			}
		})
	}
}

// corruptStateAfterCreate makes the state of every instance the fakes
// provision unreadable once Create has written it, so the launch can't read
// which servers the instance approves.
func corruptStateAfterCreate(t *testing.T) {
	t.Helper()
	inner := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, base, namePrefix, sep string, n int) (provisionResult, error) {
		res, err := inner(ctx, root, base, namePrefix, sep, n)
		if err == nil {
			if werr := os.WriteFile(statePathOf(res.Path), []byte("{not json"), 0o644); werr != nil {
				t.Fatal(werr)
			}
		}
		return res, err
	}
}

// requireCappedUnreadableRefusal asserts a capped dispatch whose instance
// state can't be read was refused before launch, naming the state file and
// the cap, and that the rollback destroyed the instance it provisioned.
func requireCappedUnreadableRefusal(t *testing.T, f *dispatchFakes, pass []string, stderr string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("a capped dispatch with an unreadable state launched and left a withheld server approvable (passthrough %q)\n%s", pass, stderr)
	}
	for _, want := range []string{"could not read " + statePathOf(f.instancePath), "caps its tool servers"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not say %q", err, want)
		}
	}
	if f.launchCalled != 0 {
		t.Errorf("the refused dispatch launched %d times", f.launchCalled)
	}
	if f.destroyCalled != 1 || f.destroyedPath != f.instancePath {
		t.Errorf("the rollback destroyed %d instances (last %q), want the provisioned %q", f.destroyCalled, f.destroyedPath, f.instancePath)
	}
}

// A dispatch narrowed by --mcp-server whose instance state can't be read is
// refused: without the approved list its launch can't disable the servers
// the share withholds.
func TestDispatchMCPShare_UnreadableStateRefusesFlagCap(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	approveBoth(t)
	corruptStateAfterCreate(t)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	dispatchMCPServers = []string{"s1"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	requireCappedUnreadableRefusal(t, f, pass, stderr, err)
}

// A child capped by its dispatcher's share is refused the same way when its
// instance state can't be read, on every route to the dispatcher.
func TestDispatchMCPShare_UnreadableStateRefusesDispatcherCap(t *testing.T) {
	for _, route := range levelCapRoutes {
		t.Run(route.name, func(t *testing.T) {
			f, pass := serverDispatcherWith(t, serverDispatcherRecord(t, []string{"s1"}), route)
			corruptStateAfterCreate(t)
			_, stderr, err := runDispatchCmd(t, "do a thing")
			requireCappedUnreadableRefusal(t, f, *pass, stderr, err)
		})
	}
}

// An operator's dispatch with no dispatcher and no --mcp-server caps nothing,
// so an unreadable state keeps the warning and the dispatch goes on.
func TestDispatchMCPShare_UnreadableStateUncappedWarns(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	approveBoth(t)
	corruptStateAfterCreate(t)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("an uncapped dispatch with an unreadable state was refused: %v\n%s", err, stderr)
	}
	requireRecordServers(t, readRecord(t, f), []string{"s1", "s2"}, authority.LayerRootShare)
	if !strings.Contains(stderr, "could not read "+statePathOf(f.instancePath)) || f.launchCalled != 1 || f.destroyCalled != 0 {
		t.Errorf("launched %d, destroyed %d; stderr:\n%s", f.launchCalled, f.destroyCalled, stderr)
	}
}

// The late re-check compares the tool servers too. Provisioning that leaves
// the workspace declaring other servers than (2e) resolved against refuses
// the dispatch, naming [mcp.servers], instead of recording the share (2e)
// printed: a record holding a server the instance no longer declares, or a
// launch approving one the record never listed.
func TestDispatchMCPShare_RecheckRefusesChangedServers(t *testing.T) {
	for name, after := range map[string]string{
		"a server dropped": autonomousWorkspace + "\n[mcp.servers.s1]\ncommand = \"s1-mcp\"\n",
		"a server added":   twoServerWorkspace + "\n[mcp.servers.s3]\ncommand = \"s3-mcp\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			resetParentFrom(t)
			plainTerminalEnv(t)
			_, f := authorityWorkspace(t, twoServerWorkspace, "")
			approveBoth(t)
			provisionThen(t, func(root, _ string) { writeWorkspaceConfig(t, root, after) })
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatalf("dispatch launched after provisioning changed the declared servers\n%s", stderr)
			}
			for _, want := range []string{"the workspace's [mcp.servers] changed", "not the s1, s2 resolved before provisioning"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not contain %q", err, want)
				}
			}
			if f.launchCalled != 0 {
				t.Errorf("launched %d times", f.launchCalled)
			}
		})
	}
}

// The late re-check applies the dispatcher's tool-server cap itself, not
// only (2e): handed a request naming a server outside the dispatcher's
// share, it refuses, naming the share and the dispatcher.
func TestRecheckDispatchAuthority_RefusesAServerOutsideTheDispatcher(t *testing.T) {
	root, _ := authorityWorkspace(t, twoServerWorkspace, "")
	cfgPath := filepath.Join(root, config.ConfigDir, config.ConfigFile)
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	policy, _, err := config.AuthorityPolicy(loaded.Config, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := authority.Request{MCPServers: []string{"s2"}, MCPServersSet: true}
	resolved, err := authority.Resolve(policy, req)
	if err != nil {
		t.Fatal(err)
	}
	auth := &dispatchAuthority{
		request:  req,
		policy:   policy,
		resolved: resolved,
		cap: &authority.DispatcherCap{DispatchID: parentDispatchID, Level: authority.CapLevel(authority.Autonomous),
			Held: []authority.Authority{}, MCPServers: []string{"s1"}},
	}
	_, err = recheckDispatchAuthority(auth, root, cfgPath, root, nil)
	for _, want := range []string{"tool server s2 (requested by --mcp-server) is outside the dispatcher's share", "dispatch " + parentDispatchID} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to contain %q", err, want)
		}
	}
}

// --no-mcp-server asks for a share with no tool server: the record holds
// none, from the flag, and the launch approves none and disables every
// server the instance approves. Under a dispatcher it's inside any share.
func TestDispatchMCPShare_NoServer(t *testing.T) {
	t.Run("no dispatcher", func(t *testing.T) {
		resetParentFrom(t)
		plainTerminalEnv(t)
		_, f := authorityWorkspace(t, twoServerWorkspace, "")
		approveBoth(t)
		var pass []string
		captureLaunchPassthrough(f, &pass)
		dispatchNoMCPServer = true
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("dispatch: %v\n%s", err, stderr)
		}
		requireRecordServers(t, readRecord(t, f), []string{}, authority.LayerFlag)
		requireLaunchedShare(t, pass, nil, []string{"s1", "s2"})
		show := runAuthorityCmd(t, f.instancePath, "show").mustSucceed(t)
		if !strings.Contains(show.stdout, "tool servers: none from flag\n") {
			t.Errorf("niwa authority show in the child:\n%s", show.stdout)
		}
	})
	for _, route := range levelCapRoutes {
		t.Run(route.name, func(t *testing.T) {
			f, pass := serverDispatcherWith(t, serverDispatcherRecord(t, []string{"s1"}), route)
			dispatchNoMCPServer = true
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			requireRecordServers(t, readRecord(t, f), []string{}, authority.LayerFlag)
			requireLaunchedShare(t, *pass, nil, []string{"s1", "s2"})
		})
	}
}

// --no-mcp-server beside --mcp-server is a command-line mistake: refused
// before anything exists, with the usage word under --json.
func TestDispatchMCPShare_NoServerWithServerRefused(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	dispatchNoMCPServer = true
	dispatchMCPServers = []string{"s1"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("dispatch launched with --no-mcp-server and --mcp-server\n%s", stderr)
	}
	if want := "--no-mcp-server and --mcp-server can't be used together"; !strings.Contains(err.Error(), want) {
		t.Errorf("refusal %q does not contain %q", err, want)
	}
	var du *dispatchRefusal
	if !errors.As(err, &du) || du.reason != clidoc.ReasonUsage {
		t.Errorf("refusal %#v is not a usage refusal", err)
	}
	if f.provisionCalled != 0 || f.launchCalled != 0 {
		t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
	}
}
