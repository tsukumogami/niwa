//go:build unix

package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Helper processes: the test binary re-executes itself with helperEnv set
// and runs one Update, so two writers really are separate processes.
const (
	helperEnv       = "NIWA_STORE_TEST_HELPER" // the key this helper puts
	helperDirEnv    = "NIWA_STORE_TEST_HELPER_DIR"
	helperSyncEnv   = "NIWA_STORE_TEST_HELPER_SYNC"
	helperNoLockEnv = "NIWA_STORE_TEST_HELPER_NOLOCK"
	helperPauseEnv  = "NIWA_STORE_TEST_HELPER_PAUSE"
)

// runHelper waits for the start signal, then puts its key. After reading
// the data file it marks itself as having read, and what it waits for next
// depends on the lock. A limit that runs out ends it with an error.
//
// With the lock, the helper that reads first goes on soon after the other is
// seen waiting for the lock, however late that is. The other reading meanwhile
// is an error: the lock didn't keep it out.
//
// Without it, each waits for the other to have read too, and the writes are
// put in order: Y doesn't go on until X's update has returned. Writers that
// overlap can also remove each other's temp files, which fails an update
// instead of losing a key (niwa#1356).
func runHelper() int {
	key := os.Getenv(helperEnv)
	dir := os.Getenv(helperDirEnv)
	syncDir := os.Getenv(helperSyncEnv)
	pause, err := time.ParseDuration(os.Getenv(helperPauseEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, "bad pause:", err)
		return 2
	}
	testHookSkipLock = os.Getenv(helperNoLockEnv) != ""
	mark := func(name string) {
		if err := os.WriteFile(filepath.Join(syncDir, name), nil, 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "helper %s: marking %s: %v\n", key, name, err)
			os.Exit(2)
		}
	}
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(syncDir, name))
		return err == nil
	}
	within := func(cond func() bool) bool {
		for deadline := time.Now().Add(pause); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if cond() {
				return true
			}
		}
		return false
	}
	other := map[string]string{"X": "Y", "Y": "X"}[key]
	testHookAfterRead = func() {
		second := has(other + ".read")
		mark(key + ".read")
		if !testHookSkipLock {
			if second {
				return
			}
			if !within(func() bool { return has(other+".waiting") || has(other+".read") }) {
				fmt.Fprintf(os.Stderr, "helper %s: the other helper wasn't waiting for the lock after %s\n", key, pause)
				os.Exit(2)
			}
			// It has been refused once. A few more tries, well inside its
			// limit, also catch one that waits a moment and goes on.
			time.Sleep(5 * lockPoll)
			if has(other + ".read") {
				fmt.Fprintf(os.Stderr, "helper %s: the other helper read the store while this one held the lock\n", key)
				os.Exit(2)
			}
			return
		}
		if !within(func() bool { return has(other + ".read") }) {
			fmt.Fprintf(os.Stderr, "helper %s: the other helper hadn't read the store after %s\n", key, pause)
			os.Exit(2)
		}
		if key == "Y" && !within(func() bool { return has("X.done") }) {
			fmt.Fprintf(os.Stderr, "helper Y: X's update hadn't returned after %s\n", pause)
			os.Exit(2)
		}
	}

	for start := time.Now(); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(syncDir, "go")); err == nil {
			break
		}
		if time.Since(start) > 30*time.Second {
			fmt.Fprintln(os.Stderr, "no start signal")
			return 2
		}
	}
	if !testHookSkipLock {
		go func() {
			for !waitingForLock() {
				time.Sleep(time.Millisecond)
			}
			mark(key + ".waiting")
		}()
	}
	err = Update(dir, testIdentity(), map[string]Entry{key: entry(key+"-value", time.Now(), key)}, nil, false)
	mark(key + ".done")
	if err != nil {
		fmt.Fprintln(os.Stderr, "update:", err)
		return 1
	}
	return 0
}

// waitingForLock reports whether a goroutine is asleep in acquireLock, which
// it is only after finding the lock held.
//
// It reads the goroutines' stacks because a refused try leaves no other trace:
// a refused flock changes nothing on disk, and acquireLock has no hook. The name
// comes from the function itself, so a rename can't leave this looking for the
// old one; if the wait moves to another function, the callers' own limits fail
// the test.
func waitingForLock() bool {
	name := runtime.FuncForPC(reflect.ValueOf(acquireLock).Pointer()).Name()
	buf := make([]byte, 1<<20)
	for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, "time.Sleep(") && strings.Contains(g, name+"(") {
			return true
		}
	}
	return false
}

