package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A child's level is capped by its dispatcher's the way its grant is: a
// --level wider than the dispatcher's is refused before anything exists, and
// a child given no --level runs at the narrower of the workspace's level and
// the dispatcher's. These tests dispatch in a workspace whose level is
// supervised (r8aExample), under a dispatcher dispatched at strict.

// strictParentRecord is a valid v1 record for a dispatch at strict.
func strictParentRecord(t *testing.T) string {
	t.Helper()
	strict := authority.Strict
	rec, err := authority.Resolve(authority.Policy{}, authority.Request{Level: &strict})
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = parentDispatchID
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// levelCapRoute sets up how the dispatch finds its strict dispatcher, from a
// workspace at root with the dispatcher's instance at inst.
type levelCapRoute struct {
	name  string
	setup func(t *testing.T, root, inst string)
}

var levelCapRoutes = []levelCapRoute{
	{"from inside the dispatcher's instance", func(t *testing.T, _, inst string) {
		plainTerminalEnv(t)
		sub := filepath.Join(inst, "group", "repo")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		chdir(t, sub)
	}},
	{"from the workspace root as the dispatcher's mapped session", func(t *testing.T, root, inst string) {
		plainTerminalEnv(t)
		checkMapping(t, root, callerSessionID, inst, workspace.MappingOriginDispatch, parentDispatchID)
		t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	}},
	{"from the workspace root with --parent-from naming its instance", func(t *testing.T, _, inst string) {
		plainTerminalEnv(t)
		dispatchParentFrom, dispatchParentFromSet = inst, true
	}},
}

// autonomousWorkspace is r8aExample at autonomous, so every level is inside
// the ceiling and only the dispatcher can refuse one.
var autonomousWorkspace = strings.Replace(r8aExample, `level = "supervised"`, `level = "autonomous"`, 1)

// strictDispatcher is a dispatch workspace at supervised holding a strict
// dispatch's instance, reached by route.
func strictDispatcher(t *testing.T, route levelCapRoute) *dispatchFakes {
	t.Helper()
	return strictDispatcherIn(t, r8aExample, route)
}

// strictDispatcherIn is strictDispatcher with the workspace config body.
func strictDispatcherIn(t *testing.T, body string, route levelCapRoute) *dispatchFakes {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, body, "")
	inst := installedInstance(t, root, "test-ws-parent", strictParentRecord(t))
	route.setup(t, root, inst)
	return f
}

// TestDispatchLevelCap_WiderLevelRefused: --level supervised or autonomous
// under a strict dispatcher is refused before an instance is created, and
// the refusal names the requested level, the dispatcher's and its dispatch.
// The workspace is at autonomous, so the ceiling refuses neither.
func TestDispatchLevelCap_WiderLevelRefused(t *testing.T) {
	for _, route := range levelCapRoutes {
		for _, level := range []string{"supervised", "autonomous"} {
			t.Run(route.name+"/"+level, func(t *testing.T) {
				f := strictDispatcherIn(t, autonomousWorkspace, route)
				dispatchLevel, dispatchLevelSet = level, true
				_, stderr, err := runDispatchCmd(t, "do a thing")
				want := "niwa: error: --level " + level + " is wider than the dispatcher's level: the dispatcher is at strict (dispatch " + parentDispatchID + ")"
				if err == nil || err.Error() != want {
					t.Fatalf("err =\n%v\nwant\n%s\n%s", err, want, stderr)
				}
				if f.provisionCalled != 0 || f.launchCalled != 0 {
					t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
				}
			})
		}
	}
}

// TestDispatchLevelCap_SameLevelLaunches: --level strict under a strict
// dispatcher launches, and `niwa authority show` in the child reads strict.
func TestDispatchLevelCap_SameLevelLaunches(t *testing.T) {
	for _, route := range levelCapRoutes {
		t.Run(route.name, func(t *testing.T) {
			f := strictDispatcher(t, route)
			dispatchLevel, dispatchLevelSet = "strict", true
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			rec := readRecord(t, f)
			if rec.Level != authority.Strict || rec.LevelSource != authority.LayerFlag {
				t.Errorf("level %s from %s, want strict from flag", rec.Level, rec.LevelSource)
			}
			if rec.ParentDispatchID != parentDispatchID && route.name != levelCapRoutes[1].name {
				t.Errorf("parent dispatch %q, want %q", rec.ParentDispatchID, parentDispatchID)
			}
			show := runAuthorityCmd(t, f.instancePath, "show").mustSucceed(t)
			if !strings.Contains(show.stdout, "level: strict from flag\n") {
				t.Errorf("niwa authority show in the child:\n%s", show.stdout)
			}
		})
	}
}

