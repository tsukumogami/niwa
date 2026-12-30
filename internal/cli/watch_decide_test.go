package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	decideTestHandle = "doc_briefs_alpha-0a1b2c3d"
	decideTestRaiser = "doc-worker"
	decideTestQID    = "0000000007"
)

// fakeDecideKoto stands in for koto on the workflow side: a question
// addressed to the staged session stays open until an answer is recorded in
// the store koto runs against, and decisions are kept as marker files there.
type fakeDecideKoto struct {
	t       *testing.T
	f       *watchDecideFixture
	mu      sync.Mutex
	calls   []fakeKotoCall
	fail    map[string]int    // verb -> exit code
	errOn   map[string]error  // verb -> run error
	outOn   map[string]string // verb -> stdout override
	openSeq []string          // successive decisions open outputs, used once each
	ids     int
}

type fakeKotoCall struct {
	Bin  string
	Env  kotoEnv
	Args []string
}

func kotoVerb(args []string) string {
	if len(args) >= 2 && (args[0] == "decisions" || args[0] == "session") {
		return args[0] + " " + args[1]
	}
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func (k *fakeDecideKoto) run(_ context.Context, bin string, env kotoEnv, args ...string) ([]byte, int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls = append(k.calls, fakeKotoCall{Bin: bin, Env: env, Args: append([]string{}, args...)})
	verb := kotoVerb(args)
	if err := k.errOn[verb]; err != nil {
		return nil, -1, err
	}
	if code := k.fail[verb]; code != 0 {
		return []byte(`{"error":"stub failure"}`), code, nil
	}
	if out, ok := k.outOn[verb]; ok {
		return []byte(out), 0, nil
	}
	staged := "niwa-staged-" + decideTestHandle
	switch verb {
	case "decisions open":
		if len(k.openSeq) > 0 {
			out := k.openSeq[0]
			k.openSeq = k.openSeq[1:]
			return []byte(out), 0, nil
		}
		if _, err := os.Stat(filepath.Join(env.KotoHome, "stub-answer")); err == nil {
			return []byte(`{"v":1,"at":"` + staged + `","questions":[]}`), 0, nil
		}
		return []byte(openQuestionJSON(staged, "q-ident", decideTestRaiser, decideTestQID, staged)), 0, nil
	case "status":
		return []byte(`{}`), 0, nil
	case "decisions list":
		data, err := os.ReadFile(filepath.Join(env.KotoHome, "stub-decision"))
		if err != nil {
			return []byte(`{"v":1,"session":"` + staged + `","decisions":[]}`), 0, nil
		}
		parts := strings.SplitN(string(data), " ", 2)
		return []byte(`{"v":1,"session":"` + staged + `","decisions":[{"session":"` + staged + `","id":"` + parts[0] +
			`","status":"in-effect","decision":{"id":"` + parts[0] + `","kind":"accept","outcome":"` + parts[1] + `","time":"2026-12-14T10:00:00.000Z"}}]}`), 0, nil
	case "decisions record":
		k.ids++
		id := "000000000" + itoaDecide(k.ids)
		outcome := argAfter(args, "--outcome")
		if err := os.WriteFile(filepath.Join(env.KotoHome, "stub-decision"), []byte(id+" "+outcome), 0o600); err != nil {
			return nil, 1, nil
		}
		return []byte(`{"v":1,"session":"` + staged + `","id":"` + id + `","status":"in-effect"}`), 0, nil
	case "decisions answer":
		k.ids++
		id := "000000000" + itoaDecide(k.ids)
		if err := os.WriteFile(filepath.Join(env.KotoHome, "stub-answer"), []byte(id), 0o600); err != nil {
			return nil, 1, nil
		}
		return []byte(`{"v":1,"session":"` + staged + `","id":"` + id + `","status":"in-effect"}`), 0, nil
	case "session pin":
		if k.f != nil {
			rec, err := watch.LoadStagedRecord(k.f.root, decideTestHandle)
			if err != nil || rec.Decided == nil {
				k.t.Errorf("a session was pinned before the record was marked decided")
			}
		}
		return []byte(`{}`), 0, nil
	}
	return []byte(`{"error":"verb not stubbed"}`), 2, nil
}

func (k *fakeDecideKoto) callsOf(verb string) []fakeKotoCall {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []fakeKotoCall
	for _, c := range k.calls {
		if kotoVerb(c.Args) == verb {
			out = append(out, c)
		}
	}
	return out
}

func itoaDecide(n int) string { return string(rune('0' + n%10)) }

func argAfter(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func argsAfterAll(args []string, flag string) []string {
	var out []string
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	return out
}

func openQuestionJSON(at, identity, raiser, id, addressee string) string {
	return `{"v":1,"at":"` + at + `","questions":[{"identity":"` + identity + `","session":"` + raiser + `","id":"` + id +
		`","relation":"addressee","addressee":{"typed":true,"kind":"session","name":"` + addressee + `"}}]}`
}

// decideKotoLog is the log koto 0.51 writes for a workflow just started, which
// names its template in the workflow_initialized event.
func decideKotoLog(workflow, template string) string {
	return `{"schema_version":1,"workflow":"` + workflow + `","template_hash":"9e7799e2697da9a68cb958c8c00cc007902046be221a52cfdea6a86e2e65f827","created_at":"2026-12-14T08:16:05.413Z","session_id":"00000000-0000-4000-8000-000000000001","template_name":"draft","dispatch_epoch":0}
{"seq":1,"timestamp":"2026-12-14T08:16:05.413Z","type":"workflow_initialized","payload":{"template_path":"` + template + `","variables":{},"machine":"host"}}
{"seq":2,"timestamp":"2026-12-14T08:16:05.413Z","type":"transitioned","payload":{"from":null,"to":"write","condition_type":"auto"}}
`
}

type watchDecideFixture struct {
	root, home, inst string
	store            watch.KotoStore
	rec              watch.StagedRecord
	koto             *fakeDecideKoto
	kills            []int
}

// setupDecide plants a launched staged document session: its record, its
// instance with document settings and a docs/ tree, and its koto store, and
// replaces every seam decide's outside effects go through.
func setupDecide(t *testing.T) *watchDecideFixture {
	t.Helper()
	root, home := setupWatchCharEnv(t)
	makeJobsDir(t)
	plainTerminalEnv(t)
	t.Setenv("KOTO_HOME", "")
	t.Setenv(config.StagedSessionEnv, "")
	stubKotoVersion(t, "koto 0.49.0 (stub)")

	f := &watchDecideFixture{root: root, home: home}
	f.inst = filepath.Join(root, "test-ws+"+decideTestHandle)
	if err := writeMinimalInstanceState(f.inst); err != nil {
		t.Fatal(err)
	}
	writeDecideFile(t, filepath.Join(f.inst, "public", "app", "docs", "briefs", "BRIEF-alpha.md"), "# Alpha\n")
	writeDecideFile(t, filepath.Join(f.inst, "public", "app", "README.md"), "outside docs\n")

	store, err := watch.NewKotoStore(home, root, filepath.Join(home, ".koto"), decideTestHandle)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(); err != nil {
		t.Fatal(err)
	}
	f.store = store
	t.Cleanup(func() { unsealDecide(store.Dir()) })
	writeDecideFile(t, filepath.Join(store.Live, "sessions", decideTestRaiser, "koto-"+decideTestRaiser+".state.jsonl"),
		decideKotoLog(decideTestRaiser, store.Live+"/cache/t.json"))
	writeDecideFile(t, filepath.Join(store.Live, "cache", "t.json"), "{}")

	if err := watch.ApplyDocumentSettings(f.inst, store, testDocumentPlaces(f.inst, store), "flow"); err != nil {
		t.Fatal(err)
	}
	digest, err := watch.ReviewSettingsDigest(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	// The settings file the session would be launched with, as every test that
	// builds its launch again writes it.
	testDocumentLaunch(f.inst, decideTestHandle, "p", "", "/p", store, testDocumentPlaces(f.inst, store), launchplan.EnvShape{ReapKey: "k"})
	f.rec = watch.StagedRecord{
		Handle: decideTestHandle, Owner: "acme", Repo: "app", InstancePath: f.inst,
		SettingsDigest: digest, Kind: watch.RecordKindDocument, Path: "docs/briefs/BRIEF-alpha.md",
		Commit: "abc1234def", Topic: "briefs-alpha", KotoRoot: store.Dir(),
		StagedSession: "niwa-staged-" + decideTestHandle, Launched: true, SessionID: reapLiveSessionID,
		ReadPlaces: testDocumentPlaces(f.inst, store),
	}
	if err := watch.SaveStagedRecord(root, f.rec); err != nil {
		t.Fatal(err)
	}

	f.koto = &fakeDecideKoto{t: t, f: f, fail: map[string]int{}, errOn: map[string]error{}, outOn: map[string]string{}}
	swapDecideSeams(t, f)
	chdir(t, root)
	return f
}

func swapDecideSeams(t *testing.T, f *watchDecideFixture) {
	t.Helper()
	prevAuth, prevAnc, prevList := decideCallerAuthority, decideStagedAncestry, decideListProcesses
	prevKG, prevKP, prevPG := decideKillGroup, decideKillPID, decideGetpgid
	prevRun, prevNow, prevWait, prevPoll, prevSettle := decideRunKoto, decideNow, decideLockWait, decideLockPoll, decideStopSettle
	prevLook, prevStop := lookKoto, stopSessionFunc
	t.Cleanup(func() {
		decideCallerAuthority, decideStagedAncestry, decideListProcesses = prevAuth, prevAnc, prevList
		decideKillGroup, decideKillPID, decideGetpgid = prevKG, prevKP, prevPG
		decideRunKoto, decideNow, decideLockWait, decideLockPoll, decideStopSettle = prevRun, prevNow, prevWait, prevPoll, prevSettle
		lookKoto, stopSessionFunc = prevLook, prevStop
	})
	decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
		return decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonNoMapping}, nil
	}
	decideStagedAncestry = func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
	}
	decideListProcesses = func(context.Context, string, string) *removal.Listing { return &removal.Listing{} }
	decideKillGroup = func(pg int) error { f.kills = append(f.kills, -pg); return nil }
	decideKillPID = func(pid int) error { f.kills = append(f.kills, pid); return nil }
	decideGetpgid = func(pid int) (int, error) { return pid, nil }
	decideRunKoto = f.koto.run
	decideNow = func() time.Time { return time.Date(2026, 12, 14, 9, 30, 15, 123e6, time.FixedZone("x", 3600)) }
	decideLockWait, decideLockPoll, decideStopSettle = 50*time.Millisecond, 10*time.Millisecond, 0
	lookKoto = func() (string, error) { return "/opt/koto/bin/koto", nil }
	stopSessionFunc = func(context.Context, string) error { return nil }
}

func writeDecideFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func unsealDecide(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type()&fs.ModeSymlink == 0 {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
}

func runDecide(t *testing.T, jsonOut bool, args ...string) (string, string, error) {
	t.Helper()
	cmd := &cobra.Command{}
	cmd.Flags().Bool("json", false, "")
	if jsonOut {
		_ = cmd.Flags().Set("json", "true")
	}
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(context.Background())
	err := runWatchDecide(cmd, args)
	return stdout.String(), stderr.String(), err
}

func (f *watchDecideFixture) loadRec(t *testing.T) watch.StagedRecord {
	t.Helper()
	rec, err := watch.LoadStagedRecord(f.root, decideTestHandle)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func (f *watchDecideFixture) exportDir(t *testing.T) string {
	t.Helper()
	d, err := watch.DraftsDir(f.home, f.root, decideTestHandle)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// assertNothingRecorded checks a refusal left no decided/, no export and an
// undecided record.
func (f *watchDecideFixture) assertNothingRecorded(t *testing.T) {
	t.Helper()
	if _, err := os.Lstat(f.store.Decided()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("decided/ was left behind (%v)", err)
	}
	if _, err := os.Lstat(f.exportDir(t)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the export was left behind (%v)", err)
	}
	if rec := f.loadRec(t); rec.Decided != nil {
		t.Errorf("the record was marked decided: %+v", rec.Decided)
	}
	if len(f.koto.callsOf("decisions record")) != 0 {
		t.Errorf("a decision was recorded")
	}
}

// assertKotoEnv checks every koto run: the absolute binary, exactly the three
// variables, never live/, and none of the verbs decide must never run.
func (f *watchDecideFixture) assertKotoEnv(t *testing.T) {
	t.Helper()
	for _, c := range f.koto.calls {
		if !filepath.IsAbs(c.Bin) {
			t.Errorf("koto ran by a relative path %q", c.Bin)
		}
		if c.Env.Home != f.home || c.Env.WorkflowsDir == "" || !strings.HasPrefix(c.Env.WorkflowsDir, watch.ScratchDir(f.home, f.root)) {
			t.Errorf("koto env = %+v", c.Env)
		}
		if c.Env.KotoHome == f.store.Live || strings.HasPrefix(c.Env.KotoHome, f.store.Live+"/") {
			t.Errorf("koto ran against live/: %v", c.Args)
		}
		switch c.Args[0] {
		case "next", "init", "rewind", "cancel":
			t.Errorf("koto %s was run", c.Args[0])
		}
	}
}

func TestDecideAcceptRecordsExportsAndSeals(t *testing.T) {
	f := setupDecide(t)
	out, _, err := runDecide(t, false, decideTestHandle, "accept")
	if err != nil {
		t.Fatalf("decide: %v", err)
	}
	for _, want := range []string{
		"accept acme/app:docs/briefs/BRIEF-alpha.md at abc1234def (handle " + decideTestHandle + ")",
		"accepted acme/app:docs/briefs/BRIEF-alpha.md",
		f.exportDir(t),
		"don't run git or an agent in " + f.inst,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	rec := f.loadRec(t)
	if rec.Decided == nil {
		t.Fatal("record not marked decided")
	}
	d := rec.Decided
	if d.Outcome != "accepted" || d.KotoOutcome != "accepted" || d.Decider != "person:owner" || d.Authority != "owner" ||
		d.Surface != "terminal" || d.DecidedAt != "2026-12-14T08:30:15.123Z" || d.Raiser != decideTestRaiser ||
		d.ExportPath != f.exportDir(t) || d.DecidedDir != f.store.Decided() || d.DecisionID == "" || d.AnswerID == "" ||
		d.Repository != "acme/app" || d.Commit != "abc1234def" || d.KotoSession != f.rec.StagedSession {
		t.Errorf("decision = %+v", d)
	}

	rc := f.koto.callsOf("decisions record")
	if len(rc) != 1 {
		t.Fatalf("decisions record ran %d times", len(rc))
	}
	a := rc[0].Args
	if a[2] != f.rec.StagedSession || argAfter(a, "--kind") != "accept" || argAfter(a, "--outcome") != "accepted" ||
		argAfter(a, "--by") != "person:owner" || argAfter(a, "--surface") != "terminal" ||
		!strings.Contains(argAfter(a, "--reason"), "2026-12-14T08:30:15.123Z") {
		t.Errorf("record args = %q", a)
	}
	subjects := argsAfterAll(a, "--subject")
	sort.Strings(subjects)
	if strings.Join(subjects, ",") != "commit=abc1234def,path=docs/briefs/BRIEF-alpha.md,repository=acme/app" {
		t.Errorf("subjects = %q", subjects)
	}
	if rc[0].Env.KotoHome != f.store.Decided() {
		t.Errorf("record ran in %s, not decided/", rc[0].Env.KotoHome)
	}
	ac := f.koto.callsOf("decisions answer")
	if len(ac) != 1 {
		t.Fatalf("decisions answer ran %d times", len(ac))
	}
	b := ac[0].Args
	if b[2] != decideTestRaiser || b[3] != decideTestQID || argAfter(b, "--in") != f.rec.StagedSession ||
		argAfter(b, "--basis") != f.rec.StagedSession+":"+d.DecisionID || argAfter(b, "--by") != "session" {
		t.Errorf("answer args = %q", b)
	}
	if argAfter(b, "--in") == b[2] {
		t.Errorf("the answer was recorded as the asker")
	}
	if n := len(f.koto.callsOf("session pin")); n != 2 {
		t.Errorf("session pin ran %d times, want 2", n)
	}
	f.assertKotoEnv(t)

	// The export holds docs/ and nothing outside it, in the default modes.
	got, err := os.ReadFile(filepath.Join(f.exportDir(t), "briefs", "BRIEF-alpha.md"))
	if err != nil || string(got) != "# Alpha\n" {
		t.Errorf("exported draft = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(f.exportDir(t), "README.md")); err == nil {
		t.Errorf("a file outside docs/ was exported")
	}
	// live/ is sealed; decided/ holds the decision.
	for _, p := range []string{f.store.Live, filepath.Join(f.store.Live, "cache")} {
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o500 {
			t.Errorf("%s mode = %v, want 0500", p, fi.Mode().Perm())
		}
	}
	if fi, _ := os.Stat(filepath.Join(f.store.Live, "cache", "t.json")); fi.Mode().Perm() != 0o400 {
		t.Errorf("live file mode = %v, want 0400", fi.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(f.store.Decided(), "stub-decision")); err != nil {
		t.Errorf("decided/ holds no decision: %v", err)
	}
	// The copy's template path points into the copy.
	state, _ := os.ReadFile(filepath.Join(f.store.Decided(), "sessions", decideTestRaiser, "koto-"+decideTestRaiser+".state.jsonl"))
	if !strings.Contains(string(state), f.store.Decided()+"/cache/t.json") {
		t.Errorf("decided/'s template_path wasn't rewritten: %s", state)
	}
	// The snapshot and workflows scratch directories are gone.
	if entries, _ := os.ReadDir(watch.ScratchDir(f.home, f.root)); len(entries) != 0 {
		t.Errorf("scratch left behind: %v", entries)
	}
}

func TestDecideDiscardRecordsRejectedAndExportsNothing(t *testing.T) {
	f := setupDecide(t)
	if _, _, err := runDecide(t, false, decideTestHandle, "discard"); err != nil {
		t.Fatalf("decide: %v", err)
	}
	rec := f.loadRec(t)
	if rec.Decided == nil || rec.Decided.Outcome != "discarded" || rec.Decided.KotoOutcome != "rejected" || rec.Decided.ExportPath != "" {
		t.Fatalf("decision = %+v", rec.Decided)
	}
	if got := argAfter(f.koto.callsOf("decisions record")[0].Args, "--outcome"); got != "rejected" {
		t.Errorf("koto outcome = %q, want rejected", got)
	}
	if _, err := os.Lstat(f.exportDir(t)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a discard exported the draft")
	}
}

func TestDecideJSONPrintsTheDecisionDocument(t *testing.T) {
	f := setupDecide(t)
	out, stderr, err := runDecide(t, true, decideTestHandle, "accept")
	if err != nil {
		t.Fatalf("decide: %v", err)
	}
	if !strings.HasPrefix(out, `{"schema":"niwa.watch.decide/v1",`) {
		t.Errorf("stdout = %s", out)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout isn't one document: %v\n%s", err, out)
	}
	if doc["outcome"] != "accepted" || doc["handle"] != decideTestHandle || doc["export_path"] != f.exportDir(t) {
		t.Errorf("doc = %v", doc)
	}
	if !strings.Contains(stderr, "accepted acme/app") {
		t.Errorf("the person's lines didn't go to stderr: %s", stderr)
	}
}

func TestDecideRefusesABadVerbOrHandleBeforeReadingAnything(t *testing.T) {
	// Outside any workspace: a check that ran after the cwd was classified
	// would fail differently.
	chdir(t, t.TempDir())
	for _, args := range [][]string{
		{decideTestHandle, "publish"},
		{"../x", "accept"},
		{"doc_a-ABCDEF12", "accept"},
		{"doc_a-1234567", "accept"},
		{"doc_" + strings.Repeat("a", 37) + "-01234567", "accept"},
	} {
		out, _, err := runDecide(t, true, args...)
		var x *exitCodeError
		if !errors.As(err, &x) || x.code != 2 {
			t.Errorf("%q: err = %v, want a usage error exiting 2", args, err)
		}
		if !strings.Contains(out, `"reason":"usage"`) {
			t.Errorf("%q: stdout = %s", args, out)
		}
	}
}

func TestDecideHandleFormMatchesMintedHandles(t *testing.T) {
	for _, topic := range []string{"briefs-alpha", "2026-roadmap", strings.Repeat("long-topic-", 8), "a"} {
		h, err := provision.NameSuffix(provision.Slug("doc-" + topic))
		if err != nil {
			t.Fatal(err)
		}
		if !watch.ValidDocumentHandle(h) {
			t.Errorf("minted handle %q for topic %q isn't accepted", h, topic)
		}
	}
}

const (
	decideTestCoordSession  = "c3c3c3c3-3333-4333-8333-c3c3c3c3c3c3"
	decideTestCoordDispatch = "3c803591-4c01-486f-a927-f96ec399d6a7"
)

func decideTestCoordinator() *watch.EligibleCoordinator {
	return &watch.EligibleCoordinator{SessionID: decideTestCoordSession, SessionName: "coord-0a1b2c3d", DispatchID: decideTestCoordDispatch}
}

func TestClassifyDecideCaller(t *testing.T) {
	coord := decideTestCoordinator()
	bound := func(id string) decideCallerAnswer {
		return decideCallerAnswer{State: authority.StateBound, SessionID: id}
	}
	// want is "developer", "coordinator" or "" for not-eligible.
	cases := []struct {
		name  string
		ans   decideCallerAnswer
		err   error
		coord *watch.EligibleCoordinator
		want  string
	}{
		{"terminal", decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonNoMapping}, nil, nil, "developer"},
		{"terminal with a coordinator named", decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonNoMapping}, nil, coord, "developer"},
		{"bound", decideCallerAnswer{State: authority.StateBound}, nil, nil, ""},
		{"bound, no coordinator named", bound(decideTestCoordSession), nil, nil, ""},
		{"bound to the eligible coordinator", bound(decideTestCoordSession), nil, coord, "coordinator"},
		{"bound to another session", bound("d4d4d4d4-4444-4444-8444-d4d4d4d4d4d4"), nil, coord, ""},
		{"bound with no session id", decideCallerAnswer{State: authority.StateBound}, nil, coord, ""},
		{"coordinator with a malformed dispatch id", bound(decideTestCoordSession), nil, &watch.EligibleCoordinator{SessionID: decideTestCoordSession, DispatchID: "x"}, ""},
		{"record-unusable for the coordinator's id", decideCallerAnswer{State: authority.StateRecordUnusable, SessionID: decideTestCoordSession}, nil, coord, ""},
		{"record-unusable", decideCallerAnswer{State: authority.StateRecordUnusable, Reason: authority.ReasonRecordMissing}, nil, nil, ""},
		{"hook-mapping", decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonHookMapping}, nil, coord, ""},
		{"other-instance", decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonOtherInstance}, nil, nil, ""},
		{"unknown state", decideCallerAnswer{State: "mystery", Reason: authority.ReasonNoMapping}, nil, nil, ""},
		{"not-dispatched without reason", decideCallerAnswer{State: authority.StateNotDispatched}, nil, nil, ""},
		{"error", decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonNoMapping}, errors.New("unreadable"), nil, ""},
		{"error for the coordinator", bound(decideTestCoordSession), errors.New("unreadable"), coord, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caller, err := classifyDecideCaller(tc.ans, tc.err, tc.coord)
			switch tc.want {
			case "developer":
				if err != nil || caller.Coordinator != nil {
					t.Fatalf("caller = %+v, err = %v, want the developer", caller, err)
				}
				if caller.Decider() != "person:owner" || caller.Authority() != "owner" {
					t.Errorf("developer decides as %s, %s", caller.Decider(), caller.Authority())
				}
			case "coordinator":
				if err != nil || caller.Coordinator == nil || *caller.Coordinator != *coord {
					t.Fatalf("caller = %+v, err = %v, want the coordinator", caller, err)
				}
				if caller.Decider() != "person:coord-0a1b2c3d" || caller.Authority() != "dispatcher:"+decideTestCoordDispatch {
					t.Errorf("coordinator decides as %s, %s", caller.Decider(), caller.Authority())
				}
			default:
				if decideWord(err) != decideNotEligible {
					t.Fatalf("err = %v, want not-eligible", err)
				}
			}
		})
	}
}

