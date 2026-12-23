package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// stopFixture is a registered workspace whose Claude Code listing, claude stop
// and instance lock are fakes, with a job store under a temporary home.
type stopFixture struct {
	root string
	jobs string

	// before is the listing until a stop succeeds; after is the listing from
	// then on.
	before []removalpass.ClaudeSessionRow
	after  []removalpass.ClaudeSessionRow

	listErr error
	stopErr error
	lockErr error

	// stops holds the short id of every claude stop, locks the path of every
	// lock taken.
	stops   []string
	locks   []string
	stopped bool
}

func newStopFixture(t *testing.T) *stopFixture {
	t.Helper()
	f := &stopFixture{root: probeWorkspace(t)}
	probeRegistry(t, probeEntry("ws", f.root))

	home := canonicalTempDir(t)
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		t.Fatal("no launch spec for the Claude agent")
	}
	if spec.Records.HomeEnv != "" {
		t.Setenv(spec.Records.HomeEnv, "")
	}
	f.jobs = removal.RecordStoreRoot(spec.Records, home, os.Getenv)
	if f.jobs == "" {
		t.Fatal("no job store under the temporary home")
	}

	savedHome, savedList, savedStop, savedLock := enginebase.HomeDir, removalpass.ListClaudeSessionsFunc, stopSessionFunc, instancelock.TryFunc
	savedBound, savedPoll, savedAlive := retaskSettleBound, retaskSettlePoll, workerProcessAlive
	savedPlace := stopPlace
	t.Cleanup(func() {
		enginebase.HomeDir, removalpass.ListClaudeSessionsFunc, stopSessionFunc, instancelock.TryFunc = savedHome, savedList, savedStop, savedLock
		retaskSettleBound, retaskSettlePoll, workerProcessAlive = savedBound, savedPoll, savedAlive
		stopPlace = savedPlace
	})
	// The listed pids are made up; whatever runs under them on the host is
	// not the worker.
	workerProcessAlive = func(int, int64) bool { return false }
	// A person at a terminal unless a test places the caller otherwise.
	stopPlace = func(string) attribution.Attribution { return testPerson }
	enginebase.HomeDir = func() string { return home }
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if f.listErr != nil {
			return nil, f.listErr
		}
		if f.stopped {
			return f.after, nil
		}
		return f.before, nil
	}
	stopSessionFunc = func(_ context.Context, shortID string) error {
		f.stops = append(f.stops, shortID)
		if f.stopErr != nil {
			return f.stopErr
		}
		f.stopped = true
		return nil
	}
	instancelock.TryFunc = func(instancePath, holder string) (func(), error) {
		f.locks = append(f.locks, instancePath)
		if f.lockErr != nil {
			return nil, f.lockErr
		}
		return func() {}, nil
	}
	retaskSettleBound = time.Second
	retaskSettlePoll = time.Millisecond
	return f
}

// job writes body as the job state of the session with id sessionID.
func (f *stopFixture) job(t *testing.T, sessionID, body string) {
	t.Helper()
	dir := filepath.Join(f.jobs, sessionID[:8])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// stopJob is a job state file for sessionID with the given extra fields.
func stopJob(sessionID, fields string) string {
	return `{"sessionId":"` + sessionID + `"` + fields + `}`
}

const (
	stopJobIdle     = `,"state":"done","tempo":"idle"`
	stopJobBusy     = `,"state":"working","tempo":"active"`
	stopJobAwaiting = `,"state":"done","tempo":"idle","needs":"an answer"`
	stopJobAttached = `,"state":"blocked","tempo":"idle"`
	stopJobStopped  = `,"state":"stopped"`
)

// stopLiveRow is s's listing row with a live process; stopDoneRow is its row
// with none.
func stopLiveRow(s tgtSession) removalpass.ClaudeSessionRow {
	return removalpass.ClaudeSessionRow{ID: s.handle, SessionID: s.sessionID, PID: 42}
}

func stopDoneRow(s tgtSession) removalpass.ClaudeSessionRow {
	return removalpass.ClaudeSessionRow{ID: s.handle, SessionID: s.sessionID}
}

// run runs niwa stop with args against the fixture's workspace and returns
// its standard output.
func (f *stopFixture) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runStopCommand(t, append([]string{"--workspace", f.root}, args...)...)
}

