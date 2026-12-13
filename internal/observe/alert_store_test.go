package observe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

func testAlertState() AlertState {
	return AlertState{Class: ClassPermissionPrompt, CallID: "call-1", FirstAlert: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Repeats: 1}
}

func TestAlertStateRoundTrip(t *testing.T) {
	home := t.TempDir()
	if err := WriteAlertState(home, sessU, testAlertState()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(hostdir.ObserverAlertDir(home), sessU+".json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %04o", info.Mode().Perm())
	}
	dir, _ := os.Stat(hostdir.ObserverAlertDir(home))
	if dir.Mode().Perm() != 0o700 {
		t.Errorf("store mode = %04o", dir.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for k := range fields {
		switch k {
		case "schema", "class", "call_id", "first_alert", "repeats", "clear_owed":
		default:
			t.Errorf("the store file holds %q", k)
		}
	}
	states, bad := ReadAlertStates(home)
	if len(bad) != 0 {
		t.Fatal(bad)
	}
	want := testAlertState()
	want.Schema = AlertStateSchema
	if states[sessU] != want {
		t.Errorf("read back %+v, want %+v", states[sessU], want)
	}
	if err := RemoveAlertState(home, sessU); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAlertState(home, sessU); err != nil {
		t.Errorf("removing a gone state: %v", err)
	}
}

func TestAlertStateRefusesABadName(t *testing.T) {
	for _, id := range []string{"", "../x", "a/b", "."} {
		if err := WriteAlertState(t.TempDir(), id, testAlertState()); err == nil {
			t.Errorf("wrote a state named %q", id)
		}
	}
}

func TestReadAlertStatesIsStrict(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, path string){
		"symlink": func(t *testing.T, path string) {
			real := path + ".real"
			if err := os.Rename(path, real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, path); err != nil {
				t.Fatal(err)
			}
		},
		"group readable": func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o640); err != nil {
				t.Fatal(err)
			}
		},
		"too large": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(strings.Repeat(" ", alertStateMax+1)), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"other schema": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"schema":"x","class":"waiting on a permission prompt"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"not a wait class": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"schema":"`+AlertStateSchema+`","class":"working"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			if err := WriteAlertState(home, sessU, testAlertState()); err != nil {
				t.Fatal(err)
			}
			spoil(t, filepath.Join(hostdir.ObserverAlertDir(home), sessU+".json"))
			states, bad := ReadAlertStates(home)
			if len(states) != 0 || len(bad) != 1 {
				t.Errorf("read %+v, errors %v; want none read and one error", states, bad)
			}
		})
	}
}

func TestReadAlertStatesRefusesAStoreOthersCanReach(t *testing.T) {
	home := t.TempDir()
	if err := WriteAlertState(home, sessU, testAlertState()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hostdir.ObserverAlertDir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	if states, bad := ReadAlertStates(home); len(states) != 0 || len(bad) == 0 {
		t.Errorf("a store others can reach was read: %+v", states)
	}
}

// TestNothingTheSessionWroteReachesTheStoreOrLog runs a prompt wait through
// a first alert and holds the store, the record and the watcher's log free
// of the command and the label.
func TestNothingTheSessionWroteReachesTheStoreOrLog(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	w, _ := alertWatcher(t, home, nil, send, nil)
	_ = w
	rows := alertPromptRowsFor(sessU, "/home/dev/secret-proj")
	w, _ = alertWatcher(t, home, rows, send, map[string]string{sessU: promptTranscript(t, "deploy --target prod-eu")})
	var log strings.Builder
	w.cfg.Log = &log
	runPasses(t, w, 2)
	if len(send.sent()) == 0 {
		t.Fatal("no alert")
	}
	var all strings.Builder
	all.WriteString(recordText(t, home))
	all.WriteString(log.String())
	files, _ := filepath.Glob(filepath.Join(hostdir.ObserverAlertDir(home), "*"))
	if len(files) == 0 {
		t.Fatal("the store holds nothing for an open wait")
	}
	for _, f := range files {
		data, _ := os.ReadFile(f)
		all.Write(data)
	}
	for _, leaked := range []string{"deploy", "prod-eu", "secret-proj", alertURL, "tk_secret"} {
		if strings.Contains(all.String(), leaked) {
			t.Errorf("%q reached the record, the log or the store", leaked)
		}
	}
}
