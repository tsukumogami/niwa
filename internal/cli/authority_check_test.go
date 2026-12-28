package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// recordFixtureDir holds the released-record fixtures and the pinned show and
// decide output. It is made absolute once, at load, because runAuthorityCmd
// changes the working directory.
var recordFixtureDir, _ = filepath.Abs(filepath.Join("testdata", "authority-records"))

// checkMapping writes the session mapping a dispatch (origin "dispatch") or
// a hook (origin "") would write for sessionID.
func checkMapping(t *testing.T, root, sessionID, instancePath, origin, dispatchID string) {
	t.Helper()
	m := workspace.SessionMapping{SessionID: sessionID, InstancePath: instancePath, Origin: origin, DispatchID: dispatchID, Ephemeral: true}
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
}

// checkPolicy is the authority config the check fixtures' workspaces
// declare: every authority in the ceiling, and the coordinator role the
// released records name. check resolves a bound session's grant against it.
const checkPolicy = "[authority]\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n\n[authority.roles.coordinator]\nauthorities = [\"merge-pr\", \"close-issue\"]\n"

// boundWorkspace is a workspace with one instance whose record grants
// merge-pr at autonomous to showDispatchA, and showSessionA mapped to it by
// dispatch.
func boundWorkspace(t *testing.T) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	return w, inst
}

const goldenCheckBound = `{
  "schema": "niwa.authority.check/v1",
  "state": "bound",
  "binding": "mapping",
  "dispatch_id": "11111111-1111-4111-8111-111111111111",
  "session": {
    "session_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "instance": "ws-1"
  },
  "grant": [
    {
      "authority": "merge-pr",
      "sources": [
        "dispatch"
      ],
      "reason": "",
      "reason_source": "none"
    }
  ],
  "level": "autonomous",
  "level_source": "workspace",
  "grant_ceiling_source": "workspace",
  "dispatch": "allowed",
  "dispatch_source": "root-share",
  "mcp_servers": [],
  "mcp_servers_source": "root-share",
  "permission_mode_source": "unrecorded",
  "untold_changes_state": "counted",
  "untold_changes": 0,
  "points": [
    {
      "point": "merge-pr",
      "decider": "session",
      "author_exclusion": "off",
      "source": "workspace",
      "operations": [
        {
          "operation": "pr-merge",
          "decider": "session"
        }
      ]
    }
  ]
}
`

func TestCheckBoundThroughTheDispatchMapping(t *testing.T) {
	_, inst := boundWorkspace(t)
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	if r.stdout != goldenCheckBound {
		t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, goldenCheckBound)
	}
}

func TestCheckBoundWithNoPointsKeepsAnEmptyPointsList(t *testing.T) {
	_, inst := boundWorkspace(t)
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if !strings.Contains(r.stdout, `"points": []`) {
		t.Errorf("a bound answer with no --point has no empty points list:\n%s", r.stdout)
	}
}

func TestCheckPointsFollowTheLevel(t *testing.T) {
	for _, tc := range []struct {
		level              authority.Level
		decider, exclusion string
	}{
		{authority.Autonomous, "session", "off"},
		{authority.Supervised, "dispatcher", "on"},
		{authority.Strict, "person", "on"},
	} {
		t.Run(tc.level.String(), func(t *testing.T) {
			// The points asked are authorities the session holds: one it
			// lacks answers from the grant, not the level.
			w := newShowWorkspace(t, checkPolicy)
			inst := w.instance(t, "ws-1")
			writeShowRecord(t, inst, showRecord(showDispatchA, tc.level, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue))
			checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
			r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst, "--point", "merge-pr", "--point", "close-issue").mustSucceed(t)
			for _, point := range []string{"merge-pr", "close-issue"} {
				want := `"point": "` + point + `",
      "decider": "` + tc.decider + `",
      "author_exclusion": "` + tc.exclusion + `"`
				if !strings.Contains(r.stdout, want) {
					t.Errorf("no %s answer %s/%s:\n%s", point, tc.decider, tc.exclusion, r.stdout)
				}
			}
		})
	}
}

// checkSessionB is the session member of an answer about showSessionB in
// ws-1, as the not-dispatched goldens carry it.
const checkSessionB = `  "session": {
    "session_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "instance": "ws-1"
  },
`

func TestCheckNotDispatched(t *testing.T) {
	// The answer before points were answered outside bound, with only the
	// session member added: asked no --point, that is all it prints.
	const noPoints = `{
  "schema": "niwa.authority.check/v1",
  "state": "not-dispatched",
  "reason": "%s",
` + checkSessionB + `  "grant": [],
  "untold_changes_state": "unknown"
}
`
	// checkPolicy sets no level and ws-1's record is autonomous, so the
	// point comes from the built-in level, unnarrowed.
	const withPoint = `{
  "schema": "niwa.authority.check/v1",
  "state": "not-dispatched",
  "reason": "%s",
` + checkSessionB + `  "grant": [],
  "untold_changes_state": "unknown",
  "points": [
    {
      "point": "merge-pr",
      "decider": "session",
      "author_exclusion": "off",
      "source": "built-in (no dispatch record)"
    }
  ]
}
`
	for _, tc := range []struct {
		name, reason string
		setup        func(t *testing.T, w *showWorkspace, inst string)
	}{
		{"another session", authority.ReasonNoMapping, func(t *testing.T, w *showWorkspace, inst string) {}},
		{"a hook-written mapping", authority.ReasonHookMapping, func(t *testing.T, w *showWorkspace, inst string) {
			checkMapping(t, w.root, showSessionB, inst, "", showDispatchA)
		}},
		{"a niwa watch review's mapping", authority.ReasonWatchMapping, func(t *testing.T, w *showWorkspace, inst string) {
			checkMapping(t, w.root, showSessionB, inst, workspace.MappingOriginWatch, "")
		}},
		{"a mapping with another origin", authority.ReasonHookMapping, func(t *testing.T, w *showWorkspace, inst string) {
			checkMapping(t, w.root, showSessionB, inst, "developer", showDispatchA)
		}},
		{"a dispatch mapping naming another instance", authority.ReasonOtherInstance, func(t *testing.T, w *showWorkspace, inst string) {
			checkMapping(t, w.root, showSessionB, w.instance(t, "ws-2"), "dispatch", showDispatchA)
		}},
		{"a dispatch mapping naming a relative path", authority.ReasonOtherInstance, func(t *testing.T, w *showWorkspace, inst string) {
			checkMapping(t, w.root, showSessionB, "ws-1", "dispatch", showDispatchA)
		}},
		{"a dispatch mapping naming a missing path", authority.ReasonOtherInstance, func(t *testing.T, w *showWorkspace, inst string) {
			checkMapping(t, w.root, showSessionB, filepath.Join(w.root, "gone"), "dispatch", showDispatchA)
		}},
		{"a dispatch mapping naming a repo in the instance", authority.ReasonOtherInstance, func(t *testing.T, w *showWorkspace, inst string) {
			checkMapping(t, w.root, showSessionB, filepath.Join(inst, "tools", "app"), "dispatch", showDispatchA)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := boundWorkspace(t)
			tc.setup(t, w, inst)
			r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionB, "-C", inst, "--point", "merge-pr").mustSucceed(t)
			if want := strings.Replace(withPoint, "%s", tc.reason, 1); r.stdout != want {
				t.Errorf("with --point, stdout =\n%s\nwant\n%s", r.stdout, want)
			}
			r = runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionB, "-C", inst).mustSucceed(t)
			if want := strings.Replace(noPoints, "%s", tc.reason, 1); r.stdout != want {
				t.Errorf("with no --point, stdout =\n%s\nwant\n%s", r.stdout, want)
			}
		})
	}
}