// A coordinator with no session name decides as its session id.
func TestDecideCallerDeciderFallsBackToTheSessionID(t *testing.T) {
	c := decideCaller{Coordinator: &watch.EligibleCoordinator{SessionID: decideTestCoordSession, DispatchID: decideTestCoordDispatch}}
	if got := c.Decider(); got != "person:"+decideTestCoordSession {
		t.Errorf("decider = %q", got)
	}
	if c.RunMode() != "unattended" || developerCaller.RunMode() != "attended" {
		t.Errorf("run modes = %s, %s", c.RunMode(), developerCaller.RunMode())
	}
}

// The eligible coordinator decides through the whole run: koto records it
// as the decider, the record carries its dispatcher authority, and decide
// --json prints the same document shape as for the developer.
func TestDecideAcceptByTheEligibleCoordinator(t *testing.T) {
	f := setupDecide(t)
	f.rec.EligibleCoordinator = decideTestCoordinator()
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
		return decideCallerAnswer{State: authority.StateBound, SessionID: decideTestCoordSession}, nil
	}
	out, _, err := runDecide(t, true, decideTestHandle, "accept")
	if err != nil {
		t.Fatalf("decide: %v", err)
	}
	d := f.loadRec(t).Decided
	if d == nil || d.Decider != "person:coord-0a1b2c3d" || d.Authority != "dispatcher:"+decideTestCoordDispatch || d.Outcome != "accepted" {
		t.Fatalf("decision = %+v", d)
	}
	a := f.koto.callsOf("decisions record")[0].Args
	if argAfter(a, "--by") != "person:coord-0a1b2c3d" || argAfter(a, "--run-mode") != "unattended" ||
		!strings.Contains(argAfter(a, "--reason"), "authority dispatcher:"+decideTestCoordDispatch) {
		t.Errorf("record args = %q", a)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout isn't one document: %v\n%s", err, out)
	}
	if doc["schema"] != "niwa.watch.decide/v1" || doc["authority"] != "dispatcher:"+decideTestCoordDispatch || doc["decider"] != "person:coord-0a1b2c3d" {
		t.Errorf("doc = %v", doc)
	}
}

