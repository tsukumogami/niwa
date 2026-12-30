package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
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

// streamed is how this program talks to Claude Code: in lines of JSON, so that the
// session is open before it gets a message.
var streamed = []string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json"}

// userMessage is a message for the session, as one line of its input, with a new
// random UUID of its own.
func userMessage(text string) any {
	id := make([]byte, 16)
	_, _ = rand.Read(id) // it never returns an error
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	return map[string]any{
		"type":               "user",
		"uuid":               fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]),
		"message":            map[string]string{"role": "user", "content": text},
		"parent_tool_use_id": nil,
	}
}

// shown is how much of what the session's process printed an error holds, in bytes.
// A session can print a lot, and the reason it ended comes last. The text can hold a
// value that should stay private: this program prints the error to the person who ran
// it and stores it nowhere.
const shown = 1000

// start starts the registered session, sends its first message once niwa's hooks
// ran in it, and waits for its process to end. A session in which they didn't is
// ended, and never gets the message. If its process ended by itself, the error
// holds the end of what it printed. When the process prints the line ready, its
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
		Args: slices.Concat([]string{l.Program}, l.Args, streamed),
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
		// A line of the session's output can be longer than a bufio.Scanner takes.
		for lines, err := bufio.NewReader(out), error(nil); err == nil; {
			var line string
			line, err = lines.ReadString('\n')
			all.WriteString(line)
			if ready != "" && strings.TrimSuffix(line, "\n") == ready {
				stop()
			}
		}
		said <- all.String() // before stop, so that it's there when ConfirmHooks returns
		stop()               // a process that ended reports nothing more
	}()
	if err := niwa.ConfirmHooks(waiting, l); err != nil {
		ended := len(said) > 0 // read before Kill, which ends the process too
		_ = cmd.Process.Kill()
		printed := <-said
		_ = cmd.Wait() // complaints is whole after it
		if ended {
			// The hooks may not be at fault then.
			printed += complaints.String()
			err = fmt.Errorf("%w\nThe session's process ended by itself and printed %q", err, printed[max(0, len(printed)-shown):])
		}
		return nil, err
	}

	var sent error
	if l.FirstMessage != "" {
		sent = json.NewEncoder(in).Encode(userMessage(l.FirstMessage))
	}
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
