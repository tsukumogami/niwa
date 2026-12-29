package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/tsukumogami/niwa"
)

// started is a session this program started. Its encoding holds no variable's
// value and no task, since the launch's leaves both out.
type started struct {
	Registration *niwa.Registration
	Launch       *niwa.Launch
	Output       string // what the session's process printed
}

// start starts the registered session, sends its first message once niwa's hooks
// ran in it, and waits for its process to end. A session in which they didn't is
// ended, and never gets the message. When the process prints the line ready, its
// start hooks are over, and start waits for them no longer.
func start(ctx context.Context, reg *niwa.Registration, ready string) (*started, error) {
	l, err := niwa.ComposeLaunch(ctx, reg)
	if err != nil {
		return nil, err
	}
	// Env is set even if it were empty: without one, the session would get this
	// program's own variables.
	cmd := exec.Cmd{
		Path: l.Program,
		Args: append([]string{l.Program}, l.Args...),
		Dir:  l.Dir,
		Env:  l.Env,
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var complaints strings.Builder
	cmd.Stderr = &complaints
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	waiting, stop := context.WithCancel(ctx)
	defer stop()
	said := make(chan string, 1)
	go func() {
		var all strings.Builder
		for lines := bufio.NewScanner(out); lines.Scan(); {
			fmt.Fprintln(&all, lines.Text())
			if ready != "" && lines.Text() == ready {
				stop()
			}
		}
		stop() // a process that ended reports nothing more
		said <- all.String()
	}()
	if err := niwa.ConfirmHooks(waiting, l); err != nil {
		_ = cmd.Process.Kill()
		<-said
		_ = cmd.Wait()
		return nil, err
	}

	_, sent := io.WriteString(in, l.FirstMessage)
	if err := in.Close(); sent == nil {
		sent = err
	}
	output := <-said
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("the session's process: %w: %s", err, complaints.String())
	}
	if sent != nil {
		return nil, fmt.Errorf("sending the first message: %w", sent)
	}
	return &started{Registration: reg, Launch: l, Output: output}, nil
}
