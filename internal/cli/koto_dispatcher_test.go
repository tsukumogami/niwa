package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	testDispatcher       = "anchor-11111111-2222-4333-8444-555555555555"
	testDispatcherPrefix = "0123456789abcdef"
	callerDispatcher     = "anchor-99999999-8888-4777-8666-555555555555"
	callerPrefix         = "fedcba9876543210"
	kotoTestSessionID    = "6a7b8c9d-0e1f-4a2b-8c3d-4e5f6a7b8c9d"
)

// envMap reads a process environment into a map; the last value wins.
func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func TestDispatchShapeSetsKotoDispatcher(t *testing.T) {
	base := []string{
		config.KotoDispatcherAnchorEnv + "=" + callerDispatcher,
		config.KotoDispatcherPrefixEnv + "=" + callerPrefix,
		"HOME=/h",
	}
	shape := launchplan.EnvShape{
		// A workspace that still passes the anchor through gets niwa's
		// value, not the caller's.
		Passthrough:      []string{config.KotoDispatcherAnchorEnv},
		KotoDispatcher:   true,
		DispatcherAnchor: testDispatcher,
		DispatcherPrefix: testDispatcherPrefix,
	}
	settings := map[string]any{}
	proc := envMap(launchplan.ApplyEnv(claudeLaunchSpec(), settings, base, shape))
	if proc[config.KotoDispatcherAnchorEnv] != testDispatcher || proc[config.KotoDispatcherPrefixEnv] != testDispatcherPrefix {
		t.Errorf("worker environment = %v, want the dispatcher's anchor and prefix", proc)
	}
	raw, err := json.Marshal(settings["env"])
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]string
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	if env[config.KotoDispatcherAnchorEnv] != testDispatcher || env[config.KotoDispatcherPrefixEnv] != testDispatcherPrefix {
		t.Errorf("settings env = %v, want the dispatcher's anchor and prefix", env)
	}

	// The launch record holds both, and they survive a write and a read.
	root := t.TempDir()
	rec := workspace.LaunchRecord{DispatchID: resumeTestDispatchID, SessionID: kotoTestSessionID, Env: launchplan.EnvValues(base, shape)}
	if err := workspace.WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	got, err := workspace.ReadLaunchRecord(root, resumeTestDispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Env[config.KotoDispatcherAnchorEnv] != testDispatcher || got.Env[config.KotoDispatcherPrefixEnv] != testDispatcherPrefix {
		t.Errorf("launch record env = %v, want the dispatcher's anchor and prefix", got.Env)
	}
}

func TestDispatchShapeWithoutDispatcherDropsCallerValues(t *testing.T) {
	base := []string{
		config.KotoDispatcherAnchorEnv + "=" + callerDispatcher,
		config.KotoDispatcherPrefixEnv + "=" + callerPrefix,
	}
	for name, shape := range map[string]launchplan.EnvShape{
		"no dispatcher":       {KotoDispatcher: true},
		"malformed anchor":    {KotoDispatcher: true, DispatcherAnchor: "1bad", DispatcherPrefix: testDispatcherPrefix},
		"prefix without one":  {KotoDispatcher: true, DispatcherPrefix: testDispatcherPrefix},
		"malformed prefix":    {KotoDispatcher: true, DispatcherAnchor: testDispatcher, DispatcherPrefix: "ABCDEF0123456789"},
		"short prefix":        {KotoDispatcher: true, DispatcherAnchor: testDispatcher, DispatcherPrefix: "0123"},
		"anchor with a slash": {KotoDispatcher: true, DispatcherAnchor: "anchor/x"},
	} {
		proc, env := launchplan.ShapeEnv(base, shape)
		m := envMap(proc)
		if m[config.KotoDispatcherAnchorEnv] == callerDispatcher || m[config.KotoDispatcherPrefixEnv] == callerPrefix {
			t.Errorf("%s: the caller's value reached the worker: %v", name, m)
		}
		if _, ok := m[config.KotoDispatcherPrefixEnv]; ok {
			t.Errorf("%s: a prefix was set: %v", name, m)
		}
		if doc := settingsEnvDoc(t, env); strings.Contains(doc, `"`+config.KotoDispatcherPrefixEnv+`"`) {
			t.Errorf("%s: a prefix went into the settings env", name)
		}
	}
}

// A launch that doesn't own the two names (a watch review) shapes them like
// any other variable.
func TestWatchShapeLeavesKotoDispatcherAlone(t *testing.T) {
	base := []string{config.KotoDispatcherAnchorEnv + "=" + callerDispatcher}
	proc, _ := launchplan.ShapeEnv(base, launchplan.EnvShape{})
	if envMap(proc)[config.KotoDispatcherAnchorEnv] != callerDispatcher {
		t.Errorf("a watch launch lost the inherited anchor: %v", proc)
	}
}

func TestCallerKotoDispatcher(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	const parent = "11111111-2222-4333-8444-555555555555"

	anchor, prefix, notice := callerKotoDispatcher(env(map[string]string{
		config.KotoDispatcherAnchorEnv: callerDispatcher,
		config.KotoDispatcherPrefixEnv: callerPrefix,
	}), parent)
	if anchor != callerDispatcher || prefix != callerPrefix || notice != "" {
		t.Errorf("both set: got %q %q %q", anchor, prefix, notice)
	}

	anchor, prefix, notice = callerKotoDispatcher(env(nil), parent)
	if anchor != "anchor-"+parent || prefix != "" || !strings.Contains(notice, config.KotoDispatcherPrefixEnv) {
		t.Errorf("nothing set: got %q %q %q, want the parent session's anchor and a notice", anchor, prefix, notice)
	}

	anchor, prefix, notice = callerKotoDispatcher(env(map[string]string{config.KotoDispatcherPrefixEnv: callerPrefix}), "")
	if anchor != "" || prefix != "" || notice != "" {
		t.Errorf("no anchor and no parent: got %q %q %q, want nothing", anchor, prefix, notice)
	}
}