// runStopCommand runs a fresh niwa stop command with args.
func runStopCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newStopCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// stopDocRead is a niwa.stop/v1 document as a reader decodes it.
type stopDocRead struct {
	Schema     string            `json:"schema"`
	Session    map[string]string `json:"session"`
	PriorState string            `json:"prior_state"`
	StopIssued bool              `json:"stop_issued"`
}

// decodeStopDoc checks out is exactly one niwa.stop/v1 document with schema
// first, and decodes it.
func decodeStopDoc(t *testing.T, out string) stopDocRead {
	t.Helper()
	if !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 {
		t.Fatalf("want one line ending in a newline, got %q", out)
	}
	if !strings.HasPrefix(out, `{"schema":"`+clidoc.KindStop+`",`) {
		t.Errorf("schema isn't the first key: %q", out)
	}
	var doc stopDocRead
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	return doc
}

// assertStopRefused checks err is stop's refusal of target with word, that
// out holds the matching niwa.refusal/v1 document, and that no claude stop
// ran.
func assertStopRefused(t *testing.T, f *stopFixture, out string, err error, target, word string) *workerRefusal {
	t.Helper()
	wr := tgtRefusal(t, err)
	if wr.Verb != verbStop || wr.Target != target || wr.State != word {
		t.Errorf("refusal = %s %q %q, want %s %q %q", wr.Verb, wr.Target, wr.State, verbStop, target, word)
	}
	doc := decodeRefusal(t, []byte(out))
	if doc.Command != verbStop || doc.Reason != word || doc.Request["target"] != target {
		t.Errorf("refusal document = %+v, want command %s, reason %s, target %q", doc, verbStop, word, target)
	}
	if f != nil && len(f.stops) != 0 {
		t.Errorf("claude stop ran for %v; a refusal must stop nothing", f.stops)
	}
	return wr
}

// A live session is stopped in every activity, busy and awaiting input
// included, by the short id its record holds, under the lock of its derived
// instance path.
func TestStopStopsALiveSessionInEveryActivity(t *testing.T) {
	cases := []struct {
		name   string
		fields string
		status string
		want   string
	}{
		{"idle", stopJobIdle, "", stopPriorIdle},
		{"idle by the listing", stopJobIdle, "idle", stopPriorIdle},
		{"busy", stopJobBusy, "", stopPriorBusy},
		{"busy by the listing", stopJobIdle, "busy", stopPriorBusy},
		{"awaiting input", stopJobAwaiting, "", stopPriorAwaitingInput},
		{"attached", stopJobAttached, "", stopPriorAttached},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStopFixture(t)
			tgtSeed(t, f.root, tgtAlpha)
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, tc.fields))
			row := stopLiveRow(tgtAlpha)
			row.Status = tc.status
			f.before = []removalpass.ClaudeSessionRow{row}
			f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}

			out, err := f.run(t, "--json", tgtAlpha.instanceName)
			if err != nil {
				t.Fatalf("stop: %v", err)
			}
			doc := decodeStopDoc(t, out)
			if doc.PriorState != tc.want || !doc.StopIssued {
				t.Errorf("prior_state %q stop_issued %v, want %q true", doc.PriorState, doc.StopIssued, tc.want)
			}
			if !slices.Equal(f.stops, []string{tgtAlpha.handle}) {
				t.Errorf("claude stop ran for %v, want the record's short id %s", f.stops, tgtAlpha.handle)
			}
			if want := filepath.Join(f.root, tgtAlpha.instanceName); !slices.Equal(f.locks, []string{want}) {
				t.Errorf("locked %v, want %s", f.locks, want)
			}
		})
	}
}

// The document's session holds every identity field niwa knows, and nothing
// a record doesn't carry.
func TestStopDocumentSession(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}

	out, err := f.run(t, "--json", tgtAlpha.sessionName)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	doc := decodeStopDoc(t, out)
	want := map[string]string{
		"dispatch_id":    tgtAlpha.dispatchID,
		"session_id":     tgtAlpha.sessionID,
		"short_id":       tgtAlpha.handle,
		"session_name":   tgtAlpha.sessionName,
		"instance_name":  tgtAlpha.instanceName,
		"instance_path":  filepath.Join(f.root, tgtAlpha.instanceName),
		"workspace_root": f.root,
		"agent":          string(agent.AgentClaude),
	}
	if len(doc.Session) != len(want) {
		t.Errorf("session = %v, want %v", doc.Session, want)
	}
	for k, v := range want {
		if doc.Session[k] != v {
			t.Errorf("session %s = %q, want %q", k, doc.Session[k], v)
		}
	}
}

