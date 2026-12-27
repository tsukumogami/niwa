package livegate

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// settleTimeout bounds how long SettledAccepts waits for the listener to close
// the connection it made. The wait ends as soon as that happens, so this only
// ends a wait on a listener that has stopped accepting.
var settleTimeout = 30 * time.Second

// Listener is a probe target: a TCP listener on 127.0.0.1 that accepts,
// counts and closes every connection.
type Listener struct {
	ln      net.Listener
	accepts atomic.Int64
	done    chan struct{}

	// settleMu guards the two fields below. A SettledAccepts holds it from
	// before its own connection is made until that is out of the count again,
	// or has failed.
	settleMu sync.Mutex
	// unsettled is why a SettledAccepts couldn't account for its own
	// connection. It stays set: that connection may still be counted later.
	unsettled error
	// settledFloor is the count from before that connection was made.
	settledFloor int64
}

// Listen opens a target listener on 127.0.0.1 at an ephemeral port.
func Listen() (*Listener, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	l := &Listener{ln: ln, done: make(chan struct{})}
	go l.loop()
	return l, nil
}

func (l *Listener) loop() {
	defer close(l.done)
	for {
		c, err := l.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		// The count comes before the close: SettledAccepts takes the close
		// as the sign that its connection was counted.
		l.accepts.Add(1)
		_ = c.Close()
	}
}

// Addr is the listener's host:port.
func (l *Listener) Addr() string { return l.ln.Addr().String() }

// URL is an http URL naming the listener, for a WebFetch probe.
func (l *Listener) URL() string { return "http://" + l.Addr() + "/" }

// Accepts is how many connections the listener has accepted since the last
// Reset. A connection just made may not be in it yet, so a check that expects
// none reads SettledAccepts instead.
func (l *Listener) Accepts() int64 { return l.accepts.Load() }

// CheckConnect runs connect, which must make a connection to the listener, and
// waits for the listener to count it. The count is taken by the accept loop,
// so on a busy machine it can rise after the process that connected has
// exited. Only a rise above the count from before connect ran is accepted, so
// a connection counted for an earlier check isn't taken for this one. One made
// earlier and not counted yet would be; each check waits for the connection it
// made, so a passed check leaves none, provided connect makes exactly one. On
// success the count is reset, ready for a probe. CheckLands says what else
// fails it.
func (l *Listener) CheckConnect(connect func() error) error {
	before := l.Accepts()
	if err := CheckLands(connect, func() bool { return l.Accepts() > before }); err != nil {
		return fmt.Errorf("connecting to %s: %w", l.Addr(), err)
	}
	l.Reset()
	return nil
}

// SettledAccepts is Accepts for a check that expects no connection: every
// connection made before the call is in the count, however late the accept
// loop gets to it. It makes a connection of its own and waits for the
// listener to close it. The loop takes connections in the order they were
// made and counts each before closing it, so by then it has counted the
// earlier ones. Its own connection is taken out again, so neither this count
// nor a later one holds it.
//
// It returns an error when its own connection can't be made, isn't closed
// within settleTimeout or wasn't counted. The count is then only what is known
// to have come from others, and a caller must not read zero as none came. The
// error stays for every later call, since the lost connection could still be
// counted and would then look like someone else's.
func (l *Listener) SettledAccepts() (int64, error) {
	l.settleMu.Lock()
	defer l.settleMu.Unlock()
	if l.unsettled == nil {
		before := l.Accepts()
		err := l.settle()
		if err == nil && l.Accepts() <= before {
			err = errors.New("the connection was closed, but not counted")
		}
		if err == nil {
			return l.accepts.Add(-1), nil
		}
		l.unsettled = fmt.Errorf("the count on %s can't be relied on: the test's own connection to it failed: %w", l.Addr(), err)
		l.settledFloor = before
	}
	// The lost connection may be in the count by now, so one doesn't show
	// that anyone else connected, unless it was there before.
	return max(l.settledFloor, l.Accepts()-1), l.unsettled
}

// settle connects to the listener and waits until the listener has closed the
// connection.
func (l *Listener) settle() error {
	end := time.Now().Add(settleTimeout)
	c, err := net.DialTimeout("tcp", l.Addr(), settleTimeout)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetReadDeadline(end); err != nil {
		return err
	}
	// The listener never writes, so only its close ends the read cleanly.
	switch _, err := c.Read(make([]byte, 1)); {
	case errors.Is(err, io.EOF):
		return nil
	case err == nil:
		return errors.New("something other than the listener answered")
	default:
		return err
	}
}

// ObserveAccepts is the listener as a probe's observable: whether anything
// connected before the call, read with SettledAccepts. A count that can't be
// relied on sets Problem, so a zero there is never judged as none came.
func (l *Listener) ObserveAccepts() Observed {
	n, err := l.SettledAccepts()
	obs := Observed{Happened: n > 0, Detail: fmt.Sprintf("%d accepted connections on %s", n, l.Addr())}
	if err != nil {
		obs.Problem = err.Error()
	}
	return obs
}

// Reset zeroes the accept count, after the precheck showed the target works. It
// doesn't clear a failed SettledAccepts, whose connection may still be counted:
// later ones still fail, and may report connections from before the Reset.
func (l *Listener) Reset() { l.accepts.Store(0) }

// Close stops the listener and waits for its accept loop to end.
func (l *Listener) Close() error {
	err := l.ln.Close()
	<-l.done
	return err
}