func TestResumeEnvRestoresRecordedDispatcher(t *testing.T) {
	base := []string{
		config.KotoDispatcherAnchorEnv + "=" + callerDispatcher,
		config.KotoDispatcherPrefixEnv + "=" + callerPrefix,
		"HOME=/h",
	}
	got := envMap(launchplan.ResumeEnv(base, nil, map[string]string{
		config.KotoDispatcherAnchorEnv: testDispatcher,
		config.KotoDispatcherPrefixEnv: testDispatcherPrefix,
	}))
	if got[config.KotoDispatcherAnchorEnv] != testDispatcher || got[config.KotoDispatcherPrefixEnv] != testDispatcherPrefix {
		t.Errorf("resumed environment = %v, want the recorded dispatcher", got)
	}

	// A record written before dispatch set the prefix restores the anchor
	// and gives the worker no prefix at all, not the caller's.
	got = envMap(launchplan.ResumeEnv(base, nil, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher}))
	if got[config.KotoDispatcherAnchorEnv] != testDispatcher {
		t.Errorf("pre-change record: anchor = %q, want %q", got[config.KotoDispatcherAnchorEnv], testDispatcher)
	}
	if v, ok := got[config.KotoDispatcherPrefixEnv]; ok {
		t.Errorf("pre-change record: the caller's prefix %q reached the worker", v)
	}

	// A record with no dispatcher passes neither of the caller's values.
	got = envMap(launchplan.ResumeEnv(base, nil, nil))
	if _, ok := got[config.KotoDispatcherAnchorEnv]; ok {
		t.Errorf("no recorded dispatcher: the caller's anchor reached the worker")
	}
}