// Without --json a stop prints one human line on standard output.
func TestStopPrintsOneHumanLine(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}

	out, err := f.run(t, tgtAlpha.handle)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("output %q, want one line", out)
	}
	if !strings.Contains(out, "stopped session "+tgtAlpha.sessionID) || !strings.Contains(out, stopPriorBusy) {
		t.Errorf("line %q doesn't name the session and its prior state", out)
	}
	if strings.HasPrefix(out, "{") {
		t.Errorf("flagless output is a document: %q", out)
	}
}

// A session with a session record and no launch record is stopped, and its
// document leaves out the fields only a launch record would carry.
func TestStopSessionWithNoLaunchRecord(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtDelta)
	f.job(t, tgtDelta.sessionID, stopJob(tgtDelta.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtDelta)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtDelta)}

	out, err := f.run(t, "--json", tgtDelta.sessionID)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	doc := decodeStopDoc(t, out)
	if doc.PriorState != stopPriorIdle || !doc.StopIssued {
		t.Errorf("prior_state %q stop_issued %v, want idle true", doc.PriorState, doc.StopIssued)
	}
	if !slices.Equal(f.stops, []string{tgtDelta.handle}) {
		t.Errorf("claude stop ran for %v, want %s", f.stops, tgtDelta.handle)
	}
	for _, k := range []string{"dispatch_id", "session_name"} {
		if _, ok := doc.Session[k]; ok {
			t.Errorf("session carries %s, which no record holds", k)
		}
	}
}

// A session that is already stopped is a success with no stop issued.
func TestStopAlreadyStopped(t *testing.T) {
	t.Run("listed with no process", func(t *testing.T) {
		f := newStopFixture(t)
		tgtSeed(t, f.root, tgtAlpha)
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
		f.before = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}

		out, err := f.run(t, "--json", tgtAlpha.instanceName)
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
		doc := decodeStopDoc(t, out)
		if doc.PriorState != stopPriorStopped || doc.StopIssued {
			t.Errorf("prior_state %q stop_issued %v, want stopped false", doc.PriorState, doc.StopIssued)
		}
		if len(f.stops) != 0 {
			t.Errorf("claude stop ran for %v", f.stops)
		}
	})
	t.Run("not listed and no job entry", func(t *testing.T) {
		f := newStopFixture(t)
		tgtSeed(t, f.root, tgtAlpha)

		out, err := f.run(t, "--json", tgtAlpha.instanceName)
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
		if doc := decodeStopDoc(t, out); doc.PriorState != stopPriorStopped || doc.StopIssued {
			t.Errorf("prior_state %q stop_issued %v, want stopped false", doc.PriorState, doc.StopIssued)
		}
		if len(f.stops) != 0 {
			t.Errorf("claude stop ran for %v", f.stops)
		}
	})
	t.Run("flagless", func(t *testing.T) {
		f := newStopFixture(t)
		tgtSeed(t, f.root, tgtAlpha)
		f.before = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}

		out, err := f.run(t, tgtAlpha.instanceName)
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
		if strings.Count(out, "\n") != 1 || !strings.Contains(out, "already stopped") {
			t.Errorf("output %q, want one line saying it was already stopped", out)
		}
	})
}