// A session bound to anything but the eligible coordinator is refused,
// and so is the coordinator once the record no longer names it.
func TestDecideRefusesASessionThatIsntTheCoordinator(t *testing.T) {
	t.Run("another session", func(t *testing.T) {
		f := setupDecide(t)
		f.rec.EligibleCoordinator = decideTestCoordinator()
		if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
			t.Fatal(err)
		}
		decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
			return decideCallerAnswer{State: authority.StateBound, SessionID: "d4d4d4d4-4444-4444-8444-d4d4d4d4d4d4"}, nil
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideNotEligible {
			t.Fatalf("err = %v, want not-eligible", err)
		}
		if len(f.koto.calls) != 0 {
			t.Errorf("koto ran for a refused caller: %v", f.koto.calls)
		}
		f.assertNothingRecorded(t)
	})
	t.Run("no coordinator named", func(t *testing.T) {
		f := setupDecide(t)
		decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
			return decideCallerAnswer{State: authority.StateBound, SessionID: decideTestCoordSession}, nil
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideNotEligible {
			t.Fatalf("err = %v, want not-eligible", err)
		}
		f.assertNothingRecorded(t)
	})
}

func TestDecideCallerCheckRefusesStagedCallers(t *testing.T) {
	cases := map[string]func(t *testing.T, f *watchDecideFixture){
		"staged marker set": func(t *testing.T, f *watchDecideFixture) {
			t.Setenv(config.StagedSessionEnv, "niwa-staged-x")
		},
		"staged ancestor": func(t *testing.T, f *watchDecideFixture) {
			decideStagedAncestry = func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "process 9"}
			}
		},
		"unreadable ancestry": func(t *testing.T, f *watchDecideFixture) {
			decideStagedAncestry = func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: callerplace.AncestryUnknown, Detail: "process 9"}
			}
		},
		"cwd inside the staged instance": func(t *testing.T, f *watchDecideFixture) {
			chdir(t, filepath.Join(f.inst, "public", "app"))
		},
		"bound session": func(t *testing.T, f *watchDecideFixture) {
			decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
				return decideCallerAnswer{State: authority.StateBound}, nil
			}
		},
		"hook mapping": func(t *testing.T, f *watchDecideFixture) {
			decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
				return decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonHookMapping}, nil
			}
		},
		"authority error": func(t *testing.T, f *watchDecideFixture) {
			decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
				return decideCallerAnswer{}, errors.New("no")
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := setupDecide(t)
			setup(t, f)
			_, _, err := runDecide(t, false, decideTestHandle, "accept")
			if decideWord(err) != decideNotEligible {
				t.Fatalf("err = %v, want not-eligible", err)
			}
			if len(f.koto.calls) != 0 {
				t.Errorf("koto ran for a refused caller: %v", f.koto.calls)
			}
			f.assertNothingRecorded(t)
		})
	}
}

