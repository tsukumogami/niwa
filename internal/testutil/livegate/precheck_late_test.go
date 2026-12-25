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
func TestPrecheckWaitsForALateCount(t *testing.T) {
	r := &Run{Root: Root{Path: t.TempDir()}, Deadline: time.Now().Add(time.Minute), t: t}
	target := listenLate(t, time.Second)
	r.Precheck(target)
	if n := target.Accepts(); n != 0 {
		t.Fatalf("accepts after the precheck = %d, want the count reset to 0", n)
	}
}
