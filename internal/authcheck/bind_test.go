package authcheck

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A reader nobody gave a Finder leaves a config dir a refresh moved aside
// where it is, and one given config.Discover puts it back.
func TestABindReaderChangesNothingUnlessAskedTo(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, config.ConfigDir)
	aside := configDir + config.PrevSuffix
	if err := os.Mkdir(aside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(aside, config.ConfigFile), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for name, r := range map[string]BindReader{"NewBindReader": NewBindReader(), "a zero BindReader": {}} {
		if _, _, err := r.loadPolicy(root); !errors.Is(err, config.ErrConfigAside) {
			t.Errorf("%s: loading the policy returned %v, want ErrConfigAside", name, err)
		}
		if _, err := os.Stat(configDir); !os.IsNotExist(err) {
			t.Fatalf("%s: the config dir was put back (%v)", name, err)
		}
	}

	r := NewBindReader()
	r.Find = config.Discover
	if _, _, err := r.loadPolicy(root); err != nil {
		t.Errorf("with config.Discover, loading the policy returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(configDir, config.ConfigFile)); err != nil {
		t.Errorf("with config.Discover, the config dir wasn't put back: %v", err)
	}
}

// A launch record that can't be read gives no permission mode and no dispatch
// time, whatever the read returned beside its error.
func TestABindReaderReadsTheLaunchRecordItIsGiven(t *testing.T) {
	const dispatch = "d1"
	root := t.TempDir()
	if err := os.Mkdir(workspace.LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	rec := workspace.LaunchRecord{Agent: "claude", PermissionMode: "plan", WrittenAt: at}
	for name, c := range map[string]struct {
		err  error
		want authority.LaunchPermission
	}{
		"a record that reads":   {nil, authority.LaunchPermission{Found: true, Mode: "plan", DispatchedAt: at}},
		"a record that doesn't": {errors.New("changed while it was read"), authority.LaunchPermission{}},
	} {
		var asked []string
		r := BindReader{launchRecord: func(root, dispatchID string) (workspace.LaunchRecord, error) {
			asked = append(asked, root+" "+dispatchID)
			return rec, c.err
		}}
		if got := r.LaunchPermission(root, dispatch); got != c.want {
			t.Errorf("%s: the reader gave %+v, want %+v", name, got, c.want)
		}
		if len(asked) != 1 || asked[0] != root+" "+dispatch {
			t.Errorf("%s: the reader asked for %q", name, asked)
		}
	}
}