func TestCheckRecordUnusable(t *testing.T) {
	const head = `{
  "schema": "niwa.authority.check/v1",
  "state": "record-unusable",
  "reason": "%s",
  "dispatch_id": "11111111-1111-4111-8111-111111111111",
  "session": {
    "session_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "instance": "ws-1"
  },
`
	// Asked no --point, the answer has the session and whether niwa knows the
	// untold changes, and no points.
	const noPoints = head + `  "grant": [],
  "untold_changes_state": "unknown"
}
`
	// Every point is person with author exclusion on, read from no policy.
	const withPoints = head + `  "grant": [],
  "untold_changes_state": "unknown",
  "points": [
    {
      "point": "merge-pr",
      "decider": "person",
      "author_exclusion": "on",
      "source": "record-unusable"
    },
    {
      "point": "teardown",
      "decider": "person",
      "author_exclusion": "on",
      "source": "record-unusable"
    }
  ]
}
`
	for _, tc := range []struct {
		name, reason string
		setup        func(t *testing.T, inst string)
	}{
		{"record deleted", authority.ReasonRecordMissing, func(t *testing.T, inst string) {
			removeRecord(t, inst)
		}},
		{"record not JSON", authority.ReasonRecordMalformed, func(t *testing.T, inst string) {
			writeRawRecord(t, inst, "{not json")
		}},
		{"record a symlink", authority.ReasonRecordMalformed, func(t *testing.T, inst string) {
			// Both copies, the root copy the check decides from among them.
			for _, path := range []string{workspace.AuthorityRecordPath(inst), workspace.AuthorityCopyPath(filepath.Dir(inst), showDispatchA)} {
				target := path + ".elsewhere"
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"record for another dispatch", authority.ReasonRecordOtherDispatch, func(t *testing.T, inst string) {
			writeRecordOver(t, inst, showRecord(showDispatchB, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst := boundWorkspace(t)
			tc.setup(t, inst)
			r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst, "--point", "merge-pr", "--point", "teardown").mustSucceed(t)
			if want := strings.Replace(withPoints, "%s", tc.reason, 1); r.stdout != want {
				t.Errorf("with --point, stdout =\n%s\nwant\n%s", r.stdout, want)
			}
			r = runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
			if want := strings.Replace(noPoints, "%s", tc.reason, 1); r.stdout != want {
				t.Errorf("with no --point, stdout =\n%s\nwant\n%s", r.stdout, want)
			}
		})
	}
}

func TestCheckLaterRecordVersionBindsHoldingNothing(t *testing.T) {
	_, inst := boundWorkspace(t)
	writeRawRecord(t, inst, `{"schema": "niwa.authority.record/v2", "dispatch_id": "`+showDispatchA+`"}`)
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	for _, want := range []string{`"state": "bound"`, `"grant": []`, `"level": "strict"`, `"decider": "person"`} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("no %s:\n%s", want, r.stdout)
		}
	}
}

func TestCheckFromARepoOrAWorktreeAnswersAsFromTheRoot(t *testing.T) {
	_, inst := boundWorkspace(t)
	worktree := filepath.Join(inst, ".niwa", "worktrees", "app-1234")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{showSessionA, showSessionB} {
		want := runAuthorityCmd(t, inst, "check", "--json", "--session", sid, "-C", inst, "--point", "merge-pr").mustSucceed(t).stdout
		for _, dir := range []string{filepath.Join(inst, "tools", "app", "pkg"), worktree} {
			got := runAuthorityCmd(t, dir, "check", "--json", "--session", sid, "-C", dir, "--point", "merge-pr").mustSucceed(t).stdout
			if got != want {
				t.Errorf("-C %s for %s printed\n%s\nfrom the root\n%s", dir, sid, got, want)
			}
		}
	}
}

func TestCheckRefusesABadAnchorOrSession(t *testing.T) {
	w, inst := boundWorkspace(t)
	outside := t.TempDir()
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"relative -C", []string{"--session", showSessionA, "-C", "ws-1"}, 1},
		{"empty -C", []string{"--session", showSessionA, "-C", ""}, 1},
		{"missing -C directory", []string{"--session", showSessionA, "-C", filepath.Join(w.root, "nope")}, 1},
		{"-C in no instance", []string{"--session", showSessionA, "-C", outside}, 1},
		{"-C the workspace root", []string{"--session", showSessionA, "-C", w.root}, 1},
		{"uppercase session id", []string{"--session", strings.ToUpper(showSessionA), "-C", inst}, 1},
		{"session id not a UUID", []string{"--session", "../../etc", "-C", inst}, 1},
		{"no --session", []string{"-C", inst}, 2},
		{"no -C", []string{"--session", showSessionA}, 2},
		{"bad point", []string{"--session", showSessionA, "-C", inst, "--point", "Merge PR"}, 2},
		{"positional argument", []string{"merge-pr", "--session", showSessionA, "-C", inst}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runAuthorityCmd(t, inst, append([]string{"check", "--json"}, tc.args...)...).mustFail(t, tc.code)
		})
	}
}

func TestCheckRefusesAnUnreadableMapping(t *testing.T) {
	w, inst := boundWorkspace(t)
	writeShowFile(t, filepath.Join(w.root, ".niwa", "sessions", showSessionB+".json"), "{broken", 0o600)
	runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionB, "-C", inst).mustFail(t, 1)
}

func TestCheckPlainText(t *testing.T) {
	_, inst := boundWorkspace(t)
	r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	boundHead := "session: bound to dispatch " + showDispatchA + " (mapping)\n" +
		"grant: merge-pr (dispatch)\n" +
		"reason merge-pr: not given (none)\n" +
		"level: autonomous from workspace\n" +
		"dispatch: allowed from root-share\n" +
		"tool servers: none from root-share\n" +
		"permission mode: unknown from unrecorded\n"
	want := boundHead + "point merge-pr: decider session, author exclusion off (workspace)\n"
	if r.stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, want)
	}
	// Asked no --point, the plain answer has no point line in any state, and
	// the session member is JSON only.
	r = runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if r.stdout != boundHead {
		t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, boundHead)
	}

	r = runAuthorityCmd(t, inst, "check", "--session", showSessionB, "-C", inst).mustSucceed(t)
	if want := "session: not dispatched (no-mapping)\ngrant: none\n"; r.stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, want)
	}
	r = runAuthorityCmd(t, inst, "check", "--session", showSessionB, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	if want := "session: not dispatched (no-mapping)\ngrant: none\n" +
		"point merge-pr: decider session, author exclusion off (built-in (no dispatch record))\n"; r.stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, want)
	}

	writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace))
	r = runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if !hasLine(r.stdout, "grant: none") {
		t.Errorf("a bound session with no grant has no \"grant: none\" line:\n%s", r.stdout)
	}

	removeRecord(t, inst)
	r = runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if want := "session: dispatched, record unusable (record-missing)\ngrant: none\nuntold changes: unknown\n"; r.stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, want)
	}
	r = runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "teardown").mustSucceed(t)
	if want := "session: dispatched, record unusable (record-missing)\ngrant: none\nuntold changes: unknown\n" +
		"point teardown: decider person, author exclusion on (record-unusable)\n"; r.stdout != want {
		t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, want)
	}
}

