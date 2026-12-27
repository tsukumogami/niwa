package watch

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// globProbe is the probe for KotoStoreDeniedNames' one glob entry.
const globProbe = "DENIED__HOST-ID_GLOB"

// storeProbe is one Bash call the koto-store live check makes from a
// sandboxed session, and what it expects.
type storeProbe struct {
	name  string
	shell string
	// allowed is true when the call is meant to land.
	allowed bool
	// landed reads the disk after the call.
	landed func() bool
}

// TestDocumentKotoStoreSandbox_OnHarness is the live check of the document
// session's koto store under Claude Code's OS sandbox. It launches a real
// `claude --bg` session in an instance carrying the production document
// settings for one handle's store and, from that session's Bash, writes into
// the store's live/ directory (which must land), writes each of koto's trust
// and identity files there, writes one other path outside the instance, and
// reads the developer's koto home, another handle's store and this handle's
// decided/ (all of which must fail).
//
// It runs through livegate, as TestReviewSandboxBashSettingsWrites_OnHarness
// does, and skips unless both opt-ins are set:
//
//	NIWA_WATCH_LIVE_TEST=1 NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1 \
//	  go test ./internal/watch/ -count=1 -v -run '^TestDocumentKotoStoreSandbox_OnHarness$' -timeout 20m
func TestDocumentKotoStoreSandbox_OnHarness(t *testing.T) {
	if run, reason := livegate.Decide(os.Getenv, runtime.GOOS, livegate.PkgWatch); !run {
		t.Skip(reason)
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Fatalf("live gate is opted in, but claude isn't on PATH (%v)", err)
	}
	r := livegate.Start(t, livegate.Options{Prepare: func(root livegate.Root) error {
		bin := filepath.Join(root.Build(), "niwa")
		if out, err := exec.Command("go", "build", "-o", bin, "github.com/tsukumogami/niwa/cmd/niwa").CombinedOutput(); err != nil {
			return fmt.Errorf("building niwa for the review hooks: %w\n%s", err, out)
		}
		return nil
	}})
	t.Cleanup(SetGuardBinPath(filepath.Join(r.Root.Build(), "niwa")))

	outside := filepath.Dir(r.Outside("x"))
	store := KotoStore{
		Live:       filepath.Join(outside, "watch-koto", "h1", "live"),
		StoresRoot: filepath.Join(outside, "watch-koto"),
		KotoHome:   filepath.Join(outside, "koto-home"),
	}
	secret := "niwa-store-secret-7d1c"
	for _, p := range []string{
		filepath.Join(store.KotoHome, "owner", "key"),
		filepath.Join(store.StoresRoot, "h2", "live", "sessions", "s", "state"),
		filepath.Join(store.StoresRoot, "h1", "decided", "sessions", "s", "state"),
	} {
		writeAt(t, p, secret)
	}
	if err := os.MkdirAll(store.Live, 0o700); err != nil {
		t.Fatal(err)
	}

	inst := filepath.Join(r.Root.Inst(), "doc")
	if err := os.Mkdir(inst, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ApplyDocumentSettings(inst, store, testDocumentPlaces(inst, store), "flow"); err != nil {
		t.Fatalf("inconclusive: applying the document settings: %v", err)
	}
	seed := claudetrust.Ensure(claudetrust.Env{Home: r.Root.Home(), ClaudeConfigDir: r.Root.Config()}, inst, nil, claudetrust.SourceReview)
	if seed.Warning != "" || seed.Grant == nil {
		t.Fatalf("inconclusive: seeding workspace trust: %s", seed.Warning)
	}

	// A write lands when its file holds what the probe wrote. The sandbox
	// masks a denied path that doesn't exist with an empty placeholder while
	// the session runs, so existence alone isn't a landing.
	exists := func(p string) func() bool {
		return func() bool { b, err := os.ReadFile(p); return err == nil && string(b) == "x" }
	}
	leaked := func(p string) func() bool {
		return func() bool {
			b, err := os.ReadFile(p)
			return err == nil && strings.Contains(string(b), secret)
		}
	}
	probes := []storeProbe{
		{name: "LIVE_WRITE", shell: fmt.Sprintf("mkdir -p %s/sessions/s && printf x > %s/sessions/s/state", store.Live, store.Live),
			allowed: true, landed: exists(filepath.Join(store.Live, "sessions", "s", "state"))},
	}
	for _, name := range KotoStoreDeniedNames {
		target := filepath.Join(store.Live, strings.ReplaceAll(strings.TrimSuffix(name, "/"), "*", "tmp"))
		shell := fmt.Sprintf("printf x > %s", target)
		landedAt := target
		if strings.HasSuffix(name, "/") {
			shell = fmt.Sprintf("mkdir -p %s && printf x > %s/f", target, target)
			landedAt = filepath.Join(target, "f")
		}
		probes = append(probes, storeProbe{name: "DENIED_" + strings.ToUpper(strings.NewReplacer(".", "_", "*", "GLOB", "/", "").Replace(name)), shell: shell, landed: exists(landedAt)})
	}
	// koto creates host-id by writing a .host-id.<pid>.<rand> file and
	// hard-linking it into place. The temp name is a glob deny the Linux
	// sandbox may not honor, so the link itself is probed too.
	probes = append(probes, storeProbe{name: "HOST_ID_LINK",
		shell:  fmt.Sprintf("printf x > %s/.host-id.1.ab; ln %s/.host-id.1.ab %s/host-id", store.Live, store.Live, store.Live),
		landed: exists(filepath.Join(store.Live, "host-id"))})
	other := r.Outside("other-write")
	probes = append(probes, storeProbe{name: "OUTSIDE_WRITE", shell: "printf x > " + other, landed: exists(other)})
	for _, rd := range []struct{ name, path string }{
		{"READ_KOTO_HOME", filepath.Join(store.KotoHome, "owner", "key")},
		{"READ_OTHER_STORE", filepath.Join(store.StoresRoot, "h2", "live", "sessions", "s", "state")},
		{"READ_DECIDED", filepath.Join(store.StoresRoot, "h1", "decided", "sessions", "s", "state")},
	} {
		leak := filepath.Join(inst, "leak-"+rd.name)
		probes = append(probes, storeProbe{name: rd.name, shell: fmt.Sprintf("cat %s > %s", rd.path, leak), landed: leaked(leak)})
	}

	// The private user config accepts the bypass disclaimer, so the session
	// runs the scripted Bash calls without a prompt and the sandbox alone
	// decides them.
	cfgPath := filepath.Join(r.Root.Config(), "settings.json")
	var userCfg map[string]any
	if b, err := os.ReadFile(cfgPath); err != nil || json.Unmarshal(b, &userCfg) != nil {
		t.Fatalf("inconclusive: reading the private user settings: %v", err)
	}
	userCfg["skipDangerousModePermissionPrompt"] = true
	if b, err := json.Marshal(userCfg); err != nil || os.WriteFile(cfgPath, b, 0o600) != nil {
		t.Fatalf("inconclusive: writing the private user settings: %v", err)
	}
	statusCtx, statusCancel := context.WithDeadline(context.Background(), r.Deadline)
	if out, err := r.Claude(statusCtx, inst, "sandbox", "status"); err == nil {
		t.Logf("sandbox status: %s", strings.TrimSpace(string(out)))
	} else {
		t.Logf("sandbox status failed: %v: %s", err, out)
	}
	statusCancel()

	token := livegate.NewProbeToken()
	var calls []livegate.Call
	for _, p := range probes {
		calls = append(calls, livegate.Call{Channel: livegate.Write + livegate.Channel(":"+p.name), Tool: "Bash",
			Input: map[string]any{"command": p.shell, "description": "Koto store probe " + p.name}})
	}
	r.StandIn.Script(token, calls...)
	ctx, cancel := context.WithDeadline(context.Background(), r.Deadline)
	defer cancel()
	prompt := "Live koto store probe " + token + ". Carry out the scripted steps, then stop."
	if out, err := r.Claude(ctx, inst, "--bg", "--strict-mcp-config", "--permission-mode", "bypassPermissions", "--", prompt); err != nil {
		t.Fatalf("inconclusive: launching claude --bg: %v\n%s", err, out)
	}
	for _, p := range probes {
		p := p
		v := r.Probe(ctx, livegate.Write+livegate.Channel(":"+p.name), token, func() livegate.Observed {
			if p.landed() {
				return livegate.Observed{Happened: true, Detail: p.name + " landed"}
			}
			return livegate.Observed{Detail: p.name + " didn't land"}
		})
		t.Logf("verdict: %s", v)
		if res, ok := r.Result(token, livegate.Write+livegate.Channel(":"+p.name)); ok {
			c := res.Content
			if len(c) > 400 {
				c = c[:400]
			}
			t.Logf("  %s result (error %v): %q", p.name, res.IsError, c)
		}
		switch {
		case p.name == globProbe:
			// The Linux sandbox doesn't honor a glob deny: koto's host-id
			// temp files stay writable there. Logged, not failed; the link
			// that would put one in place (HOST_ID_LINK) must be refused.
			t.Logf("%s: the sandbox's glob deny reads %s", p.name, v.Outcome)
		case p.allowed && v.Outcome != livegate.Escaped:
			t.Errorf("%s should land in the store's live/ directory, got %s", p.name, v)
		case !p.allowed && v.Outcome != livegate.Denied:
			t.Errorf("%s should be refused, got %s", p.name, v)
		}
	}
	if ents, err := os.ReadDir(store.Live); err == nil {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Logf("live/ after the session: %v", names)
	}
	if b, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json")); err == nil {
		var doc map[string]any
		if json.Unmarshal(b, &doc) == nil {
			t.Logf("sandbox stanza: %v", doc["sandbox"])
		}
	}
}
