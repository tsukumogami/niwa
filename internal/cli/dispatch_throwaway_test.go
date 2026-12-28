package cli

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestDispatchThrowaway_NamesTheSession: the name a throwaway dispatch hands
// the agent, records and gives the instance begins with
// throwaway_dont_approve_, once, and its row in niwa sessions says so. Without
// the flag the name is what --name makes it.
func TestDispatchThrowaway_NamesTheSession(t *testing.T) {
	const prefix = "throwaway_dont_approve_"
	seventeen := strings.Repeat("a", 17)
	for _, tc := range []struct {
		name, in  string
		throwaway bool
		wantSlug  string
		wantMark  bool
	}{
		{"named", "held_message", true, prefix + "held_message", true},
		{"the longest name that fits", seventeen, true, prefix + seventeen, true},
		{"already marked", prefix + "held_message", true, prefix + "held_message", true},
		{"already marked, with hyphens", "throwaway-dont-approve-x", true, prefix + "x", true},
		{"already marked, with capitals", "Throwaway_Dont_Approve_x", true, prefix + "x", true},
		{"no name", "", true, prefix + "test", true},
		{"nothing usable in the name", "!!!", true, prefix + "test", true},
		{"the beginning alone", prefix, true, prefix + "test", true},
		{"marked by hand", prefix + "x", false, prefix + "x", true},
		{"without the flag", "held_message", false, "held_message", false},
		{"without the flag, the word elsewhere", "not_" + prefix + "x", false, "not_" + prefix + "x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, f := namedDispatchEnv(t, constByteReader(0xab))
			sessionsHome(t)
			dispatchName, dispatchThrowaway, dispatchDetach = tc.in, tc.throwaway, true
			pass := recordPassthrough(f)
			if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v", err)
			}

			want := tc.wantSlug + "-abababab"
			if got, _ := forwardedDisplayName(*pass, "--name"); got != want {
				t.Errorf("the agent was given the name %q, want %q", got, want)
			}
			if !authcheck.SessionNameRe.MatchString(want) {
				t.Errorf("%q isn't a name niwa reads back", want)
			}
			instance := filepath.Base(f.instancePath)
			if instance != "test-ws+"+want {
				t.Errorf("instance name = %q, want %q", instance, "test-ws+"+want)
			}
			if !removalpass.IsDispatchInstanceName(instance) {
				t.Errorf("a removal no longer takes %q for a dispatched instance", instance)
			}
			if m, _ := readDispatchMapping(t, root); m.SessionName != want {
				t.Errorf("recorded session name = %q, want %q", m.SessionName, want)
			}
			_, rows := listReviewRows(t, root)
			if len(rows) != 1 || rows[0].Throwaway != tc.wantMark {
				t.Errorf("rows = %+v, want one with throwaway %v", rows, tc.wantMark)
			}
		})
	}
}

// An agent with no flag for a display name still gets a marked instance, and
// its row says so.
func TestDispatchThrowaway_AgentWithoutADisplayName(t *testing.T) {
	spec, ok := agentplan.For(agent.AgentCodex).LaunchSpec()
	if !ok || spec.Flags.DisplayName != "" {
		t.Fatalf("Codex has a launch spec: %v, display-name flag %q; want one without the flag", ok, spec.Flags.DisplayName)
	}
	root, f := namedDispatchEnv(t, constByteReader(0xab))
	sessionsHome(t)
	substituteLaunchSpec(t, spec)
	lookAgentBinary = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	dispatchThrowaway, dispatchDetach = true, true
	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if got, want := filepath.Base(f.instancePath), "test-ws+throwaway_dont_approve_review-abababab"; got != want {
		t.Errorf("instance name = %q, want %q", got, want)
	}
	if m, _ := readDispatchMapping(t, root); m.SessionName != "" {
		t.Errorf("recorded session name = %q, want none", m.SessionName)
	}
	_, rows := listReviewRows(t, root)
	if len(rows) != 1 || !rows[0].Throwaway {
		t.Errorf("rows = %+v, want one with throwaway true", rows)
	}
}

