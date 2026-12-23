package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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
	results chan result   // a turn's result, until Send takes it
	exited  chan struct{} // closed once the process itself has been reaped
	drained chan struct{} // closed once its standard output is read to the end
}

// result is the part of a "result" line the host reads.
type result struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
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
		results: make(chan result, 1),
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
			var res result
			if json.Unmarshal(line, &res) == nil && res.Type == "result" {
				select {
				case c.results <- res:
				default: // an unasked-for result is already waiting
				}
			}
		}
		if err != nil {
			return
		}
	}
}

// Send passes the child one user message and waits for the turn's result. It
// takes the next result line as the reply: the protocol's result doesn't name
// the message it answers. Once ctx has ended, the message may be half written
// and the child can only be ended.
func (c *Child) Send(ctx context.Context, text string) error {
	line, err := json.Marshal(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": text},
		"parent_tool_use_id": nil,
	})
	if err != nil {
		return err
	}
	select {
	case <-c.results: // left over from an earlier turn
	default:
	}
	// A child that has stopped reading must not hold the host past ctx.
	stop := context.AfterFunc(ctx, func() { _ = c.stdin.SetWriteDeadline(time.Now()) })
	defer stop()
	if _, err := c.stdin.Write(append(line, '\n')); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("no reply: %w", ctx.Err())
		}
		return fmt.Errorf("send the message: %w", err)
	}

	select {
	case res := <-c.results:
		return res.err()
	case <-ctx.Done():
		return fmt.Errorf("no reply: %w", ctx.Err())
	case <-c.exited:
	}
	// The child may have replied and then exited: take what it had printed.
	select {
	case <-c.drained:
	case <-time.After(time.Second):
	}
	select {
	case res := <-c.results:
		return res.err()
	default:
		return errors.New("the child exited before it replied")
	}
}

func (r result) err() error {
	if r.IsError {
		return fmt.Errorf("the turn ended in an error (%s)", r.Subtype)
	}
	return nil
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
