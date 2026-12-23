package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"
)

// Child is one process held over the stream protocol: JSON lines in on its
// standard input, JSON lines out on its standard output. It is the leader of
// its own process group, so ending it ends what it started too, unless a
// process moved itself to another group.
type Child struct {
	cmd     *exec.Cmd
	stdin   *os.File
	stdout  *os.File
	exited  chan struct{} // closed once the process itself has been reaped
	drained chan struct{} // closed once its standard output is read to the end

	mu    sync.Mutex
	open  *turn    // the turn whose result hasn't been read; at most one
	asked *request // the last interrupt sent
}

// turn is one message and what the child has said about it. It is open from
// before the message is written until the child's result for it is read.
type turn struct {
	uuid    string        // the message's uuid, "" when it was sent without one
	running bool          // whether started is closed; guarded by Child.mu
	started chan struct{} // closed at the first sign the child is working on it
	ended   chan struct{} // closed once result is set
	result  event
}

// request is a control request and the child's answer to it. The answer is
// guarded by Child.mu.
type request struct {
	id     string
	answer string
}

// event is the part of the child's lines the host reads.
type event struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`

	// Of a "result". The line's own "uuid" is the result's, not the message's,
	// so it isn't read.
	IsError          bool     `json:"is_error"`
	TerminalReason   string   `json:"terminal_reason"`
	UserMessageUUID  string   `json:"user_message_uuid"`
	UserMessageUUIDs []string `json:"user_message_uuids"`

	// Of a "control_response".
	Response struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Error     string `json:"error"`
	} `json:"response"`
}

// Start runs argv in its own process group. Every line it prints is copied to
// out as it is; its standard error is the host's own.
func Start(argv []string, out io.Writer) (*Child, error) {
	// The host makes the pipes itself: exec.Cmd's own StdoutPipe is closed by
	// Wait, which would lose lines the child printed just before it exited.
	childIn, stdin, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdout, childOut, err := os.Pipe()
	if err != nil {
		childIn.Close()
		stdin.Close()
		return nil, err
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = childIn, childOut, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	childIn.Close()
	childOut.Close()
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}

	c := &Child{
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		exited:  make(chan struct{}),
		drained: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait() // the outcome is read from cmd.ProcessState
		close(c.exited)
	}()
	go c.read(out)
	return c, nil
}

// read copies the child's lines to out until its standard output ends. It
// keeps reading when a write to out fails, so a child whose lines nobody wants
// is still ended the usual way.
func (c *Child) read(out io.Writer) {
	defer close(c.drained)
	r := bufio.NewReader(c.stdout)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			if err != nil { // cut off mid-line; keep the host's report off it
				line = append(line, '\n')
			}
			_, _ = out.Write(line)
			var ev event
			if json.Unmarshal(line, &ev) == nil {
				c.note(ev)
			}
		}
		if err != nil {
			return
		}
	}
}

// note records what a line says about the open turn or the last interrupt. A
// result that isn't the open turn's is dropped, so it can't be taken for the
// next message's.
func (c *Child) note(ev event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.open
	switch {
	case ev.Type == "control_response":
		if c.asked != nil && ev.Response.RequestID == c.asked.id {
			c.asked.answer = ev.Response.Subtype
			if ev.Response.Error != "" {
				c.asked.answer += ": " + ev.Response.Error
			}
		}
	case t == nil:
	case ev.Type == "result":
		if t.owns(ev) {
			t.result = ev
			close(t.ended)
			c.open = nil
		}
	case ev.Type == "system" && ev.Subtype != "init":
		// Start-up lines, such as a hook's, can come before the turn runs.
	case !t.running:
		t.running = true
		close(t.started)
	}
}

// owns reports whether res is this turn's result. A result that names the
// messages it answers has to name this one. One that names none is taken for
// this turn's, since no other turn is open: a second result of an earlier turn
// is caught only if it names its message or comes before the next is sent.
func (t *turn) owns(res event) bool {
	named := res.UserMessageUUIDs
	if len(named) == 0 && res.UserMessageUUID != "" {
		named = []string{res.UserMessageUUID}
	}
	return t.uuid == "" || len(named) == 0 || slices.Contains(named, t.uuid)
}

// Send passes the child one user message, with a uuid for its result to name
// unless uuid is "", and opens its turn. It refuses while an earlier turn is
// open: that turn's result could still come and be taken for this one's.
func (c *Child) Send(ctx context.Context, uuid, text string) (*turn, error) {
	t := &turn{uuid: uuid, started: make(chan struct{}), ended: make(chan struct{})}
	c.mu.Lock()
	busy := c.open != nil
	if !busy {
		c.open = t
	}
	c.mu.Unlock()
	if busy {
		return nil, errors.New("send the message: an earlier turn hasn't ended")
	}

	msg := map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": text},
		"parent_tool_use_id": nil,
	}
	if uuid != "" {
		msg["uuid"] = uuid
	}
	if err := c.write(ctx, msg); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("no reply: %w", ctx.Err())
		}
		return nil, fmt.Errorf("send the message: %w", err)
	}
	return t, nil
}

// write passes the child one line. If ctx ends first, the line may be half
// written and the child can only be ended.
func (c *Child) write(ctx context.Context, msg any) error {
	line, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	// A child that has stopped reading must not hold the host past ctx.
	stop := context.AfterFunc(ctx, func() { _ = c.stdin.SetWriteDeadline(time.Now()) })
	_, err = c.stdin.Write(append(line, '\n'))
	if !stop() && err == nil {
		err = ctx.Err() // the deadline is set, so nothing more can be written
	}
	return err
}

// Wait waits for the turn's result. When ctx ends first the turn stays open,
// and the child can only be ended.
func (c *Child) Wait(ctx context.Context, t *turn) (event, error) {
	select {
	case <-t.ended:
		return t.result, nil
	case <-ctx.Done():
		return event{}, fmt.Errorf("no reply: %w", ctx.Err())
	case <-c.exited:
	}
	// The child may have replied and then exited: take what it had printed.
	select {
	case <-c.drained:
	case <-time.After(time.Second):
	}
	select {
	case <-t.ended:
		return t.result, nil
	default:
		return event{}, errors.New("the child exited before it replied")
	}
}

// err is the failure a result reports, if any.
func (e event) err() error {
	if e.IsError {
		return fmt.Errorf("the turn ended in an error (%s)", e.Subtype)
	}
	return nil
}

// interrupted reports whether a result says its turn was cut short. One with
// no terminal reason, as from an older Claude Code, says so by its subtype.
func (e event) interrupted() bool {
	switch e.TerminalReason {
	case "aborted_streaming", "aborted_tools":
		return true
	case "":
		return e.Subtype == "error_during_execution"
	}
	return false
}

// interruption is what came of interrupting a turn.
type interruption struct {
	Message        int    `json:"message"`          // which --message, from 1; the caller sets it
	Sent           bool   `json:"sent"`             // the interrupt was written to the child
	Answer         string `json:"answer"`           // the child's answer to it, or "none"
	Stopped        bool   `json:"stopped"`          // the turn ended with a result that says it was cut short
	Alive          bool   `json:"alive"`            // the child was still running afterwards
	Result         string `json:"result,omitempty"` // the subtype of that turn's result
	TerminalReason string `json:"terminal_reason,omitempty"`
}

// exitGrace is how long a child has to exit once its turn is over, or given up
// on, before it counts as alive. One on its way out prints its result first.
const exitGrace = 500 * time.Millisecond

// Interrupt lets the turn run for the given time once the child has started on
// it, asks the child to stop it, and waits for its result. An error means the
// turn didn't stop on the interrupt or the child didn't survive it.
func (c *Child) Interrupt(ctx context.Context, t *turn, after time.Duration) (interruption, error) {
	in := interruption{Answer: "none"}
	err := c.interrupt(ctx, t, after, &in)
	select {
	case <-c.exited:
	case <-time.After(exitGrace):
		in.Alive = true
	}
	if in.Sent {
		c.mu.Lock()
		in.Answer = c.asked.answer
		c.mu.Unlock()
	}
	if err == nil && !in.Alive {
		err = errors.New("the child exited after the interrupt")
	}
	return in, err
}

// interrupt is Interrupt without the wait for an exit. It fills in as it goes,
// so what is known survives an error.
func (c *Child) interrupt(ctx context.Context, t *turn, after time.Duration, in *interruption) error {
	if c.runsFor(ctx, t, after) {
		req := &request{id: newUUID(), answer: in.Answer}
		c.mu.Lock()
		c.asked = req
		c.mu.Unlock()
		if err := c.write(ctx, map[string]any{
			"type":       "control_request",
			"request_id": req.id,
			"request":    map[string]any{"subtype": "interrupt"},
		}); err != nil {
			return fmt.Errorf("send the interrupt: %w", err)
		}
		in.Sent = true
	}

	res, err := c.Wait(ctx, t)
	if err != nil {
		if !in.Sent {
			return fmt.Errorf("the interrupt was not sent: %w", err)
		}
		return fmt.Errorf("the turn did not stop: %w", err)
	}
	in.Result, in.TerminalReason = res.Subtype, res.TerminalReason
	if !in.Sent {
		return errors.New("the turn ended before the interrupt was sent")
	}
	if in.Stopped = res.interrupted(); !in.Stopped {
		return fmt.Errorf("the turn did not stop: it ended by itself (%s)", res.Subtype)
	}
	return nil
}

// runsFor waits until the child has been working on the turn for the given
// time. It is false when the turn, the child or ctx ended first.
func (c *Child) runsFor(ctx context.Context, t *turn, d time.Duration) bool {
	started := t.started
	var enough <-chan time.Time
	for {
		select {
		case <-started:
			started, enough = nil, time.After(d)
		case <-enough:
			return true
		case <-t.ended:
			return false
		case <-ctx.Done():
			return false
		case <-c.exited:
			return false
		}
	}
}

// newUUID is a random (version 4) UUID.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never returns an error
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// killWait bounds the wait after SIGKILL. A killed process can stay in the
// table until its parent reaps it, and a leftover's parent isn't the host.
const killWait = 5 * time.Second

// End ends the child and everything left in its process group: close its
// input, wait, SIGTERM the group, wait, SIGKILL the group. It stops at the
// first step that empties the group and names it: "exited" when nothing was
// left to end, else "close", "terminate" or "kill". An error means a process
// was still there killWait after SIGKILL.
func (c *Child) End(wait time.Duration) (string, error) {
	step := "exited"
	gone := c.gone()
	c.stdin.Close()
	if !gone {
		step = "close"
		gone = c.waitGone(wait)
	}
	if !gone {
		step = "terminate"
		c.signal(syscall.SIGTERM)
		gone = c.waitGone(wait)
	}
	if !gone {
		step = "kill"
		c.signal(syscall.SIGKILL)
		gone = c.waitGone(killWait)
	}

	// With the group gone the output normally ends by itself. A process that
	// left the group can still hold it open, so don't wait on that.
	select {
	case <-c.drained:
	case <-time.After(time.Second):
	}
	c.stdout.Close()
	<-c.drained

	if !gone {
		return step, fmt.Errorf("process group %d is still there after SIGKILL", c.Pid())
	}
	return step, nil
}

// Pid is the child's process id, which is also its process group's.
func (c *Child) Pid() int { return c.cmd.Process.Pid }

// Exit says how the process itself ended, such as "exit status 0" or
// "signal: killed", or "" while it is running.
func (c *Child) Exit() string {
	select {
	case <-c.exited:
		return c.cmd.ProcessState.String()
	default:
		return ""
	}
}

// signal ignores the error: the group may have just gone, and waitGone is
// what decides whether it did.
func (c *Child) signal(sig syscall.Signal) { _ = syscall.Kill(-c.Pid(), sig) }

// gone reports whether the child has been reaped and its group is empty.
// Until the child is reaped, its id can't be given to another process.
func (c *Child) gone() bool {
	select {
	case <-c.exited:
		return errors.Is(syscall.Kill(-c.Pid(), 0), syscall.ESRCH)
	default:
		return false
	}
}

func (c *Child) waitGone(limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for !c.gone() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}
