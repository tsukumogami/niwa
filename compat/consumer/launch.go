package main

import (
	"context"
	"fmt"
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

// start starts the registered session, sends its first message and waits for its
// process to end.
func start(ctx context.Context, reg *niwa.Registration) (*started, error) {
	l, err := niwa.ComposeLaunch(ctx, reg)
	if err != nil {
		return nil, err
	}
	// Env is set even if it were empty: without one, the session would get this
	// program's own variables.
	cmd := exec.Cmd{
		Path:  l.Program,
		Args:  append([]string{l.Program}, l.Args...),
		Dir:   l.Dir,
		Env:   l.Env,
		Stdin: strings.NewReader(l.FirstMessage),
	}
	said, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("the session's process: %w: %s", err, said)
	}
	return &started{Registration: reg, Launch: l, Output: string(said)}, nil
}
