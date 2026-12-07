package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// TestContinueReview_StagedBeforeHookChanges: a sandboxed review staged while the
// egress deny's matcher still carried the dead mcp__ token, and before the MCP
// resource deny existed, is continued under the current hooks. The re-apply
// before the wake adds the current egress deny beside the old entry and adds the
// MCP resource deny; only .claude/settings.json changes, so the wake goes out,
// and the record carries the digest as it stands after the re-apply.
func TestContinueReview_StagedBeforeHookChanges(t *testing.T) {
	const (
		oldEgress     = "WebFetch|WebSearch|mcp__"
		currentEgress = "WebFetch|WebSearch"
		resourceTools = "ListMcpResourcesTool|ReadMcpResourceTool"
	)
	f := newWatchContinueFixture(t, true, nil)

	// Rewrite the stage as the older niwa wrote it: the egress deny under the old
	// matcher, and no MCP resource deny. Then record that as the stage's digest.
	editReviewSettings(t, f.inst, func(s map[string]any) {
		hooks := s["hooks"].(map[string]any)
		var kept []any
		for _, e := range hooks["PreToolUse"].([]any) {
			m := e.(map[string]any)
			switch m["matcher"] {
			case currentEgress:
				m["matcher"] = oldEgress
			case resourceTools:
				continue
			}
			kept = append(kept, m)
		}
		hooks["PreToolUse"] = kept
	})
	staged := readReviewSettingsDoc(t, f.inst)
	if preToolUseMatcherCount(staged, currentEgress) != 0 || preToolUseMatcherCount(staged, oldEgress) != 1 {
		t.Fatal("the staged settings must carry the egress deny under the old matcher only")
	}
	if preToolUseMatcherCount(staged, resourceTools) != 0 {
		t.Fatal("the staged settings must not carry the MCP resource deny")
	}
	digest, err := watch.ReviewSettingsDigest(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	rec := f.loadRecord(t)
	rec.SettingsDigest = digest
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}

	out, _, err := f.run(t)
	f.assertDelivered(t, out, err, 1, watchCharHeadSHA)

	got := readReviewSettingsDoc(t, f.inst)
	if n := preToolUseMatcherCount(got, oldEgress); n != 1 {
		t.Errorf("old egress entries after the re-apply = %d, want 1 (kept)", n)
	}
	if n := preToolUseMatcherCount(got, currentEgress); n != 1 {
		t.Errorf("current egress entries after the re-apply = %d, want 1", n)
	}
	if n := preToolUseMatcherCount(got, resourceTools); n != 1 {
		t.Errorf("MCP resource deny entries after the re-apply = %d, want 1", n)
	}
	fresh, err := watch.ReviewSettingsDigest(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	if rec := f.loadRecord(t); rec.SettingsDigest != fresh {
		t.Errorf("the record's digest isn't the instance's digest after the re-apply:\n record %s\n fresh  %s", rec.SettingsDigest, fresh)
	}
	if fresh == digest {
		t.Fatal("the re-apply didn't change the digest, so the test checks nothing")
	}
}

// preToolUseMatcherCount counts the PreToolUse entries with the given matcher.
func preToolUseMatcherCount(settings map[string]any, matcher string) int {
	hooks, _ := settings["hooks"].(map[string]any)
	entries, _ := hooks["PreToolUse"].([]any)
	n := 0
	for _, e := range entries {
		if m, ok := e.(map[string]any); ok && m["matcher"] == matcher {
			n++
		}
	}
	return n
}
