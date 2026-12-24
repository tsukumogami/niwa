package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A retask wakes a worker on the model Claude Code saved for it, and a resume
// starts one on the model dispatch recorded. Neither is always the model the
// session last ran on, so a result whose two models differ names both. It is
// only ever a report: no case here is refused or changes the exit code.

// modelsMember is the optional models member of a niwa.retask/v1 or
// niwa.resume/v1 document.
type modelsMember struct {
	StartedOn  string `json:"started_on"`
	LastRanOn  string `json:"last_ran_on"`
	Comparison string `json:"comparison"`
}

// modelCase is one pair of models and what a result says about it: want is
// nil when it says nothing.
type modelCase struct {
	name string
	// started is the saved or recorded --model, "" for none.
	started    string
	transcript []string
	want       *modelsMember
}

func modelCases() []modelCase {
	ran := func(models ...string) []string {
		lines := []string{tUserPrompt("first task")}
		for _, m := range models {
			lines = append(lines, tAssistantEnd(m), tUserPrompt("next task"))
		}
		return lines
	}
	return []modelCase{
		{"switched after launch", "sonnet", ran("claude-sonnet-5-5", "claude-opus-5-5"),
			&modelsMember{"sonnet", "claude-opus-5-5", "different"}},
		{"another version", "claude-opus-5-5", ran("claude-opus-5-6"),
			&modelsMember{"claude-opus-5-5", "claude-opus-5-6", "different"}},
		{"can't tell", "opusplan", ran("claude-opus-5-5"),
			&modelsMember{"opusplan", "claude-opus-5-5", "unknown"}},
		{"same full id", "claude-opus-5-5", ran("claude-opus-5-5"), nil},
		{"short name and full id of one family", "opus", ran("claude-sonnet-5-5", "claude-opus-5-5"), nil},
		{"started with no model", "", ran("claude-opus-5-5"), nil},
		{"no reply in the transcript", "sonnet", ran(), nil},
		{"only lines Claude Code wrote", "sonnet", ran("<synthetic>"), nil},
		{"transcript that doesn't decode", "sonnet", []string{"not json", `{"type":"assistant"`}, nil},
		{"last model that isn't a model's shape", "sonnet", ran("claude opus\x1b[31m"), nil},
	}
}

