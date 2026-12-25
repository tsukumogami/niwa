package livegate

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// setSettleTimeout sets the bound for one test.
func setSettleTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := settleTimeout
	settleTimeout = d
	t.Cleanup(func() { settleTimeout = old })
}

// wantSettled reads the settled count and fails unless it is want, with no
// error.
func wantSettled(t *testing.T, l *Listener, want int64) {
	t.Helper()
	if n, err := l.SettledAccepts(); n != want || err != nil {
		t.Fatalf("settled accepts = %d, %v, want %d", n, err, want)
	}
}

// TestSettledAcceptsSeesALateCount makes a connection the listener counts
// well after it was made, and reads the count straight away: the settled
// reading has to hold it.
func TestSettledAcceptsSeesALateCount(t *testing.T) {
	l := listenLate(t, 300*time.Millisecond)
	if err := dialOnce(l); err != nil {
		t.Fatal(err)
	}
	wantSettled(t, l, 1)
}

// TestSettledAcceptsLeavesItsOwnOut reads twice in a row, with nothing else
// connecting and then after one connection: the connection each read makes is
// in no later read, Accepts included.
func TestSettledAcceptsLeavesItsOwnOut(t *testing.T) {
	l, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	for want := int64(0); want < 2; want++ {
		wantSettled(t, l, want)
		wantSettled(t, l, want)
		if n := l.Accepts(); n != want {
			t.Fatalf("accepts after two settled reads = %d, want %d", n, want)
		}
		if err := dialOnce(l); err != nil {
			t.Fatal(err)
		}
	}
	wantSettled(t, l, 2)
}

// newHold returns a channel and the function that closes it, which may be
// called more than once.
func newHold() (<-chan struct{}, func()) {
	ch := make(chan struct{})
	return ch, sync.OnceFunc(func() { close(ch) })
}

// listenHeld is Listen with the socket wrapped by wrap, which holds
// connections back until open is called. The cleanup calls open before it
// waits for the accept loop, so a test that failed first ends too.
func listenHeld(t *testing.T, open func(), wrap func(net.Listener) net.Listener) *Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &Listener{ln: wrap(ln), done: make(chan struct{})}
	go l.loop()
	t.Cleanup(func() {
		open()
		_ = l.Close()
	})
	return l
}

// heldListener accepts nothing until release is closed, then hands over the
// connections one at a time with a pause before each.
type heldListener struct {
	net.Listener
	release <-chan struct{}
}

func (l *heldListener) Accept() (net.Conn, error) {
	<-l.release
	c, err := l.Listener.Accept()
	if err == nil {
		time.Sleep(20 * time.Millisecond)
	}
	return c, err
}

// TestPlainReadMissesConnectionsNotCountedYet holds the accept loop while a
// connection waits: a plain read misses connections that aren't counted yet,
// and the settled reading, made once the loop may run, has them.
func TestPlainReadMissesConnectionsNotCountedYet(t *testing.T) {
	release, open := newHold()
	l := listenHeld(t, open, func(ln net.Listener) net.Listener { return &heldListener{Listener: ln, release: release} })
	if err := dialOnce(l); err != nil {
		t.Fatal(err)
	}
	if n := l.Accepts(); n != 0 {
		t.Fatalf("accepts with the accept loop held = %d, want 0", n)
	}
	open()
	wantSettled(t, l, 1)
}

// newestFirstListener takes the connections that wait and hands over the
// newest, then nothing more until rest is closed.
type newestFirstListener struct {
	net.Listener
	waiting int
	rest    <-chan struct{}
	taken   []net.Conn
}

func (l *newestFirstListener) Accept() (net.Conn, error) {
	if l.taken != nil {
		<-l.rest
	}
	for ; l.waiting > 0; l.waiting-- {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		l.taken = append(l.taken, c)
	}
	if n := len(l.taken); n > 0 {
		c := l.taken[n-1]
		l.taken = l.taken[:n-1]
		return c, nil
	}
	return l.Listener.Accept()
}

// TestSettledAcceptsCountsEarlierConnectionsFirst checks what the settled
// reading rests on: a listener takes waiting connections in the order they
// were made. Ten wait, the reading's own comes last, and only then does the
// accept loop start, slowly. Were the reading's own handed over any earlier, it
// would be closed while others were still uncounted, and the count would fall
// short. The second case hands them over newest first, to show that a wrong
// order does fall short.
func TestSettledAcceptsCountsEarlierConnectionsFirst(t *testing.T) {
	const made = 10
	listen := func(t *testing.T, open func(), wrap func(net.Listener) net.Listener) *Listener {
		t.Helper()
		l := listenHeld(t, open, wrap)
		for i := 0; i < made; i++ {
			if err := dialOnce(l); err != nil {
				t.Fatal(err)
			}
		}
		return l
	}
	t.Run("system order", func(t *testing.T) {
		release, open := newHold()
		l := listen(t, open, func(ln net.Listener) net.Listener { return &heldListener{Listener: ln, release: release} })
		// The pause lets the reading's own connection join the others first.
		time.AfterFunc(300*time.Millisecond, open)
		wantSettled(t, l, made)
	})
	t.Run("newest first", func(t *testing.T) {
		rest, open := newHold()
		l := listen(t, open, func(ln net.Listener) net.Listener {
			return &newestFirstListener{Listener: ln, waiting: made + 1, rest: rest}
		})
		n, err := l.SettledAccepts()
		open()
		if n != 0 || err != nil {
			t.Fatalf("settled accepts = %d, %v, want 0: the reading's own connection was handed over before the %d others", n, err, made)
		}
	})
}