func TestCheckResumeEnvAdmitsKotoDispatcher(t *testing.T) {
	none := func(string) bool { return false }
	ok := map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher, config.KotoDispatcherPrefixEnv: testDispatcherPrefix}
	if err := launchplan.CheckRecordedEnv(ok, none, launchplan.Profile{}, "", "", false); err != nil {
		t.Errorf("a well-formed dispatcher was refused: %v", err)
	}
	if err := launchplan.CheckRecordedEnv(map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher}, none, launchplan.Profile{}, "", "", false); err != nil {
		t.Errorf("a pre-change record's anchor was refused: %v", err)
	}
	for name, env := range map[string]map[string]string{
		"bad anchor":           {config.KotoDispatcherAnchorEnv: "anchor x"},
		"bad prefix":           {config.KotoDispatcherAnchorEnv: testDispatcher, config.KotoDispatcherPrefixEnv: "nothex0123456789"},
		"prefix and no anchor": {config.KotoDispatcherPrefixEnv: testDispatcherPrefix},
	} {
		if err := launchplan.CheckRecordedEnv(env, none, launchplan.Profile{}, "", "", false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWakeRestoresRecordedDispatcher(t *testing.T) {
	caller := []string{
		config.KotoDispatcherAnchorEnv + "=" + callerDispatcher,
		config.KotoDispatcherPrefixEnv + "=" + callerPrefix,
	}
	for name, rec := range map[string]workspace.LaunchRecord{
		"with a mode": {DispatchMode: config.DispatchModeAuto, Env: map[string]string{
			config.DispatchModeEnv:         config.DispatchModeAuto,
			config.KotoDispatcherAnchorEnv: testDispatcher,
			config.KotoDispatcherPrefixEnv: testDispatcherPrefix,
		}},
		"before modes": {Env: map[string]string{
			config.KotoDispatcherAnchorEnv: testDispatcher,
			config.KotoDispatcherPrefixEnv: testDispatcherPrefix,
		}},
	} {
		got := envMap(launchplan.ResumeEnv(caller, nil, wakeRecordedEnv(workerView{Record: &rec})))
		if got[config.KotoDispatcherAnchorEnv] != testDispatcher || got[config.KotoDispatcherPrefixEnv] != testDispatcherPrefix {
			t.Errorf("%s: wake environment = %v, want the recorded dispatcher", name, got)
		}
	}
	// A watch-staged worker, with no record, gets neither of the caller's.
	got := envMap(launchplan.ResumeEnv(caller, nil, wakeRecordedEnv(workerView{})))
	if _, ok := got[config.KotoDispatcherAnchorEnv]; ok {
		t.Errorf("no record: the caller's anchor reached the wake")
	}
}

func TestKotoVersionOrder(t *testing.T) {
	required, ok := parseKotoVersion(requiredKotoVersion)
	if !ok {
		t.Fatalf("requiredKotoVersion %q doesn't parse", requiredKotoVersion)
	}
	for _, c := range []struct {
		v     string
		older bool
	}{
		{"0.46.1", true},
		{"0.47.0", true},
		{requiredKotoVersion + "-dev", true},
		{requiredKotoVersion, false},
		{"0.48.1", false},
		{"0.49.0-dev", false},
		{"1.0.0", false},
	} {
		v, ok := parseKotoVersion(c.v)
		if !ok {
			t.Fatalf("%q doesn't parse", c.v)
		}
		if got := v.less(required); got != c.older {
			t.Errorf("%s older than %s = %v, want %v", c.v, requiredKotoVersion, got, c.older)
		}
	}
	for _, bad := range []string{"", "0.48", "x.y.z", "0.48.0.1"} {
		if _, ok := parseKotoVersion(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

// stubKoto replaces koto's lookup and runner for one test. run answers each
// invocation; calls records them.
func stubKoto(t *testing.T, present bool, run func(args []string) ([]byte, int, error)) *[][]string {
	t.Helper()
	var calls [][]string
	oldLook, oldRun := lookKoto, runKoto
	t.Cleanup(func() { lookKoto, runKoto = oldLook, oldRun })
	lookKoto = func() (string, error) {
		if !present {
			return "", errors.New("not found")
		}
		return "/stub/koto", nil
	}
	runKoto = func(_ context.Context, _, _ string, args ...string) ([]byte, int, error) {
		calls = append(calls, args)
		return run(args)
	}
	return &calls
}

func TestCheckKotoVersion(t *testing.T) {
	answer := func(v string) func([]string) ([]byte, int, error) {
		return func([]string) ([]byte, int, error) {
			return []byte(`{"version":"` + v + `","commit":"x","built_at":"y"}`), 0, nil
		}
	}
	var warned []string
	warn := func(s string) { warned = append(warned, s) }

	stubKoto(t, true, answer("0.47.0"))
	err := checkKotoVersion(context.Background(), warn)
	if err == nil {
		t.Fatal("koto 0.47.0 was let through")
	}
	if !strings.Contains(err.Error(), "0.47.0") || !strings.Contains(err.Error(), requiredKotoVersion) {
		t.Errorf("the refusal doesn't name both versions: %v", err)
	}

	stubKoto(t, true, answer(requiredKotoVersion))
	if err := checkKotoVersion(context.Background(), warn); err != nil {
		t.Errorf("koto %s refused: %v", requiredKotoVersion, err)
	}

	stubKoto(t, false, nil)
	if err := checkKotoVersion(context.Background(), warn); err != nil {
		t.Errorf("a machine without koto refused: %v", err)
	}

	warned = nil
	stubKoto(t, true, func([]string) ([]byte, int, error) { return []byte("garbage"), 0, nil })
	if err := checkKotoVersion(context.Background(), warn); err != nil || len(warned) != 1 {
		t.Errorf("an unreadable version: err %v, warnings %v; want a warning and no refusal", err, warned)
	}
}

// writeKotoTestRecord writes a launch record for kotoTestSessionID under a
// fresh root and returns the root.
func writeKotoTestRecord(t *testing.T, env map[string]string) string {
	t.Helper()
	root := t.TempDir()
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{DispatchID: resumeTestDispatchID, SessionID: kotoTestSessionID, Env: env}); err != nil {
		t.Fatal(err)
	}
	return root
}

// kotoOwnPrefix is the workspace prefix of the anchor fakeOrigin keeps.
const kotoOwnPrefix = "00112233445566aa"

// fakeOrigin is a koto that keeps one anchor's dispatcher record, answers as
// koto does on its cloud backend, or on its local one when local is set, and
// counts the corrections it writes.
type fakeOrigin struct {
	dispatcher, prefix string
	// changedBy is what last changed the record after the anchor was
	// opened, "" for none: koto's origin document leaves the key out then,
	// and leaves the recorded prefix out with it.
	changedBy string
	// local keeps no prefix in a correction, as koto's local backend does.
	local bool
	// linkless is an anchor with no dispatched-by link: the record names the
	// dispatcher, and the origin document reads unrecorded for linkReason,
	// "link not found" when that is empty.
	linkless   bool
	linkReason string
	// opening means the open that writes the link is still running. It holds
	// the lock a correction needs, so it is over before one is judged.
	opening bool
	// pushExit is the code koto exits with after it has printed an answer it
	// couldn't push: 3 when the push is still owed, 1 or 2 when the bucket
	// refused it. The rest goes to standard error.
	pushExit int
	// absent is how many more origin reads find no anchor, because koto's
	// open hasn't created it yet; below zero, none ever does.
	absent int
	// gone means the dispatcher a correction names has no anchor in the
	// store, so koto refuses to write it.
	gone bool
	// onCorrect, when set, runs before the next correction is judged, once.
	onCorrect   func()
	corrections int
}

// prefixOr is koto's reading of a record with no prefix: the anchor's own
// workspace, which the local backend has no prefix for.
func (f *fakeOrigin) prefixOr(p string) string {
	if p == "" && !f.local {
		return kotoOwnPrefix
	}
	return p
}

func (f *fakeOrigin) run(args []string) ([]byte, int, error) {
	switch strings.Join(args[:3], " ") {
	case "config get session.backend":
		if f.local {
			return []byte("local\n"), 0, nil
		}
		return []byte("cloud\n"), 0, nil
	case "session origin anchor-" + kotoTestSessionID:
		if f.absent != 0 {
			f.absent--
			return []byte(`{"command":"session origin","error":"session '` + args[2] + `' does not exist"}`), 2, nil
		}
		origin := map[string]string{"state": "none"}
		if f.linkless {
			origin = map[string]string{"state": "unrecorded", "named": f.dispatcher, "reason": cmp.Or(f.linkReason, "link not found")}
		} else if f.dispatcher != "" {
			origin = map[string]string{"state": "dispatched", "dispatcher": f.dispatcher}
		}
		if f.changedBy != "" {
			origin["changed_by"] = f.changedBy
			if f.prefix != "" {
				origin["dispatcher_prefix"] = f.prefix
			}
		}
		doc := map[string]any{"session": args[2], "origin": origin}
		out, _ := json.Marshal(doc)
		return out, 0, nil
	case "session anchor correct":
		var old, nw, prefix string
		for i := 3; i < len(args); i++ {
			switch {
			case strings.HasPrefix(args[i], "--old="):
				old = strings.TrimPrefix(args[i], "--old=")
			case args[i] == "--new":
				i++
				nw = args[i]
			case args[i] == "--new-prefix":
				i++
				prefix = args[i]
			}
		}
		if f.opening {
			f.opening, f.linkless = false, false
		}
		if f.onCorrect != nil {
			f.onCorrect()
			f.onCorrect = nil
		}
		if old != f.dispatcher {
			var recorded any
			if f.dispatcher != "" {
				recorded = f.dispatcher
			}
			out, _ := json.Marshal(map[string]any{"command": "session anchor correct", "error": "--old '" + old + "' isn't the dispatcher recorded", "recorded": recorded})
			return out, 2, nil
		}
		answer := "anchor=anchor-" + kotoTestSessionID + "\ndispatcher=" + nw + "\ncorrected="
		if nw == f.dispatcher && f.prefixOr(prefix) == f.prefixOr(f.prefix) {
			return []byte(answer + "no\n"), f.pushExit, nil
		}
		if f.gone {
			out, _ := json.Marshal(map[string]any{"command": "session anchor correct", "error": "--new: no anchor named '" + nw + "' in workspace " + prefix})
			return out, 2, nil
		}
		f.dispatcher, f.prefix, f.changedBy, f.linkless = nw, f.prefixOr(prefix), "correction", false
		if f.local {
			f.prefix = ""
		}
		f.corrections++
		return []byte(answer + "yes\n"), f.pushExit, nil
	}
	return nil, 2, nil
}

func TestCorrectKotoDispatcherMismatch(t *testing.T) {
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher, config.KotoDispatcherPrefixEnv: testDispatcherPrefix})
	koto := &fakeOrigin{dispatcher: callerDispatcher, prefix: callerPrefix}
	calls := stubKoto(t, true, koto.run)

	notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
	if koto.corrections != 1 || koto.dispatcher != testDispatcher || koto.prefix != testDispatcherPrefix {
		t.Fatalf("koto holds %q at %q after %d corrections; want the recorded dispatcher", koto.dispatcher, koto.prefix, koto.corrections)
	}
	if !strings.Contains(notice, callerDispatcher) || !strings.Contains(notice, testDispatcher) {
		t.Errorf("notice %q doesn't name the old and new dispatchers", notice)
	}
	last := strings.Join((*calls)[len(*calls)-1], " ")
	want := "session anchor correct --anchor anchor-" + kotoTestSessionID + " --old=" + callerDispatcher + " --new " + testDispatcher + " --new-prefix " + testDispatcherPrefix
	if last != want {
		t.Errorf("correction = %q, want %q", last, want)
	}

	// A second start finds the record matching and writes nothing.
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); notice != "" || koto.corrections != 1 {
		t.Errorf("second run: notice %q, %d corrections; want none and one", notice, koto.corrections)
	}
}

// TestCorrectKotoDispatcherChangedBy: a dispatcher koto changed after it
// opened the anchor stands, though the launch record names another. One koto
// reports no change for, as a koto that doesn't know changed_by reports every
// record, is corrected.
func TestCorrectKotoDispatcherChangedBy(t *testing.T) {
	for _, c := range []struct {
		name, changedBy string
		corrected       bool
	}{
		{"continues", "continues", false},
		{"adopted", "adopted", false},
		{"correction naming another dispatcher", "correction", false},
		{"a cause niwa doesn't know", "reassigned", false},
		{"absent", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher, config.KotoDispatcherPrefixEnv: testDispatcherPrefix})
			koto := &fakeOrigin{dispatcher: callerDispatcher, prefix: callerPrefix, changedBy: c.changedBy}
			calls := stubKoto(t, true, koto.run)
			notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
			if c.corrected {
				if koto.corrections != 1 || koto.dispatcher != testDispatcher || koto.prefix != testDispatcherPrefix || notice == "" {
					t.Errorf("koto holds %q at %q after %d corrections, notice %q; want the launch record's after one, with a notice", koto.dispatcher, koto.prefix, koto.corrections, notice)
				}
				return
			}
			if notice != "" {
				t.Errorf("notice %q for a record koto changed", notice)
			}
			if koto.corrections != 0 || koto.dispatcher != callerDispatcher || koto.prefix != callerPrefix {
				t.Errorf("koto holds %q at %q after %d corrections; want its own record kept", koto.dispatcher, koto.prefix, koto.corrections)
			}
			if len(*calls) != 1 {
				t.Errorf("koto calls = %v, want the origin read alone", *calls)
			}
		})
	}
}

