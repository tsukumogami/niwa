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
	said, err := run(l)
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
	l, err := niwa.ComposeResume(context.Background(), niwa.ResumeOptions{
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
	said, err := run(l)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(started{Launch: l, Output: said})
}

// environ is this program's variables without the named ones.
func environ(leaveOut []string) []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(leaveOut, name)
	})
}

// run starts the session's process, sends the first message and returns what
// the process printed.
func run(l *niwa.Launch) (string, error) {
	// Env has to be set: with none, the session would get this program's own
	// variables, the ones left out above included.
	cmd := exec.Cmd{
		Path:  l.Program,
		Args:  append([]string{l.Program}, l.Args...),
		Dir:   l.Dir,
		Env:   l.Env,
		Stdin: strings.NewReader(l.FirstMessage),
	}
	said, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("the session's process: %w: %s", err, said)
	}
	return string(said), nil
}
