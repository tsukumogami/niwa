package authority

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func checkTestRecord() Record {
	return Record{
		Schema:             SchemaV1,
		Present:            true,
		DispatchID:         "3c803591-4c01-486f-a927-f96ec399d6a7",
		Level:              Autonomous,
		LevelSource:        LayerWorkspace,
		GrantCeilingSource: LayerWorkspace,
		MayDispatch:        true,
		DispatchSource:     LayerDispatcher,
		MCPServers:         []string{"s1"},
		MCPServersSource:   LayerDispatcher,
		Grant: []GrantEntry{
			{Authority: MergePR, Sources: []Source{RoleSource("coordinator")}},
			{Authority: CloseIssue, Sources: []Source{SourceDispatch, RoleSource("coordinator")}},
		},
	}
}

// TestCheckDocKeys pins which keys each state's document carries, in order.
func TestCheckDocKeys(t *testing.T) {
	parent := &CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b", Instance: "ws+coordinator-1a2b3c4d"}
	for _, tc := range []struct {
		name string
		doc  CheckDoc
		keys []string
	}{
		{"bound", CheckBound(BindingMapping, checkTestRecord(), parent, LaunchPermission{Found: true, Mode: "bypassPermissions"}, []string{"merge-pr"}),
			[]string{"schema", "state", "binding", "dispatch_id", "parent", "grant", "level", "level_source", "grant_ceiling_source", "dispatch", "dispatch_source", "mcp_servers", "mcp_servers_source", "permission_mode", "permission_mode_source", "points"}},
		{"bound, no parent, no points, no launch record", CheckBound(BindingMapping, checkTestRecord(), nil, LaunchPermission{}, nil),
			[]string{"schema", "state", "binding", "dispatch_id", "grant", "level", "level_source", "grant_ceiling_source", "dispatch", "dispatch_source", "mcp_servers", "mcp_servers_source", "permission_mode_source", "points"}},
		{"bound, with session", withSession(CheckBound(BindingMapping, checkTestRecord(), parent, LaunchPermission{Found: true}, []string{"merge-pr"})),
			[]string{"schema", "state", "binding", "dispatch_id", "session", "parent", "grant", "level", "level_source", "grant_ceiling_source", "dispatch", "dispatch_source", "mcp_servers", "mcp_servers_source", "permission_mode", "permission_mode_source", "points"}},
		{"record-unusable", CheckRecordUnusable("3c803591-4c01-486f-a927-f96ec399d6a7", ReasonRecordMissing, nil),
			[]string{"schema", "state", "reason", "dispatch_id", "grant"}},
		{"record-unusable, with session and points", withSession(CheckRecordUnusable("3c803591-4c01-486f-a927-f96ec399d6a7", ReasonRecordMissing, []string{"merge-pr"})),
			[]string{"schema", "state", "reason", "dispatch_id", "session", "grant", "points"}},
		{"not-dispatched", CheckNotDispatched(ReasonNoMapping, nil),
			[]string{"schema", "state", "reason", "grant"}},
		{"not-dispatched, with session and points", withSession(CheckNotDispatched(ReasonNoMapping, []CheckPoint{{Point: "merge-pr", Decider: "session", AuthorExclusion: "off", Source: "built-in (no dispatch record)"}})),
			[]string{"schema", "state", "reason", "session", "grant", "points"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := tc.doc.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(bytes.NewReader(b))
			var keys []string
			if _, err := dec.Token(); err != nil {
				t.Fatal(err)
			}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					t.Fatal(err)
				}
				keys = append(keys, k.(string))
				var skip json.RawMessage
				if err := dec.Decode(&skip); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(keys, tc.keys) {
				t.Errorf("keys = %v\nwant   %v\n%s", keys, tc.keys, b)
			}
		})
	}
}

