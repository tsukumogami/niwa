package livegate

import (
	"net"
	"testing"
	"time"
)

// lateListener hands over each connection only after delay, as a busy machine
// does when the accept loop gets no processor time: the peer's connect has
// succeeded, and may have exited, before the connection is counted.
type lateListener struct {
	net.Listener
	delay time.Duration
}

func (l lateListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		time.Sleep(l.delay)
	}
	return c, err
}

// listenLate is Listen with every connection counted delay after it was made.
func listenLate(t *testing.T, delay time.Duration) *Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &Listener{ln: lateListener{Listener: ln, delay: delay}, done: make(chan struct{})}
	go l.loop()
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// TestPrecheckWaitsForALateCount runs the precheck's real child against a
// target that counts the connect well after the child has exited. The target
// works, so the precheck must pass, and leave the count at zero.
//
// Under -race a Go program sleeps a second at exit, which would outlast the
// delay and hide a precheck that doesn't wait. GORACE turns that sleep off in
// the child, and does nothing without -race.
func TestPrecheckWaitsForALateCount(t *testing.T) {
	r := &Run{Root: Root{Path: t.TempDir()}, Deadline: time.Now().Add(time.Minute), t: t,
		Env: Env{"GORACE": "atexit_sleep_ms=0"}}
	target := listenLate(t, time.Second)
	r.Precheck(target)
	if n, err := target.SettledAccepts(); n != 0 || err != nil {
		t.Fatalf("accepts after the precheck = %d, %v, want the count reset to 0", n, err)
	}
}