func TestCorrectKotoDispatcherNoneRecorded(t *testing.T) {
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher})
	koto := &fakeOrigin{}
	stubKoto(t, true, koto.run)
	kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
	if koto.corrections != 1 || koto.dispatcher != testDispatcher {
		t.Errorf("an anchor with no dispatcher: koto holds %q after %d corrections", koto.dispatcher, koto.corrections)
	}
}

// TestCorrectKotoDispatcherMatch: a session whose dispatcher is the launch
// record's gets no notice at any start. koto's origin document names no
// prefix for a record that hasn't changed since its anchor was opened, so a
// launch record with a prefix never finds it there.
func TestCorrectKotoDispatcherMatch(t *testing.T) {
	for _, c := range []struct {
		name string
		// wantPrefix is the launch record's prefix, "" for a record without
		// one.
		wantPrefix string
		koto       fakeOrigin
		// corrections is how many koto writes over both starts.
		corrections int
	}{
		{"cloud", testDispatcherPrefix, fakeOrigin{prefix: testDispatcherPrefix}, 0},
		{"cloud, the session's own workspace", kotoOwnPrefix, fakeOrigin{}, 0},
		{"cloud, no prefix in the launch record", "", fakeOrigin{prefix: testDispatcherPrefix}, 0},
		{"local", testDispatcherPrefix, fakeOrigin{prefix: testDispatcherPrefix, local: true}, 0},
		// koto answers corrected=yes here, and its record names the same
		// dispatcher as before, with no prefix.
		{"local, anchor opened without the prefix", testDispatcherPrefix, fakeOrigin{local: true}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher}
			if c.wantPrefix != "" {
				env[config.KotoDispatcherPrefixEnv] = c.wantPrefix
			}
			root := writeKotoTestRecord(t, env)
			koto := c.koto
			koto.dispatcher = testDispatcher
			stubKoto(t, true, koto.run)
			for _, start := range []string{"first", "second"} {
				if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); notice != "" {
					t.Errorf("%s start: notice %q for a matching dispatcher", start, notice)
				}
			}
			if koto.corrections != c.corrections || koto.dispatcher != testDispatcher {
				t.Errorf("koto holds %q after %d corrections, want %q after %d", koto.dispatcher, koto.corrections, testDispatcher, c.corrections)
			}
		})
	}
}

