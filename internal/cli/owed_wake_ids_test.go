package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
)

// laterSID is an id a session went on under, which no record of niwa's names.
const laterSID = "99999999-0000-4000-8000-000000000009"

// owedUnderAnotherID is the states of a wake whose state file no marker and no
// mapping ties to the instance at dir. An empty want lets the instance go.
var owedUnderAnotherID = map[string]struct {
	owe  func(t *testing.T, dir string)
	want string
}{
	"under a later id":               {func(t *testing.T, dir string) { oweWake(t, dir, laterSID) }, owedText},
	"under a later id, given up on":  {func(t *testing.T, dir string) { dropWake(t, dir, laterSID) }, gaveUpText},
	"no record says where it worked": {func(t *testing.T, dir string) { oweLost(t, dir) }, "which instance it worked in can't be told"},
	"gone for good": {func(t *testing.T, dir string) {
		oweLost(t, dir)
		for _, name := range []string{"jobs", "projects", "sessions"} {
			if err := os.MkdirAll(filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}, ""},
}

// oweLost is oweWake for a session whose transcript is gone.
func oweLost(t *testing.T, dir string) {
	t.Helper()
	oweWake(t, dir, laterSID)
	if err := os.Remove(claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), dir, laterSID)); err != nil {
		t.Fatal(err)
	}
}

func TestDestroy_AWakeUnderAnotherID(t *testing.T) {
	for name, k := range owedUnderAnotherID {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			k.owe(t, held)
			err, stderr := destroyHeld(t, false)
			if k.want != "" {
				assertOwedRefusal(t, root, err, stderr, k.want, laterSID)
				return
			}
			if err != nil {
				t.Fatalf("destroy: %v\n%s", err, stderr)
			}
			assertDirGone(t, held)
		})
	}
}

func TestCleanup_AWakeUnderAnotherID(t *testing.T) {
	for name, k := range owedUnderAnotherID {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			k.owe(t, f.inst)
			_, stderr, err := f.run(t, tgtAlpha.sessionID)
			if k.want == "" {
				if err != nil {
					t.Fatalf("cleanup: %v\n%s", err, stderr)
				}
				assertDirGone(t, f.inst)
				return
			}
			if err == nil {
				t.Fatalf("cleanup removed the instance\n%s", stderr)
			}
			for _, want := range []string{k.want, laterSID} {
				if !strings.Contains(stderr+err.Error(), want) {
					t.Errorf("the refusal doesn't say %q: %v\n%s", want, err, stderr)
				}
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

func TestRetire_AWakeUnderAnotherID(t *testing.T) {
	for name, k := range owedUnderAnotherID {
		t.Run(name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			k.owe(t, f.inst)
			out, _, err := f.run(t, "test-ws-pass")
			if err != nil {
				t.Fatalf("retire: %v", err)
			}
			if k.want == "" {
				if len(*f.removed) != 1 {
					t.Errorf("removed %v, want the instance\n%s", *f.removed, out)
				}
				return
			}
			if !strings.Contains(out, k.want) || !strings.Contains(out, laterSID) {
				t.Errorf("output %q; want the instance kept for session %s because %q", out, laterSID, k.want)
			}
			if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
				t.Errorf("removed %v, claude rm %v; want the unit kept", *f.removed, f.fake.removed)
			}
		})
	}
}