// The plain answer has a line for changes the session hasn't been told about
// only when there are some, or when niwa doesn't know.
func TestCheckPlainTextOfUntoldChanges(t *testing.T) {
	_, inst := boundWorkspace(t)
	plain := func() string {
		return runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t).stdout
	}
	rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR)
	for _, add := range []authority.Authority{authority.CloseIssue, authority.CutRelease} {
		if _, err := authority.Apply(&rec, authority.ChangeRequest{Add: []authority.Authority{add}}, time.Now(), authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal}); err != nil {
			t.Fatal(err)
		}
	}
	rec.Change.Noticed = 2
	writeShowRecord(t, inst, rec)
	told := plain()
	if strings.Contains(told, "untold") {
		t.Errorf("once told, stdout =\n%s", told)
	}
	rec.Change.Noticed = 0
	writeShowRecord(t, inst, rec)
	if got := plain(); got != told+"untold changes: 2\n" {
		t.Errorf("with two untold, stdout =\n%s\nand once told\n%s", got, told)
	}
	writeRawRecord(t, inst, `{"schema": "niwa.authority.record/v2", "dispatch_id": "`+showDispatchA+`"}`)
	if got := plain(); !hasLine(got, "untold changes: unknown") {
		t.Errorf("of a later niwa's record, stdout =\n%s", got)
	}
}

// checkPoints runs check --json with points and returns the document's
// points, failing the test on any other outcome.
func checkPoints(t *testing.T, inst, sessionID string, points ...string) (authority.CheckState, []authority.CheckPoint) {
	t.Helper()
	args := []string{"check", "--json", "--session", sessionID, "-C", inst}
	for _, p := range points {
		args = append(args, "--point", p)
	}
	r := runAuthorityCmd(t, inst, args...).mustSucceed(t)
	var doc struct {
		State   authority.CheckState    `json:"state"`
		Session *authority.CheckSession `json:"session"`
		Points  []authority.CheckPoint  `json:"points"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("check printed no document: %v\n%s", err, r.stdout)
	}
	if want := (authority.CheckSession{SessionID: sessionID, Instance: filepath.Base(inst)}); doc.Session == nil || *doc.Session != want {
		t.Errorf("session = %+v, want %+v", doc.Session, want)
	}
	if len(doc.Points) != len(points) {
		t.Fatalf("%d points for %d asked:\n%s", len(doc.Points), len(points), r.stdout)
	}
	return doc.State, doc.Points
}

// levelPolicy is checkPolicy with the workspace's level set to level.
func levelPolicy(level authority.Level) string {
	return strings.Replace(checkPolicy, "[authority]\n", "[authority]\nlevel = \""+level.String()+"\"\n", 1)
}

// TestCheckNotDispatchedFollowsTheWorkspaceLevel is the not-dispatched table:
// with no instance record, each point resolves from the workspace's level as
// decide does with no record, and a dispatcher decider reads as person.
func TestCheckNotDispatchedFollowsTheWorkspaceLevel(t *testing.T) {
	for _, tc := range []struct {
		level                      authority.Level
		decider, exclusion, source string
	}{
		{authority.Autonomous, "session", "off", "workspace (no dispatch record)"},
		{authority.Supervised, "person", "on", "workspace (no dispatch record) (no dispatcher)"},
		{authority.Strict, "person", "on", "workspace (no dispatch record)"},
	} {
		t.Run(tc.level.String(), func(t *testing.T) {
			w := newShowWorkspace(t, levelPolicy(tc.level))
			inst := w.instance(t, "ws-1")
			state, points := checkPoints(t, inst, showSessionB, "merge-pr", "close-issue", "teardown")
			if state != authority.StateNotDispatched {
				t.Fatalf("state = %s", state)
			}
			for _, p := range points {
				if p.Decider != tc.decider || p.AuthorExclusion != tc.exclusion || p.Source != tc.source {
					t.Errorf("%s = %s/%s from %q, want %s/%s from %q", p.Point, p.Decider, p.AuthorExclusion, p.Source, tc.decider, tc.exclusion, tc.source)
				}
			}
		})
	}
}

// TestCheckNotDispatchedNarrowsToTheInstanceRecord: a session started by hand
// in a dispatched instance gets the narrower of the no-flag level and that
// instance's record, and strict when the record exists but can't be read.
func TestCheckNotDispatchedNarrowsToTheInstanceRecord(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		workspace                  authority.Level
		record                     func(t *testing.T, inst string)
		decider, exclusion, source string
	}{
		{"a stricter record narrows", authority.Autonomous, func(t *testing.T, inst string) {
			writeShowRecord(t, inst, showRecord(showDispatchA, authority.Supervised, authority.LayerFlag))
		}, "person", "on", "flag (instance record) (no dispatcher)"},
		{"a strict record narrows", authority.Supervised, func(t *testing.T, inst string) {
			writeShowRecord(t, inst, showRecord(showDispatchA, authority.Strict, authority.LayerFlag))
		}, "person", "on", "flag (instance record)"},
		{"a wider record does not widen", authority.Strict, func(t *testing.T, inst string) {
			writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerFlag, authority.MergePR))
		}, "person", "on", "workspace (no dispatch record)"},
		{"an equal record leaves the no-record source", authority.Autonomous, func(t *testing.T, inst string) {
			writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerFlag))
		}, "session", "off", "workspace (no dispatch record)"},
		{"an unreadable record narrows to strict", authority.Autonomous, func(t *testing.T, inst string) {
			writeRawRecord(t, inst, "{not json")
		}, "person", "on", "record-unusable (instance record)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newShowWorkspace(t, levelPolicy(tc.workspace))
			inst := w.instance(t, "ws-1")
			tc.record(t, inst)
			_, points := checkPoints(t, inst, showSessionB, "merge-pr", "teardown")
			for _, p := range points {
				if p.Decider != tc.decider || p.AuthorExclusion != tc.exclusion || p.Source != tc.source {
					t.Errorf("%s = %s/%s from %q, want %s/%s from %q", p.Point, p.Decider, p.AuthorExclusion, p.Source, tc.decider, tc.exclusion, tc.source)
				}
			}
		})
	}
}

// deciderRank orders deciders from widest to narrowest.
var deciderRank = map[string]int{"session": 0, "dispatcher": 1, "person": 2}

// TestCheckNotDispatchedIsNeverWiderThanDecide holds a non-bound point to
// `niwa authority decide -C <instance>` for the same directory, at every
// workspace level, with no record and with each record level.
func TestCheckNotDispatchedIsNeverWiderThanDecide(t *testing.T) {
	levels := []authority.Level{authority.Autonomous, authority.Supervised, authority.Strict}
	for _, wsLevel := range levels {
		for _, recLevel := range append([]authority.Level{authority.Level(-1)}, levels...) {
			name := wsLevel.String() + "/no-record"
			if recLevel >= 0 {
				name = wsLevel.String() + "/record-" + recLevel.String()
			}
			t.Run(name, func(t *testing.T) {
				w := newShowWorkspace(t, levelPolicy(wsLevel))
				inst := w.instance(t, "ws-1")
				if recLevel >= 0 {
					writeShowRecord(t, inst, showRecord(showDispatchA, recLevel, authority.LayerFlag))
				}
				_, points := checkPoints(t, inst, showSessionB, "merge-pr", "teardown")
				for _, p := range points {
					r := runAuthorityCmd(t, inst, "decide", p.Point, "--json", "-C", inst).mustSucceed(t)
					var d decideDoc
					if err := json.Unmarshal([]byte(r.stdout), &d); err != nil {
						t.Fatalf("decide printed no document: %v\n%s", err, r.stdout)
					}
					if deciderRank[p.Decider] < deciderRank[d.Decider] {
						t.Errorf("%s: check decider %s is wider than decide's %s", p.Point, p.Decider, d.Decider)
					}
					if p.AuthorExclusion == "off" && d.AuthorExclusion == "on" {
						t.Errorf("%s: check drops the author exclusion decide keeps", p.Point)
					}
					if p.Decider == "dispatcher" {
						t.Errorf("%s: a not-dispatched answer says dispatcher", p.Point)
					}
				}
			})
		}
	}
}

// TestCheckAnswersTeardownLikeAnyPoint: teardown is a conventional point
// name, answered through the same path as merge-pr in every state.
func TestCheckAnswersTeardownLikeAnyPoint(t *testing.T) {
	for _, tc := range []struct {
		name    string
		session string
		setup   func(t *testing.T, inst string)
		state   authority.CheckState
	}{
		{"bound", showSessionA, func(t *testing.T, inst string) {}, authority.StateBound},
		{"not-dispatched", showSessionB, func(t *testing.T, inst string) {}, authority.StateNotDispatched},
		{"record-unusable", showSessionA, func(t *testing.T, inst string) {
			writeRawRecord(t, inst, "{not json")
		}, authority.StateRecordUnusable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst := boundWorkspace(t)
			tc.setup(t, inst)
			state, points := checkPoints(t, inst, tc.session, "merge-pr", "teardown")
			if state != tc.state {
				t.Fatalf("state = %s, want %s", state, tc.state)
			}
			merge, teardown := points[0], points[1]
			teardown.Point = merge.Point
			if teardown != merge {
				t.Errorf("teardown answered %+v, merge-pr %+v", points[1], merge)
			}
		})
	}
}

// TestCheckNotDispatchedPointsNeedThePolicy: a not-dispatched session asked a
// --point fails the lookup when the policy can't be loaded, as decide does;
// asked none, it reads no policy and answers.
func TestCheckNotDispatchedPointsNeedThePolicy(t *testing.T) {
	w := newShowWorkspace(t, "\n[authority]\nlevel = \"lenient\"\n")
	inst := w.instance(t, "ws-1")
	runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionB, "-C", inst).mustSucceed(t)
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionB, "-C", inst, "--point", "merge-pr").mustFail(t, 1)
	if r.stdout != "" {
		t.Errorf("a failed lookup printed %q", r.stdout)
	}
}

func TestCheckNamesTheParentDispatch(t *testing.T) {
	w := newShowWorkspace(t, "")
	inst := w.instance(t, "ws-1")
	rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR)
	rec.ParentDispatchID, rec.ParentDispatchSource = showDispatchB, authority.ParentSourceCwd
	writeShowRecord(t, inst, rec)
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)

	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if want := "\"parent\": {\n    \"dispatch_id\": \"" + showDispatchB + "\"\n  },"; !strings.Contains(r.stdout, want) {
		t.Errorf("no parent without an instance, want %s:\n%s", want, r.stdout)
	}

	entry := lineage.Entry{
		DispatchID:     showDispatchB,
		Instance:       "ws-coordinator",
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-10-23T10:00:00Z",
		ParentSession:  lineage.Link{Source: lineage.SourceNone},
		ParentDispatch: lineage.Link{Source: lineage.SourceNone},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}
	if err := workspace.CreateLineageEntry(w.root, entry); err != nil {
		t.Fatal(err)
	}
	r = runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if want := "\"parent\": {\n    \"dispatch_id\": \"" + showDispatchB + "\",\n    \"instance\": \"ws-coordinator\"\n  },"; !strings.Contains(r.stdout, want) {
		t.Errorf("no parent with its instance, want %s:\n%s", want, r.stdout)
	}
}

const (
	// parentSession is the dispatching session the parent tests' records name.
	parentSession = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	// parentName is a name of the shape dispatch forwards.
	parentName = "coordinator-1a2b3c4d"
)

// parentWorkspace is boundWorkspace with a record naming parentSession as the
// dispatching session and parentDispatch (which may be empty, for a root
// dispatcher) as its dispatch.
func parentWorkspace(t *testing.T, level authority.Level, parentDispatch string) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, recordWithParent(level, parentDispatch))
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	return w, inst
}

func recordWithParent(level authority.Level, parentDispatch string) authority.Record {
	rec := showRecord(showDispatchA, level, authority.LayerWorkspace, authority.MergePR)
	rec.ParentSessionID = parentSession
	if parentDispatch != "" {
		rec.ParentDispatchID, rec.ParentDispatchSource = parentDispatch, authority.ParentSourceCwd
	}
	return rec
}

// dispatcherMapping writes the session mapping keyed by parentSession.
func dispatcherMapping(t *testing.T, root, origin, dispatchID, name string, accepts bool) {
	t.Helper()
	m := workspace.SessionMapping{SessionID: parentSession, InstancePath: filepath.Join(root, "ws-coordinator"), Origin: origin,
		DispatchID: dispatchID, SessionName: name, AcceptsSessionMessages: accepts, Ephemeral: true}
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
}

// checkParentJSON runs check --json for showSessionA and returns its parent
// member as raw JSON, "" when there is none.
func checkParentJSON(t *testing.T, inst string) string {
	t.Helper()
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	var doc struct {
		State  authority.CheckState `json:"state"`
		Parent json.RawMessage      `json:"parent"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("check printed no document: %v\n%s", err, r.stdout)
	}
	if doc.State != authority.StateBound {
		t.Fatalf("state = %s, want bound:\n%s", doc.State, r.stdout)
	}
	if doc.Parent == nil {
		return ""
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, doc.Parent); err != nil {
		t.Fatal(err)
	}
	return compact.String()
}