// TestDispatchLevelCap_NoLevelTakesTheDispatchers: with no --level the child
// launches at strict, not the workspace's supervised, and its level source
// is dispatcher, which the resolution line and authority show say too.
func TestDispatchLevelCap_NoLevelTakesTheDispatchers(t *testing.T) {
	for _, route := range levelCapRoutes {
		t.Run(route.name, func(t *testing.T) {
			f := strictDispatcher(t, route)
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			if !strings.Contains(stderr, "niwa dispatch: authority level strict from dispatcher; grant none") {
				t.Errorf("resolution line missing:\n%s", stderr)
			}
			rec := readRecord(t, f)
			if rec.Level != authority.Strict || rec.LevelSource != authority.LayerDispatcher {
				t.Errorf("level %s from %s, want strict from dispatcher", rec.Level, rec.LevelSource)
			}
			if rec.LevelCeiling != authority.Supervised || rec.LevelCeilingSource != authority.LayerWorkspace {
				t.Errorf("level ceiling %s from %s, want the workspace's supervised", rec.LevelCeiling, rec.LevelCeilingSource)
			}
			if rec.RootShare != nil {
				t.Errorf("a capped child carries root_share %+v", rec.RootShare)
			}
			show := runAuthorityCmd(t, f.instancePath, "show").mustSucceed(t)
			if !strings.Contains(show.stdout, "level: strict from dispatcher\n") {
				t.Errorf("niwa authority show in the child:\n%s", show.stdout)
			}
		})
	}
}

// TestDispatchLevelCap_NarrowerWorkspaceKeepsItsSource: when the workspace's
// level is already as narrow as the dispatcher's, the child keeps the
// workspace as its level source.
func TestDispatchLevelCap_NarrowerWorkspaceKeepsItsSource(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	root, f := authorityWorkspace(t, "[authority]\nlevel = \"strict\"\n", "")
	inst := installedInstance(t, root, "test-ws-parent", strictParentRecord(t))
	chdir(t, inst)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.Level != authority.Strict || rec.LevelSource != authority.LayerWorkspace {
		t.Errorf("level %s from %s, want strict from workspace", rec.Level, rec.LevelSource)
	}
}

// TestDispatchLevelCap_ParentlessKeepsTheRootShare: an operator's dispatch
// with no dispatcher is left as main had it: the root share (with nothing
// declared, the ceilings) caps it, the workspace level applies, and a level
// is refused only past the ceiling.
func TestDispatchLevelCap_ParentlessKeepsTheRootShare(t *testing.T) {
	t.Run("no level takes the workspace's", func(t *testing.T) {
		resetParentFrom(t)
		plainTerminalEnv(t)
		_, f := authorityWorkspace(t, r8aExample, "")
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("dispatch: %v\n%s", err, stderr)
		}
		rec := readRecord(t, f)
		if rec.Level != authority.Supervised || rec.LevelSource != authority.LayerWorkspace {
			t.Errorf("level %s from %s, want supervised from workspace", rec.Level, rec.LevelSource)
		}
		if rec.RootShare == nil || rec.RootShare.AppliedBy != authority.RootAppliedDispatch || rec.RootShare.Source != authority.RootShareDefault {
			t.Errorf("root share %+v, want the default applied by dispatch", rec.RootShare)
		}
	})
	t.Run("a level up to the ceiling launches", func(t *testing.T) {
		resetParentFrom(t)
		plainTerminalEnv(t)
		_, f := authorityWorkspace(t, r8aExample, "")
		dispatchLevel, dispatchLevelSet = "supervised", true
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("dispatch: %v\n%s", err, stderr)
		}
		if rec := readRecord(t, f); rec.Level != authority.Supervised || rec.LevelSource != authority.LayerFlag {
			t.Errorf("level %s from %s, want supervised from flag", rec.Level, rec.LevelSource)
		}
	})
	t.Run("a level past the ceiling is refused by the ceiling", func(t *testing.T) {
		resetParentFrom(t)
		plainTerminalEnv(t)
		_, f := authorityWorkspace(t, r8aExample, "")
		dispatchLevel, dispatchLevelSet = "autonomous", true
		_, _, err := runDispatchCmd(t, "do a thing")
		if err == nil || !strings.Contains(err.Error(), "--level autonomous is wider than the authority level ceiling supervised from workspace") {
			t.Fatalf("err = %v, want the ceiling refusal", err)
		}
		if strings.Contains(err.Error(), "dispatcher") {
			t.Errorf("a parentless dispatch named a dispatcher: %v", err)
		}
		if f.provisionCalled != 0 {
			t.Errorf("provisioned %d times", f.provisionCalled)
		}
	})
}

// TestDispatchLevelCap_RecheckAppliesTheCap: provisioning widens the
// workspace's level after (2e). Without the dispatcher's cap at (8a) the
// level would re-resolve wider than the strict (2e) printed; with it, it
// stays strict and the child launches at strict from dispatcher.
func TestDispatchLevelCap_RecheckAppliesTheCap(t *testing.T) {
	f := strictDispatcher(t, levelCapRoutes[0])
	registerSource(t, "test-ws", "")
	provisionThen(t, func(root, _ string) {
		writeWorkspaceConfig(t, root, strings.Replace(r8aExample, `level = "supervised"`, `level = "autonomous"`, 1))
	})
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	rec := readRecord(t, f)
	if rec.Level != authority.Strict || rec.LevelSource != authority.LayerDispatcher {
		t.Errorf("level %s from %s, want strict from dispatcher", rec.Level, rec.LevelSource)
	}
	if rec.LevelCeiling != authority.Autonomous {
		t.Errorf("level ceiling %s, want the widened autonomous", rec.LevelCeiling)
	}
}

