package cli

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchplan"
)

// passthroughFlagValues returns every value given to flag in a launch's
// passthrough, in order, so a test can tell one --model from none or two.
func passthroughFlagValues(passthrough []string, flag string) []string {
	var values []string
	for i := 0; i+1 < len(passthrough); i++ {
		if passthrough[i] == flag {
			values = append(values, passthrough[i+1])
			i++
		}
	}
	return values
}

// TestWatchReviewLaunchModel: a review's launch carries the model the host's
// [global] dispatch_model names, resolved the way niwa dispatch resolves it,
// and carries no --model when nothing is configured, so the review then runs
// on Claude Code's own default as a dispatch does.
func TestWatchReviewLaunchModel(t *testing.T) {
	resolved, _ := launchplan.ResolveModel(claudeLaunchSpec(), "opus")
	if resolved == "" {
		t.Fatal("the opus category resolves to nothing for Claude Code")
	}
	for _, tc := range []struct {
		name   string
		config string
		want   []string
	}{
		{name: "dispatch_model_set", config: "[global]\ndispatch_model = \"opus\"\n", want: []string{resolved}},
		{name: "dispatch_model_unset", config: "[global]\n", want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, home := setupWatchCharEnv(t)
			fakes := installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			client := newPullHeadServer(t)
			cmd, _, _ := newWatchCharCmd()
			stubDispatchRand(t, constByteReader(0xab))
			writeTestFile(t, filepath.Join(home, "xdg", "niwa", "config.toml"), tc.config)

			if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err != nil {
				t.Fatalf("stageReview: %v", err)
			}
			if len(fakes.launches) != 1 {
				t.Fatalf("launches = %d, want 1", len(fakes.launches))
			}
			pass := fakes.launches[0].Passthrough
			got := passthroughFlagValues(pass, "--model")
			if len(tc.want) > 0 && len(got) == 0 {
				t.Fatalf("review launch carries no `--model`: passthrough %q, want --model %q", pass, tc.want[0])
			}
			if len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
				t.Errorf("review launch --model values = %q, want %q (passthrough %q)", got, tc.want, pass)
			}
		})
	}
}

// TestWatchContinueKeepsReviewModel: a review launched with a --model is still
// continuable, and the continuation's wake runs on that saved model rather
// than on the caller's ANTHROPIC_MODEL or the machine default.
func TestWatchContinueKeepsReviewModel(t *testing.T) {
	const model = "claude-opus-4-7"
	p := newWatchPassFixture(t, func(f *watchContinueFixture, s *watchContinueSetup) {
		launch := testReviewLaunch(f.inst, watchContinueHandle, "p", model, true, testReadPlaces(f.inst), watchLaunchEnv(f.root, s.Record.ReapKey))
		if got := passthroughFlagValues(launch.Passthrough, "--model"); len(got) != 1 || got[0] != model {
			t.Fatalf("review launch --model values = %q, want [%q]", got, model)
		}
		s.Session.Respawn = launch.Passthrough
	})
	t.Setenv("ANTHROPIC_MODEL", "caller-model")

	before := p.loadRecord(t)
	if !recordContinuable(defaultJobsDir(), before, timeNow(), p.plan.sandbox, nil) {
		t.Fatal("recordContinuable refused a review saved with --model")
	}
	out, err := p.pass(t)
	p.assertDelivered(t, out, err, 1, watchCharHeadSHA)
	got, err := p.stub.LastWakeModel()
	if err != nil {
		t.Fatal(err)
	}
	if got != model {
		t.Errorf("continuation woke with ANTHROPIC_MODEL %q, want the saved model %q", got, model)
	}
}