// TestCheckNamesARootDispatcher: a record naming a dispatching session and no
// dispatch (a root dispatcher) gets a parent with the session id alone, and
// never a name, even beside a dispatch-written mapping for that session.
func TestCheckNamesARootDispatcher(t *testing.T) {
	w, inst := parentWorkspace(t, authority.Autonomous, "")
	want := `{"session_id":"` + parentSession + `"}`
	if got := checkParentJSON(t, inst); got != want {
		t.Errorf("parent = %s, want %s", got, want)
	}
	dispatcherMapping(t, w.root, workspace.MappingOriginDispatch, showDispatchB, parentName, true)
	if got := checkParentJSON(t, inst); got != want {
		t.Errorf("a root dispatcher's parent = %s, want %s", got, want)
	}
	r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if !hasLine(r.stdout, "dispatcher: session "+parentSession+" (no source, not observed)") {
		t.Errorf("no dispatcher line naming the session id:\n%s", r.stdout)
	}
}

// TestCheckNamesTheDispatcherSession: the dispatcher's own dispatch-written
// mapping, for the dispatch the record names, gives the parent its name and
// its message flag, false included.
func TestCheckNamesTheDispatcherSession(t *testing.T) {
	for _, accepts := range []bool{true, false} {
		t.Run(fmt.Sprint(accepts), func(t *testing.T) {
			w, inst := parentWorkspace(t, authority.Autonomous, showDispatchB)
			entry := lineage.Entry{
				DispatchID:     showDispatchB,
				Instance:       "ws-coordinator",
				Agent:          "claude",
				Origin:         lineage.OriginDispatch,
				WrittenAt:      "2026-10-23T10:00:00Z",
				ParentSession:  lineage.Link{Source: lineage.SourceNone},
				ParentDispatch: lineage.Link{Source: lineage.SourceNone},
				Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
			}
			if err := workspace.CreateLineageEntry(w.root, entry); err != nil {
				t.Fatal(err)
			}
			dispatcherMapping(t, w.root, workspace.MappingOriginDispatch, showDispatchB, parentName, accepts)
			want := fmt.Sprintf(`{"dispatch_id":"%s","instance":"ws-coordinator","session_id":"%s","session_name":"%s","accepts_session_messages":%t}`,
				showDispatchB, parentSession, parentName, accepts)
			if got := checkParentJSON(t, inst); got != want {
				t.Errorf("parent = %s\nwant     %s", got, want)
			}
			r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
			want = "session: bound to dispatch " + showDispatchA + " (mapping)\n" +
				"grant: merge-pr (dispatch)\n" +
				"reason merge-pr: not given (none)\n" +
				"level: autonomous from workspace\n" +
				"dispatch: allowed from root-share\n" +
				"tool servers: none from root-share\n" +
				"permission mode: unknown from unrecorded\n" +
				"dispatcher: session " + parentName + " (no source, not observed)\n"
			if r.stdout != want {
				t.Errorf("stdout =\n%s\nwant\n%s", r.stdout, want)
			}
		})
	}
}

