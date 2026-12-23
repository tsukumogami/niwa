package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// A dispatch's share can leave out dispatching (--no-dispatch). A session
// whose share leaves it out can't dispatch: niwa dispatch is refused before
// anything is provisioned, from its instance, at the workspace root through
// its mapped session, and through --parent-from naming its instance. These
// tests reuse the level-cap routes, with a dispatcher whose record says
// whether it may dispatch.

// dispatcherRecord is a valid v1 record for the dispatcher, with its share's
// dispatch set as given. An empty source writes a record from before the
// share recorded dispatching, which has neither key.
func dispatcherRecord(t *testing.T, may bool, source authority.Layer) string {
	t.Helper()
	rec, err := authority.Resolve(authority.Policy{}, authority.Request{})
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = parentDispatchID
	rec.MayDispatch, rec.DispatchSource = may, source
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if source == "" {
		// The two keys are the document's last (the record has no
		// root_share), so cut from the first to the closing brace.
		s := string(b)
		i := strings.Index(s, ",\n  \"dispatch\": ")
		if i < 0 || strings.Contains(s, "root_share") {
			t.Fatalf("could not strip the dispatch keys:\n%s", s)
		}
		return s[:i] + "\n}"
	}
	return string(b)
}

func dispatcherWith(t *testing.T, record string, route levelCapRoute) *dispatchFakes {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, autonomousWorkspace, "")
	inst := installedInstance(t, root, "test-ws-parent", record)
	route.setup(t, root, inst)
	return f
}

func TestDispatchShare_WithheldDispatcherRefused(t *testing.T) {
	for _, route := range levelCapRoutes {
		for _, src := range []authority.Layer{authority.LayerFlag, authority.LayerDispatcher} {
			t.Run(route.name+"/"+string(src), func(t *testing.T) {
				f := dispatcherWith(t, dispatcherRecord(t, false, src), route)
				_, stderr, err := runDispatchCmd(t, "do a thing")
				if err == nil {
					t.Fatalf("dispatch launched from a session whose share leaves out dispatching\n%s", stderr)
				}
				for _, want := range []string{"share leaves out dispatching", "dispatch " + parentDispatchID} {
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
}

// A session whose share leaves out dispatching can't get around the refusal
// by unsetting its session variable: a stripped caller inside the instance,
// or anchored to it with --parent-from, is refused the same way.
func TestDispatchShare_StrippedCallerStillRefused(t *testing.T) {
	for _, route := range []levelCapRoute{levelCapRoutes[0], levelCapRoutes[2]} {
		t.Run(route.name, func(t *testing.T) {
			f := dispatcherWith(t, dispatcherRecord(t, false, authority.LayerFlag), route)
			agentSessionEnv(t, "")
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatalf("a stripped caller dispatched from a share that leaves out dispatching\n%s", stderr)
			}
			for _, want := range []string{"share leaves out dispatching", "dispatch " + parentDispatchID} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not name %q", err, want)
				}
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
			}
		})
	}
	// A stripped caller under an instance whose share includes dispatching
	// still launches, holding none.
	t.Run("allowed instance", func(t *testing.T) {
		f := dispatcherWith(t, dispatcherRecord(t, true, authority.LayerRootShare), levelCapRoutes[0])
		agentSessionEnv(t, "")
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("dispatch: %v\n%s", err, stderr)
		}
		if rec := readRecord(t, f); rec.MayDispatch {
			t.Errorf("a stripped caller's child holds dispatching from %s", rec.DispatchSource)
		}
	})
}

// A dispatcher whose share includes dispatching launches, and the child
// holds it from the dispatcher. A pre-change dispatcher record reads as
// allowed and does the same.
func TestDispatchShare_AllowedDispatcherLaunches(t *testing.T) {
	for _, route := range levelCapRoutes {
		for name, record := range map[string]string{
			"allowed":    dispatcherRecord(t, true, authority.LayerRootShare),
			"pre-change": dispatcherRecord(t, true, ""),
		} {
			t.Run(route.name+"/"+name, func(t *testing.T) {
				f := dispatcherWith(t, record, route)
				if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
					t.Fatalf("dispatch: %v\n%s", err, stderr)
				}
				rec := readRecord(t, f)
				if !rec.MayDispatch || rec.DispatchSource != authority.LayerDispatcher {
					t.Errorf("child dispatch = %v from %s, want allowed from dispatcher", rec.MayDispatch, rec.DispatchSource)
				}
			})
		}
	}
}