func TestRealDecideCallerAuthorityAtTheRoot(t *testing.T) {
	root := setupDispatchWorkspace(t)
	key := strings.Repeat("a", 64)
	dispatched := "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1"
	hooked := "b2b2b2b2-2222-4222-8222-b2b2b2b2b2b2"
	for _, m := range []workspace.SessionMapping{
		{SessionID: dispatched, Origin: workspace.MappingOriginDispatch, CallerKeySHA256: callerKeyHash(key)},
		{SessionID: hooked},
	} {
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
	}
	type want struct {
		state  authority.CheckState
		reason string
		err    bool
	}
	cases := []struct {
		name  string
		setup func(t *testing.T)
		want  want
	}{
		{"plain terminal", func(t *testing.T) {}, want{state: authority.StateNotDispatched, reason: authority.ReasonNoMapping}},
		{"caller key of a dispatched session", func(t *testing.T) {
			t.Setenv(config.CallerKeyEnv, key)
		}, want{state: authority.StateBound}},
		{"caller key matching nothing", func(t *testing.T) {
			t.Setenv(config.CallerKeyEnv, strings.Repeat("d", 64))
		}, want{err: true}},
		{"agent marker with no record", func(t *testing.T) {
			t.Setenv("CLAUDECODE", "1")
		}, want{err: true}},
		{"record of a dispatched session", func(t *testing.T) {
			t.Setenv("CLAUDECODE", "1")
			t.Setenv("CLAUDE_JOB_DIR", callerRecordDir(t, dispatched, root))
			stubBoundSessionRecord(t, 4343, dispatched)
		}, want{state: authority.StateBound}},
		{"record of a hook-provisioned session", func(t *testing.T) {
			t.Setenv("CLAUDECODE", "1")
			t.Setenv("CLAUDE_JOB_DIR", callerRecordDir(t, hooked, root))
			stubBoundSessionRecord(t, 4343, hooked)
		}, want{state: authority.StateNotDispatched, reason: authority.ReasonHookMapping}},
		{"record of a chat with no mapping", func(t *testing.T) {
			t.Setenv("CLAUDECODE", "1")
			t.Setenv("CLAUDE_JOB_DIR", callerRecordDir(t, "c3c3c3c3-3333-4333-8333-c3c3c3c3c3c3", root))
			stubBoundSessionRecord(t, 4343, "c3c3c3c3-3333-4333-8333-c3c3c3c3c3c3")
		}, want{state: authority.StateNotDispatched, reason: authority.ReasonNoMapping}},
		{"variable disagreeing with the record", func(t *testing.T) {
			t.Setenv("CLAUDECODE", "1")
			t.Setenv("CLAUDE_JOB_DIR", callerRecordDir(t, hooked, root))
			t.Setenv("CLAUDE_CODE_SESSION_ID", dispatched)
		}, want{err: true}},
		{"forged record outside the record root", func(t *testing.T) {
			t.Setenv("CLAUDECODE", "1")
			t.Setenv("CLAUDE_JOB_DIR", forgedRecordDir(t, hooked, root))
		}, want{err: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plainTerminalEnv(t)
			t.Setenv(config.CallerKeyEnv, "")
			tc.setup(t)
			ans, err := realDecideCallerAuthority(root, root)
			if tc.want.err {
				if err == nil {
					t.Fatalf("answer = %+v, want an error", ans)
				}
				return
			}
			if err != nil || ans.State != tc.want.state || ans.Reason != tc.want.reason {
				t.Fatalf("answer = %+v, %v; want %s %s", ans, err, tc.want.state, tc.want.reason)
			}
		})
	}
}