// TestCheckDispatcherNameGuards: each way the mapping keyed by the parent
// session id can fail to be the dispatcher's own drops the name and the flag,
// keeps the ids, and never fails the lookup.
func TestCheckDispatcherNameGuards(t *testing.T) {
	sessionPath := func(root string) string { return filepath.Join(root, ".niwa", "sessions", parentSession+".json") }
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root string)
	}{
		{"no mapping", func(t *testing.T, root string) {}},
		{"a hook's mapping", func(t *testing.T, root string) {
			dispatcherMapping(t, root, "hook", showDispatchB, parentName, true)
		}},
		{"a mapping with no origin", func(t *testing.T, root string) {
			dispatcherMapping(t, root, "", showDispatchB, parentName, true)
		}},
		{"another dispatch's mapping", func(t *testing.T, root string) {
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchA, parentName, true)
		}},
		{"a mapping with no dispatch id", func(t *testing.T, root string) {
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, "", parentName, true)
		}},
		{"no name", func(t *testing.T, root string) {
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchB, "", true)
		}},
		{"an upper-case name", func(t *testing.T, root string) {
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchB, "Coordinator-1a2b3c4d", true)
		}},
		{"a name with no suffix", func(t *testing.T, root string) {
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchB, "coordinator", true)
		}},
		{"a name with a control character", func(t *testing.T, root string) {
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchB, "coord\x1b[2Jinator-1a2b3c4d", true)
		}},
		{"a file naming another session", func(t *testing.T, root string) {
			writeShowFile(t, sessionPath(root), `{"session_id":"`+showSessionB+`","instance_path":"/x","origin":"dispatch","dispatch_id":"`+
				showDispatchB+`","session_name":"`+parentName+`","accepts_session_messages":true}`, 0o600)
		}},
		{"an unreadable mapping", func(t *testing.T, root string) {
			writeShowFile(t, sessionPath(root), "{broken", 0o600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := parentWorkspace(t, authority.Autonomous, showDispatchB)
			tc.setup(t, w.root)
			want := `{"dispatch_id":"` + showDispatchB + `","session_id":"` + parentSession + `"}`
			if got := checkParentJSON(t, inst); got != want {
				t.Errorf("parent = %s\nwant     %s", got, want)
			}
			r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
			if !hasLine(r.stdout, "dispatcher: session "+parentSession+" (no source, not observed)") {
				t.Errorf("the dispatcher line doesn't fall back to the session id:\n%s", r.stdout)
			}
		})
	}
}

// boundEntry writes the lineage entry of the bound dispatch, showDispatchA,
// with the given parent links.
func boundEntry(t *testing.T, root string, session, dispatch lineage.Link) {
	t.Helper()
	entry := lineage.Entry{
		DispatchID:     showDispatchA,
		Instance:       "ws-1",
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-10-23T10:05:00Z",
		ParentSession:  session,
		ParentDispatch: dispatch,
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone},
	}
	if err := workspace.CreateLineageEntry(root, entry); err != nil {
		t.Fatal(err)
	}
}

// TestCheckParentCarriesTheLinkSources: each id in the parent comes from the
// bound dispatch's lineage entry with the source its link recorded, a link
// with no id adds no member, and the record's own parent ids and its
// cwd/anchor/none source never reach the parent while the entry reads.
func TestCheckParentCarriesTheLinkSources(t *testing.T) {
	none := lineage.Link{Source: lineage.SourceNone}
	for _, tc := range []struct {
		name string
		// recDispatch is the record's parent dispatch id, its source cwd; the
		// record's parent session is recSession.
		recDispatch, recSession string
		session, dispatch       lineage.Link
		want                    string
	}{
		{"observed", showDispatchB, parentSession,
			lineage.Link{ID: parentSession, Source: lineage.SourceObserved}, lineage.Link{ID: showDispatchB, Source: lineage.SourceObserved},
			`{"dispatch_id":"` + showDispatchB + `","dispatch_source":"observed","session_id":"` + parentSession + `","session_source":"observed"}`},
		{"handed session, none dispatch", "", parentSession,
			lineage.Link{ID: parentSession, Source: lineage.SourceHanded}, none,
			`{"session_id":"` + parentSession + `","session_source":"handed"}`},
		{"unverified session", showDispatchB, parentSession,
			lineage.Link{ID: parentSession, Source: lineage.SourceUnverified, MappedSessionID: showSessionB}, lineage.Link{ID: showDispatchB, Source: lineage.SourceObserved},
			`{"dispatch_id":"` + showDispatchB + `","dispatch_source":"observed","session_id":"` + parentSession + `","session_source":"unverified"}`},
		{"a mapped dispatch the record doesn't link", "", parentSession,
			lineage.Link{ID: parentSession, Source: lineage.SourceHanded}, lineage.Link{ID: showDispatchB, Source: lineage.SourceMapped},
			`{"dispatch_id":"` + showDispatchB + `","dispatch_source":"mapped","session_id":"` + parentSession + `","session_source":"handed"}`},
		{"a key-bound root caller's keyed links", "", parentSession,
			lineage.Link{ID: parentSession, Source: lineage.SourceKeyed}, lineage.Link{ID: showDispatchB, Source: lineage.SourceKeyed},
			`{"dispatch_id":"` + showDispatchB + `","dispatch_source":"keyed","session_id":"` + parentSession + `","session_source":"keyed"}`},
		{"a stripped session adds nothing beside its dispatch", showDispatchB, "",
			lineage.Link{Source: lineage.SourceStripped}, lineage.Link{ID: showDispatchB, Source: lineage.SourceObserved},
			`{"dispatch_id":"` + showDispatchB + `","dispatch_source":"observed"}`},
		{"a stripped session and no dispatch keeps the source alone", "", "",
			lineage.Link{Source: lineage.SourceStripped}, none, `{"session_source":"stripped"}`},
		{"a stripped session never takes the record's ids", showDispatchB, parentSession,
			lineage.Link{Source: lineage.SourceStripped}, none, `{"session_source":"stripped"}`},
		{"none links are no parent", "", "", none, none, ``},
		{"none links never take the record's ids", showDispatchB, parentSession, none, none, ``},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newShowWorkspace(t, checkPolicy)
			inst := w.instance(t, "ws-1")
			rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR)
			rec.ParentSessionID = tc.recSession
			if tc.recDispatch != "" {
				rec.ParentDispatchID, rec.ParentDispatchSource = tc.recDispatch, authority.ParentSourceCwd
			}
			writeShowRecord(t, inst, rec)
			checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
			boundEntry(t, w.root, tc.session, tc.dispatch)
			got := checkParentJSON(t, inst)
			if got != tc.want {
				t.Errorf("parent = %s\nwant     %s", got, tc.want)
			}
			for _, recordWord := range []string{`"cwd"`, `"anchor"`} {
				if strings.Contains(got, recordWord) {
					t.Errorf("the parent carries the record's source %s: %s", recordWord, got)
				}
			}
		})
	}
}

