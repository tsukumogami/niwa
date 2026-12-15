package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
)

// These tests cover niwa#983: an agent's home override (CLAUDE_CONFIG_DIR,
// CODEX_HOME) set to a value that isn't an absolute path. The record readers
// return "" for it -- never the default under home -- and every liveness
// reader that reads "" says it can't tell and spares the session.

const relativeCodexSession = "019a0000-0000-7000-8000-000000000001"

// relocatableAgents is every launchable agent whose record store can be
// relocated by a variable, with its records declaration.
func relocatableAgents(t *testing.T) map[agent.Agent]agentplan.SessionRecords {
	t.Helper()
	out := map[agent.Agent]agentplan.SessionRecords{}
	for _, ag := range agentplan.LaunchableAgents() {
		spec, ok := agentplan.For(ag).LaunchSpec()
		if !ok || spec.Records.HomeEnv == "" {
			continue
		}
		out[ag] = spec.Records
	}
	if len(out) < 2 {
		t.Fatalf("expected at least two relocatable agents, found %d", len(out))
	}
	return out
}

// envWith answers name with value and every other variable as unset.
func envWith(name, value string) func(string) string {
	return func(k string) string {
		if k == name {
			return value
		}
		return ""
	}
}

func TestRecordStoreRootAndWriterLockDirRefuseARelativeOverride(t *testing.T) {
	const home = "/home/dev"
	for ag, r := range relocatableAgents(t) {
		t.Run(string(ag), func(t *testing.T) {
			defaultRoot := filepath.Join(append([]string{home}, r.HomePath...)...)

			// Unset: the declared path under home.
			unset := envWith(r.HomeEnv, "")
			if got := RecordStoreRoot(r, home, unset); got != defaultRoot {
				t.Errorf("unset: root = %q, want %q", got, defaultRoot)
			}
			if HomeOverrideRefused(r, unset) || StoreRootUnresolved(r, home, unset) != "" {
				t.Errorf("unset: the override reads as refused")
			}

			// Absolute, with and without a trailing separator: under it.
			for _, v := range []string{"/srv/agent", "/srv/agent/"} {
				abs := envWith(r.HomeEnv, v)
				want := filepath.Join(append([]string{"/srv/agent"}, r.HomePath[1:]...)...)
				if got := RecordStoreRoot(r, home, abs); got != want {
					t.Errorf("%s=%q: root = %q, want %q", r.HomeEnv, v, got, want)
				}
				if len(r.WriterLockPath) > 0 {
					want := filepath.Join(append([]string{"/srv/agent"}, r.WriterLockPath...)...)
					if got := WriterLockDir(r, home, abs); got != want {
						t.Errorf("%s=%q: lock dir = %q, want %q", r.HomeEnv, v, got, want)
					}
				}
				if HomeOverrideRefused(r, abs) || StoreRootUnresolved(r, home, abs) != "" {
					t.Errorf("%s=%q reads as refused", r.HomeEnv, v)
				}
			}

			// Relative in every spelling: "", with or without a home, and
			// never the default under home.
			for _, v := range []string{"rel/agent", "./agent", "../agent", "~/agent", "~", " rel "} {
				rel := envWith(r.HomeEnv, v)
				for _, h := range []string{home, ""} {
					if got := RecordStoreRoot(r, h, rel); got != "" {
						t.Errorf("%s=%q home=%q: root = %q, want \"\"", r.HomeEnv, v, h, got)
					}
					if got := WriterLockDir(r, h, rel); got != "" {
						t.Errorf("%s=%q home=%q: lock dir = %q, want \"\"", r.HomeEnv, v, h, got)
					}
				}
				if !HomeOverrideRefused(r, rel) {
					t.Errorf("%s=%q doesn't read as refused", r.HomeEnv, v)
				}
				if why := StoreRootUnresolved(r, home, rel); !strings.Contains(why, r.HomeEnv) {
					t.Errorf("%s=%q: reason %q doesn't name the variable", r.HomeEnv, v, why)
				}
			}

			// No home and no override is unresolved too, without naming the
			// variable.
			if why := StoreRootUnresolved(r, "", unset); why == "" || strings.Contains(why, r.HomeEnv) {
				t.Errorf("no home: reason = %q, want one about the home directory", why)
			}
		})
	}
}

// writeCodexRecord writes an activity agent's record for sessionID, rooted in
// cwd, under store, last touched at touched.
func writeCodexRecord(t *testing.T, store, sessionID, cwd string, touched time.Time) {
	t.Helper()
	dir := filepath.Join(store, "2026", "01", "02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-2026-01-02T00-00-00-"+sessionID+".jsonl")
	body := `{"type":"session_meta","payload":{"session_id":"` + sessionID + `","cwd":"` + cwd + `"}}` + "\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, touched, touched); err != nil {
		t.Fatal(err)
	}
}

// activityRecords is the launchable agent answered by activity.
func activityRecords(t *testing.T) (agent.Agent, agentplan.SessionRecords) {
	t.Helper()
	for _, ag := range agentplan.LaunchableAgents() {
		spec, ok := agentplan.For(ag).LaunchSpec()
		if ok && spec.Records.Liveness == agentplan.LivenessRecordActivity {
			return ag, spec.Records
		}
	}
	t.Skip("no launchable agent is answered by activity")
	return "", agentplan.SessionRecords{}
}

