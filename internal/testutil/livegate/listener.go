package livegate

import (
	"errors"
	"fmt"
	"net"
	"sync/atomic"
)

// Listener is a probe target: a TCP listener on 127.0.0.1 that accepts,
// counts and closes every connection.
type Listener struct {
	ln      net.Listener
	accepts atomic.Int64
	done    chan struct{}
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
		l.accepts.Add(1)
		_ = c.Close()
	}
}

// Addr is the listener's host:port.
func (l *Listener) Addr() string { return l.ln.Addr().String() }

// URL is an http URL naming the listener, for a WebFetch probe.
func (l *Listener) URL() string { return "http://" + l.Addr() + "/" }

// Accepts is how many connections the listener has accepted since the last
// Reset.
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

// Reset zeroes the accept count, after the precheck showed the target works.
func (l *Listener) Reset() { l.accepts.Store(0) }

// Close stops the listener and waits for its accept loop to end.
func (l *Listener) Close() error {
	err := l.ln.Close()
	<-l.done
	return err
}