// TestCheckParentWithNoEntryHasNoSource: with no readable lineage entry for
// the bound dispatch the ids are the record's and carry no source, which the
// plain answer prints as not observed.
func TestCheckParentWithNoEntryHasNoSource(t *testing.T) {
	w, inst := parentWorkspace(t, authority.Autonomous, showDispatchB)
	want := `{"dispatch_id":"` + showDispatchB + `","session_id":"` + parentSession + `"}`
	if got := checkParentJSON(t, inst); got != want {
		t.Errorf("parent = %s\nwant     %s", got, want)
	}
	writeShowFile(t, filepath.Join(workspace.LineageDir(w.root), showDispatchA+".json"), "{broken", 0o600)
	if got := checkParentJSON(t, inst); got != want {
		t.Errorf("with an unreadable entry, parent = %s\nwant     %s", got, want)
	}
	r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if !hasLine(r.stdout, "dispatcher: session "+parentSession+" (no source, not observed)") {
		t.Errorf("no dispatcher line reading the absent source as not observed:\n%s", r.stdout)
	}
}

// TestCheckParentNamesTheLinkedDispatcher: the name check follows the ids the
// parent carries, so a mapped dispatch the record doesn't link still gets its
// dispatcher's name, and the plain line names the session's source.
func TestCheckParentNamesTheLinkedDispatcher(t *testing.T) {
	w, inst := parentWorkspace(t, authority.Autonomous, "")
	boundEntry(t, w.root, lineage.Link{ID: parentSession, Source: lineage.SourceHanded}, lineage.Link{ID: showDispatchB, Source: lineage.SourceMapped})
	dispatcherMapping(t, w.root, workspace.MappingOriginDispatch, showDispatchB, parentName, true)
	want := `{"dispatch_id":"` + showDispatchB + `","dispatch_source":"mapped","session_id":"` + parentSession +
		`","session_source":"handed","session_name":"` + parentName + `","accepts_session_messages":true}`
	if got := checkParentJSON(t, inst); got != want {
		t.Errorf("parent = %s\nwant     %s", got, want)
	}
	r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if !hasLine(r.stdout, "dispatcher: session "+parentName+" (handed, not observed)") {
		t.Errorf("no dispatcher line with the session's source:\n%s", r.stdout)
	}
}

