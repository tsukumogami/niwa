package niwa

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Launch is how to start a session: run Program in Dir with Args and Env, then
// send FirstMessage when it isn't empty. It holds the person's variables and the
// task. Printing it with fmt, logging it with log/slog, and encoding it as JSON,
// XML or gob leave both out, as they do for PrepareOptions and with the same
// exceptions. They show Args.
//
// It's for one start. When that fails, compose again for the next one. Starting a
// session again once it has run isn't covered yet. ConfirmHooks takes the pointer
// ComposeLaunch returned, or a copy of the struct made in this process.
//
// Pass Env to the process as it is. A process started without one gets the
// calling program's own variables, which aren't the session's.
type Launch struct {
	// Dir is the folder to start in and Program Claude Code, both absolute
	// paths.
	Dir, Program string
	// Args holds no "--" and no prompt, so the program can add the flags that
	// choose how it talks to Claude Code. Put no secret in one.
	Args []string
	// Env is the whole environment, as KEY=VALUE.
	Env []string
	// FirstMessage is the task, byte for byte. It's in no argument.
	FirstMessage string
	// Settings is the path of the settings file, also in Args. The next
	// ComposeLaunch for the session writes that file anew.
	Settings string
	// PermissionMode is also in Args. Empty: Claude Code's own default.
	PermissionMode string
	// PermissionModeFrom is what set PermissionMode: request, machine, workspace
	// or dispatcher, as in PreparedInstance. It's empty when nothing did. A later
	// release may add a value, so show one you don't know as it is.
	PermissionModeFrom string
	// Model is also in Args. Empty: Claude Code's own default.
	Model string
	// PluginDirs are also in Args.
	PluginDirs []string
	// DispatchID is the registration's.
	DispatchID string
	// StartID names this one start. It is new at each call, and in Env as
	// NIWA_START_ID.
	StartID string
	// Warnings are what this launch does without that a niwa dispatch's could
	// have, and, when PermissionModeFrom is dispatcher, why the mode isn't the
	// one the settings give. No variable's value is in one.
	Warnings []string

	// composed is what ConfirmHooks needs. It stays the last field: String cuts it
	// off the end of what it prints.
	composed *composed
}

// launching is a launch as far as PrepareInstance could work it out. All of it
// is of the time the instance was made, so each ComposeLaunch gives the same
// launch.
type launching struct {
	program, shell string
	env            []string
	task           string

	shape        launchplan.EnvShape        // with no Lineage
	attributes   launchplan.AttributeInputs // with no HostName
	inherited    string                     // the attributes in the person's settings file
	inheritedErr error                      // why they can't be carried
	mcpServers   []string                   // to approve
	record       workspace.LaunchRecord     // with no ids, Settings or Env
	modeFrom     string
	warnings     []string
}

// ComposeLaunch works out how to start a registered session and writes the
// records niwa keeps of a launch: the session's authority record, its lineage
// entry, its launch record, and a settings file in the instance. reg is what
// RegisterSession returned, in this process, for an instance prepared with
// PrepareOptions.Shell. It starts nothing.
//
// Calling it again for the same session succeeds, with another StartID and
// otherwise the same launch. It leaves the records as they are, an authority
// record changed since included, and writes the settings file anew.
//
// A call that fails takes back what it wrote and nothing an earlier call wrote.
// The session stays held, so the program can compose again or end the hold. What
// a call wrote whose process was killed stays, and the session is held then too.
//
// An instance has one launched session: once a call wrote its records, the instance
// takes no other, whether or not that session was ever started. The first call
// removes the session mappings of sessions that were registered there and never
// launched.
//
// It takes the instance's lock and doesn't wait for it: ErrLockHeld matches the
// error, and the call can be made again. ErrLockUnsupported matches it on a
// platform without locks. Any other error is an *Error. The reasons are
// session-not-registered (reg isn't one RegisterSession returned in this
// process), shell-missing (the instance was prepared without a shell; end the
// hold and prepare one with it), hold-ended (the session's hold in this instance
// has ended), instance-gone (it isn't there, or another instance is at its path),
// instance-removing (its removal has begun), instance-used (another session was
// launched in it), hold-unreadable and failed, which it also gives when a record
// that says which session was launched can't be read.
//
// Compose once for each start, and confirm it with ConfirmHooks. A call also
// removes the reports niwa's start hooks left in the workspace more than an hour
// ago.
//
// Once ctx has ended nothing is written; after the first write the call runs to
// its end. Several goroutines may call it at once.
func ComposeLaunch(ctx context.Context, reg *Registration) (*Launch, error) {
	if reg == nil || reg.of == nil {
		return nil, newError(enginebase.Refuse(clidoc.ReasonSessionNotRegistered, "the registration isn't one RegisterSession returned in this process"))
	}
	m := reg.of.made
	if m.launch.shell == "" {
		return nil, newError(enginebase.Refuse(clidoc.ReasonShellMissing, "the instance was prepared without PrepareOptions.Shell; end the hold and prepare an instance with it"))
	}
	l, c, err := m.compose(reg.of)
	if err != nil {
		return nil, newError(err)
	}
	if err := launchreg.Compose(ctx, c); err != nil {
		return nil, lockError(err)
	}
	return l, nil
}

