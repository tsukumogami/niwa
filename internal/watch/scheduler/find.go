package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Found is one install record found under ~/.niwa.
type Found struct {
	// Key is the key directory the record was found in. It is the key remove
	// uses; the record's own fields never supply a path.
	Key    string
	Record *watch.ScheduleRecord
	// Err is why the record couldn't be read; Record is nil then.
	Err error
}

// FindRecords lists every install record under ~/.niwa/w-*/, ordered by key.
// A record that can't be read is listed with its error.
func FindRecords(home string) []Found {
	entries, err := os.ReadDir(filepath.Join(home, ".niwa"))
	if err != nil {
		return nil
	}
	var out []Found
	for _, e := range entries {
		key := e.Name()
		if !ValidKey(key) || !e.IsDir() {
			continue
		}
		rec, err := watch.LoadScheduleRecordForKey(home, key)
		if err == watch.ErrNoScheduleRecord {
			continue
		}
		f := Found{Key: key, Record: rec, Err: err}
		if err == nil && !ValidID(rec.ID) {
			f.Record, f.Err = nil, &watch.ScheduleRecordError{
				Path: filepath.Join(KeyDir(home, key), watch.ScheduleRecordName),
				Err:  errInvalidID(rec.ID),
			}
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

type errInvalidID string

func (e errInvalidID) Error() string {
	return "schedule id " + string(e) + " is not one install writes"
}

// Unit is a niwa-named unit found on the host, with or without a record.
type Unit struct {
	ID     string
	Driver watch.ScheduleDriver
	// Key is the key the unit names, when it names a valid one (cron's
	// comment line, the plist's comment); "" otherwise.
	Key string
	// Path is the unit file, or "crontab" for a block.
	Path string
}

// FindUnits lists the niwa-named units on the host: systemd unit files named
// niwa-watch-<id>.service or .timer in the user unit directory, launchd
// plists named dev.niwa.watch.<id>.plist in ~/Library/LaunchAgents, and the
// blocks in the user crontab when it can be read. Only valid ids are listed,
// one entry per id and driver.
func FindUnits(ctx context.Context, home string, r Runner) []Unit {
	var out []Unit
	seen := map[string]bool{}
	if entries, err := os.ReadDir(LaunchdAgentDir(home)); err == nil {
		prefix := LaunchdLabel("")
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".plist") {
				continue
			}
			id := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".plist")
			if !ValidID(id) || seen["launchd/"+id] {
				continue
			}
			seen["launchd/"+id] = true
			path := LaunchdPlistPath(home, id)
			out = append(out, Unit{ID: id, Driver: watch.DriverLaunchd, Key: launchdPlistKey(path), Path: path})
		}
	}
	if entries, err := os.ReadDir(SystemdUnitDir(home)); err == nil {
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "niwa-watch-") {
				continue
			}
			base := strings.TrimPrefix(name, "niwa-watch-")
			id := strings.TrimSuffix(strings.TrimSuffix(base, ".service"), ".timer")
			if id == base || !ValidID(id) || seen["systemd/"+id] {
				continue
			}
			seen["systemd/"+id] = true
			out = append(out, Unit{ID: id, Driver: watch.DriverSystemd, Path: filepath.Join(SystemdUnitDir(home), SystemdUnitName(id)+".timer")})
		}
	}
	if content, err := ReadCrontab(ctx, r); err == nil {
		for _, b := range ListCronBlocks(content) {
			if seen["cron/"+b.ID] {
				continue
			}
			seen["cron/"+b.ID] = true
			out = append(out, Unit{ID: b.ID, Driver: watch.DriverCron, Key: b.Key, Path: "crontab"})
		}
	}
	return out
}

// FindUnitFiles lists the units for id that live in files, found by the
// paths the id names without asking any scheduler: the systemd timer or
// service and the launchd plist. A crontab block isn't a file and isn't
// listed. It costs one lstat per path.
func FindUnitFiles(home, id string) []Unit {
	if !ValidID(id) {
		return nil
	}
	var out []Unit
	for _, p := range []string{SystemdTimerPath(home, id), SystemdServicePath(home, id)} {
		if lexists(p) {
			out = append(out, Unit{ID: id, Driver: watch.DriverSystemd, Path: p})
			break
		}
	}
	if p := LaunchdPlistPath(home, id); lexists(p) {
		out = append(out, Unit{ID: id, Driver: watch.DriverLaunchd, Key: launchdPlistKey(p), Path: p})
	}
	return out
}

func lexists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