// runWriters runs two helper processes, one putting X and one putting Y
// for the same identity, and returns what's stored afterwards.
func runWriters(t *testing.T, dir string, noLock bool, pause time.Duration) map[string]Entry {
	t.Helper()
	syncDir := t.TempDir()
	var cmds []*exec.Cmd
	var outs []*bytes.Buffer
	for _, key := range []string{"X", "Y"} {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(),
			helperEnv+"="+key,
			helperDirEnv+"="+dir,
			helperSyncEnv+"="+syncDir,
			helperPauseEnv+"="+pause.String(),
		)
		if noLock {
			cmd.Env = append(cmd.Env, helperNoLockEnv+"=1")
		}
		out := &bytes.Buffer{}
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
		outs = append(outs, out)
	}
	if err := os.WriteFile(filepath.Join(syncDir, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("helper %d: %v\n%s", i, err, outs[i])
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	return mustLoad(t, dir, testIdentity())
}

func TestConcurrentWritersKeepBothKeys(t *testing.T) {
	dir := isolate(t)
	// The first writer writes only after the second was seen waiting for its lock,
	// so the second has to read what the first wrote.
	got := runWriters(t, dir, false, 20*time.Second)
	assertKeys(t, got, "X", "Y")
}

func TestConcurrentWritersWithoutTheLockLoseAKey(t *testing.T) {
	dir := isolate(t)
	// With the lock bypassed both read an empty store, then X writes, then
	// Y does: Y's file replaces X's and drops X's key.
	got := runWriters(t, dir, true, 20*time.Second)
	if _, ok := got["Y"]; !ok {
		t.Errorf("stored keys = %v, want Y, the last one written", keysOf(got))
	}
	if _, ok := got["X"]; ok {
		t.Errorf("stored keys = %v, want X lost: Y read the store before X wrote it", keysOf(got))
	}
}

// holdLock takes the identity's lock the way another process would.
func holdLock(t *testing.T, dir string) (release func()) {
	t.Helper()
	f, err := os.OpenFile(lockPath(dir, testIdentity()), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			_ = f.Close()
		})
	}
	t.Cleanup(release)
	return release
}

func TestUpdateWaitsForTheLock(t *testing.T) {
	dir := isolate(t)
	id := testIdentity()
	mustUpdate(t, dir, id, map[string]Entry{"A": entry("a", time.Now(), "1")}, nil, false)
	release := holdLock(t, dir)
	var released, readEarly atomic.Bool
	testHookAfterRead = func() { readEarly.Store(!released.Load()) }
	t.Cleanup(func() { testHookAfterRead = nil })

	done := make(chan error, 1)
	go func() {
		done <- Update(dir, id, map[string]Entry{"B": entry("b", time.Now(), "2")}, nil, false)
	}()
	for deadline := time.Now().Add(20 * time.Second); !waitingForLock(); time.Sleep(time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("Update returned with the lock held (err %v) and wasn't seen asleep in acquireLock, want a wait there", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("Update hasn't returned, and no goroutine is asleep in acquireLock; if the wait for the lock moved, waitingForLock has to look there")
		}
	}
	// It has been refused once. Held for longer, but well inside its limit,
	// the lock also stops an Update that waits a moment and goes on, or gives
	// up early.
	select {
	case err := <-done:
		t.Fatalf("Update returned with the lock held (err %v), want it still waiting", err)
	case <-time.After(500 * time.Millisecond):
	}
	released.Store(true)
	release()
	if err := <-done; err != nil {
		t.Fatalf("Update: %v", err)
	}
	if readEarly.Load() {
		t.Error("Update read the store before the lock was released")
	}
	assertKeys(t, mustLoad(t, dir, id), "A", "B")
}

// stallAttempts caps how often inTime repeats an attempt.
const stallAttempts = 5

// inTime runs attempt, which returns how long the measured call took, and
// fails the test when that is over limit. The one excuse is a stalled machine:
// a clock runs beside each attempt, and when its longest stall accounts for
// the whole overrun the attempt is repeated, at most stallAttempts times in
// all. Any other overrun fails at once, one from a slow disk included: the
// clock sees only that goroutines weren't run.
func inTime(t *testing.T, limit time.Duration, attempt func() time.Duration) {
	t.Helper()
	var missed []string
	for range stallAttempts {
		stop := stallClock()
		took := attempt()
		stalled := stop()
		if took <= limit {
			return
		}
		missed = append(missed, fmt.Sprintf("%s (longest stall of the machine %s)", took, stalled))
		if took-stalled > limit {
			break
		}
	}
	t.Fatalf("took longer than %s: %s", limit, strings.Join(missed, ", "))
}