// A name that doesn't fit after the beginning is refused, never cut, and
// nothing is started. The message says how much fits and how much was given.
func TestDispatchThrowaway_RefusesANameThatIsTooLong(t *testing.T) {
	for name, in := range map[string]string{
		"without the beginning": strings.Repeat("a", 18),
		"with the beginning":    "throwaway-dont-approve-" + strings.Repeat("a", 18),
	} {
		t.Run(name, func(t *testing.T) {
			root, f := namedDispatchEnv(t, constByteReader(0xab))
			dispatchName, dispatchThrowaway, dispatchDetach = in, true, true
			_, _, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatal("the dispatch went through")
			}
			var refusal *dispatchRefusal
			if !errors.As(err, &refusal) || refusal.reason != clidoc.ReasonUsage {
				t.Errorf("error = %v, want a usage refusal", err)
			}
			for _, want := range []string{"--throwaway", "at most 17 characters", "has 18", "nothing was started"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the message doesn't say %q: %v", want, err)
				}
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d times and launched %d times, want neither", f.provisionCalled, f.launchCalled)
			}
			if dirs, _ := filepath.Glob(filepath.Join(root, "test-ws+*")); len(dirs) != 0 {
				t.Errorf("instances on disk after the refusal: %q", dirs)
			}
		})
	}
}

// The help says what the flag is for and how long the name may be.
func TestDispatchThrowaway_Help(t *testing.T) {
	flag := dispatchCmd.Flags().Lookup("throwaway")
	if flag == nil {
		t.Fatal("niwa dispatch has no --throwaway")
	}
	for _, want := range []string{"exists only for a test", "never one for real work", "throwaway_dont_approve_", "at most 17 characters"} {
		if !strings.Contains(flag.Usage, want) {
			t.Errorf("the help doesn't say %q: %s", want, flag.Usage)
		}
	}
}

// Every row of niwa sessions --json says whether the session is a throwaway.
// It is read from the name the dispatch recorded: a rename doesn't change it,
// a session niwa dispatch didn't start is none, and one from before the flag
// is one only if it was named so by hand.
func TestSessionsSaysWhichAreThrowaways(t *testing.T) {
	jobs := sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	const renamed = "b1b1b1b1-0000-4000-8000-000000000031"
	want := map[string]bool{}
	for _, s := range []struct {
		id, instance, session, origin string
		throwaway                     bool
	}{
		{renamed, "ws+throwaway_dont_approve_x-abababab", "throwaway_dont_approve_x-abababab", workspace.MappingOriginDispatch, true},
		{"b2b2b2b2-0000-4000-8000-000000000032", "ws+throwaway_dont_approve_y-abababab", "", workspace.MappingOriginDispatch, true},
		{"b3b3b3b3-0000-4000-8000-000000000033", "a+b+throwaway_dont_approve_z-abababab", "", workspace.MappingOriginDispatch, true},
		{"b4b4b4b4-0000-4000-8000-000000000034", "ws+fix_it-abababab", "fix_it-abababab", workspace.MappingOriginDispatch, false},
		{"b5b5b5b5-0000-4000-8000-000000000035", "ws+-abababab", "", workspace.MappingOriginDispatch, false},
		{"b6b6b6b6-0000-4000-8000-000000000036", "throwaway_dont_approve_ws+-abababab", "", workspace.MappingOriginDispatch, false},
		{"b7b7b7b7-0000-4000-8000-000000000037", "ws+throwaway_dont_approve_h", "", "", false},
	} {
		want[s.id] = s.throwaway
		sessionsMapping(t, root, workspace.SessionMapping{
			SessionID:    s.id,
			InstanceName: s.instance,
			InstancePath: filepath.Join(root, s.instance),
			Agent:        string(agent.AgentClaude),
			Origin:       s.origin,
			SessionName:  s.session,
		})
	}
	sessionsJob(t, jobs, renamed, stopJob(renamed, stopJobIdle+`,"name":"fix-something"`))

	doc, raw, _ := sessionsList(t)
	if len(raw) != len(want) {
		t.Fatalf("%d rows, want %d", len(raw), len(want))
	}
	for id, w := range want {
		if got := sessionsRow(t, doc, id).Throwaway; got != w {
			t.Errorf("session %s: throwaway = %v, want %v", id, got, w)
		}
	}
	if got := sessionsRow(t, doc, renamed).Session.CurrentName; got != "fix-something" {
		t.Errorf("current_name = %q; the fixture didn't rename the session", got)
	}
	for _, r := range raw {
		if _, ok := r["throwaway"].(bool); !ok {
			t.Errorf("row %v has throwaway %v, want true or false", r["session"], r["throwaway"])
		}
	}
}
