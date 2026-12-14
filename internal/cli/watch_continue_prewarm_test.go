package cli

import (
	"path/filepath"
	"testing"
)

// prewarmLocalSettings is what niwa's plugin pre-warm leaves in a review
// instance's .claude/settings.local.json: `claude plugin marketplace add
// --scope local` and `claude plugin install --scope local` record the
// marketplace and the plugin's enablement there. Provisioning runs the
// pre-warm, so the file is on disk before the stage digests the instance.
const prewarmLocalSettings = `{
  "extraKnownMarketplaces": {
    "shirabe": {"source": {"source": "github", "repo": "tsukumogami/shirabe"}}
  },
  "enabledPlugins": {
    "shirabe@shirabe": true
  }
}
`

// writePrewarmLocalSettings stands in for the pre-warm during provisioning.
func writePrewarmLocalSettings(t *testing.T, inst string) {
	t.Helper()
	writeTestFile(t, filepath.Join(inst, ".claude", "settings.local.json"), prewarmLocalSettings)
}

// TestContinueReview_PluginPrewarmContinues: a review whose instance holds the
// settings.local.json niwa's own plugin pre-warm wrote is continued at a
// fast-forward head, and so is the next push after it. The file is part of
// what the stage recorded, so it isn't something the session wrote.
func TestContinueReview_PluginPrewarmContinues(t *testing.T) {
	f := newWatchContinueFixture(t, true, func(_ *watchContinueFixture, s *watchContinueSetup) {
		s.BeforeApply = writePrewarmLocalSettings
	})

	out, _, err := f.run(t)
	f.assertDelivered(t, out, err, 1, watchCharHeadSHA)

	const secondHead = "fedcba9876543210fedcba9876543210fedcba98"
	f.setHead(secondHead)
	out, _, err = f.run(t)
	f.assertDelivered(t, out, err, 2, secondHead)
}