// registered is a registration's part no field shows. Nothing changes it later,
// so the copies of a Registration share one.
type registered struct {
	made               *made
	sessionID, program string // the holder's program
}

// sessionIDFlag gives a new session its id.
const sessionIDFlag = "--session-id"

// compose works out the launch and what is to be recorded of it.
func (m *made) compose(reg *registered) (*Launch, launchreg.Composing, error) {
	none := launchreg.Composing{}
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		return nil, none, errors.New("niwa has no launch description for Claude Code")
	}
	startID, err := launchreg.NewStartID()
	if err != nil {
		return nil, none, err
	}
	p := m.launch
	l := &Launch{
		Dir:                m.path,
		Program:            p.program,
		FirstMessage:       p.task,
		Settings:           launchreg.SettingsPath(m.path),
		PermissionMode:     p.record.PermissionMode,
		PermissionModeFrom: p.modeFrom,
		Model:              p.record.Model,
		DispatchID:         m.dispatchID,
		StartID:            startID,
		Warnings:           slices.Clone(p.warnings),
	}
	l.composed = &composed{made: m, sessionID: reg.sessionID, startID: startID, settings: l.Settings}
	warn := func(s string) { l.Warnings = append(l.Warnings, s) }
	if p.record.Environment != nil {
		l.PluginDirs = slices.Clone(p.record.Environment.PluginDirs)
	}
	plugins, ok := launchplan.PluginDirArgs(spec, l.PluginDirs)
	if !ok {
		return nil, none, errors.New("niwa has plugin folders to give Claude Code and no flag for them")
	}

	inEnv, inFiles := p.shape, p.shape
	if inEnv.Lineage, inFiles.Lineage, err = p.composeAttributes(reg.program, warn); err != nil {
		warn(err.Error())
	}
	shaped, _ := launchplan.ShapeEnv(p.env, inEnv)
	var hooksOff []string
	l.Env, hooksOff = startEnv(shaped, p.shell, startID)
	for _, name := range hooksOff {
		why := ": it turns off Claude Code's hooks, niwa's with them"
		if name == safeModeEnv {
			why = ", so the session doesn't run in safe mode, which turns off Claude Code's hooks, niwa's with them"
		}
		warn(name + " is left out of the launch's variables" + why)
	}

	// The settings file and the launch record are files, so they're made from
	// niwa's own values and the person's settings. The caller's variables are in
	// Env alone.
	settings := map[string]any{
		launchplan.HooksKey: map[string]any{
			launchplan.ResumedHookEvent: launchplan.NamedStartHook(workspace.HookNiwaLink(m.root, m.name())),
		},
	}
	launchplan.ApplyEnv(spec, settings, nil, inFiles)
	if len(p.mcpServers) > 0 {
		settings[config.EnabledMcpjsonServersKey] = launchplan.MCPApprovalList{Names: p.mcpServers}
	}
	record := p.record
	record.Settings, _ = launchplan.RenderSettings(settings)
	record.Env = launchplan.EnvValues(nil, inFiles)

	l.Args = []string{sessionIDFlag, reg.sessionID}
	for _, a := range []struct{ flag, value string }{
		{spec.Flags.Model, l.Model},
		{spec.Flags.PermissionMode, l.PermissionMode},
		{spec.Flags.DisplayName, record.SessionName},
		{spec.Flags.Settings, l.Settings},
	} {
		if a.value != "" {
			l.Args = append(l.Args, a.flag, a.value)
		}
	}
	l.Args = append(l.Args, plugins...)
	return l, launchreg.Composing{
		Root:       m.root,
		Instance:   m.path,
		SessionID:  reg.sessionID,
		DispatchID: m.dispatchID,
		MCPServers: p.mcpServers,
		Launch:     record,
	}, nil
}

// composeAttributes gives the telemetry attributes for the launch's variables
// and for its files. With an error both are empty, and the session keeps the
// attributes it would have had without niwa.
func (p *launching) composeAttributes(host string, warn func(string)) (inEnv, inFiles string, err error) {
	if p.inheritedErr != nil {
		return "", "", p.inheritedErr
	}
	in := p.attributes
	in.HostName = host
	var said bytes.Buffer
	own := launchplan.AttributeEntries(in, &said)
	for _, line := range saidByDispatch(&said) {
		warn(line)
	}
	inEnv, inFiles, dropped, err := launchplan.ProgramAttributes(p.inherited, variable(p.env, launchplan.ResourceAttributes), own)
	if dropped {
		warn(launchplan.ResourceAttributes + " in Env isn't carried in full: the one in Claude Code's user settings file takes its place, as it does without niwa")
	}
	return inEnv, inFiles, err
}

// saidByDispatch is the warnings a function shared with niwa dispatch wrote,
// without the command's name.
func saidByDispatch(said *bytes.Buffer) []string {
	var lines []string
	for line := range strings.Lines(said.String()) {
		lines = append(lines, strings.TrimPrefix(strings.TrimSpace(line), "niwa dispatch: "))
	}
	return lines
}

