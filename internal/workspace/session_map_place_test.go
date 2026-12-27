package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A mapping recorded through a link names the instance the link reaches,
// whether the link leads to the root, sits beside the instance or sits
// outside the workspace, and one rewritten with a changed field keeps the spelling it
// was recorded under.
func TestSessionMapping_PlacedByDirectoryAndWrittenAsRecorded(t *testing.T) {
	base := CanonicalPath(t.TempDir())
	root := filepath.Join(base, "root")
	inst := filepath.Join(root, "inst")
	elsewhere := filepath.Join(base, "elsewhere")
	for _, d := range []string{inst, elsewhere} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		filepath.Join(base, "rootlink"):  root,
		filepath.Join(root, "alias"):     inst,
		filepath.Join(elsewhere, "into"): inst,
		filepath.Join(root, "away"):      elsewhere,
		filepath.Join(root, "dangling"):  filepath.Join(root, "gone"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}

	const id = "11111111-2222-4333-8444-555555555555"
	for _, tc := range []struct{ name, recorded, want string }{
		{"as it is", inst, inst},
		{"through a link to the root", filepath.Join(base, "rootlink", "inst"), inst},
		{"through a link in the root", filepath.Join(root, "alias"), inst},
		{"through both", filepath.Join(base, "rootlink", "alias"), inst},
		{"through a link outside the root", filepath.Join(elsewhere, "into"), inst},
		{"a link that leaves the root", filepath.Join(root, "away"), filepath.Join(root, "away")},
		{"a link to nothing", filepath.Join(root, "dangling"), filepath.Join(root, "dangling")},
		{"an instance that is gone", filepath.Join(base, "rootlink", "removed"), filepath.Join(root, "removed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := WriteSessionMapping(root, SessionMapping{SessionID: id, InstancePath: tc.recorded}); err != nil {
				t.Fatal(err)
			}
			m, err := ReadSessionMapping(root, id)
			if err != nil {
				t.Fatal(err)
			}
			if m.InstancePath != tc.want || m.PathUnread != "" {
				t.Errorf("read as %q (unread %q), want %q", m.InstancePath, m.PathUnread, tc.want)
			}
			m.Ephemeral = true
			m.OnReapFailures++
			if err := WriteSessionMapping(root, m); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(sessionsDir(root), id+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var onDisk struct {
				InstancePath   string `json:"instance_path"`
				OnReapFailures int    `json:"on_reap_failures"`
			}
			if err := json.Unmarshal(data, &onDisk); err != nil {
				t.Fatal(err)
			}
			if onDisk.InstancePath != tc.recorded || onDisk.OnReapFailures != 1 {
				t.Errorf("rewritten as %+v, want the path as recorded: %q", onDisk, tc.recorded)
			}
			mappings, err := ListSessionMappings(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := ephemeralInstancePaths(mappings); len(got) != 1 || !got[tc.want] {
				t.Errorf("ephemeral instances = %v, want %q", got, tc.want)
			}
		})
	}
}