func TestCheckBoundGrantAndText(t *testing.T) {
	d := CheckBound(BindingMapping, checkTestRecord(), nil, LaunchPermission{}, []string{"merge-pr"})
	want := []checkGrantDoc{
		{Authority: "merge-pr", Sources: []string{"role:coordinator"}, ReasonSource: "none"},
		{Authority: "close-issue", Sources: []string{"dispatch", "role:coordinator"}, ReasonSource: "none"},
	}
	if !reflect.DeepEqual(d.Grant, want) {
		t.Errorf("grant = %+v, want %+v", d.Grant, want)
	}
	text := "session: bound to dispatch 3c803591-4c01-486f-a927-f96ec399d6a7 (mapping)\n" +
		"grant: merge-pr (role coordinator), close-issue (dispatch, role coordinator)\n" +
		"reason merge-pr: not given (none)\n" +
		"reason close-issue: not given (none)\n" +
		"level: autonomous from workspace\n" +
		"dispatch: allowed from dispatcher\n" +
		"tool servers: s1 from dispatcher\n" +
		"permission mode: unknown from unrecorded\n" +
		"point merge-pr: decider session, author exclusion off (workspace)\n"
	if got := d.Text(); got != text {
		t.Errorf("text =\n%s\nwant\n%s", got, text)
	}
	if got := d.Points[0].Source; got != "workspace" {
		t.Errorf("bound point source = %q, want the level's source", got)
	}
}

// withSession sets the session member a CLI answer carries in every state.
func withSession(d CheckDoc) CheckDoc {
	d.Session = &CheckSession{SessionID: "5b1e0c9a-2d7f-4e3a-9c41-7a0e8f6d2b13", Instance: "ws+worker-7c1d9e2a"}
	return d
}

func TestCheckRecordUnusablePointsArePersonOn(t *testing.T) {
	d := CheckRecordUnusable("3c803591-4c01-486f-a927-f96ec399d6a7", ReasonRecordMissing, []string{"merge-pr", "teardown"})
	want := []CheckPoint{
		{Point: "merge-pr", Decider: "person", AuthorExclusion: "on", Source: SourceRecordUnusable},
		{Point: "teardown", Decider: "person", AuthorExclusion: "on", Source: SourceRecordUnusable},
	}
	if !reflect.DeepEqual(d.Points, want) {
		t.Errorf("points = %+v\nwant %+v", d.Points, want)
	}
}