// A job state that reads stopped is reported as stopped, never as
// state-unknown, and no stop is issued for it.
func TestStopJobStateStopped(t *testing.T) {
	t.Run("no process", func(t *testing.T) {
		f := newStopFixture(t)
		tgtSeed(t, f.root, tgtAlpha)
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
		f.before = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}

		out, err := f.run(t, "--json", tgtAlpha.instanceName)
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
		if doc := decodeStopDoc(t, out); doc.PriorState != stopPriorStopped || doc.StopIssued {
			t.Errorf("prior_state %q stop_issued %v, want stopped false", doc.PriorState, doc.StopIssued)
		}
		if len(f.stops) != 0 {
			t.Errorf("claude stop ran for %v", f.stops)
		}
	})
	t.Run("not listed", func(t *testing.T) {
		f := newStopFixture(t)
		tgtSeed(t, f.root, tgtAlpha)
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))

		out, err := f.run(t, "--json", tgtAlpha.instanceName)
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
		if doc := decodeStopDoc(t, out); doc.PriorState != stopPriorStopped || doc.StopIssued {
			t.Errorf("prior_state %q stop_issued %v, want stopped false", doc.PriorState, doc.StopIssued)
		}
	})
	t.Run("a process still listed settles", func(t *testing.T) {
		f := newStopFixture(t)
		tgtSeed(t, f.root, tgtAlpha)
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
		calls := 0
		removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
			calls++
			if calls == 1 {
				return []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}, nil
			}
			return []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}, nil
		}

		out, err := f.run(t, "--json", tgtAlpha.instanceName)
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
		if doc := decodeStopDoc(t, out); doc.PriorState != stopPriorStopped || doc.StopIssued {
			t.Errorf("prior_state %q stop_issued %v, want stopped false", doc.PriorState, doc.StopIssued)
		}
		if len(f.stops) != 0 || calls < 2 {
			t.Errorf("claude stop ran for %v after %d listings; want no stop and a settle wait", f.stops, calls)
		}
	})
}

// Each refusal names its word, prints its refusal document under --json and
// runs no claude stop.
func TestStopRefusals(t *testing.T) {
	codex := tgtSession{
		sessionID:    "eeeeeeee-0000-4000-8000-000000000005",
		instanceName: "st+epsilon",
		handle:       "eeeeeeee",
	}
	cases := []struct {
		name   string
		target string
		word   string
		setup  func(t *testing.T, f *stopFixture)
	}{
		{
			name:   "an agent that declares no in-place stop",
			target: codex.handle,
			word:   retaskAgentUnsupported,
			setup: func(t *testing.T, f *stopFixture) {
				if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
					SessionID:    codex.sessionID,
					InstanceName: codex.instanceName,
					InstancePath: filepath.Join(f.root, codex.instanceName),
					Agent:        string(agent.AgentCodex),
					Handle:       codex.handle,
				}); err != nil {
					t.Fatal(err)
				}
				f.before = []removalpass.ClaudeSessionRow{stopLiveRow(codex)}
			},
		},
		{
			name:   "a session record whose short id fails its check",
			target: tgtAlpha.sessionID,
			word:   retaskInvalidRecord,
			setup: func(t *testing.T, f *stopFixture) {
				if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
					SessionID:    tgtAlpha.sessionID,
					InstanceName: tgtAlpha.instanceName,
					InstancePath: filepath.Join(f.root, tgtAlpha.instanceName),
					Agent:        string(agent.AgentClaude),
					Handle:       "bad handle;x",
				}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// The session id is checked before the missing short id is
			// refused, so the bad id gives invalid-record, never a
			// state-unknown that would quote it.
			name:   "a launch record whose session id fails its check, with no session record",
			target: tgtGamma.sessionName,
			word:   retaskInvalidRecord,
			setup: func(t *testing.T, f *stopFixture) {
				bad := tgtGamma
				bad.sessionID = "not a session id;x"
				tgtSeed(t, f.root, bad)
			},
		},
		{
			name:   "a launch record with no session record",
			target: tgtGamma.sessionName,
			word:   retaskStateUnknown,
			setup: func(t *testing.T, f *stopFixture) {
				tgtSeed(t, f.root, tgtGamma)
			},
		},
		{
			name:   "an unreadable job state",
			target: tgtAlpha.instanceName,
			word:   retaskStateUnknown,
			setup: func(t *testing.T, f *stopFixture) {
				tgtSeed(t, f.root, tgtAlpha)
				f.job(t, tgtAlpha.sessionID, "not a job state")
				f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
			},
		},
		{
			name:   "a listing that fails",
			target: tgtAlpha.instanceName,
			word:   retaskStateUnknown,
			setup: func(t *testing.T, f *stopFixture) {
				tgtSeed(t, f.root, tgtAlpha)
				f.listErr = errors.New("claude agents failed")
			},
		},
		{
			name:   "a live process with no job entry",
			target: tgtAlpha.instanceName,
			word:   retaskStateUnknown,
			setup: func(t *testing.T, f *stopFixture) {
				tgtSeed(t, f.root, tgtAlpha)
				f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
			},
		},
		{
			name:   "listed under another short id",
			target: tgtAlpha.instanceName,
			word:   retaskStateUnknown,
			setup: func(t *testing.T, f *stopFixture) {
				tgtSeed(t, f.root, tgtAlpha)
				f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
				f.before = []removalpass.ClaudeSessionRow{{ID: "ffffffff", SessionID: tgtAlpha.sessionID, PID: 42}}
			},
		},
		{
			name:   "a short id another session shares",
			target: tgtAlpha.instanceName,
			word:   stopShortIDShared,
			setup: func(t *testing.T, f *stopFixture) {
				tgtSeed(t, f.root, tgtAlpha)
				f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
				f.before = []removalpass.ClaudeSessionRow{
					stopLiveRow(tgtAlpha),
					{ID: tgtAlpha.handle, SessionID: tgtBeta.sessionID, PID: 43},
				}
			},
		},
		{
			name:   "an unknown target",
			target: "nobody",
			word:   retaskUnknownTarget,
			setup: func(t *testing.T, f *stopFixture) {
				tgtSeed(t, f.root, tgtAlpha)
			},
		},
		{
			name:   "an ambiguous target",
			target: "shared-name",
			word:   retaskAmbiguousTarget,
			setup: func(t *testing.T, f *stopFixture) {
				a, b := tgtAlpha, tgtBeta
				a.sessionName, b.sessionName = "shared-name", "shared-name"
				tgtSeed(t, f.root, a, b)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStopFixture(t)
			tc.setup(t, f)
			out, err := f.run(t, "--json", tc.target)
			assertStopRefused(t, f, out, err, tc.target, tc.word)
		})
	}
}

