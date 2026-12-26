package removalpass

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestResumedRunningIDOrErr: the id a resumed session runs under comes from
// the agent's record and the session's mapping. A mapping that isn't there
// gives the original id, and one that can't be read is an error.
func TestResumedRunningIDOrErr(t *testing.T) {
	const (
		original = "11111111-1111-4111-8111-111111111111"
		resumed  = "22222222-2222-4222-8222-222222222222"
	)
	for name, c := range map[string]struct {
		change  func(t *testing.T, record string)
		want    string
		wantErr bool
	}{
		"the mapping is there": {func(*testing.T, string) {}, resumed, false},
		"no mapping": {func(t *testing.T, record string) {
			if err := os.Remove(record); err != nil {
				t.Fatal(err)
			}
		}, original, false},
		"the mapping is a link out of .niwa": {func(t *testing.T, record string) {
			moved := filepath.Join(t.TempDir(), "record.json")
			if err := os.Rename(record, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, record); err != nil {
				t.Fatal(err)
			}
		}, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			t.Setenv("HOME", home)
			instance := filepath.Join(root, "ws-1")
			for _, dir := range []string{instance, filepath.Join(root, config.ConfigDir)} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, config.ConfigDir, config.ConfigFile), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID:    original,
				InstancePath: instance,
				Origin:       workspace.MappingOriginDispatch,
			}); err != nil {
				t.Fatal(err)
			}

			prev := CallerRecordsHome
			CallerRecordsHome = func() string { return home }
			t.Cleanup(func() { CallerRecordsHome = prev })
			spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
			if !ok {
				t.Fatal("no launch spec for Claude Code")
			}
			doc := map[string]string{}
			for value, path := range map[string][]string{
				original: spec.Records.IDPath, resumed: spec.Records.ResumeIDPath, instance: spec.Records.CwdPath,
			} {
				if len(path) != 1 {
					t.Fatalf("record path %v; this test writes top-level keys only", path)
				}
				doc[path[0]] = value
			}
			b, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			job := filepath.Join(CallerRecordsRoot(spec.Records), "job-1")
			if err := os.MkdirAll(job, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(job, spec.Records.FileName), b, 0o600); err != nil {
				t.Fatal(err)
			}

			c.change(t, filepath.Join(workspace.SessionsDir(root), original+".json"))
			got, err := resumedRunningIDOrErr(original, instance, root)
			if got != c.want || (err != nil) != c.wantErr {
				t.Errorf("got %q, %v; want %q, an error: %v", got, err, c.want, c.wantErr)
			}
		})
	}
}