// --no-dispatch leaves dispatching out of the child's share, under a
// dispatcher and with none, and show reads it back with its source.
func TestDispatchShare_NoDispatchFlag(t *testing.T) {
	check := func(t *testing.T, f *dispatchFakes) {
		t.Helper()
		rec := readRecord(t, f)
		if rec.MayDispatch || rec.DispatchSource != authority.LayerFlag {
			t.Errorf("child dispatch = %v from %s, want withheld from flag", rec.MayDispatch, rec.DispatchSource)
		}
		show := runAuthorityCmd(t, f.instancePath, "show").mustSucceed(t)
		if !strings.Contains(show.stdout, "dispatch: withheld from flag\n") {
			t.Errorf("niwa authority show in the child:\n%s", show.stdout)
		}
	}
	t.Run("parentless", func(t *testing.T) {
		resetParentFrom(t)
		plainTerminalEnv(t)
		_, f := authorityWorkspace(t, autonomousWorkspace, "")
		dispatchNoDispatch = true
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("dispatch: %v\n%s", err, stderr)
		}
		check(t, f)
	})
	t.Run("under an allowed dispatcher", func(t *testing.T) {
		f := dispatcherWith(t, dispatcherRecord(t, true, authority.LayerRootShare), levelCapRoutes[0])
		dispatchNoDispatch = true
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("dispatch: %v\n%s", err, stderr)
		}
		check(t, f)
	})
}

// A parentless dispatch keeps the root share's answer: allowed, from
// root-share, as before the share recorded dispatching.
func TestDispatchShare_ParentlessKeepsTheRootShare(t *testing.T) {
	for _, body := range []string{autonomousWorkspace, rootShareWorkspace} {
		resetParentFrom(t)
		plainTerminalEnv(t)
		_, f := authorityWorkspace(t, body, "")
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("dispatch: %v\n%s", err, stderr)
		}
		rec := readRecord(t, f)
		if !rec.MayDispatch || rec.DispatchSource != authority.LayerRootShare {
			t.Errorf("parentless dispatch = %v from %s, want allowed from root-share", rec.MayDispatch, rec.DispatchSource)
		}
	}
}

// niwa authority check reads a bound session's share on dispatching back,
// with its source, in both forms.
func TestDispatchShare_CheckReadsItBack(t *testing.T) {
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace)
	rec.MayDispatch, rec.DispatchSource = false, authority.LayerFlag
	writeShowRecord(t, inst, rec)
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	js := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if !strings.Contains(js.stdout, "\"dispatch\": \"withheld\",\n  \"dispatch_source\": \"flag\",") {
		t.Errorf("check --json:\n%s", js.stdout)
	}
	text := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if !strings.Contains(text.stdout, "dispatch: withheld from flag\n") {
		t.Errorf("check:\n%s", text.stdout)
	}
}