// A listed short id that fails the safe-handle check is never quoted: the
// refusal says the session is listed under another short id, and neither the
// document nor the human text carries the listed value.
func TestStopDoesNotQuoteAnUnsafeListedShortID(t *testing.T) {
	const listed = "ffff/../x $(y)"
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{{ID: listed, SessionID: tgtAlpha.sessionID, PID: 42}}
	out, err := f.run(t, "--json", tgtAlpha.instanceName)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.instanceName, retaskStateUnknown)
	if strings.Contains(out, listed) || strings.Contains(wr.Error(), listed) {
		t.Errorf("the refusal quotes the unchecked listed short id %q: %s", listed, out)
	}
	if !strings.Contains(wr.Error(), "under another short id") {
		t.Errorf("refusal = %q, want it to say the session is listed under another short id", wr.Error())
	}
}

// An ambiguous target's list quotes only the record values that pass their
// format checks, for stop and cleanup alike: a session record whose session
// id, instance name, dispatch id and session name all fail shows each as
// unreadableValue, in the document and the human text.
func TestAmbiguousTargetListLeavesUncheckedValuesOut(t *testing.T) {
	const (
		badSID  = "BAD-SID-SENTINEL"
		badInst = "bad/inst-sentinel"
		badDID  = "BAD-DID-SENTINEL"
		badName = "bad;name;sentinel"
	)
	seed := func(t *testing.T, root string) {
		t.Helper()
		tgtSeed(t, root, tgtAlpha)
		writeRawMapping(t, root, "zz-malformed", workspace.SessionMapping{
			SessionID:    badSID,
			InstanceName: badInst,
			InstancePath: filepath.Join(root, "elsewhere"),
			Agent:        string(agent.AgentClaude),
			Handle:       tgtAlpha.handle,
			SessionName:  badName,
			DispatchID:   badDID,
		})
	}
	check := func(t *testing.T, out string, err error) {
		t.Helper()
		wr := tgtRefusal(t, err)
		if wr.State != retaskAmbiguousTarget {
			t.Fatalf("refusal = %v, want ambiguous-target", err)
		}
		doc := decodeRefusal(t, []byte(out))
		for _, bad := range []string{badSID, badInst, badDID, badName} {
			if strings.Contains(out, bad) {
				t.Errorf("the refusal document quotes the unchecked value %q: %s", bad, out)
			}
			if strings.Contains(wr.Error(), bad) {
				t.Errorf("the refusal text quotes the unchecked value %q: %s", bad, wr.Error())
			}
		}
		if !strings.Contains(doc.Detail, unreadableValue) || !strings.Contains(doc.Detail, "session "+tgtAlpha.sessionID+": ") {
			t.Errorf("detail %q, want the checked session listed and the other's values shown as %s", doc.Detail, unreadableValue)
		}
	}
	t.Run("stop", func(t *testing.T) {
		f := newStopFixture(t)
		seed(t, f.root)
		out, err := f.run(t, "--json", tgtAlpha.handle)
		check(t, out, err)
		if len(f.stops) != 0 {
			t.Errorf("claude stop ran for %v", f.stops)
		}
	})
	t.Run("cleanup", func(t *testing.T) {
		f := newCleanupFixture(t)
		seed(t, f.root)
		out, _, err := f.run(t, "--json", tgtAlpha.handle)
		check(t, out, err)
		if len(f.rms) != 0 {
			t.Errorf("claude rm ran for %v", f.rms)
		}
	})
}

