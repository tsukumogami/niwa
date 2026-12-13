package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// The steps of session-watcher-arm.feature: the armed marker niwa observe arm
// writes, a seeded record for it to score, and the watcher's daily re-check.

func registerObserveArmSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the session watcher's record holds (\d+) seeded finished stops$`, theRecordHoldsSeededStops)
	ctx.Step(`^the session watcher's armed marker is absent$`, theArmedMarkerIsAbsent)
	ctx.Step(`^the session watcher's armed marker is in place, readable by its owner only$`, theArmedMarkerIsInPlace)
	ctx.Step(`^the session watcher is restarted with its last arming check a day ago$`, theWatcherRestartsADayAfterItsCheck)
	ctx.Step(`^the session watcher's next pass records a disarmed line naming "([^"]*)"$`, theNextPassRecordsDisarmed)
}

func armedPath(s *testState) string {
	return filepath.Join(observerDir(s), "armed")
}

// theRecordHoldsSeededStops writes n finished stops, each a different
// session's first line, into yesterday's day file, which no running watcher
// appends to.
func theRecordHoldsSeededStops(ctx context.Context, n int) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	record := filepath.Join(observerDir(s), "record")
	for _, dir := range []string{filepath.Join(s.homeDir, ".niwa"), observerDir(s), record} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	day := time.Now().UTC().AddDate(0, 0, -1)
	at := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.UTC)
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"t":%q,"kind":"session","session":"%08x-5eed-4000-8000-000000000000","watched":true,"class":"finished","reason":"seeded"}`+"\n",
			at.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano), i)
	}
	path := filepath.Join(record, at.Format("2006-01-02")+".jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func theArmedMarkerIsAbsent(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(armedPath(s)); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the armed marker %s is in place (%v)", armedPath(s), err)
	}
	return nil
}

// theArmedMarkerIsInPlace checks the marker's mode and its fields.
func theArmedMarkerIsInPlace(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	info, err := os.Lstat(armedPath(s))
	if err != nil {
		return fmt.Errorf("no armed marker: %w", err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("the armed marker has mode %04o, which others can reach", perm)
	}
	data, err := os.ReadFile(armedPath(s))
	if err != nil {
		return err
	}
	var m struct {
		Schema   string         `json:"schema"`
		ArmedAt  string         `json:"armed_at"`
		Summary  map[string]any `json:"summary"`
		GuardAck bool           `json:"guard_ack"`
		ArmedBy  struct {
			User string `json:"user"`
		} `json:"armed_by"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("the armed marker doesn't parse: %w", err)
	}
	if m.Schema != "niwa.observe.armed/v1" || m.ArmedAt == "" || !m.GuardAck || m.Summary["pass"] != true || m.ArmedBy.User == "" {
		return fmt.Errorf("the armed marker reads %s", data)
	}
	return nil
}

// theWatcherRestartsADayAfterItsCheck stops the scenario's watcher, records
// the marker's last check as a day and a minute ago, the same as that much
// time passing on the observer's clock while it was down, and starts the
// watcher again.
func theWatcherRestartsADayAfterItsCheck(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := killSettledWatcher(s); err != nil {
		return err
	}
	data, err := os.ReadFile(armedPath(s))
	if err != nil {
		return fmt.Errorf("no armed marker: %w", err)
	}
	var m struct {
		ArmedAt string `json:"armed_at"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	check, err := json.Marshal(map[string]string{
		"schema":     "niwa.observe.armed-check/v1",
		"armed_at":   m.ArmedAt,
		"checked_at": time.Now().UTC().Add(-24*time.Hour - time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(observerDir(s), "armed-check.json"), check, 0o600); err != nil {
		return err
	}
	passes, err := passesOnDisk(s)
	if err != nil {
		return err
	}
	o.passesBefore = passes
	// Any niwa command starts a missing watcher.
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	return nil
}

// theNextPassRecordsDisarmed waits up to thirty seconds for a pass after the
// restart to print a disarmed line, and checks the condition it names.
func theNextPassRecordsDisarmed(ctx context.Context, condition string) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
			return err
		}
		if s.exitCode != 0 {
			return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
		}
		passes := 0
		var found []map[string]any
		for _, l := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
			var m map[string]any
			if l == "" || json.Unmarshal([]byte(l), &m) != nil {
				continue
			}
			switch {
			case m["kind"] == "pass":
				passes++
			case m["kind"] == "decision" && m["reason"] == "disarmed" && passes > o.passesBefore:
				found = append(found, m)
			}
		}
		if len(found) > 0 {
			if len(found) != 1 || found[0]["condition"] != condition || found[0]["decision"] != "leave" {
				return fmt.Errorf("disarmed lines after the restart: %v, want one naming %q", found, condition)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no pass after the restart recorded a disarmed line within thirty seconds:\n%s", s.stdout)
		}
		time.Sleep(300 * time.Millisecond)
	}
}