// checkModelsJSON checks the document's models member against want.
func checkModelsJSON(t *testing.T, stdout string, want *modelsMember) {
	t.Helper()
	var doc struct {
		Models *modelsMember `json:"models"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, stdout)
	}
	switch {
	case want == nil && strings.Contains(stdout, `"models"`):
		t.Errorf("the document reports models %+v, want no models member: %s", doc.Models, stdout)
	case want != nil && doc.Models == nil:
		t.Errorf("want a result that names both models, %q and %q, got %s", want.StartedOn, want.LastRanOn, stdout)
	case want != nil && *doc.Models != *want:
		t.Errorf("models = %+v, want %+v", *doc.Models, *want)
	}
}

// checkModelsLine checks the one line plain output has for want.
func checkModelsLine(t *testing.T, stdout string, want *modelsMember) {
	t.Helper()
	var lines []string
	for _, l := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(l, "  model: ") {
			lines = append(lines, l)
		}
	}
	if want == nil {
		if len(lines) != 0 {
			t.Errorf("plain output has model lines %q, want none", lines)
		}
		return
	}
	line := "  model: started on " + want.StartedOn + "; the session last ran on " + want.LastRanOn
	if want.Comparison == "unknown" {
		line += " (niwa can't tell whether they are the same model)"
	}
	if len(lines) != 1 || lines[0] != line {
		t.Errorf("want plain output that names both models in the one line %q, got %q", line, lines)
	}
}

// TestRetaskNamesBothModels: a delivered retask reports the two models, live
// or stopped worker, and exits 0 in every case. The transcript is read before
// the wake, which adds lines of its own.
func TestRetaskNamesBothModels(t *testing.T) {
	for _, c := range modelCases() {
		for _, live := range []bool{true, false} {
			for _, jsonOut := range []bool{true, false} {
				name := c.name + map[bool]string{true: "/live", false: "/stopped"}[live] + map[bool]string{true: "/json", false: "/plain"}[jsonOut]
				t.Run(name, func(t *testing.T) {
					rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
						if !live {
							stoppedWorker(rf, s)
						}
						s.Record.Model = c.started
						s.Session.Respawn = recordRespawn(s.Record)
					})
					rf.writeTranscriptLines(t, c.transcript...)
					args := []string{resumeTestInstance, retaskTestPrompt}
					if jsonOut {
						args = append([]string{"--" + retaskJSONFlag}, args...)
					}
					stdout, stderr, code, err := runRetaskCommandLine(t, args)
					if err != nil || code != 0 {
						t.Fatalf("retask exited %d (%v), want 0 whatever the models are\n%s", code, err, stderr)
					}
					if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 1 {
						t.Errorf("%d wakes ran, want 1", wakes)
					}
					if got, err := rf.stub.LastWakeModel(); err != nil || got != c.started {
						t.Errorf("the wake carried model %q (%v), want the saved %q", got, err, c.started)
					}
					if jsonOut {
						checkModelsJSON(t, stdout, c.want)
					} else {
						checkModelsLine(t, stdout, c.want)
					}
				})
			}
		}
	}
}

// TestResumeNamesBothModels is the same for a resume, which starts the worker
// on the model its launch record holds.
func TestResumeNamesBothModels(t *testing.T) {
	for _, c := range modelCases() {
		instances := []string{"present-instance"}
		if c.name == "switched after launch" {
			// The transcript is looked up the same way after a restore, so
			// one case covers it.
			instances = append(instances, "restored")
		}
		for _, instance := range instances {
			for _, jsonOut := range []bool{true, false} {
				t.Run(c.name+"/"+instance+map[bool]string{true: "/json", false: "/plain"}[jsonOut], func(t *testing.T) {
					rc := resumeGoldenCaseNamed(t, instance)
					rc.mod = func(r *workspace.LaunchRecord) { r.Model = c.started }
					rc.before = func(t *testing.T, f *resumeFixture) {
						writeResumeTranscriptLines(t, f, c.transcript)
					}
					var extra []string
					if jsonOut {
						extra = []string{"--json"}
					}
					_, stdout, stderr, code, err := runResumeCase(t, rc, extra...)
					if err != nil || code != 0 {
						t.Fatalf("resume exited %d (%v), want 0 whatever the models are\n%s", code, err, stderr)
					}
					if jsonOut {
						checkModelsJSON(t, stdout, c.want)
					} else {
						checkModelsLine(t, stdout, c.want)
					}
				})
			}
		}
	}
}

// writeResumeTranscriptLines replaces the resumed session's transcript.
func writeResumeTranscriptLines(t *testing.T, f *resumeFixture, lines []string) {
	t.Helper()
	rf := &retaskFixture{resumeFixture: f}
	rf.writeTranscriptLines(t, lines...)
}

// withSavedModel returns opts with --model model saved, in place of any other.
func withSavedModel(opts []string, model string) []string {
	out := slices.Clone(opts)
	if i := slices.Index(out, "--model"); i >= 0 {
		out[i+1] = model
		return out
	}
	return append(out, "--model", model)
}

// TestReviewFollowupNamesBothModels: a follow-up to a staged review prints
// the niwa.retask/v1 document, so it reports the models too.
func TestReviewFollowupNamesBothModels(t *testing.T) {
	want := &modelsMember{"sonnet", "claude-opus-5-5", "different"}
	for _, jsonOut := range []bool{true, false} {
		t.Run(map[bool]string{true: "json", false: "plain"}[jsonOut], func(t *testing.T) {
			f := newFollowupFixture(t, false, func(f *watchContinueFixture, s *watchContinueSetup) {
				launch := watchReviewLaunch(f.inst, watchContinueHandle, "p", "", false, watchLaunchEnv(f.root, watchContinueReapKey))
				s.Session.Respawn = withSavedModel(launch.Passthrough, want.StartedOn)
			})
			writeTestFile(t, sessionattach.TranscriptPath(f.home, f.inst, watchCharSessionID),
				tUserPrompt("review")+"\n"+tAssistantEnd(want.LastRanOn)+"\n")
			stdout, _, err := f.followup(t, jsonOut, false)
			if err != nil {
				t.Fatalf("follow-up refused: %v", err)
			}
			if jsonOut {
				checkModelsJSON(t, stdout, want)
			} else {
				checkModelsLine(t, stdout, want)
			}
		})
	}
}