// A held lock refuses with concurrency and names the holder; nothing is
// listed or stopped.
func TestStopRefusesAHeldLock(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.lockErr = fmt.Errorf("%w: niwa cleanup (pid 4242)", workspace.ErrLockHeld)

	out, err := f.run(t, "--json", tgtAlpha.instanceName)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.instanceName, retaskConcurrency)
	if !strings.Contains(wr.Detail, "niwa cleanup (pid 4242)") {
		t.Errorf("detail %q doesn't name the holder", wr.Detail)
	}
}

// A claude stop that fails refuses with stop-failed.
func TestStopRefusesAFailedStop(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.stopErr = errors.New("exit status 1")

	out, err := f.run(t, "--json", tgtAlpha.instanceName)
	assertStopRefused(t, nil, out, err, tgtAlpha.instanceName, retaskStopFailed)
	if !slices.Equal(f.stops, []string{tgtAlpha.handle}) {
		t.Errorf("claude stop ran for %v, want one stop of %s", f.stops, tgtAlpha.handle)
	}
}

// A stop the listing never shows within the bound refuses with
// settle-timeout.
func TestStopRefusesAStopThatDoesntSettle(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	retaskSettleBound = 0

	out, err := f.run(t, "--json", tgtAlpha.instanceName)
	assertStopRefused(t, nil, out, err, tgtAlpha.instanceName, retaskSettleTimeout)
	if !slices.Equal(f.stops, []string{tgtAlpha.handle}) {
		t.Errorf("claude stop ran for %v, want one stop of %s", f.stops, tgtAlpha.handle)
	}
}

// A row that comes back under another short id after the stop is no settled
// stop: stop refuses with state-unknown instead of reporting success, and
// doesn't quote the new short id.
func TestStopRefusesARowThatMovesShortIDAfterTheStop(t *testing.T) {
	const moved = "ffffffff"
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{{ID: moved, SessionID: tgtAlpha.sessionID, PID: 42}}

	out, err := f.run(t, "--json", tgtAlpha.instanceName)
	wr := assertStopRefused(t, nil, out, err, tgtAlpha.instanceName, retaskStateUnknown)
	if !slices.Equal(f.stops, []string{tgtAlpha.handle}) {
		t.Errorf("claude stop ran for %v, want one stop of %s", f.stops, tgtAlpha.handle)
	}
	if !strings.Contains(wr.Error(), "under another short id") {
		t.Errorf("refusal = %q, want it to say the session is listed under another short id", wr.Error())
	}
	if strings.Contains(out, moved) {
		t.Errorf("the refusal document quotes the listed short id %q: %s", moved, out)
	}
}

// A row that is gone after the stop counts as stopped.
func TestStopCountsAGoneRowAsStopped(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = nil

	out, err := f.run(t, "--json", tgtAlpha.instanceName)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if doc := decodeStopDoc(t, out); doc.PriorState != stopPriorIdle || !doc.StopIssued {
		t.Errorf("prior_state %q stop_issued %v, want idle true", doc.PriorState, doc.StopIssued)
	}
}

