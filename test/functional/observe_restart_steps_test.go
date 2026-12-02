package functional

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The steps of session-watcher-restart.feature: any niwa command starts a
// watcher that was killed while a session is watched, and the watcher ends
// by itself once no session is left to watch.

func registerObserveRestartSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the session watcher is killed$`, theSessionWatcherIsKilled)
	ctx.Step(`^the session watcher's record ends with a final pass$`, theRecordEndsWithAFinalPass)
	ctx.Step(`^the session watcher's lock is held by the test$`, theSessionWatchersLockIsHeldByTheTest)
}

// theSessionWatchersLockIsHeldByTheTest takes the scenario's watcher lifetime
// lock in the test process and keeps it to the scenario's end, standing in
// for a watcher the commands can't see as a niwa process.
func theSessionWatchersLockIsHeldByTheTest(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(s.homeDir), "functional test")
	if err != nil {
		return fmt.Errorf("taking the session watcher's lock: %w", err)
	}
	s.cleanups = append(s.cleanups, release)
	return nil
}

// spawnedPath is the file a command that starts a watcher writes, and the
// watcher removes once it holds its lock.
func spawnedPath(s *testState) string {
	return filepath.Join(s.homeDir, ".niwa", "observer", "spawned")
}

// killSettledWatcher kills this scenario's watcher once it holds its lock,
// and waits for it to be gone. Killed before that, a watcher leaves the
// spawned file behind, and for a minute no command would start another: the
// hold-off a start that never came up gets. Waiting here keeps the steps that
// follow about a watcher that had been running.
func killSettledWatcher(s *testState) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := os.Lstat(spawnedPath(s))
		if os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the session watcher didn't take its lock within ten seconds (%v)", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	killScenarioWatchers(s)
	return waitForNoWatcher(s)
}

func theSessionWatcherIsKilled(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	return killSettledWatcher(s)
}

// recordFiles are the record's day files, oldest first.
func recordFiles(s *testState) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(s.homeDir, ".niwa", "observer", "record", "*.jsonl"))
	sort.Strings(files)
	return files, err
}

// passLines reads every pass line of the record straight from its files,
// without running niwa: a niwa command would itself start a watcher while a
// session is watched.
func passLines(s *testState) ([]map[string]any, error) {
	files, err := recordFiles(s)
	if err != nil {
		return nil, err
	}
	var passes []map[string]any
	for _, f := range files {
		file, err := os.Open(f)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(file)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) == nil && m["kind"] == "pass" {
				passes = append(passes, m)
			}
		}
		err = sc.Err()
		file.Close()
		if err != nil {
			return nil, err
		}
	}
	return passes, nil
}

func passesOnDisk(s *testState) (int, error) {
	passes, err := passLines(s)
	return len(passes), err
}

// theRecordEndsWithAFinalPass checks the record's last pass line is a final
// one with no session counted, and the only final one after the restart.
func theRecordEndsWithAFinalPass(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	passes, err := passLines(s)
	if err != nil {
		return err
	}
	if len(passes) == 0 {
		return fmt.Errorf("the record holds no pass")
	}
	last := passes[len(passes)-1]
	counts, _ := last["counts"].(map[string]any)
	if last["final"] != true || len(counts) != 0 {
		return fmt.Errorf("the record's last pass line isn't a final one with no session: %v", last)
	}
	finals := 0
	for _, p := range passes[o.passesBefore:] {
		if p["final"] == true {
			finals++
		}
	}
	if finals != 1 {
		return fmt.Errorf("%d final pass lines since the restart, want 1", finals)
	}
	return nil
}