// TestCorrectKotoDispatcherPrefixOnly: a record naming the right dispatcher
// in the wrong workspace is corrected and reported once, unless koto changed
// it after the anchor was opened.
func TestCorrectKotoDispatcherPrefixOnly(t *testing.T) {
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher, config.KotoDispatcherPrefixEnv: testDispatcherPrefix})
	for name, prefix := range map[string]string{"another prefix": callerPrefix, "no prefix": ""} {
		t.Run(name, func(t *testing.T) {
			koto := &fakeOrigin{dispatcher: testDispatcher, prefix: prefix}
			stubKoto(t, true, koto.run)
			notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
			if koto.corrections != 1 || koto.dispatcher != testDispatcher || koto.prefix != testDispatcherPrefix {
				t.Errorf("koto holds %q at %q after %d corrections; want the launch record's after one", koto.dispatcher, koto.prefix, koto.corrections)
			}
			if !strings.Contains(notice, "corrected") || !strings.Contains(notice, testDispatcherPrefix) || strings.Contains(notice, "from "+testDispatcher) {
				t.Errorf("notice %q; want one naming the prefix, not a move from a dispatcher to itself", notice)
			}
			if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); notice != "" || koto.corrections != 1 {
				t.Errorf("second start: notice %q, %d corrections; want none and one", notice, koto.corrections)
			}
		})
	}
	t.Run("the dispatcher's anchor is gone", func(t *testing.T) {
		koto := &fakeOrigin{dispatcher: testDispatcher, local: true, gone: true}
		stubKoto(t, true, koto.run)
		for _, start := range []string{"first", "second"} {
			if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); notice != "" || koto.corrections != 0 {
				t.Errorf("%s start: notice %q, %d corrections; want neither, as the dispatcher is right", start, notice, koto.corrections)
			}
		}
		// The cloud backend keeps a prefix, and it may be the wrong one, so
		// the worker is told. So it is when koto doesn't name its backend.
		for name, c := range map[string]struct {
			koto  *fakeOrigin
			names bool
		}{
			"cloud":             {&fakeOrigin{dispatcher: testDispatcher, prefix: callerPrefix, gone: true}, true},
			"backend not named": {&fakeOrigin{dispatcher: testDispatcher, local: true, gone: true}, false},
		} {
			stubKoto(t, true, func(args []string) ([]byte, int, error) {
				if args[0] == "config" && !c.names {
					return nil, 1, nil
				}
				return c.koto.run(args)
			})
			notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
			for _, want := range []string{"dispatcher is " + testDispatcher, "couldn't check its workspace prefix", testDispatcherPrefix, "no anchor named"} {
				if !strings.Contains(notice, want) {
					t.Errorf("%s: notice %q, want %q in it", name, notice, want)
				}
			}
			if strings.Contains(notice, "not written") {
				t.Errorf("%s: notice %q reads as if the dispatcher were wrong", name, notice)
			}
		}
		// Another dispatcher is wrong, and koto's refusal to correct it is
		// reported.
		koto = &fakeOrigin{dispatcher: callerDispatcher, local: true, gone: true}
		stubKoto(t, true, koto.run)
		if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); !strings.Contains(notice, "not written") || !strings.Contains(notice, "no anchor named") {
			t.Errorf("another dispatcher: notice %q, want koto's refusal in it", notice)
		}
	})
	t.Run("the read after it fails", func(t *testing.T) {
		koto := &fakeOrigin{dispatcher: testDispatcher, prefix: callerPrefix}
		stubKoto(t, true, func(args []string) ([]byte, int, error) {
			if args[1] == "origin" && koto.corrections > 0 {
				return []byte(`{"error":"bucket unreachable"}`), 3, nil
			}
			return koto.run(args)
		})
		notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
		if !strings.Contains(notice, "couldn't check that it kept "+testDispatcherPrefix) || !strings.Contains(notice, "koto session origin") || strings.Contains(notice, "niwa: corrected") {
			t.Errorf("notice %q; want one that says the prefix couldn't be checked", notice)
		}
	})
	t.Run("changed since", func(t *testing.T) {
		koto := &fakeOrigin{dispatcher: testDispatcher, prefix: callerPrefix, changedBy: "continues"}
		calls := stubKoto(t, true, koto.run)
		if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); notice != "" || koto.prefix != callerPrefix || len(*calls) != 1 {
			t.Errorf("notice %q, koto at %q, calls %v; want its own record kept", notice, koto.prefix, *calls)
		}
	})
}

