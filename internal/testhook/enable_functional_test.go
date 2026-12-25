//go:build niwa_functional

package testhook

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Run with go test -tags niwa_functional ./internal/testhook/.

// enableForTest turns the hooks on for one test. Those tests aren't parallel:
// the switch is the process's.
func enableForTest(t *testing.T) {
	t.Helper()
	was := enabled.Load()
	Enable()
	t.Cleanup(func() { enabled.Store(was) })
}

// TestFunctional_EveryHookIsInertUntilEnabled sets every variable the hooks
// read and calls each hook with the switch off, then with it on. Off is what a
// program that uses niwa as a library gets when it's built with the tag.
func TestFunctional_EveryHookIsInertUntilEnabled(t *testing.T) {
	if enabled.Load() {
		t.Fatal("the hooks are on in a process that never called Enable")
	}
	dir := t.TempDir()
	planted := filepath.Join(dir, "planted")
	probe := filepath.Join(dir, "probe")
	t.Setenv("NIWA_TEST_FAULT", "error:injected@"+LabelBorrowClone)
	t.Setenv(lockWaitEnv, "1s")
	t.Setenv(probeEnv, probe)
	t.Setenv(ancestryStopPIDEnv, "4242")
	t.Setenv(callerTerminalEnv, "1")
	t.Setenv(callerRecordsHomeEnv, dir)
	t.Setenv(removalCAFileEnv, "/ca.pem")
	t.Setenv(removalFileRemotesEnv, "1")
	t.Setenv("NIWA_GITHUB_API_URL", "http://127.0.0.1:1")
	t.Setenv(removalPlantCmdEnv, `echo ran >> '`+planted+`'; exit 1`)

	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	// plant reports whether call ran the plant command at stage.
	plant := func(stage string, call func()) bool {
		t.Setenv(removalPlantAtEnv, stage)
		_ = os.Remove(planted)
		call()
		return exists(planted)
	}
	hooks := map[string]func() bool{
		"Fault":                            func() bool { return Fault(LabelBorrowClone) != nil },
		"MirrorLockWait":                   func() bool { return MirrorLockWait(time.Minute) != time.Minute },
		"ProbeGitEnv":                      func() bool { ProbeGitEnv(KindLocal, "status", nil); return exists(probe) },
		"AncestryStopPID":                  func() bool { return AncestryStopPID() != 0 },
		"CallerTerminal":                   CallerTerminal,
		"CallerRecordsHome":                func() bool { home, set, err := CallerRecordsHome(); return home == dir && set && err == nil },
		"ReleaseAPIURLAcceptsLoopbackHTTP": ReleaseAPIURLAcceptsLoopbackHTTP,
		"RemovalCAFile":                    func() bool { return RemovalCAFile() != "" },
		"RemovalFileRemotes":               RemovalFileRemotes,
		"RemovalGitHubAPIURL":              func() bool { return RemovalGitHubAPIURL() != "" },
		"RemovalBeforeStatus": func() bool {
			return plant(StageRule, func() { RemovalBeforeStatus(StageRule, dir, dir) })
		},
		"RemovalBeforeRule": func() bool {
			t.Setenv(removalPlantAtEnv, StageRule)
			waited := false
			RemovalBeforeRule(func() { waited = true })
			return waited
		},
		"RemovalAtTombstoneLock": func() bool {
			return plant(StageTombstoneLock, func() { RemovalAtTombstoneLock(dir) })
		},
		"RemovalBeforeDelete": func() bool {
			return plant(StageBeforeDelete, func() { RemovalBeforeDelete(dir) })
		},
		"RemovalAfterRecord": func() bool {
			var failed bool
			ran := plant(StageRemovalRecord, func() { failed = RemovalAfterRecord(dir) })
			if ran != failed {
				t.Errorf("RemovalAfterRecord = %v with its command run: %v", failed, ran)
			}
			return ran
		},
	}
	for name, acts := range hooks {
		if acts() {
			t.Errorf("%s acted before Enable was called", name)
		}
	}
	enableForTest(t)
	for name, acts := range hooks {
		if !acts() {
			t.Errorf("%s did nothing after Enable was called", name)
		}
	}
	for _, name := range hookFuncs(t) {
		if hooks[name] == nil {
			t.Errorf("%s is a hook this test doesn't call; add it", name)
		}
	}
}
