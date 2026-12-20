package cli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// liveKotoBinEnv names a koto binary for TestLiveKotoDispatcherCorrection.
// The test is skipped without it.
const liveKotoBinEnv = "NIWA_LIVE_KOTO_BIN"

// TestLiveKotoDispatcherCorrection runs the start hook's correction against
// a real koto in a scratch KOTO_HOME: a worker whose anchor names the wrong
// dispatcher is corrected to the one its launch record names, koto reports
// the recorded dispatcher afterwards, and a second run writes nothing. An
// adoption or a correction by hand made after that is left alone. A worker
// whose anchor already names the recorded dispatcher gets no notice, with or
// without the launch record's prefix in its anchor.
//
// Run it with NIWA_LIVE_KOTO_BIN=<path to koto> go test ./internal/cli -run
// TestLiveKotoDispatcherCorrection.
func TestLiveKotoDispatcherCorrection(t *testing.T) {
	bin := os.Getenv(liveKotoBinEnv)
	if bin == "" {
		t.Skipf("set %s to a koto binary to run this check", liveKotoBinEnv)
	}
	t.Setenv("KOTO_HOME", t.TempDir())
	t.Setenv("KOTO_SESSION_BACKEND", "local")
	for _, name := range []string{"KOTO_ANCHOR", config.KotoDispatcherAnchorEnv, config.KotoDispatcherPrefixEnv} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	prev := lookKoto
	lookKoto = func() (string, error) { return bin, nil }
	t.Cleanup(func() { lookKoto = prev })

	dir := t.TempDir()
	ctx := context.Background()
	// The koto under test must clear dispatch's version check: a release that
	// carries the correction is one dispatch accepts, with its version read.
	if err := checkKotoVersion(ctx, func(w string) { t.Fatalf("version check warned: %s", w) }); err != nil {
		t.Fatalf("dispatch refuses this koto: %v", err)
	}
	koto := func(args ...string) string {
		t.Helper()
		out, code, err := runKoto(ctx, bin, dir, args...)
		if err != nil || code != 0 {
			t.Fatalf("koto %s: exit %d, %v\n%s", strings.Join(args, " "), code, err, out)
		}
		return string(out)
	}
	open := func(sid string, extra ...string) {
		koto(append([]string{"session", "anchor", "open", "--harness-session", sid, "--source", "startup", "--workspace", dir}, extra...)...)
	}
	type originReport struct {
		State, Dispatcher, DispatcherPrefix string
	}
	origin := func(anchor string) originReport {
		t.Helper()
		var got kotoOrigin
		if err := json.Unmarshal([]byte(koto("session", "origin", anchor)), &got); err != nil {
			t.Fatalf("koto session origin %s: %v", anchor, err)
		}
		return originReport{got.Origin.State, got.Origin.Dispatcher, got.Origin.DispatcherPrefix}
	}

	const (
		dispatcherSID = "11111111-2222-4333-8444-555555555555"
		wrongSID      = "99999999-8888-4777-8666-555555555555"
		otherSID      = "77777777-8888-4777-8666-555555555555"
	)
	open(dispatcherSID)
	open(otherSID)
	open(wrongSID)
	open(kotoTestSessionID, "--dispatched-by", "anchor-"+wrongSID)
	worker := "anchor-" + kotoTestSessionID
	before := origin(worker)
	if before.Dispatcher != "anchor-"+wrongSID {
		t.Fatalf("the worker's anchor opened under %q, want anchor-%s", before.Dispatcher, wrongSID)
	}

	root := t.TempDir()
	env := map[string]string{config.KotoDispatcherAnchorEnv: "anchor-" + dispatcherSID}
	if before.DispatcherPrefix != "" {
		env[config.KotoDispatcherPrefixEnv] = before.DispatcherPrefix
	}
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{DispatchID: resumeTestDispatchID, SessionID: kotoTestSessionID, Env: env}); err != nil {
		t.Fatal(err)
	}

	if notice := correctKotoDispatcher(ctx, root, kotoTestSessionID, dir); !strings.Contains(notice, "corrected") || strings.Contains(notice, "not written") {
		t.Fatalf("first correction: %q", notice)
	}
	if got := origin(worker); got.State != "dispatched" || got.Dispatcher != "anchor-"+dispatcherSID {
		t.Errorf("after the correction koto reports %+v, want dispatched by anchor-%s", got, dispatcherSID)
	}
	if notice := correctKotoDispatcher(ctx, root, kotoTestSessionID, dir); notice != "" {
		t.Errorf("a second run wrote or reported something: %q", notice)
	}

	// A dispatcher koto changed since stands: here an adoption, then a
	// correction by hand to a dispatcher the launch record doesn't name.
	koto("session", "link", worker, "--adopted-by", "anchor-"+wrongSID)
	if notice := correctKotoDispatcher(ctx, root, kotoTestSessionID, dir); notice != "" || origin(worker).Dispatcher != "anchor-"+wrongSID {
		t.Errorf("after an adoption: notice %q, koto reports %+v; want the adopter kept", notice, origin(worker))
	}
	koto("session", "anchor", "correct", "--anchor", worker, "--old", "anchor-"+wrongSID, "--new", "anchor-"+otherSID)
	if notice := correctKotoDispatcher(ctx, root, kotoTestSessionID, dir); notice != "" || origin(worker).Dispatcher != "anchor-"+otherSID {
		t.Errorf("after a correction by hand: notice %q, koto reports %+v; want that dispatcher kept", notice, origin(worker))
	}

	// A worker whose anchor opened under the dispatcher its launch record
	// names, when that record has a prefix too. The last one's dispatcher has
	// no anchor in the store.
	for name, c := range map[string]struct {
		sid, dispatcherSID string
		open               []string
	}{
		"anchor opened with the prefix":    {"22222222-2222-4333-8444-555555555555", dispatcherSID, []string{"--dispatcher-prefix", testDispatcherPrefix}},
		"anchor opened without the prefix": {"33333333-2222-4333-8444-555555555555", dispatcherSID, nil},
		"dispatcher with no anchor":        {"44444444-2222-4333-8444-555555555555", "55555555-2222-4333-8444-555555555555", nil},
	} {
		open(c.sid, append([]string{"--dispatched-by", "anchor-" + c.dispatcherSID}, c.open...)...)
		root := t.TempDir()
		if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{DispatchID: resumeTestDispatchID, SessionID: c.sid, Env: map[string]string{
			config.KotoDispatcherAnchorEnv: "anchor-" + c.dispatcherSID,
			config.KotoDispatcherPrefixEnv: testDispatcherPrefix,
		}}); err != nil {
			t.Fatal(err)
		}
		for _, start := range []string{"first", "second"} {
			if notice := correctKotoDispatcher(ctx, root, c.sid, dir); notice != "" || origin("anchor-"+c.sid).Dispatcher != "anchor-"+c.dispatcherSID {
				t.Errorf("%s, %s start: notice %q, koto reports %+v; want no notice and the same dispatcher", name, start, notice, origin("anchor-"+c.sid))
			}
		}
	}
}