// narrowerCap lets the child dispatch only when both caps do, and a share
// that leaves out dispatching refuses the dispatch whichever cap carries it,
// beside a missing record too.
func TestNarrowerCapDispatch(t *testing.T) {
	const other = "22222222-2222-4222-8222-222222222222"
	allowed := func(id string) *authority.DispatcherCap {
		c := &authority.DispatcherCap{DispatchID: id, Level: authority.CapLevel(authority.Autonomous)}
		c.RecordDispatch(authority.Record{DispatchID: id, MayDispatch: true, DispatchSource: authority.LayerRootShare})
		return c
	}
	withheld := func(id string) *authority.DispatcherCap {
		c := &authority.DispatcherCap{DispatchID: id, Level: authority.CapLevel(authority.Autonomous)}
		c.RecordDispatch(authority.Record{DispatchID: id, DispatchSource: authority.LayerFlag})
		return c
	}
	missing := &authority.DispatcherCap{DispatchID: other, Missing: true}
	for _, tc := range []struct {
		name              string
		anchored, session *authority.DispatcherCap
		held              bool
		withheldBy        string
	}{
		{"both allowed", allowed(parentDispatchID), allowed(other), true, ""},
		{"anchored withheld", withheld(parentDispatchID), allowed(other), false, parentDispatchID},
		{"session withheld", allowed(parentDispatchID), withheld(other), false, other},
		{"withheld beside missing", withheld(parentDispatchID), missing, false, parentDispatchID},
		{"allowed beside missing", allowed(parentDispatchID), missing, false, ""},
		{"no value set", &authority.DispatcherCap{DispatchID: parentDispatchID}, allowed(other), false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := narrowerCap(tc.anchored, tc.session)
			if got.HeldDispatch() != tc.held || got.WithheldBy != tc.withheldBy {
				t.Errorf("held %v, withheld by %q; want %v, %q", got.HeldDispatch(), got.WithheldBy, tc.held, tc.withheldBy)
			}
		})
	}
}

// narrowerCap counts a pass-on right only from the anchored dispatch, the
// one the child's parent link names. A calling session that only carries the
// right beside an anchor holding the authority allows nothing, so dispatch
// refuses the grant as wider than the dispatcher rather than launching a
// worker that holds nothing on its next read.
func TestNarrowerCapPassOnOnlyFromTheAnchor(t *testing.T) {
	const other = "22222222-2222-4222-8222-222222222222"
	merge := []authority.Authority{authority.MergePR}
	holds := func(id string) *authority.DispatcherCap {
		return &authority.DispatcherCap{DispatchID: id, Held: merge}
	}
	carries := func(id string) *authority.DispatcherCap {
		return &authority.DispatcherCap{DispatchID: id, Held: []authority.Authority{}, PassOn: merge}
	}
	for _, tc := range []struct {
		name              string
		anchored, session *authority.DispatcherCap
		wantPassOn        []string
	}{
		{"anchor carries, caller holds", carries(parentDispatchID), holds(other), []string{"merge-pr"}},
		{"anchor holds, caller carries", holds(parentDispatchID), carries(other), nil},
		{"caller is the anchor", holds(parentDispatchID), carries(parentDispatchID), []string{"merge-pr"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := narrowerCap(tc.anchored, tc.session)
			if len(got.Held) != 0 {
				t.Errorf("held %v, want none", got.Held)
			}
			if p := authorityStrings(got.PassOn); !sameStrings(p, tc.wantPassOn) {
				t.Errorf("narrowerCap counts the calling session pass-on set when the caller is not the parent link: passes on %v, want %v", p, tc.wantPassOn)
			}
		})
	}
}

// A dispatcher whose record is gone, or a caller that can't be identified,
// isn't refused, but its child gets no dispatching.
func TestDispatchShare_MissingDispatcherGivesNone(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	root, f := authorityWorkspace(t, autonomousWorkspace, "")
	inst := installedInstance(t, root, "test-ws-parent", dispatcherRecord(t, true, authority.LayerRootShare))
	checkMapping(t, root, callerSessionID, inst, "dispatch", "22222222-2222-4222-8222-222222222222")
	t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	rec := readRecord(t, f)
	if rec.MayDispatch || rec.DispatchSource != authority.LayerDispatcher {
		t.Errorf("child dispatch = %v from %s, want withheld from dispatcher", rec.MayDispatch, rec.DispatchSource)
	}
}
