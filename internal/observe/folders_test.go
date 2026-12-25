package observe

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

func TestWatcherFoldersRoundTrip(t *testing.T) {
	home := t.TempDir()
	if f, ok, err := ReadWatcherFolders(home); f != nil || ok || err != nil {
		t.Fatalf("with no record: %v %v %v", f, ok, err)
	}
	if removed, err := RemoveWatcherFolders(home); removed || err != nil {
		t.Fatalf("removing no record: %v %v", removed, err)
	}
	for _, want := range []WatcherFolders{
		{"CLAUDE_CONFIG_DIR": "/a/claude", "XDG_STATE_HOME": "/a/state"},
		{},
	} {
		if err := WriteWatcherFolders(home, want); err != nil {
			t.Fatal(err)
		}
		got, ok, err := ReadWatcherFolders(home)
		if err != nil || !ok || !maps.Equal(got, want) {
			t.Fatalf("read %v %v %v, want %v", got, ok, err, want)
		}
		if info, err := os.Lstat(hostdir.ObserverFoldersPath(home)); err != nil || info.Mode() != 0o600 {
			t.Fatalf("record's mode: %v %v", info, err)
		}
	}
	if removed, err := RemoveWatcherFolders(home); !removed || err != nil {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if _, ok, err := ReadWatcherFolders(home); ok || err != nil {
		t.Fatalf("after remove: %v %v", ok, err)
	}
}

// The record holds the watcher's folders and nothing else, so nothing a
// caller has in its environment can end up in it.
func TestWriteWatcherFoldersRefusesWhatIsntAFolder(t *testing.T) {
	home := t.TempDir()
	for _, f := range []WatcherFolders{
		{"TMPDIR": "/tmp"},
		{"PATH": "/usr/bin"},
		{"XDG_STATE_HOME": "relative"},
		{"XDG_STATE_HOME": ""},
	} {
		if err := WriteWatcherFolders(home, f); err == nil {
			t.Errorf("%v was recorded", f)
		}
	}
	if _, err := os.Lstat(hostdir.ObserverFoldersPath(home)); !os.IsNotExist(err) {
		t.Errorf("a refused record was written: %v", err)
	}
}

// A record niwa can't fully understand is an error and never a set of
// folders, a later niwa's record included.
func TestReadWatcherFoldersRefusesARecordItCantTrust(t *testing.T) {
	good := `{"schema":"` + WatcherFoldersSchema + `","folders":{}}`
	for name, c := range map[string]struct {
		body string
		mode os.FileMode
	}{
		"a later schema":        {`{"schema":"niwa.observe.watcher-folders/v2","folders":{}}`, 0o600},
		"no schema":             {`{"folders":{}}`, 0o600},
		"no folders":            {`{"schema":"` + WatcherFoldersSchema + `"}`, 0o600},
		"another variable":      {`{"schema":"` + WatcherFoldersSchema + `","folders":{"PATH":"/x"}}`, 0o600},
		"a relative folder":     {`{"schema":"` + WatcherFoldersSchema + `","folders":{"XDG_STATE_HOME":"x"}}`, 0o600},
		"not JSON":              {"x", 0o600},
		"empty":                 {"", 0o600},
		"readable by others":    {good, 0o644},
		"larger than the bound": {good + strings.Repeat(" ", watcherFoldersMax), 0o600},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			if err := hostdir.EnsureObserverTree(home); err != nil {
				t.Fatal(err)
			}
			path := hostdir.ObserverFoldersPath(home)
			if err := os.WriteFile(path, []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, c.mode); err != nil {
				t.Fatal(err)
			}
			if f, ok, err := ReadWatcherFolders(home); err == nil || ok || f != nil {
				t.Fatalf("read %v %v %v, want an error", f, ok, err)
			}
			// The commands that put it right work on it all the same.
			if err := WriteWatcherFolders(home, nil); err != nil {
				t.Fatal(err)
			}
			if _, ok, err := ReadWatcherFolders(home); !ok || err != nil {
				t.Fatalf("after recording again: %v %v", ok, err)
			}
		})
	}
	t.Run("a symlink", func(t *testing.T) {
		home := t.TempDir()
		if err := hostdir.EnsureObserverTree(home); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(home, "elsewhere")
		if err := os.WriteFile(target, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, hostdir.ObserverFoldersPath(home)); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := ReadWatcherFolders(home); ok || err == nil {
			t.Fatalf("read through a symlink: %v %v", ok, err)
		}
	})
}

func TestFoldersToldMark(t *testing.T) {
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	if FoldersTold(home, FoldersRefused) {
		t.Fatal("told before anything was")
	}
	if err := MarkFoldersTold(home, FoldersRefused); err != nil {
		t.Fatal(err)
	}
	if !FoldersTold(home, FoldersRefused) || FoldersTold(home, FoldersDefaulted) {
		t.Fatal("the mark isn't there, or stands for the other line too")
	}
}