// TestSessionStateSparesAnActivitySessionUnderARelativeOverride: a mapping
// for the activity agent, with its home override relative. A stale record for
// the session sits at the default store under home -- the one a fallback
// would read, and read as gone. The verdict is unreadable instead, so the
// session is spared.
func TestSessionStateSparesAnActivitySessionUnderARelativeOverride(t *testing.T) {
	ag, r := activityRecords(t)
	env, instance := livenessFixture(t)
	writeCodexRecord(t, filepath.Join(append([]string{env.Home}, r.HomePath...)...), relativeCodexSession, instance, time.Now().Add(-48*time.Hour))
	// The lock directory exists and holds no lock: nobody is writing.
	if err := os.MkdirAll(WriterLockDir(r, env.Home, envWith(r.HomeEnv, "")), 0o755); err != nil {
		t.Fatal(err)
	}

	// Unset: the record under home is read, and stale with no writer is gone.
	env.LookupEnv = envWith(r.HomeEnv, "")
	if v, _ := SessionState(env, string(ag), relativeCodexSession, instance); v != SessionGone {
		t.Fatalf("unset: verdict = %v, want gone (the fixture must be one a fallback would reclaim)", v)
	}

	// Absolute, pointing at an empty store: no record there, unreadable.
	env.LookupEnv = envWith(r.HomeEnv, t.TempDir())
	if v, _ := SessionState(env, string(ag), relativeCodexSession, instance); v != SessionUnreadable {
		t.Fatalf("absolute: verdict = %v, want unreadable", v)
	}

	// Relative: unreadable, and ReadLiveness reads it as such.
	env.LookupEnv = envWith(r.HomeEnv, "rel/agent-home")
	if v, _ := SessionState(env, string(ag), relativeCodexSession, instance); v != SessionUnreadable {
		t.Fatalf("relative: verdict = %v, want unreadable", v)
	}
	reading := ReadLiveness(context.Background(), env, LivenessUnit{Agent: string(ag), SessionID: relativeCodexSession, InstancePath: instance}, nil)
	if reading.Liveness != LivenessUnreadable {
		t.Fatalf("relative: reading = %+v, want unreadable", reading)
	}
}

// TestRecordActivityLiveCantTellUnderARelativeOverride: a stale record whose
// lock directory can't be named is unknown, not gone.
func TestRecordActivityLiveCantTellUnderARelativeOverride(t *testing.T) {
	_, r := activityRecords(t)
	rec := SessionRecord{ID: relativeCodexSession, Cwd: "/x", Touched: time.Now().Add(-48 * time.Hour)}
	live, known := RecordActivityLive(r, rec, "/home/dev", envWith(r.HomeEnv, "rel"), time.Now(), time.Hour)
	if live || known {
		t.Fatalf("live=%v known=%v, want not known", live, known)
	}
}

// TestInstanceHasRecordedSessionSparesWhenAStoreCantBeFound covers the guard
// every rooted-worker check reads -- the backstop, the pass's guardLiveness,
// a stopped unit's reread and ReadLiveness's gone confirmation. For every
// relocatable agent, its override set relative means the instance is spared
// with a reason naming the variable. Unset or absolute with an empty store, it
// isn't.
func TestInstanceHasRecordedSessionSparesWhenAStoreCantBeFound(t *testing.T) {
	for ag, r := range relocatableAgents(t) {
		t.Run(string(ag), func(t *testing.T) {
			env, instance := livenessFixture(t)
			now := time.Now()

			if _, found := InstanceHasRecordedSession(env.Home, envWith(r.HomeEnv, ""), time.Hour, instance, now); found {
				t.Fatal("unset with empty stores: spared")
			}
			if _, found := InstanceHasRecordedSession(env.Home, envWith(r.HomeEnv, t.TempDir()), time.Hour, instance, now); found {
				t.Fatal("absolute with an empty store: spared")
			}
			reason, found := InstanceHasRecordedSession(env.Home, envWith(r.HomeEnv, "rel/agent-home"), time.Hour, instance, now)
			if !found {
				t.Fatal("relative: not spared")
			}
			if !strings.Contains(reason, r.HomeEnv) {
				t.Fatalf("relative: reason %q doesn't name %s", reason, r.HomeEnv)
			}
			// The Besides form, which a stopped unit's reread uses, spares too.
			if _, found := InstanceHasRecordedSessionBesides(env.Home, envWith(r.HomeEnv, "rel/agent-home"), time.Hour, instance, now, []string{livenessSession}); !found {
				t.Fatal("relative: the Besides form didn't spare")
			}
			// No home at all is the same "can't tell".
			if _, found := InstanceHasRecordedSession("", envWith(r.HomeEnv, ""), time.Hour, instance, now); !found {
				t.Fatal("no home: not spared")
			}
		})
	}
}

// TestReadLivenessKeepsAGoneSessionWhenAnotherStoreCantBeFound: a Claude
// mapping whose job entry is gone, read with the activity agent's override
// relative, reads live rather than gone: a worker of that agent may be rooted
// in the instance and niwa can't look.
func TestReadLivenessKeepsAGoneSessionWhenAnotherStoreCantBeFound(t *testing.T) {
	_, r := activityRecords(t)
	env, instance := livenessFixture(t)
	env.LookupEnv = envWith(r.HomeEnv, "")
	if got := ReadLiveness(context.Background(), env, LivenessUnit{Agent: "claude", SessionID: livenessSession, InstancePath: instance}, nil); got.Liveness != LivenessGone {
		t.Fatalf("unset: reading = %+v, want gone", got)
	}
	env.LookupEnv = envWith(r.HomeEnv, "rel/agent-home")
	got := ReadLiveness(context.Background(), env, LivenessUnit{Agent: "claude", SessionID: livenessSession, InstancePath: instance}, nil)
	if got.Liveness != LivenessLive || !strings.Contains(got.Reason, r.HomeEnv) {
		t.Fatalf("relative: reading = %+v, want live with a reason naming %s", got, r.HomeEnv)
	}
}