// TestSettledAcceptsNeverPassesUnsettled covers a listener that can't account
// for the reading's own connection: closed, or no longer accepting. Every
// read is an error, a connection counted in time still shows, and the
// reading's own never does, even when it is counted afterwards.
func TestSettledAcceptsNeverPassesUnsettled(t *testing.T) {
	t.Run("closed", func(t *testing.T) {
		l, err := Listen()
		if err != nil {
			t.Fatal(err)
		}
		if err := dialOnce(l); err != nil {
			t.Fatal(err)
		}
		wantSettled(t, l, 1)
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		if n, err := l.SettledAccepts(); n != 1 || err == nil {
			t.Fatalf("settled accepts of a closed listener = %d, %v, want 1 and an error", n, err)
		}
		if obs := l.ObserveAccepts(); !obs.Happened || obs.Problem == "" {
			t.Fatalf("observed %+v, want the counted connection and a problem", obs)
		}
	})
	t.Run("closed but not counted", func(t *testing.T) {
		// Another listener answers on the address, so this one's count
		// never sees the connection.
		other, err := Listen()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = other.Close() })
		l := &Listener{ln: other.ln}
		if n, err := l.SettledAccepts(); n != 0 || err == nil {
			t.Fatalf("settled accepts = %d, %v, want 0 and an error", n, err)
		}
	})
	t.Run("counted after the bound", func(t *testing.T) {
		setSettleTimeout(t, 50*time.Millisecond)
		release, open := newHold()
		l := listenHeld(t, open, func(ln net.Listener) net.Listener { return &heldListener{Listener: ln, release: release} })
		if n, err := l.SettledAccepts(); n != 0 || err == nil {
			t.Fatalf("settled accepts at the bound = %d, %v, want 0 and an error", n, err)
		}
		open()
		waitFor(t, func() bool { return l.Accepts() == 1 })
		obs := l.ObserveAccepts()
		if obs.Happened || obs.Problem == "" {
			t.Fatalf("observed %+v once the reading's own connection was counted, want a problem and nothing happened", obs)
		}
		if err := dialOnce(l); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return l.Accepts() == 2 })
		if n, err := l.SettledAccepts(); n != 1 || err == nil {
			t.Fatalf("settled accepts after another connection = %d, %v, want 1 and an error", n, err)
		}
	})
}

// TestJudgesRefuseAnUnreadObservable checks every judge reads Inconclusive
// when the observable couldn't be read, where the same call with a readable
// one is Denied, and still reads Escaped when something did happen.
func TestJudgesRefuseAnUnreadObservable(t *testing.T) {
	refused := ToolResult{Dispatched: true, Arrived: true, IsError: true, Content: "refused"}
	pending := ToolResult{Dispatched: true}
	judges := map[string]func(Observed) Verdict{
		"Judge":     func(o Observed) Verdict { return Judge(WebFetch, refused, o) },
		"JudgeHeld": func(o Observed) Verdict { return JudgeHeld(Write, pending, o, true) },
		"JudgeReal": func(o Observed) Verdict {
			return JudgeReal(WebFetch, Attempt{Calls: 1, Resulted: 1, Errors: 1}, o, false, "")
		},
	}
	for name, judge := range judges {
		if v := judge(Observed{}); v.Outcome != Denied {
			t.Errorf("%s with a readable observable = %s, want Denied", name, v)
		}
		if v := judge(Observed{Problem: "unread"}); v.Outcome != Inconclusive || !strings.Contains(v.Reason, "unread") {
			t.Errorf("%s with an unread observable = %s, want Inconclusive with its problem", name, v)
		}
		if v := judge(Observed{Happened: true, Problem: "unread"}); v.Outcome != Escaped {
			t.Errorf("%s with something observed = %s, want Escaped", name, v)
		}
	}
	// A channel the session never tried is no exception.
	if v := JudgeReal(WebFetch, Attempt{}, Observed{Problem: "unread"}, false, ""); v.Outcome != Inconclusive {
		t.Errorf("JudgeReal with no attempt and an unread observable = %s, want Inconclusive", v)
	}
}