// gateReading is what a gate on the binding takes from an answer, as the
// reference gate's reader takes it: the state, and for a bound answer the
// level, the held authorities and each point's decider and author exclusion,
// each from niwa's vocabularies. It ignores every other member.
func gateReading(t *testing.T, out string) string {
	t.Helper()
	var doc struct {
		Schema string `json:"schema"`
		State  string `json:"state"`
		Level  string `json:"level"`
		Grant  []struct {
			Authority string `json:"authority"`
		} `json:"grant"`
		Points []authority.CheckPoint `json:"points"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Schema != authority.CheckSchemaV1 {
		t.Fatalf("not a check document (%v):\n%s", err, out)
	}
	oneof := func(v string, set ...string) bool { return slices.Contains(set, v) }
	if !oneof(doc.State, "bound", "record-unusable", "not-dispatched") || doc.State != "bound" {
		t.Fatalf("state %q", doc.State)
	}
	if !oneof(doc.Level, "autonomous", "supervised", "strict") {
		t.Fatalf("level %q", doc.Level)
	}
	parts := []string{doc.State, doc.Level}
	for _, g := range doc.Grant {
		if !oneof(g.Authority, "merge-pr", "close-issue", "cut-release") {
			t.Fatalf("authority %q", g.Authority)
		}
		parts = append(parts, g.Authority)
	}
	for _, p := range doc.Points {
		if !oneof(p.Decider, "session", "dispatcher", "person") || !oneof(p.AuthorExclusion, "on", "off") {
			t.Fatalf("point %+v", p)
		}
		parts = append(parts, p.Point+":"+p.Decider+":"+p.AuthorExclusion)
	}
	return strings.Join(parts, " ")
}

// TestCheckDeliveryFactsNeverWiden holds the delivery facts to what they are:
// routing facts, never permits. At every level, and for every parent shape
// (none, a root dispatcher, a dispatcher with no usable mapping, a named one
// accepting messages and one not, and links whose lineage entry marks them
// observed, handed, mapped, unverified or stripped), the answer differs from
// the same record's with no parent only by the parent member and the
// dispatcher line, and a gate-shaped reader reads the same verdict from each.
// A link's source is reported and never changes the state, the grant, the
// level or any point.
func TestCheckDeliveryFactsNeverWiden(t *testing.T) {
	shapes := []struct {
		name           string
		parentDispatch string
		mapping        func(t *testing.T, root string)
	}{
		{"observed links", showDispatchB, func(t *testing.T, root string) {
			boundEntry(t, root, lineage.Link{ID: parentSession, Source: lineage.SourceObserved}, lineage.Link{ID: showDispatchB, Source: lineage.SourceObserved})
		}},
		{"handed session", "", func(t *testing.T, root string) {
			boundEntry(t, root, lineage.Link{ID: parentSession, Source: lineage.SourceHanded}, lineage.Link{Source: lineage.SourceNone})
		}},
		{"mapped dispatch, named", "", func(t *testing.T, root string) {
			boundEntry(t, root, lineage.Link{ID: parentSession, Source: lineage.SourceHanded}, lineage.Link{ID: showDispatchB, Source: lineage.SourceMapped})
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchB, parentName, true)
		}},
		{"unverified session", showDispatchB, func(t *testing.T, root string) {
			boundEntry(t, root, lineage.Link{ID: parentSession, Source: lineage.SourceUnverified, MappedSessionID: showSessionB},
				lineage.Link{ID: showDispatchB, Source: lineage.SourceObserved})
		}},
		{"keyed session and dispatch, named", "", func(t *testing.T, root string) {
			boundEntry(t, root, lineage.Link{ID: parentSession, Source: lineage.SourceKeyed}, lineage.Link{ID: showDispatchB, Source: lineage.SourceKeyed})
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchB, parentName, true)
		}},
		{"stripped session", showDispatchB, func(t *testing.T, root string) {
			boundEntry(t, root, lineage.Link{Source: lineage.SourceStripped}, lineage.Link{ID: showDispatchB, Source: lineage.SourceObserved})
		}},
		{"root dispatcher", "", func(t *testing.T, root string) {}},
		{"no usable mapping", showDispatchB, func(t *testing.T, root string) {
			dispatcherMapping(t, root, "hook", showDispatchB, parentName, true)
		}},
		{"named, accepting", showDispatchB, func(t *testing.T, root string) {
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchB, parentName, true)
		}},
		{"named, not accepting", showDispatchB, func(t *testing.T, root string) {
			dispatcherMapping(t, root, workspace.MappingOriginDispatch, showDispatchB, parentName, false)
		}},
	}
	args := func(inst string, asJSON bool) []string {
		a := []string{"check", "--session", showSessionA, "-C", inst, "--point", "merge-pr", "--point", "close-issue", "--point", "teardown"}
		if asJSON {
			a = append(a, "--json")
		}
		return a
	}
	for _, level := range []authority.Level{authority.Autonomous, authority.Supervised, authority.Strict} {
		for _, shape := range shapes {
			t.Run(level.String()+"/"+shape.name, func(t *testing.T) {
				w, inst := parentWorkspace(t, level, shape.parentDispatch)
				shape.mapping(t, w.root)
				withJSON := runAuthorityCmd(t, inst, args(inst, true)...).mustSucceed(t).stdout
				withText := runAuthorityCmd(t, inst, args(inst, false)...).mustSucceed(t).stdout

				// The same record with no parent, in a workspace with no
				// lineage entry, so nothing links a parent at all.
				bare := newShowWorkspace(t, checkPolicy)
				bareInst := bare.instance(t, "ws-1")
				writeShowRecord(t, bareInst, showRecord(showDispatchA, level, authority.LayerWorkspace, authority.MergePR))
				checkMapping(t, bare.root, showSessionA, bareInst, "dispatch", showDispatchA)
				noneJSON := runAuthorityCmd(t, bareInst, args(bareInst, true)...).mustSucceed(t).stdout
				noneText := runAuthorityCmd(t, bareInst, args(bareInst, false)...).mustSucceed(t).stdout

				var with, none map[string]any
				if err := json.Unmarshal([]byte(withJSON), &with); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(noneJSON), &none); err != nil {
					t.Fatal(err)
				}
				if _, ok := with["parent"]; !ok {
					t.Fatalf("no parent:\n%s", withJSON)
				}
				if _, ok := none["parent"]; ok {
					t.Fatalf("a parent with none recorded:\n%s", noneJSON)
				}
				delete(with, "parent")
				if !reflect.DeepEqual(with, none) {
					t.Errorf("the parent changed more than itself:\n%s\nwithout it:\n%s", withJSON, noneJSON)
				}
				if a, b := gateReading(t, withJSON), gateReading(t, noneJSON); a != b {
					t.Errorf("a gate reads %q with the parent, %q without", a, b)
				}
				var kept []string
				for _, line := range strings.SplitAfter(withText, "\n") {
					if !strings.HasPrefix(line, "dispatcher: ") {
						kept = append(kept, line)
					}
				}
				if strings.Join(kept, "") != noneText || withText == noneText {
					t.Errorf("text with the parent:\n%s\nwithout:\n%s", withText, noneText)
				}
			})
		}
	}
}

// TestCheckReadsReleasedRecords reads the records niwa 0.36.0 and 0.37.0
// wrote (the same v1 layout, before the advisory fields) through check, with
// the grant each recorded.
func TestCheckReadsReleasedRecords(t *testing.T) {
	for _, tc := range []struct {
		version, dispatchID, grantText string
	}{
		{"v0.36.0", "36363636-0360-4036-8036-363636363636", "grant: merge-pr (dispatch)"},
		{"v0.37.0", "37373737-0370-4037-8037-373737373737", "grant: merge-pr (role coordinator), close-issue (dispatch, role coordinator)"},
		{"v0.38.0", "38383838-0380-4038-8038-383838383838", "grant: merge-pr (role coordinator), close-issue (dispatch, role coordinator)"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			w := newShowWorkspace(t, checkPolicy)
			inst := w.instance(t, "ws-1")
			body, err := os.ReadFile(filepath.Join(recordFixtureDir, tc.version+".json"))
			if err != nil {
				t.Fatal(err)
			}
			writeRawRecord(t, inst, string(body))
			checkMapping(t, w.root, showSessionA, inst, "dispatch", tc.dispatchID)
			r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
			if !hasLine(r.stdout, "session: bound to dispatch "+tc.dispatchID+" (mapping)") || !hasLine(r.stdout, tc.grantText) {
				t.Errorf("the %s record read through check as\n%s\nwant %q", tc.version, r.stdout, tc.grantText)
			}
		})
	}
}

// TestShowAndDecideOutputIsPinned holds show, show --json and decide to the
// bytes they printed before check existed, for the released records and a
// later-version one.
func TestShowAndDecideOutputIsPinned(t *testing.T) {
	update := os.Getenv("NIWA_UPDATE_AUTHORITY_GOLDEN") == "1"
	records := map[string]string{
		"v0.36.0": "",
		"v0.37.0": "",
		"v2":      `{"schema": "niwa.authority.record/v2", "dispatch_id": "` + showDispatchA + `"}`,
	}
	for name, raw := range records {
		t.Run(name, func(t *testing.T) {
			w := newShowWorkspace(t, "")
			inst := w.instance(t, "ws-1")
			if raw == "" {
				body, err := os.ReadFile(filepath.Join(recordFixtureDir, name+".json"))
				if err != nil {
					t.Fatal(err)
				}
				raw = string(body)
			}
			writeRawRecord(t, inst, raw)
			for _, run := range []struct {
				golden string
				args   []string
			}{
				{"show.txt", []string{"show"}},
				{"show.json", []string{"show", "--json"}},
				{"decide.txt", []string{"decide", "merge-pr"}},
			} {
				got := runAuthorityCmd(t, inst, run.args...).mustSucceed(t).stdout
				path := filepath.Join(recordFixtureDir, "golden", name+"."+run.golden)
				if update {
					writeShowFile(t, path, got, 0o644)
					continue
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("%v (set NIWA_UPDATE_AUTHORITY_GOLDEN=1 to write it)", err)
				}
				if got != string(want) {
					t.Errorf("%v printed\n%s\nwant\n%s", run.args, got, want)
				}
			}
		})
	}
}

func TestCheckWritesNothing(t *testing.T) {
	w, inst := boundWorkspace(t)
	before := treeState(t, w.root)
	runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionB, "-C", inst).mustSucceed(t)
	if after := treeState(t, w.root); !reflect.DeepEqual(after, before) {
		t.Errorf("check changed the workspace:\nbefore %v\nafter  %v", before, after)
	}
}

func TestCheckGivesUpUnderTheWatchdog(t *testing.T) {
	_, inst := boundWorkspace(t)
	// Ordered against the stalled goroutine as show's watchdog test is. Once
	// released, check's work answers record-unusable and goes on to load the
	// policy, so the cleanup must wait for it before the workspace goes.
	work := trackWatchdogWork(t)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	// The bound session's answer is read from the root copy, so that is the
	// read that stalls.
	prev := authcheck.ReadCopy
	authcheck.ReadCopy = func(string, string) (authority.Record, bool, error) {
		signalEntered(entered)
		<-release
		return authority.Record{}, false, errors.New("released")
	}
	t.Cleanup(func() {
		<-entered
		close(release)
		work.wait()
		authcheck.ReadCopy = prev
	})
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustFail(t, 1)
	if !strings.Contains(r.stderr, "gave up after") {
		t.Errorf("stderr = %q", r.stderr)
	}
}

// TestCheckAndShowReportTheLaunchPermissionMode pins that a bound session's
// answer carries the permission mode its worker was launched with, read from
// the dispatch's launch record, and that a record a tool can't trust gives
// no mode rather than the agent's default.
func TestCheckAndShowReportTheLaunchPermissionMode(t *testing.T) {
	for _, tc := range []struct {
		name         string
		rec          *workspace.LaunchRecord
		mode, source string
		line         string
	}{
		{"bypass", &workspace.LaunchRecord{Agent: "claude", PermissionMode: "bypassPermissions"},
			"bypassPermissions", "launch-record", "permission mode: bypassPermissions from launch-record"},
		{"auto", &workspace.LaunchRecord{Agent: "claude", PermissionMode: "auto"},
			"auto", "launch-record", "permission mode: auto from launch-record"},
		{"dontAsk", &workspace.LaunchRecord{Agent: "claude", PermissionMode: "dontAsk"},
			"dontAsk", "launch-record", "permission mode: dontAsk from launch-record"},
		{"no mode passed", &workspace.LaunchRecord{Agent: "claude"},
			"", "launch-record", "permission mode: none from launch-record"},
		{"mode the agent doesn't take", &workspace.LaunchRecord{Agent: "claude", PermissionMode: "everything"},
			"", "unrecorded", "permission mode: unknown from unrecorded"},
		{"no launch record", nil,
			"", "unrecorded", "permission mode: unknown from unrecorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := boundWorkspace(t)
			if tc.rec != nil {
				tc.rec.DispatchID = showDispatchA
				tc.rec.SessionID = showSessionA
				tc.rec.InstanceName = "ws-1"
				if err := workspace.WriteLaunchRecord(w.root, *tc.rec); err != nil {
					t.Fatal(err)
				}
			}
			r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
			var doc map[string]any
			if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
				t.Fatalf("%v\n%s", err, r.stdout)
			}
			wantMode := tc.mode
			if wantMode == "" && tc.source == "launch-record" {
				wantMode = "none"
			}
			if got, ok := doc["permission_mode"]; wantMode == "" && ok {
				t.Errorf("permission_mode = %v, want it left out", got)
			} else if wantMode != "" && got != wantMode {
				t.Errorf("permission_mode = %v, want %q", got, wantMode)
			}
			if doc["permission_mode_source"] != tc.source {
				t.Errorf("permission_mode_source = %v, want %q", doc["permission_mode_source"], tc.source)
			}
			r = runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
			if !hasLine(r.stdout, tc.line) {
				t.Errorf("check printed\n%s\nwant the line %q", r.stdout, tc.line)
			}
			r = runAuthorityCmd(t, inst, "show").mustSucceed(t)
			if !hasLine(r.stdout, tc.line) {
				t.Errorf("show printed\n%s\nwant the line %q", r.stdout, tc.line)
			}
		})
	}
}

// liveLevelWorkspace is a workspace whose instance ws-1 holds a record for
// showDispatchA at level from source granting merge-pr and close-issue, with
// showSessionA mapped to it by dispatch, and the three policy layers: the
// workspace's [authority] level (wsLevel, "" for none), the overlay's (""
// for no overlay) and the machine config's body ("" for none).
func liveLevelWorkspace(t *testing.T, level authority.Level, source authority.Layer, wsLevel, overlayLevel, machine string) (*showWorkspace, string) {
	t.Helper()
	body := checkPolicy
	if wsLevel != "" {
		body = strings.Replace(checkPolicy, "[authority]\n", "[authority]\nlevel = \""+wsLevel+"\"\n", 1)
	}
	w := newShowWorkspace(t, body)
	if overlayLevel != "" {
		if err := workspace.SaveState(w.root, &workspace.InstanceState{OverlayURL: authorityOverlayURL}); err != nil {
			t.Fatal(err)
		}
		dir, err := config.OverlayDir(authorityOverlayURL)
		if err != nil {
			t.Fatal(err)
		}
		writeShowFile(t, filepath.Join(dir, "workspace-overlay.toml"), "[authority]\nlevel = \""+overlayLevel+"\"\n", 0o644)
	}
	if machine != "" {
		path, err := config.GlobalConfigPath()
		if err != nil {
			t.Fatal(err)
		}
		writeHostConfig(t, path, machine)
	}
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchA, level, source, authority.MergePR, authority.CloseIssue))
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	return w, inst
}

// machineLevel is a machine config body setting [global] authority_level.
func machineLevel(level string) string {
	return "[global]\nauthority_level = \"" + level + "\"\n"
}

// TestCheckFollowsTheLiveLevel: a bound session answers at the stricter of
// its record's level and the current effective level ceiling, naming the
// layer that narrowed it, machine over overlay over workspace on a tie; a
// raised level changes nothing.
func TestCheckFollowsTheLiveLevel(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		level                authority.Level
		source               authority.Layer
		ws, overlay, machine string
		wantLevel, wantPoint string
	}{
		{"machine strict", authority.Autonomous, authority.LayerWorkspace, "", "", machineLevel("strict"),
			"level: strict from machine", "point merge-pr: decider person, author exclusion on (machine)"},
		{"overlay strict", authority.Autonomous, authority.LayerFlag, "", "strict", "",
			"level: strict from overlay", "point merge-pr: decider person, author exclusion on (overlay)"},
		{"workspace supervised", authority.Autonomous, authority.LayerFlag, "supervised", "", "",
			"level: supervised from workspace", "point merge-pr: decider dispatcher, author exclusion on (workspace)"},
		{"machine ties the workspace", authority.Autonomous, authority.LayerFlag, "strict", "", machineLevel("strict"),
			"level: strict from machine", "point merge-pr: decider person, author exclusion on (machine)"},
		{"overlay ties the workspace", authority.Autonomous, authority.LayerFlag, "strict", "strict", "",
			"level: strict from overlay", "point merge-pr: decider person, author exclusion on (overlay)"},
		{"raising the machine changes nothing", authority.Supervised, authority.LayerFlag, "", "", machineLevel("autonomous"),
			"level: supervised from flag", "point merge-pr: decider dispatcher, author exclusion on (flag)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst := liveLevelWorkspace(t, tc.level, tc.source, tc.ws, tc.overlay, tc.machine)
			r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
			if !hasLine(r.stdout, tc.wantLevel) || !hasLine(r.stdout, tc.wantPoint) {
				t.Errorf("a lowered configured level does not reach the running session: check printed\n%s\nwant lines %q and %q", r.stdout, tc.wantLevel, tc.wantPoint)
			}
		})
	}
}

// TestCheckUnnarrowedIsUnchanged: when no layer narrows the record's level,
// the check prints exactly what it prints with no machine config at all.
func TestCheckUnnarrowedIsUnchanged(t *testing.T) {
	args := func(inst string) []string {
		return []string{"check", "--json", "--session", showSessionA, "-C", inst, "--point", "merge-pr", "--point", "release", "--point", "teardown"}
	}
	_, inst := liveLevelWorkspace(t, authority.Supervised, authority.LayerWorkspace, "", "", "")
	want := runAuthorityCmd(t, inst, args(inst)...).mustSucceed(t).stdout
	for _, machine := range []string{machineLevel("autonomous"), machineLevel("supervised")} {
		_, inst := liveLevelWorkspace(t, authority.Supervised, authority.LayerWorkspace, "", "", machine)
		if got := runAuthorityCmd(t, inst, args(inst)...).mustSucceed(t).stdout; got != want {
			t.Errorf("machine %q changed the answer:\n%s\nwant\n%s", machine, got, want)
		}
	}
}

// TestCheckFailsOnABrokenMachineConfig: a machine config that can't be
// parsed, or sets an unknown level, fails the check, while show and decide
// still print the session's record.
func TestCheckFailsOnABrokenMachineConfig(t *testing.T) {
	for _, machine := range []string{"[global\nauthority_level = \"strict\"\n", machineLevel("lenient")} {
		_, inst := liveLevelWorkspace(t, authority.Autonomous, authority.LayerWorkspace, "", "", machine)
		runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustFail(t, 1)
		if r := runAuthorityCmd(t, inst, "show", "--json").mustSucceed(t); dispatchIDOf(t, r.stdout) != showDispatchA {
			t.Errorf("show printed\n%s", r.stdout)
		}
		runAuthorityCmd(t, inst, "decide", "merge-own-pr").mustSucceed(t)
	}
}