// TestRecheckDispatchAuthority_RefusesALevelWiderThanTheDispatcher: (8a)
// applies the level cap itself, not only (2e): handed a request wider than
// the dispatcher's level, the re-check refuses it, naming the dispatcher.
func TestRecheckDispatchAuthority_RefusesALevelWiderThanTheDispatcher(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	cfgPath := filepath.Join(root, config.ConfigDir, config.ConfigFile)
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	policy, _, err := config.AuthorityPolicy(loaded.Config, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	supervised := authority.Supervised
	req := authority.Request{Level: &supervised}
	resolved, err := authority.Resolve(policy, req)
	if err != nil {
		t.Fatal(err)
	}
	auth := &dispatchAuthority{
		request:  req,
		policy:   policy,
		resolved: resolved,
		cap:      &authority.DispatcherCap{DispatchID: parentDispatchID, Level: authority.CapLevel(authority.Strict), Held: []authority.Authority{}},
	}
	_, err = recheckDispatchAuthority(auth, root, cfgPath, root, nil)
	want := "--level supervised is wider than the dispatcher's level: the dispatcher is at strict (dispatch " + parentDispatchID + ")"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
}

// TestNarrowerCapKeepsTheNarrowerLevel: outside every instance, when both
// the --parent-from instance and the calling session cap the child, the
// combined cap holds the narrower of their levels, whichever names it.
func TestNarrowerCapKeepsTheNarrowerLevel(t *testing.T) {
	strict := &authority.DispatcherCap{DispatchID: showDispatchA, Held: []authority.Authority{}, Level: authority.CapLevel(authority.Strict)}
	supervised := &authority.DispatcherCap{DispatchID: showDispatchB, Held: []authority.Authority{}, Level: authority.CapLevel(authority.Supervised)}
	autonomous := &authority.DispatcherCap{DispatchID: showDispatchB, Held: []authority.Authority{}, Level: authority.CapLevel(authority.Autonomous)}
	unset := &authority.DispatcherCap{DispatchID: showDispatchA, Held: []authority.Authority{}}
	for _, tc := range []struct {
		name              string
		anchored, session *authority.DispatcherCap
	}{
		{"a strict anchor under a supervised caller", strict, supervised},
		{"a supervised anchor under a strict caller", supervised, strict},
		{"an anchor with no level under an autonomous caller", unset, autonomous},
		{"an autonomous anchor under a caller with no level", autonomous, unset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := narrowerCap(tc.anchored, tc.session)
			if got.Level == nil || *got.Level != authority.Strict || got.DispatchID != tc.session.DispatchID {
				t.Errorf("cap at %s naming %s, want strict naming the caller's %s", got.HeldLevel(), got.DispatchID, tc.session.DispatchID)
			}
		})
	}
}

// TestCapByDispatcherUnsetLevelFailsClosed: a cap built without a level,
// by any path now or later, holds the child to strict. The zero Level is
// autonomous, the widest, so a cap that read an unset level as a value
// would let the child run wider than its dispatcher.
func TestCapByDispatcherUnsetLevelFailsClosed(t *testing.T) {
	unset := &authority.DispatcherCap{DispatchID: parentDispatchID, Held: []authority.Authority{}}
	if got := unset.HeldLevel(); got != authority.Strict {
		t.Fatalf("HeldLevel of a cap with no level = %s, want strict", got)
	}
	for _, asked := range []authority.Level{authority.Autonomous, authority.Supervised} {
		t.Run("--level "+asked.String(), func(t *testing.T) {
			rec := authority.Record{Level: asked, LevelSource: authority.LayerFlag, Grant: []authority.GrantEntry{}}
			_, err := authority.CapByDispatcher(rec, authority.Request{Level: &asked}, unset)
			want := "--level " + asked.String() + " is wider than the dispatcher's level: the dispatcher is at strict (dispatch " + parentDispatchID + ")"
			if err == nil || err.Error() != want {
				t.Fatalf("err = %v, want %q", err, want)
			}
		})
	}
	t.Run("no --level", func(t *testing.T) {
		rec := authority.Record{Level: authority.Autonomous, LevelSource: authority.LayerWorkspace, Grant: []authority.GrantEntry{}}
		got, err := authority.CapByDispatcher(rec, authority.Request{}, unset)
		if err != nil {
			t.Fatal(err)
		}
		if got.Level != authority.Strict || got.LevelSource != authority.LayerDispatcher {
			t.Errorf("child at %s from %s, want strict from dispatcher", got.Level, got.LevelSource)
		}
	})
}