// variable is the value of name in env, or empty. The last entry counts, as it
// does for a process started with env.
func variable(env []string, name string) string {
	value := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value = v
		}
	}
	return value
}

const (
	// simpleEnv and safeModeEnv each turn Claude Code's hooks off, and niwa's with
	// them.
	simpleEnv   = "CLAUDE_CODE_SIMPLE"
	safeModeEnv = "CLAUDE_CODE_SAFE_MODE"
	// claudeShellEnv is the shell Claude Code prefers over SHELL.
	claudeShellEnv = "CLAUDE_CODE_SHELL"
)

// startEnv is shaped, the caller's variables with niwa's, with those every
// composed launch sets, and the names of those it had to leave out because they
// turn Claude Code's hooks off. An inherited NIWA_BIN is left out too: the
// instance's settings name the niwa to run, and that one is another session's.
func startEnv(shaped []string, shell, startID string) (env, hooksOff []string) {
	ownShell := false
	for _, kv := range shaped {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "SHELL", workspace.NiwaBinEnv:
		case simpleEnv, safeModeEnv:
			if !slices.Contains(hooksOff, name) {
				hooksOff = append(hooksOff, name)
			}
		case claudeShellEnv:
			ownShell = true
		default:
			env = append(env, kv)
		}
	}
	env = append(env, "SHELL="+shell)
	if ownShell {
		env = append(env, claudeShellEnv+"="+shell)
	}
	return append(env, config.StartIDEnv+"="+startID), hooksOff
}

// planLaunch works out the launch of the instance's session, once settle has
// checked the instance. What it has to say about the launch is for
// ComposeLaunch.
func planLaunch(i *PreparedInstance, opts PrepareOptions, of workedOut) *launching {
	p := &launching{
		program:  of.program,
		shell:    opts.Shell,
		env:      of.env,
		task:     opts.Request.Task,
		modeFrom: i.PermissionModeFrom,
	}
	warn := func(s string) { p.warnings = append(p.warnings, s) }
	if of.narrowed != "" {
		warn(of.narrowed)
	}
	if on := of.global.Global.AcceptSessionMessagesOnDispatch; on != nil && *on {
		warn("the machine's accept_session_messages_on_dispatch isn't applied: a program's session can't accept other sessions' messages yet")
	}
	kept, dropped := launchplan.FilterMCPServerNames(of.state.ApprovedMCPServers)
	for _, name := range dropped {
		warn("MCP server " + launchplan.QuoteDroppedName(name) + " left out of the launch approval: " + launchplan.DroppedNameReason(name))
	}
	p.mcpServers = kept

	brief := ""
	if p.task != "" {
		brief = launchplan.BriefDigest([]byte(p.task))
	}
	p.attributes = launchplan.AttributeInputs{
		DispatchID:     of.dispatchID,
		Slug:           launchplan.AttributeSlug(of.slug),
		BriefID:        brief,
		Workspace:      of.workspace.Workspace.Name,
		AuthorityLevel: launchreg.StrictRecord(of.dispatchID, nil).Level.String(),
		AuthorityGrant: "none",
	}
	p.inherited, p.inheritedErr = launchplan.UserSettingsAttributes(of.spec, variable(p.env, "HOME"), func(name string) string { return variable(p.env, name) })

	name := of.workspace.Workspace.Name
	if name != "" && !launchplan.ValidDispatchIdentity(name) {
		warn(config.WorkspaceEnv + " left out: the workspace name doesn't fit its alphabet")
		name = ""
	}
	p.shape = launchplan.EnvShape{
		KotoDispatcher:  true, // no dispatching session, so inherited names only go
		Passthrough:     of.workspace.Session.DispatchEnv.Passthrough,
		Unset:           of.workspace.Session.DispatchEnv.Unset,
		ReapKey:         of.dispatchID,
		DispatchID:      of.dispatchID,
		Workspace:       name,
		Mode:            config.DispatchModeAuto,
		SessionStateDir: workspace.SessionStateDir(of.root),
		CallerKey:       of.callerKey,
		// WakeWatcherOn stays empty: niwa has no way to wake a session a
		// program holds.
	}
	p.record = workspace.LaunchRecord{
		Agent:          string(agent.AgentClaude),
		PermissionMode: i.PermissionMode,
		SessionName:    of.sessionName,
		Model:          of.model,
		DispatchMode:   config.DispatchModeAuto,
	}
	if len(of.plugins) > 0 {
		p.record.Environment = &workspace.LaunchEnvironment{PluginDirs: of.plugins}
	}
	return p
}

// workedOut is what PrepareInstance found and made on the way that the launch
// depends on.
type workedOut struct {
	spec                  agentplan.LaunchSpec
	root                  string
	env                   []string
	program, model        string
	slug, sessionName     string
	dispatchID, callerKey string
	workspace             *config.WorkspaceConfig
	global                *config.GlobalConfig
	state                 *workspace.InstanceState
	plugins               []string
	narrowed              string // why the mode isn't the settings', empty when it is
}
