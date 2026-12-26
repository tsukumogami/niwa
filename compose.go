package niwa

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Launch is how to start a session: run Program in Dir with Args and Env, then
// send FirstMessage when it isn't empty. It holds the person's variables and
// the task, so printing it, encoding it as JSON or logging it leaves both out.
//
// It's for one start. Compose again for the next one: ConfirmHooks can't tell
// two processes started from the same Launch apart.
//
// Pass Env to the process. With none, Go starts it with the calling program's
// own variables, credentials included.
type Launch struct {
	// Dir is the folder to start in and Program the absolute path of Claude
	// Code.
	Dir, Program string
	// Args holds no "--" and no prompt, so the program can add the flags that
	// choose how it talks to Claude Code before or after them.
	Args, Env []string
	// FirstMessage is the task, byte for byte, or empty.
	FirstMessage string
	// SystemPrompt is also in Args. It's empty during the trial.
	SystemPrompt string
	// Settings is the path of the settings file, also in Args.
	Settings string
	// PermissionMode and Model are also in Args. Empty: Claude Code's own
	// default.
	PermissionMode, Model string
	// PermissionModeFrom is what set PermissionMode: request, machine or
	// workspace, or recorded when a resume keeps the mode the session had.
	// Empty: nothing set one. It's a trial name.
	PermissionModeFrom string
	// PluginDirs are also in Args.
	PluginDirs []string
	// AcceptMessages says whether other sessions can message this one without
	// asking. It's false during the trial.
	AcceptMessages bool
	DispatchID     string
	// StartID is new at each compose and also in Env.
	StartID  string
	Warnings []string

	made *composed
}

const (
	// simpleEnv turns Claude Code's hooks off, and niwa's with them.
	simpleEnv = "CLAUDE_CODE_SIMPLE"
	// claudeShellEnv is the shell Claude Code prefers over SHELL.
	claudeShellEnv = "CLAUDE_CODE_SHELL"
)

// ComposeLaunch returns the first start of a session just registered. It can be
// called again: each call writes the settings file anew and has a StartID of
// its own.
//
// The reasons of its error are instance-gone, session-not-registered and
// failed.
func ComposeLaunch(ctx context.Context, reg *Registration) (*Launch, error) {
	if err := ctx.Err(); err != nil {
		return nil, newError(err)
	}
	if reg == nil || reg.made == nil {
		return nil, newError(enginebase.Refuse(clidoc.ReasonSessionNotRegistered, "the registration isn't one RegisterSession returned in this process"))
	}
	l, err := composeLaunch(reg)
	if err != nil {
		return nil, newError(err)
	}
	return l, nil
}

func composeLaunch(reg *Registration) (*Launch, error) {
	p := reg.made
	rec, err := launchreg.RegisteredLaunch(p.root, p.path, reg.SessionID, p.dispatchID)
	if err != nil {
		return nil, err
	}
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		return nil, fmt.Errorf("niwa has no launch description for Claude Code")
	}
	env, _ := launchplan.ShapeEnv(p.env, p.shape)
	l, err := start{
		root: p.root, instance: p.path, dir: p.path, program: p.program, shell: p.shell,
		env: env, rec: rec, modeFrom: p.modeFrom, session: []string{sessionIDFlag, reg.SessionID}, message: p.task,
	}.compose(spec)
	if err != nil {
		return nil, err
	}
	launchreg.RemoveOldMarks(p.root, now())
	return l, nil
}

// start is what a launch is composed from, a first one or a later one.
type start struct {
	root           string
	instance, dir  string
	program, shell string
	env            []string // the caller's variables with niwa's in place
	rec            workspace.LaunchRecord
	modeFrom       string   // what set the record's permission mode
	session        []string // the arguments that name the session
	message        string
}

// compose writes the settings file, last, and returns the launch.
func (s start) compose(spec agentplan.LaunchSpec) (*Launch, error) {
	// A start whose marks can't be trusted could never be confirmed.
	if err := launchreg.CheckStarts(s.root); err != nil {
		return nil, err
	}
	startID, err := launchreg.NewStartID()
	if err != nil {
		return nil, err
	}
	l := &Launch{
		Dir:                s.dir,
		Program:            s.program,
		FirstMessage:       s.message,
		PermissionMode:     s.rec.PermissionMode,
		PermissionModeFrom: s.modeFrom,
		Model:              s.rec.Model,
		DispatchID:         s.rec.DispatchID,
		StartID:            startID,
		made:               &composed{root: s.root, dir: s.dir, sessionID: s.rec.SessionID, startID: startID},
	}
	if s.rec.Environment != nil {
		l.PluginDirs = slices.Clone(s.rec.Environment.PluginDirs)
	}
	plugins, ok := launchplan.PluginDirArgs(spec, l.PluginDirs)
	if !ok {
		return nil, fmt.Errorf("niwa has plugin folders to give Claude Code and no flag for them")
	}
	var dropped bool
	if l.Env, dropped = launchEnv(s.env, s.shell, l.StartID); dropped {
		l.Warnings = append(l.Warnings, simpleEnv+" is left out of the launch's variables: it turns off Claude Code's hooks, niwa's with them")
	}
	if l.Settings, err = launchreg.WriteLaunchSettings(s.instance, s.rec.Settings); err != nil {
		return nil, err
	}
	l.Args = slices.Clone(s.session)
	for _, a := range []struct{ flag, value string }{
		{spec.Flags.Model, l.Model},
		{spec.Flags.PermissionMode, l.PermissionMode},
		{spec.Flags.DisplayName, s.rec.SessionName},
		{spec.Flags.Settings, l.Settings},
	} {
		if a.value != "" {
			l.Args = append(l.Args, a.flag, a.value)
		}
	}
	l.Args = append(l.Args, plugins...)
	return l, nil
}

// sessionIDFlag gives a new session its id.
const sessionIDFlag = "--session-id"

// launchEnv is shaped, the caller's variables with niwa's, with those every
// launch sets itself, and whether it had to leave out CLAUDE_CODE_SIMPLE.
// NIWA_BIN is left out too: the instance's settings name the niwa to run, and an
// inherited one is another session's.
func launchEnv(shaped []string, personShell, startID string) (env []string, simple bool) {
	shell := false
	for _, kv := range shaped {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "SHELL", launchreg.StartIDEnv, workspace.NiwaBinEnv:
		case simpleEnv:
			simple = true
		case claudeShellEnv:
			shell = true
		default:
			env = append(env, kv)
		}
	}
	env = append(env, "SHELL="+personShell)
	if shell {
		env = append(env, claudeShellEnv+"="+personShell)
	}
	return append(env, launchreg.StartIDEnv+"="+startID), simple
}
