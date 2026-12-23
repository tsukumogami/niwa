package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// rootShareWorkspace declares a root share narrower than the ceiling: the
// ceiling holds every authority at autonomous, the root share close-issue at
// supervised.
const rootShareWorkspace = `[authority]
level = "autonomous"
ceiling = ["merge-pr", "close-issue", "cut-release"]

[authority.roles.coordinator]
authorities = ["merge-pr", "close-issue"]

[authority.roles.closer]
authorities = ["close-issue"]

[authority.root]
level = "supervised"
grant = ["close-issue"]
`

// A parentless dispatch in a workspace whose root share is narrower than the
// ceiling holds the root share's level, not the ceiling's, and records that
// the root share applied. A Codex worker gets the same record.
func TestDispatchRootShare_ParentlessHoldsDeclaredRootShare(t *testing.T) {
	records := map[string]string{}
	for _, harness := range []string{"claude", "codex"} {
		t.Run(harness, func(t *testing.T) {
			_, f := authorityWorkspace(t, rootShareWorkspace, "")
			dispatchHarness = harness
			dispatchRoles = []string{"closer"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			if !strings.Contains(stderr, "niwa dispatch: authority level supervised from root-share; grant close-issue (role closer)") {
				t.Errorf("resolution line missing:\n%s", stderr)
			}
			rec := readRecord(t, f)
			if rec.Level != authority.Supervised || rec.LevelSource != authority.LayerRootShare {
				t.Errorf("level %s from %s, want supervised from root-share", rec.Level, rec.LevelSource)
			}
			if rec.LevelCeiling != authority.Autonomous {
				t.Errorf("level ceiling %s", rec.LevelCeiling)
			}
			want := &authority.RootShareDoc{AppliedBy: "dispatch", Source: "workspace", Level: "supervised", Grant: []string{"close-issue"}}
			if !reflect.DeepEqual(rec.RootShare, want) {
				t.Errorf("root share %+v, want %+v", rec.RootShare, want)
			}
			records[harness] = withoutDispatchID(recordBytes(t, f))
		})
	}
	if records["claude"] != records["codex"] {
		t.Errorf("records differ by agent:\nclaude %s\ncodex  %s", records["claude"], records["codex"])
	}
}

// A parentless dispatch asking for more than the root share is refused
// before anything is provisioned, for a Claude and a Codex worker alike.
func TestDispatchRootShare_ParentlessRefusesWiderThanRootShare(t *testing.T) {
	for _, harness := range []string{"claude", "codex"} {
		for _, tc := range []struct {
			name  string
			flags func()
			want  string
		}{
			{"role", func() { dispatchRoles = []string{"coordinator"} },
				"niwa: error: authority merge-pr (requested by role coordinator) is outside the workspace's root share ([authority.root]) grant: close-issue; a dispatch with no dispatcher starts from the root share"},
			{"level", func() { dispatchLevel, dispatchLevelSet = "autonomous", true },
				"niwa: error: --level autonomous is wider than the workspace's root share ([authority.root]) level supervised; a dispatch with no dispatcher starts from the root share"},
		} {
			t.Run(harness+"/"+tc.name, func(t *testing.T) {
				_, f := authorityWorkspace(t, rootShareWorkspace, "")
				dispatchHarness = harness
				tc.flags()
				_, _, err := runDispatchCmd(t, "do a thing")
				if err == nil || err.Error() != tc.want {
					t.Fatalf("err =\n%v\nwant\n%s", err, tc.want)
				}
				if f.provisionCalled != 0 || f.launchCalled != 0 {
					t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
				}
			})
		}
	}
}

// With no [authority.root], a parentless dispatch resolves as before (the
// ceiling level with its own source, any grant inside the ceiling), and the
// record names the default root share.
func TestDispatchRootShare_ParentlessDefaultRootShare(t *testing.T) {
	for _, harness := range []string{"claude", "codex"} {
		t.Run(harness, func(t *testing.T) {
			_, f := authorityWorkspace(t, r8aExample, "")
			dispatchHarness = harness
			dispatchRoles = []string{"coordinator"}
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			rec := readRecord(t, f)
			if rec.Level != authority.Supervised || rec.LevelSource != authority.LayerWorkspace || len(rec.Grant) != 3 {
				t.Errorf("level %s from %s, grant %v", rec.Level, rec.LevelSource, rec.Grant)
			}
			if rec.RootShare == nil || rec.RootShare.Source != authority.RootShareDefault || rec.RootShare.AppliedBy != authority.RootAppliedDispatch {
				t.Errorf("root share %+v, want the default applied by dispatch", rec.RootShare)
			}
			show := runAuthorityCmd(t, f.instancePath, "show").mustSucceed(t)
			if !strings.Contains(show.stdout, "root share: default root share applied by dispatch (level supervised, grant merge-pr, close-issue, cut-release)\n") {
				t.Errorf("niwa authority show:\n%s", show.stdout)
			}
		})
	}
}

// A child dispatched from an instance with a record is capped by its
// dispatcher, not the root share, and its record carries no root_share, so
// a reader can tell it from a root dispatch.
func TestDispatchRootShare_ChildCarriesNoRootShare(t *testing.T) {
	root, f := authorityWorkspace(t, rootShareWorkspace, "")
	parent := installedInstance(t, root, "test-ws-parent", parentRecord(t))
	chdir(t, parent)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	rec := readRecord(t, f)
	if rec.RootShare != nil {
		t.Errorf("a child's record carries root_share %+v", rec.RootShare)
	}
	if rec.LevelSource == authority.LayerRootShare {
		t.Errorf("a child's level came from the root share")
	}
}
