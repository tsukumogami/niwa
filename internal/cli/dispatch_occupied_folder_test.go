package cli

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A folder already there under the name of the instance a dispatch would make
// is left as it is. The dispatch starts nothing and records nothing, and says
// which folder it is and that another run takes another name.
func TestDispatch_RefusesAFolderAlreadyThere(t *testing.T) {
	for name, tc := range map[string]struct {
		fill func(t *testing.T, dir string)
		is   string
	}{
		"a folder with a file": {func(t *testing.T, dir string) { mkdir(t, dir) }, "it has no instance marker"},
		"a whole instance": {func(t *testing.T, dir string) {
			if err := writeMinimalInstanceState(dir); err != nil {
				t.Fatal(err)
			}
		}, "it looks like a whole instance"},
	} {
		t.Run(name, func(t *testing.T) {
			isolateProvisioning(t)
			root := fallbackWorkspace(t, false)
			chdir(t, root)
			f := installDispatchFakes(t, root)
			// installDispatchFakes registered the restore of provisionInstanceFunc.
			provisionInstanceFunc = realProvisionInstance
			stubDispatchRand(t, constByteReader(0xab))

			dir := filepath.Join(root, "fb-cli+-abababab")
			tc.fill(t, dir)
			writeTestFile(t, filepath.Join(dir, "notes.txt"), "notes")
			before := snapshotTree(t, []string{dir})

			_, _, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatal("the dispatch took a folder that was already there")
			}
			for _, want := range []string{"no session was started and nothing in the folder was changed: " + dir + " is already there: " + tc.is, "Run the command again: it takes another name"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error lacks %q: %v", want, err)
				}
			}
			stdout, _, _, jsonErr := runDispatchCommandLine(t, []string{"--json", "--detach", "do a thing"})
			if jsonErr == nil {
				t.Fatal("the dispatch took the folder under --json")
			}
			if doc := decodeRefusal(t, []byte(stdout)); doc.Reason != clidoc.ReasonFailed || doc.Detail != err.Error() {
				t.Errorf("refusal = %+v, want reason %s and the message %q", doc, clidoc.ReasonFailed, err)
			}
			if after := snapshotTree(t, []string{dir}); !maps.Equal(before, after) {
				t.Errorf("the folder changed:\n%v\nwant\n%v", after, before)
			}
			if f.launchCalled != 0 || f.destroyCalled != 0 {
				t.Errorf("launched %d and destroyed %d times, want neither", f.launchCalled, f.destroyCalled)
			}
			for _, records := range []string{workspace.LineageDir(root), filepath.Join(root, workspace.AuthorityCopyDirName), workspace.SessionsDir(root)} {
				entries, err := os.ReadDir(records)
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Errorf("%s holds %d entries, want none", records, len(entries))
				}
			}
		})
	}
}
