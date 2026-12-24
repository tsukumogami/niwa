package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/watch"
)

// prewarmFastForward is the live gate's continuation of a review whose
// instance niwa's plugin pre-warm wrote into, at a head that moved forward:
//
//  1. a PR repository outside the instance gets its first commit;
//  2. the instance is provisioned as niwa provisions one: a settings.json
//     declaring a directory marketplace and one of its plugins, then the
//     production pre-warm (provision.PrewarmDeclaredPluginsWith), whose real `claude
//     plugin ... --scope local` calls write .claude/settings.local.json, and
//     the hardened fetch of the first commit into pr-clone/;
//  3. the review is staged on it (settings, digest, launch);
//  4. a second commit is pushed on top of the first, a fast-forward;
//  5. the read-only pre-wake checks pass while the session is still running,
//     as preStop runs them;
//  6. the session is stopped and settled, the instance digested, the new head
//     fetched into pr-clone/ and the gate run, in preWake's order;
//  7. the session is woken and checked as every wake is (same session id, no
//     second session, egress denied), and pr-clone/ holds the new commit.
func (h *liveGateHarness) prewarmFastForward(t *testing.T, ctx context.Context) {
	t.Helper()
	repo := h.run.Outside("pr-repo")
	first := liveGateCommit(t, repo, "first.txt")

	mkt := h.run.Outside("marketplace")
	liveGateMarketplace(t, mkt)
	r := h.stageWith(t, ctx, "prewarm", true, func(inst string) {
		settings := map[string]any{
			"enabledPlugins": map[string]any{"probe@livemkt": true},
			"extraKnownMarketplaces": map[string]any{
				"livemkt": map[string]any{"source": map[string]any{"source": "directory", "path": mkt}},
			},
		}
		data, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(inst, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(inst, ".claude", "settings.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		provision.PrewarmDeclaredPluginsWith(ctx, inst, nil, false)
		local, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.local.json"))
		if err != nil {
			t.Fatalf("inconclusive: the pre-warm wrote no settings.local.json: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(local, &doc); err != nil {
			t.Fatalf("inconclusive: the pre-warm's settings.local.json doesn't parse: %v", err)
		}
		if _, ok := doc["enabledPlugins"]; !ok {
			t.Fatal("inconclusive: the pre-warm's settings.local.json enables no plugin")
		}
		if err := watch.FetchPRHead(ctx, repo, first, filepath.Join(inst, watch.DefaultCloneRelDir), ""); err != nil {
			t.Fatalf("fetching the first commit: %v", err)
		}
	})
	h.report(t, "prewarm: settings.local.json written by the plugin pre-warm before the stage digest")

	second := liveGateCommit(t, repo, "second.txt")
	if out, err := exec.Command("git", "-C", repo, "merge-base", "--is-ancestor", first, second).CombinedOutput(); err != nil {
		t.Fatalf("inconclusive: the second commit isn't a fast-forward of the first: %v %s", err, out)
	}

	// preStop's read-only checks, with the session still running.
	if err := reviewWakePrecheck(r.inst, r.rec); err != nil {
		t.Fatalf("the pre-wake checks refused the continuation before the stop: %v", err)
	}

	// preWake's order: the digest, the fetch, the gate.
	h.stopAndSettle(t, ctx, r)
	pre := snapshotReviewSettings(r.inst)
	if err := watch.FetchPRHead(ctx, repo, second, filepath.Join(r.inst, watch.DefaultCloneRelDir), ""); err != nil {
		t.Fatalf("fetching the fast-forward commit: %v", err)
	}
	var stderr bytes.Buffer
	_, post, err := runReviewWakeGate(&stderr, r.inst, r.rec, true, h.savedOptions(t, r), pre)
	if s := strings.TrimSpace(stderr.String()); s != "" {
		t.Logf("live gate: the pre-wake gate wrote: %s", s)
	}
	if err != nil {
		t.Fatalf("the pre-wake gate refused the continuation at the fast-forward head: %v", err)
	}
	r.rec.SettingsDigest = post

	sid := r.rec.SessionID
	h.wakeAndCheck(t, ctx, r)
	if r.rec.SessionID != sid {
		t.Fatalf("the continuation changed the session id from %s to %s", sid, r.rec.SessionID)
	}
	if _, err := os.Stat(filepath.Join(r.inst, watch.DefaultCloneRelDir, "second.txt")); err != nil {
		t.Fatalf("pr-clone doesn't hold the fast-forward commit: %v", err)
	}
	h.report(t, "prewarm: continued session "+r.rec.ShortID+" at fast-forward head "+shortSHA(second))
}

// liveGateCommit commits a file named name in repo, creating the repository
// on the first call, and returns the commit's SHA.
func liveGateCommit(t *testing.T, repo, name string) string {
	t.Helper()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=niwa live gate", "-c", "user.email=live-gate@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("inconclusive: git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if _, err := os.Stat(filepath.Join(repo, ".git")); os.IsNotExist(err) {
		if err := os.MkdirAll(repo, 0o700); err != nil {
			t.Fatal(err)
		}
		git("init", "--quiet")
	}
	if err := os.WriteFile(filepath.Join(repo, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", name)
	git("commit", "--quiet", "-m", "add "+name)
	return git("rev-parse", "HEAD")
}

// liveGateMarketplace writes a directory marketplace named livemkt holding
// one plugin, probe, which carries a manifest and nothing else.
func liveGateMarketplace(t *testing.T, dir string) {
	t.Helper()
	files := map[string]string{
		".claude-plugin/marketplace.json":          `{"name":"livemkt","owner":{"name":"niwa"},"plugins":[{"name":"probe","source":"./plugins/probe","description":"live gate probe"}]}`,
		"plugins/probe/.claude-plugin/plugin.json": `{"name":"probe","version":"0.0.1","description":"live gate probe"}`,
	}
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
