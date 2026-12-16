package authority

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func mcpPolicy(names ...string) Policy { return Policy{MCPServers: names} }

func mcpRequest(names ...string) Request {
	return Request{MCPServers: names, MCPServersSet: true}
}

// With no --mcp-server a dispatch resolves every declared server; with it,
// only the names, each of which must be declared.
func TestResolve_MCPServers(t *testing.T) {
	rec, err := Resolve(mcpPolicy("s2", "s1"), Request{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.MCPServers, []string{"s1", "s2"}) {
		t.Errorf("unnamed servers = %v, want every declared one", rec.MCPServers)
	}
	rec, err = Resolve(mcpPolicy("s1", "s2"), mcpRequest("s1", "s1"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.MCPServers, []string{"s1"}) || rec.MCPServersSource != LayerFlag {
		t.Errorf("named servers = %v from %q, want [s1] from flag", rec.MCPServers, rec.MCPServersSource)
	}
	_, err = Resolve(mcpPolicy("s1"), mcpRequest("s3"))
	var unknown *UnknownValueError
	if !errors.As(err, &unknown) || unknown.Key != "--mcp-server" || !strings.Contains(err.Error(), `"s3"`) {
		t.Errorf("undeclared --mcp-server: err = %v", err)
	}
	_, err = Resolve(Policy{}, mcpRequest("s1"))
	if err == nil || !strings.Contains(err.Error(), "no tool servers are declared") {
		t.Errorf("--mcp-server with none declared: err = %v", err)
	}
}

// The servers round-trip through the stored document, and an empty share is
// stored as [] so it never reads as a record that caps nothing.
func TestParseRecord_MCPServers(t *testing.T) {
	r := mustParse(t, doc(t, map[string]any{"mcp_servers": []string{"s2", "s1"}, "mcp_servers_source": "flag"}))
	if !reflect.DeepEqual(r.MCPServers, []string{"s1", "s2"}) || r.MCPServersSource != LayerFlag {
		t.Errorf("servers = %v from %q", r.MCPServers, r.MCPServersSource)
	}
	empty := goldenRecord()
	empty.MCPServers = []string{}
	b, err := empty.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"mcp_servers": [],`) {
		t.Errorf("empty share not written as []:\n%s", b)
	}
	if again := mustParse(t, b); again.HoldsAllMCPServers() || len(again.MCPServers) != 0 {
		t.Errorf("empty share reads back as %v from %q", again.MCPServers, again.MCPServersSource)
	}
	for name, edits := range map[string]map[string]any{
		"source missing":   {"mcp_servers_source": nil},
		"source newer":     {"mcp_servers_source": "newer-version"},
		"bad name":         {"mcp_servers": []string{"has space"}},
		"not a list":       {"mcp_servers": "s1"},
		"source bad shape": {"mcp_servers_source": "Not A Name"},
	} {
		if _, err := ParseRecord(doc(t, edits)); err == nil {
			t.Errorf("%s: parsed, want malformed", name)
		}
	}
}

// A record written before the share recorded servers caps nothing, reads as
// unrecorded, and says so.
func TestParseRecord_PreServerRecordReadsUnrecorded(t *testing.T) {
	r := mustParse(t, doc(t, map[string]any{"mcp_servers": nil, "mcp_servers_source": nil}))
	if !r.HoldsAllMCPServers() || r.MCPServers != nil {
		t.Fatalf("servers = %v from %q, want every declared one from unrecorded", r.MCPServers, r.MCPServersSource)
	}
	if !strings.Contains(r.Text(""), "tool servers: every declared server from unrecorded\n") {
		t.Errorf("text does not read the default back:\n%s", r.Text(""))
	}
	b, err := r.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"mcp_servers":`) {
		t.Errorf("an unrecorded share wrote a server list:\n%s", b)
	}
	if again := mustParse(t, b); !again.HoldsAllMCPServers() {
		t.Errorf("rewritten record reads %v from %q", again.MCPServers, again.MCPServersSource)
	}
}

func serverCap(names ...string) *DispatcherCap {
	c := &DispatcherCap{DispatchID: testDispatchID, Level: CapLevel(Autonomous), MayDispatch: true}
	c.RecordMCPServers(Record{MCPServers: names, MCPServersSource: LayerFlag})
	return c
}

// A child naming a server its dispatcher lacks is refused, naming the share;
// a child naming none takes the dispatcher's servers.
func TestCapByDispatcher_MCPServers(t *testing.T) {
	p := mcpPolicy("s1", "s2")
	resolved, err := Resolve(p, mcpRequest("s2"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = CapByDispatcher(resolved, mcpRequest("s2"), serverCap("s1"))
	var wider *WiderThanDispatcherError
	if !errors.As(err, &wider) || !reflect.DeepEqual(wider.MCPServers, []string{"s2"}) {
		t.Fatalf("err = %v, want s2 refused", err)
	}
	if want := "tool server s2 (requested by --mcp-server) is outside the dispatcher's share: the dispatcher's share holds the tool servers s1 (dispatch " + testDispatchID + ")"; err.Error() != want {
		t.Errorf("refusal = %q\nwant %q", err.Error(), want)
	}

	resolved, err = Resolve(p, Request{})
	if err != nil {
		t.Fatal(err)
	}
	child, err := CapByDispatcher(resolved, Request{}, serverCap("s1"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(child.MCPServers, []string{"s1"}) || child.MCPServersSource != LayerDispatcher {
		t.Errorf("unnamed child servers = %v from %q, want [s1] from dispatcher", child.MCPServers, child.MCPServersSource)
	}

	resolved, err = Resolve(p, mcpRequest("s1"))
	if err != nil {
		t.Fatal(err)
	}
	child, err = CapByDispatcher(resolved, mcpRequest("s1"), serverCap("s1", "s2"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(child.MCPServers, []string{"s1"}) || child.MCPServersSource != LayerFlag {
		t.Errorf("narrowed child servers = %v from %q, want [s1] from flag", child.MCPServers, child.MCPServersSource)
	}
}

// A cap built without servers holds none, the way an unset Level and
// MayDispatch fail closed, and so do a missing record and a stripped caller.
func TestCapByDispatcher_UnsetMCPServersFailsClosed(t *testing.T) {
	p := mcpPolicy("s1", "s2")
	for name, cap := range map[string]*DispatcherCap{
		"servers unset":  {DispatchID: testDispatchID, Level: CapLevel(Autonomous), MayDispatch: true},
		"record missing": {DispatchID: testDispatchID, Missing: true, AllMCPServers: true, MCPServers: []string{"s1"}},
		"caller stripped": {Stripped: "the calling session can't be identified", AllMCPServers: true,
			MCPServers: []string{"s1"}},
	} {
		t.Run(name, func(t *testing.T) {
			resolved, err := Resolve(p, Request{})
			if err != nil {
				t.Fatal(err)
			}
			child, err := CapByDispatcher(resolved, Request{}, cap)
			if err != nil {
				t.Fatal(err)
			}
			if child.MCPServers == nil || len(child.MCPServers) != 0 || child.HoldsAllMCPServers() {
				t.Errorf("child servers = %v from %q, want none", child.MCPServers, child.MCPServersSource)
			}
			resolved, err = Resolve(p, mcpRequest("s1"))
			if err != nil {
				t.Fatal(err)
			}
			var wider *WiderThanDispatcherError
			if _, err := CapByDispatcher(resolved, mcpRequest("s1"), cap); !errors.As(err, &wider) {
				t.Errorf("--mcp-server s1: err = %v, want refused", err)
			}
		})
	}
}

// A dispatcher whose record a later schema wrote gives the child no server
// and doesn't refuse the dispatch.
func TestCapByDispatcher_NewerVersionDispatcherGivesNoServers(t *testing.T) {
	newer := mustParse(t, []byte(`{"schema":"niwa.authority.record/v2","dispatch_id":"`+testDispatchID+`"}`))
	cap := &DispatcherCap{DispatchID: newer.DispatchID, Level: CapLevel(newer.Level)}
	cap.RecordDispatch(newer)
	cap.RecordMCPServers(newer)
	resolved, err := Resolve(mcpPolicy("s1", "s2"), Request{})
	if err != nil {
		t.Fatal(err)
	}
	child, err := CapByDispatcher(resolved, Request{}, cap)
	if err != nil {
		t.Fatalf("newer-version dispatcher refused the dispatch: %v", err)
	}
	if len(child.MCPServers) != 0 || child.HoldsAllMCPServers() {
		t.Errorf("child servers = %v from %q, want none", child.MCPServers, child.MCPServersSource)
	}
}

// A dispatcher whose record predates the server share caps nothing: the
// child gets every declared server, or the ones it names.
func TestCapByDispatcher_PreServerDispatcherCapsNothing(t *testing.T) {
	pre := mustParse(t, doc(t, map[string]any{"mcp_servers": nil, "mcp_servers_source": nil}))
	cap := &DispatcherCap{DispatchID: pre.DispatchID, Level: CapLevel(Autonomous), MayDispatch: true}
	cap.RecordMCPServers(pre)
	p := mcpPolicy("s1", "s2")
	resolved, err := Resolve(p, Request{})
	if err != nil {
		t.Fatal(err)
	}
	child, err := CapByDispatcher(resolved, Request{}, cap)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(child.MCPServers, []string{"s1", "s2"}) || child.MCPServersSource != LayerDispatcher {
		t.Errorf("child servers = %v from %q", child.MCPServers, child.MCPServersSource)
	}
	resolved, err = Resolve(p, mcpRequest("s2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CapByDispatcher(resolved, mcpRequest("s2"), cap); err != nil {
		t.Errorf("--mcp-server s2 under an unrecorded dispatcher: %v", err)
	}
}

// With no dispatcher the root share holds every declared server unless
// --mcp-server narrows it, as before the share recorded servers.
func TestCapByRootShare_MCPServers(t *testing.T) {
	p := mcpPolicy("s1", "s2")
	resolved, err := Resolve(p, Request{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := CapByRootShare(resolved, Request{}, EffectiveRootShare(p))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.MCPServers, []string{"s1", "s2"}) || out.MCPServersSource != LayerRootShare {
		t.Errorf("root servers = %v from %q, want every declared one from root-share", out.MCPServers, out.MCPServersSource)
	}
	resolved, err = Resolve(p, mcpRequest("s1"))
	if err != nil {
		t.Fatal(err)
	}
	out, err = CapByRootShare(resolved, mcpRequest("s1"), EffectiveRootShare(p))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.MCPServers, []string{"s1"}) || out.MCPServersSource != LayerFlag {
		t.Errorf("narrowed root servers = %v from %q, want [s1] from flag", out.MCPServers, out.MCPServersSource)
	}
	if w := RootRecord(p); !reflect.DeepEqual(w.MCPServers, []string{"s1", "s2"}) || w.MCPServersSource != LayerRootShare {
		t.Errorf("watch record servers = %v from %q", w.MCPServers, w.MCPServersSource)
	}
}

// check --json carries a bound session's servers.
func TestCheckBound_MCPServers(t *testing.T) {
	rec := goldenRecord()
	d := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, nil)
	if d.MCPServers == nil || !reflect.DeepEqual(*d.MCPServers, []string{"github"}) || d.MCPServersSource != "dispatcher" {
		t.Errorf("check servers = %v from %q", d.MCPServers, d.MCPServersSource)
	}
	if !strings.Contains(d.Text(), "tool servers: github from dispatcher\n") {
		t.Errorf("check text:\n%s", d.Text())
	}
}
