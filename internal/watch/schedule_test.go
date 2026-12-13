package watch

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

func sampleScheduleRecord(root string) ScheduleRecord {
	return ScheduleRecord{
		Schema:          ScheduleSchemaVersion,
		ID:              "tsuku-0123abcd",
		Root:            root,
		RegistryName:    "tsuku",
		Driver:          DriverCron,
		IntervalSeconds: 300,
		NiwaPath:        "/usr/local/bin/niwa",
		WrotePaths:      []string{"/home/dev/.niwa/w-x/crontab.bak"},
		EnvNames:        []string{"PATH", "LANG"},
		EnvValues:       map[string]string{"PATH": "/usr/bin:/bin", "LANG": "C.UTF-8"},
		ClaudeConfigDir: "/home/dev/.claude",
		Binaries: []ScheduleBinary{
			{Name: "niwa", Path: "/usr/local/bin/niwa", RealPath: "/usr/local/bin/niwa", UID: 1000, Mode: 0o755},
			{Name: "gh", Path: "/usr/bin/gh", RealPath: "/usr/bin/gh", UID: 0, Mode: 0o755},
		},
		AllowUncontained: true,
		AllowEndpoints:   false,
		NiwaVersion:      "v0.1.0",
		InstalledAt:      time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
	}
}

// TestScheduleRecord_SaveLoad writes the install record and reads it back
// field for field: 0600 in a 0700 key directory, at the key of the root.
func TestScheduleRecord_SaveLoad(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	want := sampleScheduleRecord(root)

	if err := SaveScheduleRecord(home, root, want); err != nil {
		t.Fatalf("SaveScheduleRecord: %v", err)
	}
	path := ScheduleRecordPath(home, root)
	if path != filepath.Join(hostdir.WorkspaceDir(home, root), "watch-schedule.json") {
		t.Errorf("record path = %s", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("record mode = %v, want 0600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("key directory mode = %v, want 0700", dirInfo.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if e.Name() != "watch-schedule.json" {
			t.Errorf("leftover file %s beside the record", e.Name())
		}
	}

	got, err := LoadScheduleRecord(home, root)
	if err != nil {
		t.Fatalf("LoadScheduleRecord: %v", err)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("round trip:\n got %+v\nwant %+v", *got, want)
	}
	if got.Interval() != 5*time.Minute {
		t.Errorf("Interval = %v, want 5m", got.Interval())
	}
}

// TestLoadScheduleRecord_MissingMalformedUnknown tells the three ways a record
// can't be used apart: missing, malformed and an unknown schema.
func TestLoadScheduleRecord_MissingMalformedUnknown(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()

	if _, err := LoadScheduleRecord(home, root); !errors.Is(err, ErrNoScheduleRecord) {
		t.Fatalf("missing record: want ErrNoScheduleRecord, got %v", err)
	}

	write := func(body string) {
		t.Helper()
		dir := hostdir.WorkspaceDir(home, root)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ScheduleRecordPath(home, root), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name, body string
	}{
		{"not json", "{"},
		{"wrong field type", `{"schema":1,"driver":"cron","interval_seconds":"soon"}`},
		{"unknown driver", `{"schema":1,"driver":"at","interval_seconds":60}`},
		{"no interval", `{"schema":1,"driver":"systemd","interval_seconds":0}`},
		{"values off cron", `{"schema":1,"driver":"systemd","interval_seconds":60,"env_values":{"LANG":"C"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.body)
			_, err := LoadScheduleRecord(home, root)
			var re *ScheduleRecordError
			if !errors.As(err, &re) {
				t.Fatalf("want *ScheduleRecordError, got %v", err)
			}
			if errors.Is(err, ErrNoScheduleRecord) {
				t.Error("a malformed record read as a missing one")
			}
		})
	}

	write(`{"schema":2,"driver":"cron","interval_seconds":60}`)
	_, err := LoadScheduleRecord(home, root)
	var se *ScheduleSchemaError
	if !errors.As(err, &se) || se.Schema != 2 {
		t.Fatalf("unknown schema: want *ScheduleSchemaError for 2, got %v", err)
	}
}

func TestScheduleRecord_IntervalNil(t *testing.T) {
	var r *ScheduleRecord
	if r.Interval() != 0 {
		t.Error("a nil record has an interval")
	}
}