// TestCorrectKotoDispatcherReportsOnlyCorrectedYes: a correction koto didn't
// say it wrote is never reported as one.
func TestCorrectKotoDispatcherReportsOnlyCorrectedYes(t *testing.T) {
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher, config.KotoDispatcherPrefixEnv: testDispatcherPrefix})
	for _, c := range []struct {
		name, answer, want string
	}{
		{"yes", "anchor=a\ndispatcher=d\ncorrected=yes\n", "corrected this session's"},
		{"no", "anchor=a\ndispatcher=d\ncorrected=no\n", ""},
		{"neither", "anchor=a\n", "not written"},
	} {
		t.Run(c.name, func(t *testing.T) {
			stubKoto(t, true, func(args []string) ([]byte, int, error) {
				if args[1] == "origin" {
					return []byte(`{"origin":{"state":"dispatched","dispatcher":"` + callerDispatcher + `"}}`), 0, nil
				}
				return []byte(c.answer), 0, nil
			})
			notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
			if (c.want == "") != (notice == "") || !strings.Contains(notice, c.want) {
				t.Errorf("notice %q, want %q in it", notice, c.want)
			}
		})
	}
}

// TestCorrectKotoDispatcherUnrecorded: while an open is between creating the
// anchor and linking it, the origin reads unrecorded although koto's record
// names the dispatcher. The correction goes by the recorded one, and once the
// open is over a right dispatcher needs no notice.
func TestCorrectKotoDispatcherUnrecorded(t *testing.T) {
	for _, c := range []struct {
		name, wantPrefix string
		koto             fakeOrigin
		corrections      int
		notice           string // "" for none
	}{
		{"the right dispatcher", "", fakeOrigin{dispatcher: testDispatcher}, 0, ""},
		{"the right dispatcher and prefix", testDispatcherPrefix, fakeOrigin{dispatcher: testDispatcher, prefix: testDispatcherPrefix}, 0, ""},
		{"the right dispatcher, another prefix", testDispatcherPrefix, fakeOrigin{dispatcher: testDispatcher, prefix: callerPrefix}, 1, "corrected the workspace prefix"},
		{"another dispatcher", "", fakeOrigin{dispatcher: callerDispatcher}, 1, "from " + callerDispatcher + " to " + testDispatcher},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := writeKotoTestRecord(t, kotoTestEnv(c.wantPrefix))
			koto := c.koto
			koto.linkless, koto.opening = true, true
			stubKoto(t, true, koto.run)
			for _, want := range []string{c.notice, ""} {
				notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
				if (want == "") != (notice == "") || !strings.Contains(notice, want) || strings.Contains(notice, "link") {
					t.Errorf("notice %q, want %q in it", notice, want)
				}
			}
			if koto.corrections != c.corrections || koto.dispatcher != testDispatcher {
				t.Errorf("koto holds %q after %d corrections, want %q after %d", koto.dispatcher, koto.corrections, testDispatcher, c.corrections)
			}
		})
	}
}

// kotoTestEnv is a launch record's env naming testDispatcher, with prefix
// when it isn't empty.
func kotoTestEnv(prefix string) map[string]string {
	env := map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher}
	if prefix != "" {
		env[config.KotoDispatcherPrefixEnv] = prefix
	}
	return env
}

// TestCorrectKotoDispatcherLinkMissing: an origin that still isn't dispatched
// once koto has judged a correction has no link, so the dispatcher's list can
// leave out the session's questions. When no correction is written, which
// would make up for the link, every start says so.
func TestCorrectKotoDispatcherLinkMissing(t *testing.T) {
	const repair = "koto session link anchor-" + kotoTestSessionID + " --dispatched-by " + testDispatcher
	const failed = "link write failed: store error"
	for _, c := range []struct {
		name, wantPrefix string
		koto             fakeOrigin
		want             []string
		repaired         bool // whether the notice names the repair
	}{
		{"no link", "", fakeOrigin{}, []string{"link not found"}, true},
		{"its write failed", "", fakeOrigin{linkReason: failed}, []string{failed}, false},
		{"the prefix is right", testDispatcherPrefix, fakeOrigin{prefix: testDispatcherPrefix}, []string{"link not found"}, true},
		{"the prefix is right, its write failed", testDispatcherPrefix, fakeOrigin{prefix: testDispatcherPrefix, linkReason: failed}, []string{failed}, false},
		{"the dispatcher's anchor is gone, local", testDispatcherPrefix, fakeOrigin{local: true, gone: true}, []string{"link not found"}, true},
		{"the dispatcher's anchor is gone, cloud", testDispatcherPrefix, fakeOrigin{prefix: callerPrefix, gone: true}, []string{"couldn't check its workspace prefix", "link not found"}, true},
		{"a push is owed", testDispatcherPrefix, fakeOrigin{prefix: testDispatcherPrefix, pushExit: 3}, []string{"still has to push", "link not found"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := writeKotoTestRecord(t, kotoTestEnv(c.wantPrefix))
			koto := c.koto
			koto.dispatcher, koto.linkless = testDispatcher, true
			stubKoto(t, true, koto.run)
			for _, start := range []string{"first", "second"} {
				notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
				for _, want := range append(c.want, "dispatcher is "+testDispatcher, "the link to it is missing", "can leave out this session's") {
					if !strings.Contains(notice, want) {
						t.Errorf("%s start: notice %q, want %q in it", start, notice, want)
					}
				}
				if strings.Contains(notice, repair) != c.repaired || strings.Contains(notice, "not written") {
					t.Errorf("%s start: notice %q; want the repair named: %v, and no failed correction", start, notice, c.repaired)
				}
			}
			if koto.corrections != 0 {
				t.Errorf("%d corrections, want none", koto.corrections)
			}
		})
	}

	// A correction makes koto read the origin as dispatched again, so one that
	// was written leaves nothing to say about the link.
	for name, koto := range map[string]*fakeOrigin{
		"another dispatcher": {dispatcher: callerDispatcher, linkless: true},
		"another prefix":     {dispatcher: testDispatcher, prefix: callerPrefix, linkless: true},
	} {
		root := writeKotoTestRecord(t, kotoTestEnv(testDispatcherPrefix))
		stubKoto(t, true, koto.run)
		if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); !strings.Contains(notice, "niwa: corrected") || strings.Contains(notice, "link") || koto.corrections != 1 {
			t.Errorf("%s: notice %q after %d corrections; want the one correction reported", name, notice, koto.corrections)
		}
	}

	// The read that would tell whether the link is there can fail.
	root := writeKotoTestRecord(t, kotoTestEnv(""))
	koto, reads := &fakeOrigin{dispatcher: testDispatcher, linkless: true}, 0
	stubKoto(t, true, func(args []string) ([]byte, int, error) {
		if args[1] == "origin" {
			if reads++; reads > 1 {
				return []byte(`{"error":"store error"}`), 3, nil
			}
		}
		return koto.run(args)
	})
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); !strings.Contains(notice, "dispatcher is "+testDispatcher) || !strings.Contains(notice, "couldn't check that koto links") || strings.Contains(notice, "not written") {
		t.Errorf("the second read fails: notice %q; want the right dispatcher and an unchecked link", notice)
	}
}

