package niwa

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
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
	// PluginDirs are also in Args.
	PluginDirs []string
	// AcceptMessages says whether other sessions can message this one without
	// asking. It's false during the trial.
	AcceptMessages bool
	DispatchID     string
	// StartID is new at each compose and also in Env.
	StartID  string
	Warnings []string
}

const (
	// startIDEnv holds Launch.StartID. It's in no file.
	startIDEnv = "NIWA_START_ID"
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
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, fmt.Errorf("making the start's id: %w", err)
	}
	l := &Launch{
		Dir:            p.path,
		Program:        p.program,
		FirstMessage:   p.task,
		PermissionMode: rec.PermissionMode,
		Model:          rec.Model,
		DispatchID:     p.dispatchID,
		StartID:        hex.EncodeToString(id[:]),
	}
	if rec.Environment != nil {
		l.PluginDirs = slices.Clone(rec.Environment.PluginDirs)
	}
	plugins, ok := launchplan.PluginDirArgs(spec, l.PluginDirs)
	if !ok {
		return nil, fmt.Errorf("niwa has plugin folders to give Claude Code and no flag for them")
	}
	if l.Settings, err = launchreg.WriteLaunchSettings(p.path, rec.Settings); err != nil {
		return nil, err
	}
	for _, a := range []struct{ flag, value string }{
		{sessionIDFlag, reg.SessionID},
		{spec.Flags.Model, l.Model},
		{spec.Flags.PermissionMode, l.PermissionMode},
		{spec.Flags.DisplayName, rec.SessionName},
		{spec.Flags.Settings, l.Settings},
	} {
		if a.value != "" {
			l.Args = append(l.Args, a.flag, a.value)
		}
	}
	l.Args = append(l.Args, plugins...)

	var dropped bool
	if l.Env, dropped = p.launchEnv(l.StartID); dropped {
		l.Warnings = append(l.Warnings, simpleEnv+" is left out of the launch's variables: it turns off Claude Code's hooks, niwa's with them")
	}
	return l, nil
}

// sessionIDFlag gives a new session its id.
const sessionIDFlag = "--session-id"

// launchEnv is the caller's variables with niwa's changes, and whether it had
// to leave out CLAUDE_CODE_SIMPLE. NIWA_BIN is left out too: the instance's
// settings name the niwa to run, and an inherited one is another session's.
func (p *prepared) launchEnv(startID string) (env []string, simple bool) {
	shaped, _ := launchplan.ShapeEnv(p.env, p.shape)
	shell := false
	for _, kv := range shaped {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "SHELL", startIDEnv, workspace.NiwaBinEnv:
		case simpleEnv:
			simple = true
		case claudeShellEnv:
			shell = true
		default:
			env = append(env, kv)
		}
	}
	env = append(env, "SHELL="+p.shell)
	if shell {
		env = append(env, claudeShellEnv+"="+p.shell)
	}
	return append(env, startIDEnv+"="+startID), simple
}
