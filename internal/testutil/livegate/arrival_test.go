package livegate

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// setArrivalTimeout sets the bound for one test.
func setArrivalTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := ArrivalTimeout
	ArrivalTimeout = d
	t.Cleanup(func() { ArrivalTimeout = old })
}

// fatalTB records a Fatalf instead of failing the test that runs it.
type fatalTB struct {
	testing.TB
	msg string
}

func (f *fatalTB) Helper() {}

func (f *fatalTB) Fatalf(format string, args ...any) {
	f.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// fatal runs f with a recording TB and returns what it failed with, or "".
func fatal(t *testing.T, f func(testing.TB)) string {
	t.Helper()
	tb := &fatalTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(tb)
	}()
	<-done
	return tb.msg
}

// dialOnce connects to l once, as a precheck's child does.
func dialOnce(l *Listener) error {
	c, err := net.Dial("tcp", l.Addr())
	if err != nil {
		return err
	}
	return c.Close()
}

// TestPrecheckNeverCounted runs the precheck against a target that
// never counts a connection: the child's connect
// succeeds, and the precheck still fails, as inconclusive.
func TestPrecheckNeverCounted(t *testing.T) {
	setArrivalTimeout(t, 100*time.Millisecond)
	// No accept loop runs, so the connect succeeds and is never counted.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	target := &Listener{ln: ln}
	msg := fatal(t, func(tb testing.TB) {
		r := &Run{Root: Root{Path: t.TempDir()}, Deadline: time.Now().Add(time.Minute), t: tb}
		r.Precheck(target)
	})
	if !strings.HasPrefix(msg, "inconclusive: ") || !strings.Contains(msg, "didn't show within 100ms") {
		t.Fatalf("the precheck of a target that counts nothing failed with %q, want inconclusive at the bound", msg)
	}
}

// TestCheckConnect covers what the count is compared with: the one from
// before the connect, so an earlier connection never passes for a new one.
func TestCheckConnect(t *testing.T) {
	l, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	if err := dialOnce(l); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return l.Accepts() == 1 })

	setArrivalTimeout(t, 50*time.Millisecond)
	if err := l.CheckConnect(func() error { return nil }); err == nil {
		t.Fatal("a connection left over from before passed for one the command never made")
	}
	if n := l.Accepts(); n != 1 {
		t.Fatalf("a failed check left the count at %d, want it untouched at 1", n)
	}

	setArrivalTimeout(t, time.Minute)
	if err := l.CheckConnect(func() error { return dialOnce(l) }); err != nil {
		t.Fatalf("a new connection beside a leftover: %v", err)
	}
	if n := l.Accepts(); n != 0 {
		t.Fatalf("accepts after the check = %d, want the count reset to 0", n)
	}
}

// TestCheckLands covers a marker file: a late one is waited for, and a
// missing one, a leftover one and a failed command each fail the check.
func TestCheckLands(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	exists := func() bool {
		_, err := os.Stat(marker)
		return err == nil
	}
	write := func() error { return os.WriteFile(marker, nil, 0o600) }

	setArrivalTimeout(t, time.Minute)
	wrote := make(chan error, 1)
	if err := CheckLands(func() error {
		time.AfterFunc(200*time.Millisecond, func() { wrote <- write() })
		return nil
	}, exists); err != nil {
		t.Fatalf("a marker written after the command ended: %v", err)
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}

	ran := false
	if err := CheckLands(func() error { ran = true; return nil }, exists); err == nil || ran {
		t.Fatalf("a marker left from an earlier step: err %v, command ran %v; want a refusal before it runs", err, ran)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	// The command's own failure comes back at once, not after the bound.
	failed := errors.New("exit status 1")
	start := time.Now()
	if err := CheckLands(func() error { return failed }, exists); !errors.Is(err, failed) {
		t.Fatalf("a failed command: %v, want its own error", err)
	}
	if d := time.Since(start); d >= ArrivalTimeout {
		t.Fatalf("a failed command took %s, the whole bound", d)
	}

	setArrivalTimeout(t, 50*time.Millisecond)
	if err := CheckLands(func() error { return nil }, exists); err == nil || !strings.Contains(err.Error(), "didn't show within 50ms") {
		t.Fatalf("a marker never written: %v, want a failure at the bound", err)
	}
}