// A wrong command line is a usage error: exit code 2, and under --json a
// refusal with reason usage. Nothing is stopped.
func TestStopUsageErrors(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}

	cases := []struct {
		name string
		args []string
	}{
		{"no target", []string{"--workspace", f.root, "--json"}},
		{"an empty target", []string{"--workspace", f.root, "--json", ""}},
		{"a target starting with a dash", []string{"--workspace", f.root, "--json", "--", "-x"}},
		{"two targets", []string{"--workspace", f.root, "--json", "a", "b"}},
		{"an empty workspace", []string{"--workspace", "", "--json", tgtAlpha.instanceName}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runStopCommand(t, tc.args...)
			var ur *usageRefusal
			if !errors.As(err, &ur) {
				t.Fatalf("error = %v (%T), want a usage refusal", err, err)
			}
			var xe *exitCodeError
			if !errors.As(err, &xe) || xe.code != 2 {
				t.Errorf("exit code error %v, want code 2", xe)
			}
			if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonUsage || doc.Command != verbStop {
				t.Errorf("refusal document = %+v, want command stop and reason usage", doc)
			}
			if len(f.stops) != 0 || len(f.locks) != 0 {
				t.Errorf("a usage error locked %v and stopped %v", f.locks, f.stops)
			}
		})
	}
}

// A flag cobra can't parse is a usage error too: exit code 2, with the usage
// document only when --json was parsed before the flag that failed. Nothing
// is stopped.
func TestStopFlagErrorsAreUsageErrors(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}

	cases := []struct {
		name    string
		args    []string
		wantDoc bool
	}{
		{"an unknown flag under --json", []string{"--workspace", f.root, "--json", "--bogus", tgtAlpha.instanceName}, true},
		{"a flag missing its value under --json", []string{"--json", tgtAlpha.instanceName, "--workspace"}, true},
		{"an unknown flag without --json", []string{"--workspace", f.root, "--bogus", tgtAlpha.instanceName}, false},
		{"--json after the unknown flag", []string{"--workspace", f.root, "--bogus", "--json", tgtAlpha.instanceName}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runStopCommand(t, tc.args...)
			var ur *usageRefusal
			if !errors.As(err, &ur) {
				t.Fatalf("error = %v (%T), want a usage refusal", err, err)
			}
			if code := wsExitCode(err); code != 2 {
				t.Errorf("exit code %d, want 2", code)
			}
			if !strings.HasPrefix(err.Error(), "niwa: error: "+verbStop+": ") {
				t.Errorf("human line = %q", err.Error())
			}
			if !tc.wantDoc {
				if out != "" {
					t.Errorf("standard output = %q, want nothing", out)
				}
				return
			}
			if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonUsage || doc.Command != verbStop {
				t.Errorf("refusal document = %+v, want command stop and reason usage", doc)
			}
		})
	}
	if len(f.stops) != 0 || len(f.locks) != 0 {
		t.Errorf("a flag error locked %v and stopped %v", f.locks, f.stops)
	}
}

// A --workspace the registry doesn't hold refuses with workspace-unknown.
func TestStopRefusesAnUnknownWorkspace(t *testing.T) {
	f := newStopFixture(t)
	other := probeWorkspace(t)

	for _, value := range []string{other, "no-such-workspace"} {
		out, err := runStopCommand(t, "--workspace", value, "--json", "anything")
		probeWorkspaceUnknown(t, err)
		doc := decodeRefusal(t, []byte(out))
		if doc.Reason != clidoc.ReasonWorkspaceUnknown || doc.Request["workspace"] != value || doc.Request["target"] != "anything" {
			t.Errorf("%q: refusal document = %+v", value, doc)
		}
	}
	if len(f.stops) != 0 || len(f.locks) != 0 {
		t.Errorf("locked %v and stopped %v", f.locks, f.stops)
	}
}

// The short -w spelling names the workspace too.
func TestStopTakesTheShortWorkspaceFlag(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.before = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}

	out, err := runStopCommand(t, "-w", "ws", "--json", tgtAlpha.instanceName)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if doc := decodeStopDoc(t, out); doc.PriorState != stopPriorStopped {
		t.Errorf("prior_state %q, want stopped", doc.PriorState)
	}
}

func TestStopIsWiredIntoRoot(t *testing.T) {
	for _, c := range rootCmd.Commands() {
		if c.Name() != verbStop {
			continue
		}
		ws := c.Flags().Lookup(stopWorkspaceFlag)
		if ws == nil || ws.Shorthand != "w" {
			t.Errorf("stop has no --%s/-w flag", stopWorkspaceFlag)
		}
		if j := c.Flags().Lookup(stopJSONFlag); j == nil || j.DefValue != "false" {
			t.Errorf("stop has no --%s flag that defaults to off", stopJSONFlag)
		}
		return
	}
	t.Fatal("stop is not registered on the root command")
}