// TestCorrectKotoDispatcherNotPushed: on the cloud backend koto can write a
// correction, print corrected=yes, and still fail to push it. The correction
// is reported as written. An exit 3 means the push is owed and can be tried
// again; with any other code the bucket refused it.
func TestCorrectKotoDispatcherNotPushed(t *testing.T) {
	for name, c := range map[string]struct {
		koto fakeOrigin
		want string
	}{
		"another dispatcher": {fakeOrigin{dispatcher: callerDispatcher}, "corrected this session's koto dispatcher from " + callerDispatcher},
		"another prefix":     {fakeOrigin{dispatcher: testDispatcher, prefix: callerPrefix}, "corrected the workspace prefix"},
		"nothing to correct": {fakeOrigin{dispatcher: testDispatcher, prefix: testDispatcherPrefix}, "dispatcher is " + testDispatcher},
	} {
		for _, exit := range []int{1, 2, 3} {
			root := writeKotoTestRecord(t, kotoTestEnv(testDispatcherPrefix))
			koto := c.koto
			koto.pushExit = exit
			stubKoto(t, true, koto.run)
			notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
			wants, not := []string{"push to koto's bucket was refused"}, "flush"
			if exit == 3 {
				wants, not = []string{"still has to push", "koto session flush anchor-" + kotoTestSessionID}, "refused"
			}
			for _, want := range append(wants, c.want, "recorded on this host", fmt.Sprintf("exited %d", exit)) {
				if !strings.Contains(notice, want) {
					t.Errorf("%s, exit %d: notice %q, want %q in it", name, exit, notice, want)
				}
			}
			if strings.Contains(notice, "not written") || strings.Contains(notice, not) {
				t.Errorf("%s, exit %d: notice %q; want neither %q nor a correction that wasn't written", name, exit, notice, not)
			}
		}
	}
}

// TestCorrectKotoDispatcherHidesTheHomeDirectory: an error koto's refusal
// quotes, and one from running koto, can name a path under the home directory.
func TestCorrectKotoDispatcherHidesTheHomeDirectory(t *testing.T) {
	real := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(real, home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	resolved := resolvedPath(home)
	root := writeKotoTestRecord(t, kotoTestEnv(""))
	said, _ := json.Marshal(map[string]string{"error": "can't read '" + home + "/.koto/a' or " + resolved + "/b, under " + home + "; not " + home + "x/c"})
	for name, c := range map[string]struct {
		run  func() ([]byte, int, error)
		want string
	}{
		"a refusal":    {func() ([]byte, int, error) { return said, 2, nil }, "can't read '~/.koto/a' or ~/b, under ~; not " + home + "x/c"},
		"running koto": {func() ([]byte, int, error) { return nil, -1, errors.New("fork/exec " + home + "/bin/koto: denied") }, "fork/exec ~/bin/koto: denied"},
	} {
		for _, command := range []string{"origin", "correct"} {
			stubKoto(t, true, func(args []string) ([]byte, int, error) {
				if command == "correct" && args[1] == "origin" {
					return []byte(`{"origin":{"state":"none"}}`), 0, nil
				}
				return c.run()
			})
			oldWait := kotoAnchorWait
			kotoAnchorWait = 0
			notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
			kotoAnchorWait = oldWait
			if !strings.Contains(notice, c.want) {
				t.Errorf("%s, %s: notice %q, want %q in it", name, command, notice, c.want)
			}
		}
	}
}

// TestCorrectKotoDispatcherTakeoverMeanwhile: a session that takes over a run
// between the origin read and the correction keeps the dispatcher koto moved
// it to.
func TestCorrectKotoDispatcherTakeoverMeanwhile(t *testing.T) {
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher})
	const third = "anchor-33333333-2222-4333-8444-555555555555"
	koto := &fakeOrigin{dispatcher: callerDispatcher}
	koto.onCorrect = func() { koto.dispatcher, koto.changedBy = third, "continues" }
	stubKoto(t, true, koto.run)
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); notice != "" || koto.corrections != 0 || koto.dispatcher != third {
		t.Errorf("notice %q, koto holds %q after %d corrections; want the takeover's dispatcher kept", notice, koto.dispatcher, koto.corrections)
	}
}