func TestDecideBusyWhileAPassHoldsTheLock(t *testing.T) {
	f := setupDecide(t)
	release, err := watch.TakePassLock(f.home, f.root, 4242, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, _, err = runDecide(t, false, decideTestHandle, "accept")
	if decideWord(err) != decideBusy || !strings.Contains(err.Error(), "pid 4242") {
		t.Fatalf("err = %v, want busy naming the holder", err)
	}
	if len(f.koto.calls) != 0 {
		t.Errorf("koto ran while the lock was held")
	}
	f.assertNothingRecorded(t)
}

func TestDecideNotWaiting(t *testing.T) {
	staged := "niwa-staged-" + decideTestHandle
	cases := map[string]func(k *fakeDecideKoto){
		"no question": func(k *fakeDecideKoto) { k.outOn["decisions open"] = `{"v":1,"questions":[]}` },
		"another addressee": func(k *fakeDecideKoto) {
			k.outOn["decisions open"] = openQuestionJSON(staged, "q", "w", "0000000001", "someone-else")
		},
		"two questions":       func(k *fakeDecideKoto) { k.outOn["decisions open"] = twoQuestions(staged) },
		"open exits 2":        func(k *fakeDecideKoto) { k.fail["decisions open"] = 2 },
		"open times out":      func(k *fakeDecideKoto) { k.errOn["decisions open"] = errors.New("timed out") },
		"unparsable output":   func(k *fakeDecideKoto) { k.outOn["decisions open"] = `not json` },
		"status of the asker": func(k *fakeDecideKoto) { k.fail["status"] = 2 },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := setupDecide(t)
			setup(f.koto)
			stopped := false
			stopSessionFunc = func(context.Context, string) error { stopped = true; return nil }
			f.rec.ShortID = "abc123"
			if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
				t.Fatal(err)
			}
			_, _, err := runDecide(t, false, decideTestHandle, "accept")
			if decideWord(err) != decideNotWaiting {
				t.Fatalf("err = %v, want not-waiting", err)
			}
			switch name {
			case "no question", "another addressee", "two questions", "unparsable output":
				if !strings.Contains(err.Error(), "no open question is addressed to "+staged) {
					t.Errorf("err = %v, want it to say that no question is open", err)
				}
			}
			if name == "no question" && !strings.Contains(err.Error(), "it won't ask. In that case: "+discardDocumentAdvice(f.rec)) {
				t.Errorf("the refusal doesn't say how to end a session that won't ask: %v", err)
			}
			if stopped {
				t.Errorf("the session was stopped although it wasn't waiting")
			}
			f.assertKotoEnv(t)
			f.assertNothingRecorded(t)
			if entries, _ := os.ReadDir(watch.ScratchDir(f.home, f.root)); len(entries) != 0 {
				t.Errorf("the snapshot was left behind: %v", entries)
			}
			if fi, _ := os.Stat(f.store.Live); fi.Mode().Perm() != 0o700 {
				t.Errorf("live/ was sealed on a refusal")
			}
		})
	}
}

func twoQuestions(staged string) string {
	q := `{"identity":"qN","session":"w","id":"000000000N","addressee":{"typed":true,"kind":"session","name":"` + staged + `"}}`
	return `{"v":1,"questions":[` + strings.ReplaceAll(q, "N", "1") + `,` + strings.ReplaceAll(q, "N", "2") + `]}`
}

