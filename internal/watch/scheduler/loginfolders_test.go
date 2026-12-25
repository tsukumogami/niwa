package scheduler

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

var wantedNames = []string{"CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME"}

// oddFolder holds every character the unit files quote.
const oddFolder = `/a/b "c" \d 100%h <&> 'e'`

// placeLogin puts driver's login item, as niwa renders it with env, under
// home, with its record unless record is false.
func placeLogin(t *testing.T, home string, driver Driver, env []EnvVar, record bool) {
	t.Helper()
	spec := LoginSpec(home, "/usr/local/bin/niwa", env, "tester")
	rendered, err := driver.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rendered.Files {
		if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.Path, f.Content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if !record {
		return
	}
	rec := LoginRecord{Schema: LoginRecordSchema, Driver: driver.Name(), NiwaPath: spec.NiwaPath}
	values := map[string]string{}
	for _, e := range env {
		rec.EnvNames = append(rec.EnvNames, e.Name)
		values[e.Name] = e.Value
	}
	if driver.Name() == watch.DriverCron {
		rec.EnvValues = values
	}
	if err := SaveLoginRecord(home, rec); err != nil {
		t.Fatal(err)
	}
}

// The folders come back from each scheduler's item as they were captured,
// and nothing but the names asked for does.
func TestLoginEnvReadsWhatEachDriverWrote(t *testing.T) {
	if env, ok, err := LoginEnv(t.TempDir(), wantedNames); env != nil || ok || err != nil {
		t.Fatalf("with no item: %v %v %v", env, ok, err)
	}
	path := EnvVar{Name: "PATH", Value: "/usr/bin"}
	for _, driver := range []Driver{Systemd{}, Launchd{UID: testUID}, Cron{}} {
		for _, record := range []bool{true, false} {
			if driver.Name() == watch.DriverCron && !record {
				continue // the record is where cron's values are
			}
			for name, c := range map[string]struct {
				env  []EnvVar
				want map[string]string
			}{
				"folders":    {[]EnvVar{path, {Name: "CLAUDE_CONFIG_DIR", Value: oddFolder}, {Name: "XDG_STATE_HOME", Value: "/s"}}, map[string]string{"CLAUDE_CONFIG_DIR": oddFolder, "XDG_STATE_HOME": "/s"}},
				"no folders": {[]EnvVar{path}, map[string]string{}},
			} {
				t.Run(string(driver.Name())+"/"+name, func(t *testing.T) {
					home := t.TempDir()
					placeLogin(t, home, driver, c.env, record)
					got, ok, err := LoginEnv(home, wantedNames)
					if err != nil || !ok || !maps.Equal(got, c.want) {
						t.Fatalf("record %v: %q %v %v, want %q", record, got, ok, err, c.want)
					}
				})
			}
		}
	}
}

// An item whose folders can't be read is an error, never an item without any.
func TestLoginEnvRefusesAnItemItCantRead(t *testing.T) {
	folders := []EnvVar{{Name: "PATH", Value: "/usr/bin"}, {Name: "XDG_STATE_HOME", Value: "/s"}}
	for name, c := range map[string]struct {
		driver Driver
		spoil  func(home string) error
	}{
		"the service is gone": {Systemd{}, func(home string) error { return os.Remove(LoginSystemdPath(home)) }},
		"the plist is gone":   {Launchd{UID: testUID}, func(home string) error { return os.Remove(LoginPlistPath(home)) }},
		"the service has another form of the line": {Systemd{}, func(home string) error {
			return os.WriteFile(LoginSystemdPath(home), []byte("[Service]\nEnvironment=XDG_STATE_HOME=/s\n"), 0o644)
		}},
		"the plist is binary": {Launchd{UID: testUID}, func(home string) error {
			return os.WriteFile(LoginPlistPath(home), []byte("bplist00\x01"), 0o644)
		}},
		"the plist is some other XML": {Launchd{UID: testUID}, func(home string) error {
			return os.WriteFile(LoginPlistPath(home), []byte("<html><dict></dict></html>"), 0o644)
		}},
		"the plist is empty": {Launchd{UID: testUID}, func(home string) error {
			return os.WriteFile(LoginPlistPath(home), nil, 0o644)
		}},
		"the record doesn't parse": {Cron{}, func(home string) error {
			return os.WriteFile(LoginRecordPath(home), []byte("x"), 0o600)
		}},
		"the service is a directory": {Systemd{}, func(home string) error {
			if err := os.Remove(LoginSystemdPath(home)); err != nil {
				return err
			}
			return os.Mkdir(LoginSystemdPath(home), 0o755)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			placeLogin(t, home, c.driver, folders, true)
			if err := c.spoil(home); err != nil {
				t.Fatal(err)
			}
			env, ok, err := LoginEnv(home, wantedNames)
			if err == nil || ok {
				t.Fatalf("read %v %v %v, want an error", env, ok, err)
			}
			// Refused before it is opened: opening a pipe would wait.
			if name == "the service is a directory" && !strings.Contains(err.Error(), "not a regular file") {
				t.Fatalf("a directory was opened: %v", err)
			}
		})
	}
}

// People keep unit files in a dotfiles directory and link them.
func TestLoginEnvReadsALinkedUnit(t *testing.T) {
	home := t.TempDir()
	placeLogin(t, home, Systemd{}, []EnvVar{{Name: "XDG_STATE_HOME", Value: "/s"}}, true)
	kept := filepath.Join(home, "dotfiles.service")
	if err := os.Rename(LoginSystemdPath(home), kept); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kept, LoginSystemdPath(home)); err != nil {
		t.Fatal(err)
	}
	if env, ok, err := LoginEnv(home, wantedNames); err != nil || !ok || env["XDG_STATE_HOME"] != "/s" {
		t.Fatalf("read %v %v %v", env, ok, err)
	}
}