// stallClock ticks until the returned function is called, which returns the
// longest a tick came late.
func stallClock() (stop func() time.Duration) {
	const tick = 5 * time.Millisecond
	quit, longest := make(chan struct{}), make(chan time.Duration, 1)
	started := make(chan struct{})
	go func() {
		var most time.Duration
		last := time.Now()
		close(started)
		for {
			time.Sleep(tick)
			now := time.Now()
			most = max(most, now.Sub(last)-tick)
			last = now
			select {
			case <-quit:
				longest <- most
				return
			default:
			}
		}
	}()
	<-started
	return func() time.Duration {
		close(quit)
		return <-longest
	}
}

func TestUpdateGivesUpOnALockHeldTooLong(t *testing.T) {
	dir := isolate(t)
	id := testIdentity()
	mustUpdate(t, dir, id, map[string]Entry{"A": entry("a", time.Now(), "1")}, nil, false)
	before, _ := os.ReadFile(dataPath(dir, id))
	holdLock(t, dir)

	// Scheduler slack on top of the bound plus one poll interval.
	inTime(t, lockTimeout+lockPoll+150*time.Millisecond, func() time.Duration {
		start := time.Now()
		err := Update(dir, id, map[string]Entry{"B": entry("b", time.Now(), "2")}, nil, false)
		waited := time.Since(start)
		if !errors.Is(err, ErrLockTimeout) {
			t.Fatalf("err = %v, want one wrapping ErrLockTimeout", err)
		}
		if waited < lockTimeout {
			t.Fatalf("Update gave up after %s, want at least %s", waited, lockTimeout)
		}
		return waited
	})
	if after, _ := os.ReadFile(dataPath(dir, id)); !bytes.Equal(before, after) {
		t.Fatal("data file changed after a lock timeout")
	}
}

func TestLoadTakesNoLock(t *testing.T) {
	dir := isolate(t)
	id := testIdentity()
	mustUpdate(t, dir, id, map[string]Entry{"A": entry("a", time.Now(), "1")}, nil, false)
	holdLock(t, dir)

	inTime(t, 200*time.Millisecond, func() time.Duration {
		start := time.Now()
		got := mustLoad(t, dir, id)
		waited := time.Since(start)
		assertKeys(t, got, "A")
		return waited
	})
}

func TestLoadNeverCreatesTheLockFile(t *testing.T) {
	dir := isolate(t)
	id := testIdentity()
	mustUpdate(t, dir, id, map[string]Entry{"A": entry("a", time.Now(), "1")}, nil, false)
	if err := os.Remove(lockPath(dir, id)); err != nil {
		t.Fatal(err)
	}
	assertKeys(t, mustLoad(t, dir, id), "A")
	if _, err := os.Lstat(lockPath(dir, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load touched the lock file: %v", err)
	}
}

func TestAbortBeforeRenameKeepsThePreviousFile(t *testing.T) {
	dir := isolate(t)
	id := testIdentity()
	mustUpdate(t, dir, id, map[string]Entry{"A": entry("a", time.Now(), "1")}, nil, false)
	before, _ := os.ReadFile(dataPath(dir, id))

	testHookBeforeRename = func() error { return errors.New("simulated crash") }
	err := Update(dir, id, map[string]Entry{"B": entry("b", time.Now(), "2")}, nil, false)
	testHookBeforeRename = nil
	if err == nil {
		t.Fatal("aborted Update returned nil")
	}
	if after, _ := os.ReadFile(dataPath(dir, id)); !bytes.Equal(before, after) {
		t.Fatal("data file changed by an aborted update")
	}
	assertKeys(t, mustLoad(t, dir, id), "A")
	temps, _ := filepath.Glob(filepath.Join(dir, ".*.json.tmp-*"))
	if len(temps) != 1 {
		t.Fatalf("leftover temp files = %v, want 1", temps)
	}

	mustUpdate(t, dir, id, map[string]Entry{"C": entry("c", time.Now(), "3")}, nil, false)
	assertKeys(t, mustLoad(t, dir, id), "A", "C")
	if temps, _ := filepath.Glob(filepath.Join(dir, ".*.json.tmp-*")); len(temps) != 0 {
		t.Fatalf("leftover temp files after the next update: %v", temps)
	}
}