func TestDecideStopUnconfirmed(t *testing.T) {
	t.Run("listing fails", func(t *testing.T) {
		f := setupDecide(t)
		decideListProcesses = func(context.Context, string, string) *removal.Listing {
			return &removal.Listing{Err: errors.New("ps failed")}
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStopUnconfirmed {
			t.Fatalf("err = %v, want stop-unconfirmed", err)
		}
		f.assertNothingRecorded(t)
	})
	t.Run("a process survives every round", func(t *testing.T) {
		f := setupDecide(t)
		decideListProcesses = func(context.Context, string, string) *removal.Listing {
			return &removal.Listing{Procs: []removal.Process{
				{PID: 500, Cwd: f.inst},
				{PID: 501, Files: []string{filepath.Join(f.store.Live, "x")}},
				{PID: 600, Cwd: "/elsewhere"},
			}}
		}
		// 500 and 600 share group 500; 501 is alone in its own group.
		decideGetpgid = func(pid int) (int, error) {
			if pid == 600 {
				return 500, nil
			}
			return pid, nil
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStopUnconfirmed {
			t.Fatalf("err = %v, want stop-unconfirmed", err)
		}
		f.assertNothingRecorded(t)
		groupKills, pidKills := map[int]int{}, map[int]int{}
		for _, k := range f.kills {
			if k < 0 {
				groupKills[-k]++
			} else {
				pidKills[k]++
			}
		}
		if groupKills[500] != 0 {
			t.Errorf("a group with a member outside the instance was killed")
		}
		if pidKills[500] != decideStopRounds || groupKills[501] != decideStopRounds {
			t.Errorf("kills = %v, want pid 500 alone and group 501 each round", f.kills)
		}
		if pidKills[600] != 0 {
			t.Errorf("a process outside the instance was killed")
		}
	})
	t.Run("a stopped session confirms", func(t *testing.T) {
		f := setupDecide(t)
		rounds := 0
		decideListProcesses = func(context.Context, string, string) *removal.Listing {
			rounds++
			if rounds > 2 {
				return &removal.Listing{}
			}
			return &removal.Listing{Procs: []removal.Process{{PID: 700, Cwd: f.inst}}}
		}
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
			t.Fatalf("decide: %v", err)
		}
	})
}

func TestDecideStoreTampered(t *testing.T) {
	cases := map[string]func(t *testing.T, f *watchDecideFixture){
		"settings digest changed": func(t *testing.T, f *watchDecideFixture) {
			f.rec.SettingsDigest = "0000"
			if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
				t.Fatal(err)
			}
		},
		"koto config.toml in live changed from niwa's seed": func(t *testing.T, f *watchDecideFixture) {
			// Create seeds config.toml read-only; a session that got it
			// writable and changed it is tampering.
			p := filepath.Join(f.store.Live, "config.toml")
			if err := os.Chmod(p, 0o600); err != nil {
				t.Fatal(err)
			}
			writeDecideFile(t, p, "x")
		},
		"owner directory in live": func(t *testing.T, f *watchDecideFixture) {
			writeDecideFile(t, filepath.Join(f.store.Live, "owner", "id"), "x")
		},
		"symlink in live": func(t *testing.T, f *watchDecideFixture) {
			if err := os.Symlink("/etc/passwd", filepath.Join(f.store.Live, "link")); err != nil {
				t.Fatal(err)
			}
		},
		"hard link in live": func(t *testing.T, f *watchDecideFixture) {
			if err := os.Link(filepath.Join(f.store.Live, "cache", "t.json"), filepath.Join(f.store.Live, "twin")); err != nil {
				t.Fatal(err)
			}
		},
		"answer aimed already": func(t *testing.T, f *watchDecideFixture) {
			writeDecideFile(t, filepath.Join(f.store.Live, "sessions", decideTestRaiser, "ctx", "koto", "aimed", "a1"), "{}")
		},
		"decision already in the staged session": func(t *testing.T, f *watchDecideFixture) {
			writeDecideFile(t, filepath.Join(f.store.Live, "stub-decision"), "0000000099 accepted")
		},
		"question gone from the copy": func(t *testing.T, f *watchDecideFixture) {
			staged := "niwa-staged-" + decideTestHandle
			f.koto.openSeq = []string{
				openQuestionJSON(staged, "q-ident", decideTestRaiser, decideTestQID, staged),
				`{"v":1,"questions":[]}`,
			}
		},
		"template outside the store cache": func(t *testing.T, f *watchDecideFixture) {
			writeDecideFile(t, filepath.Join(f.store.Live, "sessions", decideTestRaiser, "koto-"+decideTestRaiser+".state.jsonl"),
				decideKotoLog(decideTestRaiser, "/tmp/evil.json"))
		},
		"docs is a link out of the clone": func(t *testing.T, f *watchDecideFixture) {
			docs := filepath.Join(f.inst, "public", "app", "docs")
			if err := os.RemoveAll(docs); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), docs); err != nil {
				t.Fatal(err)
			}
		},
		"hard link in docs": func(t *testing.T, f *watchDecideFixture) {
			docs := filepath.Join(f.inst, "public", "app", "docs")
			if err := os.Link(filepath.Join(docs, "briefs", "BRIEF-alpha.md"), filepath.Join(docs, "twin.md")); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := setupDecide(t)
			setup(t, f)
			_, _, err := runDecide(t, false, decideTestHandle, "accept")
			if decideWord(err) != decideStoreTampered {
				t.Fatalf("err = %v, want store-tampered", err)
			}
			f.assertKotoEnv(t)
			f.assertNothingRecorded(t)
		})
	}
}

func TestDecideCopyLimit(t *testing.T) {
	t.Run("too many files in live", func(t *testing.T) {
		f := setupDecide(t)
		dir := filepath.Join(f.store.Live, "many")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < watch.CopyMaxFiles; i++ {
			if err := os.WriteFile(filepath.Join(dir, "f"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+itoaWide(i)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideCopyLimit {
			t.Fatalf("err = %v, want copy-limit", err)
		}
		f.assertNothingRecorded(t)
	})
	t.Run("export over the byte cap", func(t *testing.T) {
		f := setupDecide(t)
		big, err := os.Create(filepath.Join(f.inst, "public", "app", "docs", "big.bin"))
		if err != nil {
			t.Fatal(err)
		}
		if err := big.Truncate(watch.CopyMaxBytes + 1); err != nil {
			t.Fatal(err)
		}
		big.Close()
		_, _, err = runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideCopyLimit {
			t.Fatalf("err = %v, want copy-limit", err)
		}
		f.assertNothingRecorded(t)
	})
}

func itoaWide(n int) string {
	s := ""
	for i := 0; i < 5; i++ {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

func TestDecideKotoFailed(t *testing.T) {
	t.Run("record fails", func(t *testing.T) {
		f := setupDecide(t)
		f.koto.fail["decisions record"] = 1
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideKotoFailed {
			t.Fatalf("err = %v, want koto-failed", err)
		}
		if _, err := os.Lstat(f.store.Decided()); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("decided/ left behind")
		}
		if _, err := os.Lstat(f.exportDir(t)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("export left behind")
		}
	})
	t.Run("answer fails after the record", func(t *testing.T) {
		f := setupDecide(t)
		f.koto.fail["decisions answer"] = 1
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideKotoFailed {
			t.Fatalf("err = %v, want koto-failed", err)
		}
		if _, err := os.Lstat(f.store.Decided()); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("decided/ left behind after the answer failed")
		}
		if rec := f.loadRec(t); rec.Decided != nil {
			t.Errorf("record marked decided")
		}
	})
	t.Run("koto outside the supported versions", func(t *testing.T) {
		f := setupDecide(t)
		stubKotoVersion(t, "koto 0.51.1")
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideKotoFailed {
			t.Fatalf("err = %v, want koto-failed", err)
		}
		f.assertNothingRecorded(t)
	})
	t.Run("koto not found", func(t *testing.T) {
		f := setupDecide(t)
		lookKoto = func() (string, error) { return "", errors.New("not found") }
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideKotoFailed {
			t.Fatalf("err = %v, want koto-failed", err)
		}
		f.assertNothingRecorded(t)
	})
}

func TestDecideAlreadyDecidedRecordsNothingNew(t *testing.T) {
	f := setupDecide(t)
	if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
		t.Fatalf("first decide: %v", err)
	}
	first := *f.loadRec(t).Decided
	out, _, err := runDecide(t, true, decideTestHandle, "discard")
	if decideWord(err) != decideAlreadyDecided {
		t.Fatalf("second decide: err = %v, want already-decided", err)
	}
	if !strings.Contains(out, `"reason":"already-decided"`) {
		t.Errorf("stdout = %s", out)
	}
	if n := len(f.koto.callsOf("decisions record")); n != 1 {
		t.Errorf("decisions record ran %d times, want 1", n)
	}
	if n := len(f.koto.callsOf("decisions answer")); n != 1 {
		t.Errorf("decisions answer ran %d times, want 1", n)
	}
	if got := *f.loadRec(t).Decided; got != first {
		t.Errorf("the decision changed: %+v, was %+v", got, first)
	}
}

func TestDecideFinishesACrashedRun(t *testing.T) {
	f := setupDecide(t)
	// A run that recorded the decision in decided/ and crashed before the
	// answer and the mark.
	decided := f.store.Decided()
	writeDecideFile(t, filepath.Join(decided, "stub-decision"), "0000000005 accepted")
	if err := os.MkdirAll(f.exportDir(t), 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, err := runDecide(t, false, decideTestHandle, "accept")
	if decideWord(err) != decideAlreadyDecided {
		t.Fatalf("err = %v, want already-decided", err)
	}
	if n := len(f.koto.callsOf("decisions record")); n != 0 {
		t.Errorf("a new decision was recorded")
	}
	ac := f.koto.callsOf("decisions answer")
	if len(ac) != 1 || argAfter(ac[0].Args, "--basis") != f.rec.StagedSession+":0000000005" {
		t.Fatalf("answer calls = %v", ac)
	}
	rec := f.loadRec(t)
	if rec.Decided == nil || rec.Decided.DecisionID != "0000000005" || rec.Decided.Outcome != "accepted" ||
		rec.Decided.ExportPath != f.exportDir(t) || rec.Decided.Raiser != decideTestRaiser {
		t.Fatalf("decision = %+v", rec.Decided)
	}
	if fi, _ := os.Stat(f.store.Live); fi.Mode().Perm() != 0o500 {
		t.Errorf("live/ wasn't sealed")
	}
	f.assertKotoEnv(t)

	// A third run finds everything done: reads only.
	f.koto.calls = nil
	if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
		t.Fatalf("third decide: err = %v", err)
	}
	for _, c := range f.koto.calls {
		switch kotoVerb(c.Args) {
		case "decisions record", "decisions answer":
			t.Errorf("the finished run wrote %v", c.Args)
		}
	}
}

func TestDecideStartsFreshOverAnUnfinishedRun(t *testing.T) {
	f := setupDecide(t)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "leftover"), "x")
	writeDecideFile(t, filepath.Join(f.exportDir(t), "stale.md"), "x")
	if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
		t.Fatalf("decide: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.store.Decided(), "leftover")); err == nil {
		t.Errorf("the unfinished decided/ wasn't replaced")
	}
	if _, err := os.Stat(filepath.Join(f.exportDir(t), "stale.md")); err == nil {
		t.Errorf("the unfinished export wasn't replaced")
	}
	if f.loadRec(t).Decided == nil {
		t.Errorf("the fresh run didn't record")
	}
}

