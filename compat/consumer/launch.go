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

// started is what -launch prints. No variable's value and no task is in it.
type started struct {
	Instance     *niwa.PreparedInstance
	Registration *niwa.Registration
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

	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(r.LeaveOut, name)
	})
	inst, err := niwa.PrepareInstance(ctx, niwa.PrepareOptions{
		WorkspaceRoot: r.Workspace,
		NiwaPath:      r.Niwa,
		Env:           env,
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
		return fmt.Errorf("the session's process: %w: %s", err, said)
	}
	return json.NewEncoder(out).Encode(started{inst, reg, l, string(said)})
}