// TestCorrectKotoDispatcherWaitsForTheAnchor: koto's start hook runs beside
// niwa's, so the anchor may not be there at the first read.
func TestCorrectKotoDispatcherWaitsForTheAnchor(t *testing.T) {
	oldWait, oldPoll := kotoAnchorWait, kotoAnchorPoll
	t.Cleanup(func() { kotoAnchorWait, kotoAnchorPoll = oldWait, oldPoll })
	kotoAnchorWait, kotoAnchorPoll = 10*time.Second, time.Millisecond
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher})

	koto := &fakeOrigin{dispatcher: testDispatcher, absent: 3}
	stubKoto(t, true, koto.run)
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); notice != "" {
		t.Errorf("an anchor opened late with the right dispatcher: notice %q", notice)
	}
	koto = &fakeOrigin{dispatcher: callerDispatcher, absent: 3}
	stubKoto(t, true, koto.run)
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); !strings.Contains(notice, "corrected this session's") || koto.dispatcher != testDispatcher {
		t.Errorf("an anchor opened late with another dispatcher: notice %q, koto holds %q", notice, koto.dispatcher)
	}

	kotoAnchorWait = 20 * time.Millisecond
	koto = &fakeOrigin{absent: -1}
	stubKoto(t, true, koto.run)
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); !strings.Contains(notice, "not written") || !strings.Contains(notice, "does not exist") {
		t.Errorf("an anchor that never opens: notice %q, want koto's error in it", notice)
	}
}

// TestCorrectKotoDispatcherNamesKotosError: a refusal names the koto command
// and what koto said, on one line.
func TestCorrectKotoDispatcherNamesKotosError(t *testing.T) {
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher})
	stubKoto(t, true, func(args []string) ([]byte, int, error) {
		if args[1] == "origin" {
			return []byte(`{"origin":{"state":"none"}}`), 0, nil
		}
		return []byte(`{"command":"session anchor correct","error":"--new: no anchor\nnamed '` + testDispatcher + `'"}`), 2, nil
	})
	notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
	if !strings.Contains(notice, "koto session anchor correct exited 2: --new: no anchor") || strings.Contains(notice, "\n") {
		t.Errorf("notice %q; want the command, its exit code and koto's error on one line", notice)
	}
}

// TestCorrectKotoDispatcherLimit: a koto that hangs, here one whose child
// keeps its output open too, can't hold the start hook past the correction's
// own limit, and the notice names the command that hung.
func TestCorrectKotoDispatcherLimit(t *testing.T) {
	// The hook's own limit, and what the rest of it may need.
	if most := kotoCorrectionLimit + time.Second; most > 8*time.Second {
		t.Errorf("a correction can take %s of the context hook's 10s", most)
	}
	oldLook, oldLimit := lookKoto, kotoCorrectionLimit
	t.Cleanup(func() { lookKoto, kotoCorrectionLimit = oldLook, oldLimit })
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher})
	for _, c := range []struct{ name, script, want string }{
		{"the origin read", "sleep 30", "not written (koto session origin anchor-" + kotoTestSessionID + " didn't answer in time)"},
		{"the correction", `[ "$2" = origin ] && echo '{"origin":{"state":"none"}}' && exit 0; sleep 30`,
			"couldn't tell whether this session's koto dispatcher correction was written (koto session anchor correct didn't answer in time)"},
	} {
		bin := filepath.Join(t.TempDir(), "koto")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+c.script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		lookKoto = func() (string, error) { return bin, nil }
		kotoCorrectionLimit = 2 * time.Second
		start := time.Now()
		notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root)
		if took := time.Since(start); took > 15*time.Second {
			t.Errorf("%s hangs: the correction took %s", c.name, took)
		}
		if !strings.Contains(notice, c.want) {
			t.Errorf("%s hangs: notice %q, want %q in it", c.name, notice, c.want)
		}
	}
}

func TestCorrectKotoDispatcherNoRecordRunsNothing(t *testing.T) {
	calls := stubKoto(t, true, (&fakeOrigin{}).run)
	if notice := kotoDispatcherNotice(context.Background(), t.TempDir(), kotoTestSessionID, ""); notice != "" || len(*calls) != 0 {
		t.Errorf("no launch record: notice %q, koto calls %v; want neither", notice, *calls)
	}
	// A record naming no dispatcher runs nothing either.
	root := writeKotoTestRecord(t, map[string]string{config.ReapKeyEnv: resumeTestDispatchID})
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); notice != "" || len(*calls) != 0 {
		t.Errorf("no recorded dispatcher: notice %q, koto calls %v; want neither", notice, *calls)
	}
}

func TestCorrectKotoDispatcherFailuresAreNotices(t *testing.T) {
	root := writeKotoTestRecord(t, map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher})

	stubKoto(t, false, nil)
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); !strings.Contains(notice, "not written") {
		t.Errorf("koto missing: notice %q", notice)
	}

	stubKoto(t, true, func(args []string) ([]byte, int, error) {
		if args[1] == "origin" {
			return []byte(`{"origin":{"state":"none"}}`), 0, nil
		}
		return []byte(`{"error":"bucket unreachable"}`), 3, nil
	})
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); !strings.Contains(notice, "not written") || strings.Contains(notice, "bucket") ||
		!strings.Contains(notice, "koto session anchor correct exited 3") || !strings.Contains(notice, "storage error is left out") {
		t.Errorf("koto infrastructure failure: notice %q; want the command and that its storage error is left out", notice)
	}

	stubKoto(t, true, func([]string) ([]byte, int, error) { return nil, -1, errors.New("timed out") })
	if notice := kotoDispatcherNotice(context.Background(), root, kotoTestSessionID, root); !strings.Contains(notice, "not written") {
		t.Errorf("koto not answering: notice %q", notice)
	}
}