func TestDecideRefusesARecordThatIsntADocument(t *testing.T) {
	f := setupDecide(t)
	f.rec.KotoRoot = filepath.Join(f.home, "elsewhere")
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	out, _, err := runDecide(t, true, decideTestHandle, "accept")
	if err == nil || decideWord(err) != "" {
		t.Fatalf("err = %v, want a plain failure", err)
	}
	if !strings.Contains(out, `"reason":"`+clidoc.ReasonWord("failed")+`"`) {
		t.Errorf("stdout = %s, want a failed refusal", out)
	}
	f.assertNothingRecorded(t)
}

func TestPruneLeavesADecidedDocumentAlone(t *testing.T) {
	f := setupDecide(t)
	f.rec.Decided = &watch.DocumentDecision{Handle: decideTestHandle, Outcome: "accepted"}
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	pruneStagedRecord(context.Background(), &out, f.root, decideTestHandle, f.rec, nil, nil, nil, t.TempDir(), nil, nil, nil)
	if _, err := watch.LoadStagedRecord(f.root, decideTestHandle); err != nil {
		t.Errorf("the decided record was pruned: %v", err)
	}
	if _, err := os.Stat(f.inst); err != nil {
		t.Errorf("the decided instance was removed: %v", err)
	}
}

func TestRunKotoFixedSetsOnlyThreeVariables(t *testing.T) {
	for _, p := range []string{"/bin/sh", "/usr/bin/env"} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("%s is missing", p)
		}
	}
	// A koto that prints the environment it was started with. exec hands
	// the shell's exported environment to env unchanged.
	bin := filepath.Join(t.TempDir(), "koto")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec /usr/bin/env\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env := kotoEnv{Home: "/home/x", KotoHome: dir, WorkflowsDir: "/scratch/w"}
	out, code, err := runKotoFixed(context.Background(), bin, env, "status")
	if err != nil || code != 0 {
		t.Fatalf("run = %d, %v: %s", code, err, out)
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		// The shell sets these itself (macOS's /bin/sh exports SHLVL, some
		// shells export OLDPWD or _); none is something decide passed.
		name, _, _ := strings.Cut(line, "=")
		switch name {
		case "PWD", "OLDPWD", "SHLVL", "_":
			continue
		}
		got = append(got, line)
	}
	sort.Strings(got)
	want := []string{"HOME=/home/x", "KOTO_HOME=" + dir, "KOTO_WORKFLOWS_DIR=/scratch/w"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("environment = %q, want %q", got, want)
	}
	if _, _, err := runKotoFixed(context.Background(), "koto", env); err == nil {
		t.Errorf("a relative koto path was run")
	}
}

func TestParseOpenQuestion(t *testing.T) {
	staged := "niwa-staged-h"
	one := openQuestion{Identity: "i", Session: "w", ID: "0000000001"}
	for _, tc := range []struct {
		name, out string
		want      openFound
	}{
		{"one", openQuestionJSON(staged, "i", "w", "0000000001", staged), openOne},
		{"an empty list", `{"v":1,"questions":[]}`, openNone},
		{"a question to a person", `{"questions":[{"identity":"i","session":"w","id":"1","addressee":{"typed":true,"kind":"person","handle":"x"}}]}`, openNone},
		{"an unusable question to another session", openQuestionJSON(staged, "", "-w", "--x", "someone-else"), openNone},
		{"two", twoQuestions(staged), openSeveral},
		{"not JSON", "not json", openUnreadable},
		{"no output", "", openUnreadable},
		{"no list", `{"v":1}`, openUnreadable},
		{"a null list", `{"v":1,"questions":null}`, openUnreadable},
		{"an unusable session", openQuestionJSON(staged, "i", "-w", "0000000001", staged), openUnreadable},
		{"an unusable id", openQuestionJSON(staged, "i", "w", "--x", staged), openUnreadable},
		{"no identity", openQuestionJSON(staged, "", "w", "0000000001", staged), openUnreadable},
	} {
		wantQ := openQuestion{}
		if tc.want == openOne {
			wantQ = one
		}
		if q, found := parseOpenQuestion([]byte(tc.out), staged); found != tc.want || q != wantQ {
			t.Errorf("%s: = %+v, %d; want %+v, %d", tc.name, q, found, wantQ, tc.want)
		}
	}
}
