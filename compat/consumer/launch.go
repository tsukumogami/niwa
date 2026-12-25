package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa"
)

// request is what -launch reads from standard input. The program names no
// variable's value: it passes on the ones it has itself.
type request struct {
	Workspace string
	Niwa      string
	Shell     string
	LeaveOut  []string // variables of this program the session doesn't get
	Request   niwa.LaunchRequest
	Task      string // apart from Request, whose encoding leaves it out
	SessionID string
	Holder    niwa.Holder
	session
}

// session is what the program's own part in a start needs.
type session struct {
	// Over is what the session's process prints once its start is over. A hook
	// that hasn't run by then won't, so the wait for them ends there. Empty: it
	// lasts as long as niwa lets it.
	Over string
	// Add is variables for the process beside the launch's.
	Add []string
}

// resumeRequest is what -resume reads from standard input. Nothing in it comes
// from what -launch got but the instance's path and the session's id.
type resumeRequest struct {
	Instance   string
	SessionID  string
	Niwa       string
	Shell      string
	LeaveOut   []string
	NotStarted bool
	Task       string
	// Unsent is a task this program knows it never sent, for a session niwa says
	// has a conversation. niwa isn't told: the program sends it itself.
	Unsent string
	session
}

// started is what -launch prints, and -resume the last two fields of. No
// variable's value and no task is in it.
type started struct {
	Instance     *niwa.PreparedInstance `json:",omitempty"`
	Registration *niwa.Registration     `json:",omitempty"`
	Launch       *niwa.Launch
	Output       string // what the session's process printed
}

// launch starts one session from the request on in and writes what it started
// to out.
func launch(in io.Reader, out io.Writer) error {
	var r request
	if err := json.NewDecoder(in).Decode(&r); err != nil {
		return err
	}
	r.Request.Task = r.Task
	ctx := context.Background()

	inst, err := niwa.PrepareInstance(ctx, niwa.PrepareOptions{
		WorkspaceRoot: r.Workspace,
		NiwaPath:      r.Niwa,
		Env:           environ(r.LeaveOut),
		Shell:         r.Shell,
		Request:       r.Request,
	})
	if err != nil {
		return err
	}
	reg, err := niwa.RegisterSession(ctx, inst, niwa.RegisterOptions{SessionID: r.SessionID, Holder: r.Holder})
	if err != nil {
		return err
	}
	l, err := niwa.ComposeLaunch(ctx, reg)
	if err != nil {
		return err
	}
	said, err := run(ctx, l, l.FirstMessage, r.session)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(started{inst, reg, l, said})
}

// resume starts a session again from the request on in and writes what it
// started to out.
func resume(in io.Reader, out io.Writer) error {
	var r resumeRequest
	if err := json.NewDecoder(in).Decode(&r); err != nil {
		return err
	}
	ctx := context.Background()
	l, err := niwa.ComposeResume(ctx, niwa.ResumeOptions{
		InstancePath: r.Instance,
		SessionID:    r.SessionID,
		NiwaPath:     r.Niwa,
		Env:          environ(r.LeaveOut),
		Shell:        r.Shell,
		NotStarted:   r.NotStarted,
		Task:         r.Task,
	})
	if err != nil {
		return err
	}
	said, err := run(ctx, l, l.FirstMessage+r.Unsent, r.session)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(started{Launch: l, Output: said})
}

// endHold gives up the session the request on in names.
func endHold(in io.Reader) error {
	var opts niwa.EndHoldOptions
	if err := json.NewDecoder(in).Decode(&opts); err != nil {
		return err
	}
	return niwa.EndHold(context.Background(), opts)
}

// environ is this program's variables without the named ones.
func environ(leaveOut []string) []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(leaveOut, name)
	})
}

// run starts the session's process, sends message once niwa's hooks have run in
// it, and returns what the process printed. That order is here and nowhere else.
func run(ctx context.Context, l *niwa.Launch, message string, s session) (string, error) {
	// Env has to be set: with none, the session would get this program's own
	// variables, the ones left out above included.
	cmd := exec.Cmd{
		Path: l.Program,
		Args: append([]string{l.Program}, l.Args...),
		Dir:  l.Dir,
		Env:  append(slices.Clone(l.Env), s.Add...),
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	ctx, over := context.WithCancel(ctx)
	defer over()
	said := &output{over: over, at: s.Over}
	cmd.Stdout, cmd.Stderr = said, said
	if err := cmd.Start(); err != nil {
		return "", err
	}
	if err := niwa.ConfirmHooks(ctx, l); err != nil {
		// Without its hooks nothing guards the session, so it gets no message.
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return "", err
	}
	_, sent := io.WriteString(in, message)
	if err := in.Close(); sent == nil {
		sent = err
	}
	if err := cmd.Wait(); err != nil {
		return "", fmt.Errorf("the session's process: %w: %s", err, said.text.String())
	}
	if sent != nil {
		return "", fmt.Errorf("sending the first message: %w", sent)
	}
	return said.text.String(), nil
}

// output is what a process printed. It calls over once at is in it. exec writes
// to it from one goroutine, which Wait ends.
type output struct {
	text strings.Builder
	at   string
	over func()
}

func (o *output) Write(p []byte) (int, error) {
	o.text.Write(p)
	if o.at != "" && strings.Contains(o.text.String(), o.at) {
		o.over()
	}
	return len(p), nil
}