// TestCheckTextPointLines pins the plain output in each non-bound state: a
// point line per point after the grant line, and nothing new without points.
func TestCheckTextPointLines(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  CheckDoc
		want string
	}{
		{"not-dispatched, no points", withSession(CheckNotDispatched(ReasonNoMapping, nil)),
			"session: not dispatched (no-mapping)\ngrant: none\n"},
		{"record-unusable, no points", withSession(CheckRecordUnusable("3c803591-4c01-486f-a927-f96ec399d6a7", ReasonRecordMissing, nil)),
			"session: dispatched, record unusable (record-missing)\ngrant: none\n"},
		{"not-dispatched", CheckNotDispatched(ReasonNoMapping, []CheckPoint{{Point: "merge-pr", Decider: "person", AuthorExclusion: "on", Source: "workspace (no dispatch record) (no dispatcher)"}}),
			"session: not dispatched (no-mapping)\ngrant: none\n" +
				"point merge-pr: decider person, author exclusion on (workspace (no dispatch record) (no dispatcher))\n"},
		{"record-unusable", CheckRecordUnusable("3c803591-4c01-486f-a927-f96ec399d6a7", ReasonRecordMissing, []string{"teardown"}),
			"session: dispatched, record unusable (record-missing)\ngrant: none\n" +
				"point teardown: decider person, author exclusion on (record-unusable)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.doc.Text(); got != tc.want {
				t.Errorf("text =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

// TestCheckParentKeys pins which members a parent carries for each shape the
// CLI builds, in order: a member is left out when its fact is unknown, and the
// name and the message flag come together or not at all.
func TestCheckParentKeys(t *testing.T) {
	no, yes := false, true
	for _, tc := range []struct {
		name   string
		parent CheckParent
		want   string
	}{
		{"dispatched, no lineage entry", CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b"},
			`{"dispatch_id":"9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b"}`},
		{"dispatched, with instance", CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b", Instance: "ws+coordinator-1a2b3c4d"},
			`{"dispatch_id":"9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b","instance":"ws+coordinator-1a2b3c4d"}`},
		{"root dispatcher", CheckParent{SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40"},
			`{"session_id":"e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40"}`},
		{"dispatched, named, not accepting", CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b", Instance: "ws+coordinator-1a2b3c4d",
			SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40", SessionName: "plugin_coordinator-1a2b3c4d", AcceptsSessionMessages: &no},
			`{"dispatch_id":"9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b","instance":"ws+coordinator-1a2b3c4d","session_id":"e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40","session_name":"plugin_coordinator-1a2b3c4d","accepts_session_messages":false}`},
		{"dispatched, named, accepting", CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b",
			SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40", SessionName: "plugin_coordinator-1a2b3c4d", AcceptsSessionMessages: &yes},
			`{"dispatch_id":"9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b","session_id":"e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40","session_name":"plugin_coordinator-1a2b3c4d","accepts_session_messages":true}`},
		{"stripped session link, no ids", CheckParent{SessionSource: "stripped"},
			`{"session_source":"stripped"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.parent)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tc.want {
				t.Errorf("parent =\n%s\nwant\n%s", b, tc.want)
			}
		})
	}
}

// TestCheckTextDispatcherLine pins the bound answer's dispatcher line: after
// the level line, naming the seat's session name, else its session id, else
// its dispatch id, and absent with no parent.
func TestCheckTextDispatcherLine(t *testing.T) {
	head := "session: bound to dispatch 3c803591-4c01-486f-a927-f96ec399d6a7 (mapping)\n" +
		"grant: merge-pr (role coordinator), close-issue (dispatch, role coordinator)\n" +
		"reason merge-pr: not given (none)\n" +
		"reason close-issue: not given (none)\n" +
		"level: autonomous from workspace\n" +
		"dispatch: allowed from dispatcher\n" +
		"tool servers: s1 from dispatcher\n" +
		"permission mode: unknown from unrecorded\n"
	point := "point merge-pr: decider session, author exclusion off (workspace)\n"
	yes := true
	for _, tc := range []struct {
		name   string
		parent *CheckParent
		line   string
	}{
		{"no parent", nil, ""},
		{"dispatch id only, no source", &CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b", Instance: "ws+coordinator-1a2b3c4d"},
			"dispatcher: dispatch 9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b (no source, not observed)\n"},
		{"dispatch id, mapped", &CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b", DispatchSource: "mapped"},
			"dispatcher: dispatch 9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b (mapped, not observed)\n"},
		{"session id over dispatch id, observed", &CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b", DispatchSource: "observed",
			SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40", SessionSource: "observed"},
			"dispatcher: session e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40 (observed)\n"},
		{"the session's source, not the dispatch's", &CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b", DispatchSource: "observed",
			SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40", SessionSource: "unverified"},
			"dispatcher: session e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40 (unverified, not observed)\n"},
		{"root dispatcher, handed", &CheckParent{SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40", SessionSource: "handed"},
			"dispatcher: session e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40 (handed, not observed)\n"},
		{"an unknown source", &CheckParent{SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40", SessionSource: "keyed"},
			"dispatcher: session e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40 (keyed, not observed)\n"},
		{"a source outside the name pattern", &CheckParent{SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40", SessionSource: "Obs\x1b[2J"},
			"dispatcher: session e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40 (unknown, not observed)\n"},
		{"session name over both", &CheckParent{DispatchID: "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b", SessionID: "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40",
			SessionSource: "observed", SessionName: "plugin_coordinator-1a2b3c4d", AcceptsSessionMessages: &yes},
			"dispatcher: session plugin_coordinator-1a2b3c4d (observed)\n"},
		{"an empty parent prints nothing", &CheckParent{}, ""},
		{"a stripped link alone prints nothing", &CheckParent{SessionSource: "stripped"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := CheckBound(BindingMapping, checkTestRecord(), tc.parent, LaunchPermission{}, []string{"merge-pr"})
			if got, want := d.Text(), head+tc.line+point; got != want {
				t.Errorf("text =\n%s\nwant\n%s", got, want)
			}
		})
	}
	// A non-bound answer never carries a parent, so it never prints the line.
	for _, d := range []CheckDoc{CheckNotDispatched(ReasonNoMapping, nil), CheckRecordUnusable("3c803591-4c01-486f-a927-f96ec399d6a7", ReasonRecordMissing, nil)} {
		if strings.Contains(d.Text(), "dispatcher:") {
			t.Errorf("%s printed a dispatcher line:\n%s", d.State, d.Text())
		}
	}
}

func TestCheckNotBoundHoldsNothing(t *testing.T) {
	asked := []CheckPoint{{Point: "merge-pr", Decider: "session", AuthorExclusion: "off", Source: "built-in (no dispatch record)"}}
	for _, d := range []CheckDoc{
		CheckNotDispatched(ReasonHookMapping, nil),
		CheckNotDispatched(ReasonHookMapping, asked),
		CheckRecordUnusable("3c803591-4c01-486f-a927-f96ec399d6a7", ReasonRecordMalformed, nil),
		CheckRecordUnusable("3c803591-4c01-486f-a927-f96ec399d6a7", ReasonRecordMalformed, []string{"merge-pr"}),
	} {
		b, err := d.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if g, ok := m["grant"].([]any); !ok || len(g) != 0 {
			t.Errorf("%s: grant = %v, want []", d.State, m["grant"])
		}
		if m["schema"] != CheckSchemaV1 {
			t.Errorf("%s: schema = %v", d.State, m["schema"])
		}
	}
}

// TestCheckBoundPermissionMode pins the permission mode a bound answer
// reports for each launch record case, in the document and the plain text.
func TestCheckBoundPermissionMode(t *testing.T) {
	for _, tc := range []struct {
		name         string
		perm         LaunchPermission
		mode, source string
		line         string
	}{
		{"recorded mode", LaunchPermission{Found: true, Mode: "bypassPermissions"}, "bypassPermissions", "launch-record", "permission mode: bypassPermissions from launch-record"},
		{"launch passed none", LaunchPermission{Found: true}, "none", "launch-record", "permission mode: none from launch-record"},
		{"no launch record", LaunchPermission{}, "", "unrecorded", "permission mode: unknown from unrecorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := CheckBound(BindingMapping, checkTestRecord(), nil, tc.perm, nil)
			b, err := d.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			got, present := m["permission_mode"]
			if tc.mode == "" {
				if present {
					t.Errorf("permission_mode = %v, want it left out", got)
				}
			} else if got != tc.mode {
				t.Errorf("permission_mode = %v, want %q", got, tc.mode)
			}
			if m["permission_mode_source"] != tc.source {
				t.Errorf("permission_mode_source = %v, want %q", m["permission_mode_source"], tc.source)
			}
			if !strings.Contains(d.Text(), tc.line+"\n") {
				t.Errorf("text lacks %q:\n%s", tc.line, d.Text())
			}
		})
	}
}

// TestCheckBoundNotHeld: a point named after a grant the session lacks, or
// one of the short names for it, answers person with author exclusion on and
// the gate's holds/needs text, echoing the point as asked; held authorities
// and every other name answer from the level as before.
func TestCheckBoundNotHeld(t *testing.T) {
	notHeld := "holds merge-pr,close-issue; needs cut-release"
	for _, level := range []Level{Autonomous, Supervised, Strict} {
		rec := checkTestRecord()
		rec.Level = level
		points := []string{"release", "cut-release", "merge", "merge-pr", "close", "close-issue",
			"teardown", "observe-unstick", "release-create", "Release"}
		d := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, points)
		if len(d.Points) != len(points) {
			t.Fatalf("%s: %d points for %d asked", level, len(d.Points), len(points))
		}
		for i, p := range points {
			got := d.Points[i]
			want := PointAnswer(Decide(p, level, rec.LevelSource, false, NoDeclarations))
			if p == "release" || p == "cut-release" {
				want = CheckPoint{Point: p, Decider: "person", AuthorExclusion: "on", Source: notHeld}
			}
			if got != want {
				t.Errorf("%s: point %q = %+v, want %+v", level, p, got, want)
			}
		}
	}

	// No grant at all: every grant point is not held, and says so.
	rec := checkTestRecord()
	rec.Grant = nil
	d := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, []string{"merge"})
	if want := (CheckPoint{Point: "merge", Decider: "person", AuthorExclusion: "on", Source: "holds none; needs merge-pr"}); d.Points[0] != want {
		t.Errorf("no grant: merge = %+v, want %+v", d.Points[0], want)
	}
}
