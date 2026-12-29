package niwa

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/tomlread"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// PrepareOptions says where PrepareInstance creates an instance and what the
// session in it is for. It holds the person's variables and the task. Printing
// it with fmt, logging it with log/slog, and encoding it as JSON, XML or gob
// leave both out, by value, by pointer and in an exported field of another
// struct. An encoder for another format does too when it uses MarshalText.
//
// Three things still show them: fmt's %p, fmt printing another struct that
// holds a PrepareOptions in an unexported field, and a package that reads
// fields by reflection and looks for no such method.
//
// What the call returns doesn't show the task either. Error messages and
// warnings hold no value of an address or credential variable, and no other
// value from Env except a folder in a path the message has to name.
//
// niwa does that by putting the variable's name where it recognises such a
// value, and it doesn't recognise every one. A value under six characters, a
// number or a common word can stay. The other way round, any text that equals a
// part of such a value can be replaced, a repository's owner or name included.
//
// So what was encoded can't be decoded into the same request. From JSON it comes
// back with no task and no variables, and no error says so. What was written as
// XML or gob isn't for decoding at all.
type PrepareOptions struct {
	// WorkspaceRoot is the workspace's root folder, an absolute path.
	WorkspaceRoot string
	// NiwaPath is the niwa the instance's hooks run, an absolute path.
	NiwaPath string
	// Env is the environment the session will have, as KEY=VALUE. Each
	// variable has to equal the calling process's, which is what git and a
	// setup script get. HOME, XDG_CONFIG_HOME, XDG_STATE_HOME and
	// CLAUDE_CONFIG_DIR also can't be left out when the calling process has
	// them. claude is looked for on its PATH.
	Env []string
	// Shell is the person's shell, an absolute path. The session's commands run
	// in it. PrepareInstance makes an instance without it, and ComposeLaunch
	// refuses that instance's session.
	Shell string
	// Request is what the session is for.
	Request LaunchRequest
}

// LaunchRequest is what a session is asked for. It holds the task, which it
// leaves out where PrepareOptions leaves it out, and shows it where
// PrepareOptions does.
type LaunchRequest struct {
	// Task is the session's first message. It may be empty. No call writes it
	// anywhere: ComposeLaunch gives it back, and a digest of it as an attribute
	// of the session's telemetry.
	Task string
	// Name becomes part of the instance's name. It may be empty.
	Name string
	// Model is a model's name or one of niwa's model categories. Empty: the
	// machine's setting, else Claude Code's own default. PrepareInstance checks
	// it, and ComposeLaunch gives the model a category or the machine's setting
	// stands for.
	Model string
	// PermissionMode is as strict as or stricter than the mode the machine and
	// the workspace settle on, and within the mode of the dispatch whose instance
	// the program runs in, if any. Empty: the loosest mode those allow.
	PermissionMode string
	// NoProfile says that the session does without the workspace's default
	// dispatch profile. No program's session gets the profile, and without
	// NoProfile a warning says so.
	NoProfile bool
	// Authority is refused when it isn't empty.
	Authority AuthorityRequest
}

// AuthorityRequest asks for a level or grants. No program can have either yet.
type AuthorityRequest struct {
	Level  string
	Grants []string
}

// PreparedInstance is an instance created for a session that isn't there yet.
type PreparedInstance struct {
	// Path is the instance's folder and Name its name.
	Path, Name string
	// PermissionMode is the mode to start the session with. When nothing sets
	// one it is empty: pass no mode, and Claude Code takes its own settings'
	// default.
	PermissionMode string
	// PermissionModeFrom is what set PermissionMode: request, machine,
	// workspace, or dispatcher when the program runs in a dispatch's instance
	// and that dispatch's mode changed this one; a warning then says
	// why. It's empty when nothing did. With it a program can tell the person
	// where to change the mode. A later release may add a value, so show one you
	// don't know as it is.
	PermissionModeFrom string
	// Warnings are what the matching command would print to standard error, and
	// what only this call has to say. A long name in one can be cut or taken for
	// a secret; Path and Name have the instance's exactly.
	Warnings []string
	// StepFailures are the steps that failed and didn't fail the call, such as
	// a repository's setup script.
	StepFailures []*StepError

	// made is what later calls need and no field shows. It is nil in a
	// value PrepareInstance didn't return.
	made *made
}

// made is an instance as PrepareInstance made it. Nothing changes it later, so
// the copies of a PreparedInstance share one.
type made struct {
	root, path string // canonical
	dispatchID string
	callerKey  string // a secret of the session's
	launch     *launching
}

// name is the instance's name, which its folder has.
func (m *made) name() string { return filepath.Base(m.path) }

// folderVariables move the folders niwa and Claude Code keep their records in.
// niwa finds its records through the process's own, so setting one on one side
// only would write a session's records where no later command looks.
var folderVariables = []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "CLAUDE_CONFIG_DIR"}

// PrepareInstance creates an instance for a session the program will start.
// An instance in which no session is recorded is removed by a later niwa
// command, after the wait niwa dispatch's instances have. The wait begins when
// PrepareInstance returns.
//
// The reasons of its error are request-invalid, authority-unsupported,
// environment-mismatch (a *VariableError), niwa-path-missing,
// niwa-path-invalid, github-api-url-invalid, claude-not-found,
// inside-agent-session, folder-missing, not-workspace-root, mid-refresh,
// config-unreadable, config-syntax, config-invalid, global-config-unreadable,
// global-config-invalid, disk-floor (a *LowDiskError),
// permission-mode-unsupported and permission-mode-too-loose (a
// *PermissionModeError) and failed (a *StepError when a child process failed).
//
// The call is the person's unless an agent's session is found behind the
// program, as a niwa dispatch is, and inside-agent-session refuses it there.
//
// Every one but failed is given before anything is created, except that the
// create can refresh the workspace's configuration, or read a value from a
// secret store, and bring a permission mode the request may not have. A call
// that fails, or whose ctx ends, removes the instance it made. Its message
// names a folder or a link niwa couldn't remove, and a folder niwa's removal
// rule kept with its link. A setup script that runs when ctx ends is let finish,
// and no further one starts.
func PrepareInstance(ctx context.Context, opts PrepareOptions) (*PreparedInstance, error) {
	// Before anything else, so that no child runs without it.
	ctx = childoutput.Apart(ctx)
	env := slices.Concat(os.Environ(), opts.Env)
	created, err := create(ctx, opts)
	// Now that it's known what the call left.
	left := leftIn(err)
	folders := slices.Concat(opts.folders(env), left)
	for _, e := range errorsOf[*throughFolder](err) {
		folders = append(folders, e.folder)
	}
	text := cleanFor(env, folders, left)
	if err != nil {
		return nil, prepareError(ctx, text, err)
	}
	inst := &created.PreparedInstance
	if inst.made != nil { // only a test's stand-in has none
		for i, w := range inst.made.launch.warnings {
			inst.made.launch.warnings[i] = text(w)
		}
	}
	for _, w := range created.warnings {
		inst.Warnings = append(inst.Warnings, text(w))
	}
	for _, f := range created.failures {
		inst.StepFailures = append(inst.StepFailures, newStepError(text, f))
	}
	return inst, nil
}

// folders is the folders and files a call with these options and the variables
// of env works in, as far as they're there.
func (o PrepareOptions) folders(env []string) []string {
	all := []string{onDisk(o.WorkspaceRoot), onDisk(o.NiwaPath)}
	for _, kv := range env {
		if name, value, _ := strings.Cut(kv, "="); slices.Contains(folderVariables, name) {
			all = append(all, onDisk(value))
		}
	}
	return all
}

// onDisk is path when something is there, or the nearest folder above it that
// is. The rest of such a path can be anything, such as a command's arguments with
// a secret in them.
func onDisk(path string) string {
	if path == "" {
		return ""
	}
	if _, err := os.Lstat(path); err == nil {
		return path
	}
	for at := path; at != filepath.Dir(at); {
		at = filepath.Dir(at)
		if info, err := os.Stat(at); err == nil && info.IsDir() {
			return at
		}
	}
	return ""
}

// unnamed is what a refusal calls the path of an option where nothing is there:
// by the option's name and the folder it would be in, and not by its text.
func unnamed(option, path string) string {
	if above := onDisk(path); filepath.IsAbs(path) && above != "" && above != "/" {
		return fmt.Sprintf("%s (below %s)", option, strconv.Quote(above))
	}
	return option
}

// create is prepareInstance. A test replaces it.
var create = prepareInstance

// uncleaned is an instance whose warnings and failed steps can still show a
// variable's value. Its PreparedInstance has none of them.
type uncleaned struct {
	PreparedInstance
	warnings []string
	failures []*childoutput.Failure
}

func prepareInstance(ctx context.Context, opts PrepareOptions) (*uncleaned, error) {
	var warnings []string
	warn := func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	}
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		return nil, errors.New("niwa has no launch description for Claude Code")
	}
	req := opts.Request
	if req.Authority.Level != "" || len(req.Authority.Grants) > 0 {
		return nil, enginebase.Refuse(clidoc.ReasonAuthorityUnsupported, "a program's session can't have a level or a grant; leave Request.Authority empty")
	}
	model, ok := usableModel(spec, req.Model, warn)
	if !ok {
		return nil, invalid("Request.Model isn't a model's name")
	}
	if err := checkShell(opts.Shell); err != nil {
		return nil, err
	}
	env := slices.Clone(opts.Env)
	if err := checkEnv(env, spec); err != nil {
		return nil, err
	}
	if err := checkNiwaPath(opts.NiwaPath); err != nil {
		return nil, err
	}
	// The create builds the client the person's token goes out with.
	if err := githubclient.Check(); err != nil {
		return nil, enginebase.Refuse(clidoc.ReasonGitHubAPIURLInvalid, "%v", err)
	}
	program, err := findProgram(spec.Binary, env)
	if err != nil {
		return nil, err
	}
	if err := refuseInsideAgent("an instance is prepared"); err != nil {
		return nil, err
	}
	root, cfg, err := openWorkspace(opts.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	gc, err := enginebase.LoadRegistry()
	if err != nil {
		return nil, err
	}
	if req.Model == "" {
		if model, ok = usableModel(spec, gc.Global.DispatchModel, warn); !ok {
			return nil, enginebase.Refuse(clidoc.ReasonGlobalConfigInvalid, "niwa's global config: dispatch_model isn't a model's name")
		}
	}
	if name := cfg.Session.DefaultDispatchProfile; name != "" && !req.NoProfile {
		warn("the workspace's default dispatch profile %q isn't applied: a program's session can't use a profile yet", name)
	}

	readings := admission.Read(gc, root)
	if v, short := admission.FirstShort(readings); short {
		return nil, &LowDiskError{Path: v.At, AvailableBytes: v.AvailableBytes, NeededBytes: uint64(v.FloorGiB) << 30}
	}
	for _, v := range readings {
		if v.Err != nil {
			warn("%s", strings.TrimPrefix(admission.SkipLine(v), "niwa: "))
		}
	}
	posture, err := provision.DeclaredPosture(ctx, root, cfg, gc)
	if err != nil {
		return nil, fmt.Errorf("reading the workspace's permissions setting: %w", err)
	}
	// Read once, so that the create doesn't change what the launch is held to.
	limit, err := programLimit(warn)
	if err != nil {
		return nil, err
	}
	if _, err := sessionMode(req.PermissionMode, gc, posture, spec, limit); err != nil {
		return nil, err
	}

	token, err := provision.NewToken()
	if err != nil {
		return nil, fmt.Errorf("generating the instance's name: %w", err)
	}
	dispatchID, err := launchreg.NewDispatchID(rand.Reader)
	if err != nil {
		return nil, err
	}
	callerKey, err := launchreg.NewCallerKey()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slug := provision.Slug(req.Name)
	// The undo runs whole when ctx has ended.
	keep := func(instanceRoot string) string {
		return keptByRule(context.WithoutCancel(ctx), root, instanceRoot)
	}
	res, err := provision.Instance(workspace.WithDisposableGit(ctx), provision.Options{
		WorkspaceRoot: root,
		Dir:           root,
		// The name niwa dispatch would give it, by which a removal pass knows
		// an instance that may be left over.
		InstanceName: func(configName string) (string, bool, error) {
			return configName + "+" + provision.InstancePrefix(slug, token), false, nil
		},
		TakeLock: true,
		Collect:  true,
		Create: workspace.CreateOptions{
			NiwaPath:        opts.NiwaPath,
			PendingMarker:   launchreg.WritePending,
			RemoveOnFailure: true,
			KeepOnFailure:   keep,
			RecordAsWritten: true,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("creating the instance: %w", err)
	}
	inst := &uncleaned{PreparedInstance: PreparedInstance{Path: res.Path, Name: res.Name}}
	state, plugins, narrowed, err := inst.settle(req, gc, spec, limit, warn)
	if err != nil {
		return nil, inst.remove(root, keep, err)
	}
	// Last, so that a call that was given up leaves no instance.
	if err := ctx.Err(); err != nil {
		return nil, inst.remove(root, keep, err)
	}
	for _, w := range res.Warnings {
		warn("%s", w)
	}
	for _, text := range []string{keyreport.RenderText(res.Keys), res.Notices.RenderText()} {
		if text = strings.TrimSpace(text); text != "" {
			warn("%s", strings.TrimPrefix(text, "niwa: "))
		}
	}
	inst.warnings, inst.failures = warnings, res.StepFailures
	inst.made = &made{root: root, path: workspace.CanonicalPath(res.Path), dispatchID: dispatchID, callerKey: callerKey}
	inst.made.launch = planLaunch(&inst.PreparedInstance, opts, workedOut{
		spec: spec, root: root, env: env, program: program, model: model,
		slug: slug, sessionName: provision.SessionName(slug, token),
		dispatchID: dispatchID, callerKey: callerKey,
		workspace: cfg, global: gc, state: state, plugins: plugins, narrowed: narrowed,
	})
	return inst, nil
}

// usableModel is the model asked for as Claude Code names it, or empty for none,
// and whether a session can be recorded with it. A resume checks the recorded
// model, so one it would refuse can't be started.
func usableModel(spec agentplan.LaunchSpec, asked string, warn func(string, ...any)) (model string, ok bool) {
	model, unknown := launchplan.ResolveModel(spec, asked)
	if model == "" {
		return "", true
	}
	if !launchplan.ValidRecordModel(model) {
		return "", false
	}
	if unknown != "" {
		warn("%s", unknown)
	}
	return model, true
}

// sessionMode is the permission mode a session gets on this machine, in a
// workspace whose permissions setting is posture, and what set it. limit is the
// dispatch the program runs under.
func sessionMode(requested string, gc *config.GlobalConfig, posture string, spec agentplan.LaunchSpec, limit launchplan.ProgramLimit) (launchplan.ProgramMode, error) {
	host, err := gc.DispatchPermissionMode()
	if err != nil {
		return launchplan.ProgramMode{}, enginebase.Refuse(clidoc.ReasonGlobalConfigInvalid, "niwa's global config: %v", err)
	}
	return launchplan.ProgramPermissionMode(requested, host, posture, spec.Flags, limit)
}

// refuseInsideAgent refuses a program an agent's session is found behind, by
// the rule niwa dispatch takes its caller by (callerplace.WhoseAct): the session
// it started could have a looser mode than the agent has, and the hold it ended
// could be of a session that isn't the agent's to touch. Any other program's
// call is the person's, with or without a terminal, and also where niwa couldn't
// read a process above it. what says what is done only outside an agent's
// session. The error holds a variable's name and never a value.
func refuseInsideAgent(what string) error {
	act := callerplace.WhoseAct(callerplace.FindWithoutKeyLookup())
	if act.IsPerson() {
		return nil
	}
	sign := act.Evidence
	if sign == callerplace.EvidenceUnmatchedKey {
		// No workspace was asked whose key it is.
		sign = config.CallerKeyEnv + " is set"
	}
	return enginebase.Refuse(clidoc.ReasonInsideAgentSession, "this program runs in an agent's session (%s); %s only outside an agent's session", sign, what)
}

// settle checks the instance as it was created and sets its permission mode. It
// warns of one that limit changes, or could have with more on record. It returns
// the instance's state, the plugin folders its session is to be given, and the
// warning about a mode that limit changed, empty for none.
func (i *PreparedInstance) settle(req LaunchRequest, gc *config.GlobalConfig, spec agentplan.LaunchSpec, limit launchplan.ProgramLimit, warn func(string, ...any)) (state *workspace.InstanceState, plugins []string, narrowed string, err error) {
	state, err = workspace.LoadState(i.Path)
	if err != nil {
		return nil, nil, "", fmt.Errorf("reading the instance's state: %w", err)
	}
	// The create may have refreshed the workspace's configuration or read a
	// secret store, and the state holds what it was made with.
	mode, err := sessionMode(req.PermissionMode, gc, state.ClaudePermissions, spec, limit)
	if err != nil {
		return nil, nil, "", err
	}
	i.PermissionMode, i.PermissionModeFrom = mode.Mode, mode.From
	if mode.Narrowed != "" {
		narrowed = mode.Narrowed + ". This goes for every session the program prepares while its working folder is in that instance; started from a folder outside the instance, it isn't held so"
		warn("%s", narrowed)
	} else {
		warnUnsure(limit, warn)
	}
	if !state.LeaveUserConfig {
		return state, nil, narrowed, nil
	}
	// The session will have to be given its plugins, so each has to be there.
	repos := make(map[string]bool, len(state.Repos))
	for name := range state.Repos {
		repos[name] = true
	}
	merged, err := launchplan.MergeDeclaredPlugins(nil, i.Path, repos)
	if err != nil {
		// The message is one a command prints as it is.
		return nil, nil, "", errors.New(strings.TrimPrefix(err.Error(), "niwa: error: "))
	}
	if merged != nil {
		plugins = merged.PluginDirs
	}
	return state, plugins, narrowed, nil
}

// remove takes back an instance nobody was given, and returns why with what
// stayed. A setup script can have left work in it, so keep, the removal rule, is
// asked first.
func (i *PreparedInstance) remove(root string, keep func(string) string, why error) error {
	release, err := provision.TakeLock(i.Path, "create")
	if err != nil {
		return workspace.InstanceStayed(root, i.Path, workspace.LeftoverError{Remove: err}, why)
	}
	defer release()
	return workspace.TakeBackInstance(root, i.Path, true, keep, func() error {
		// With no reporter a destroy prints.
		return workspace.DestroyInstance(root, i.Path, workspace.WithDestroyReporter(workspace.NewCollectingReporter()))
	}, why)
}

// keptByRule is why the removal rule keeps the instance at path, or empty when
// it lets it go. A rule that can't be asked keeps it. What a check found isn't
// said: it can hold what git or gh printed.
func keptByRule(ctx context.Context, root, path string) string {
	jobsRoot := func() (string, error) { return removal.ResolveJobsRoot(os.LookupEnv, enginebase.HomeDir()) }
	verdict, unasked := removalpass.JudgeByRule(ctx, root, removalpass.RollbackUnit{
		InstancePath: path,
		Liveness:     removal.LivenessGone, LivenessReason: "no session was started in it",
		JustCreated: true,
	}, jobsRoot, io.Discard)
	if unasked != "" {
		return unasked
	}
	if verdict.Kind != removal.Reap {
		first, _ := verdict.First()
		return fmt.Sprintf("the removal rule's %s check keeps it", first.Name)
	}
	if _, err := removalpass.RecordLeftoversLetGo(root, path, verdict.LetGo); err != nil {
		return err.Error()
	}
	return ""
}

func invalid(format string, args ...any) error {
	return enginebase.Refuse(clidoc.ReasonRequestInvalid, format, args...)
}

// checkShell refuses a shell no session can be started with. None is fine here.
func checkShell(shell string) error {
	if shell != "" && (!filepath.IsAbs(shell) || strings.ContainsFunc(shell, unicode.IsControl)) {
		return invalid("Shell isn't an absolute path, or holds a control character")
	}
	return nil
}

// checkEnv refuses variables niwa can't use or that differ from this
// process's, which git, setup scripts and niwa's own reads still see. A value
// is in no message.
func checkEnv(env []string, spec agentplan.LaunchSpec) error {
	has := map[string]bool{}
	for i, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" || strings.ContainsRune(kv, 0) {
			return invalid("entry %d of Env isn't a name, an equals sign and a value", i)
		}
		own, set := os.LookupEnv(name)
		if !set && !slices.Contains(folderVariables, name) {
			return &VariableError{Entry: i}
		}
		if !set || own != value {
			return &VariableError{Name: name, Entry: i}
		}
		has[name] = true
	}
	for _, name := range folderVariables {
		if _, set := os.LookupEnv(name); set && !has[name] {
			return &VariableError{Name: name, Entry: -1}
		}
	}
	// These hold what niwa keeps on this machine. One that isn't absolute names
	// another folder for each command that reads it, and would be in every
	// message that names a file below it.
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME"} {
		if dir := os.Getenv(name); dir != "" && !filepath.IsAbs(dir) {
			return invalid("Env can't be used: %s is set to a path that isn't absolute, so no later command could find what niwa keeps", name)
		}
	}
	// No later command could find the session's records.
	if why := removal.StoreRootUnresolved(spec.Records, enginebase.HomeDir(), os.Getenv); why != "" {
		return invalid("Env can't be used: %s", why)
	}
	return nil
}

// unsafeInHooks reports a character that niwa won't put in, or behind, a
// hook's command.
func unsafeInHooks(path string) bool {
	return strings.ContainsFunc(path, func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune("'\"`", r) })
}

// checkNiwaPath checks the niwa the hooks will run, as it was given and as it
// resolves.
func checkNiwaPath(path string) error {
	if path == "" {
		return enginebase.Refuse(clidoc.ReasonNiwaPathMissing, "NiwaPath is empty: name the niwa the instance's hooks run")
	}
	if !filepath.IsAbs(path) {
		return enginebase.Refuse(clidoc.ReasonNiwaPathInvalid, "NiwaPath isn't an absolute path")
	}
	// A path that's there is quoted whole: the guard wouldn't know a piece of one.
	named := "NiwaPath " + strconv.Quote(path)
	if onDisk(path) != path {
		named = unnamed("NiwaPath", path)
	}
	refuse := func(why string) error {
		return enginebase.Refuse(clidoc.ReasonNiwaPathInvalid, "%s %s", named, why)
	}
	resolved, open, err := followPath(path)
	if err != nil {
		return refuse("isn't there or can't be read")
	}
	if open != "" {
		return &throughFolder{refuse(fmt.Sprintf("goes through %s, which everyone can write to, another user owns or niwa can't read", strconv.Quote(open))), open}
	}
	if !isProgram(path) {
		return refuse("isn't a file that can be run")
	}
	if info, err := os.Stat(resolved); err != nil || info.Mode().Perm()&0o002 != 0 || anothersFile(resolved, info) {
		return refuse("is a file everyone can write to or another user owns")
	}
	if unsafeInHooks(path) || unsafeInHooks(resolved) {
		return refuse("holds a quote or a control character")
	}
	return nil
}

// followPath goes along an absolute path one name at a time, as the system
// does, to the file it ends at. open is the first folder on the way in which
// someone else can put another file, folder or link in the place of the one the
// path goes through, or the first link someone else owns, and "" when there is
// none.
func followPath(path string) (file, open string, err error) {
	const most = 255 // links, as filepath.EvalSymlinks has it
	at, names, links, climbing := "/", strings.Split(path, "/"), 0, false
	for len(names) > 0 {
		name := names[0]
		names = names[1:]
		if name == "" || name == "." {
			continue
		}
		if name == ".." {
			// The folder left here isn't above the file, so it's checked now,
			// and those above it with it.
			if !climbing {
				if open := openToOthers(at); open != "" {
					return "", open, nil
				}
			}
			at, climbing = filepath.Dir(at), true
			continue
		}
		climbing = false
		next := filepath.Join(at, name)
		info, err := os.Lstat(next)
		if err != nil {
			return "", "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			at = next
			continue
		}
		if open := openToOthers(at); open != "" {
			return "", open, nil
		}
		if anothersFile(next, info) {
			return "", next, nil
		}
		if links++; links > most {
			return "", "", errors.New("too many links")
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", "", err
		}
		if filepath.IsAbs(target) {
			at = "/"
		}
		names = append(strings.Split(target, "/"), names...)
	}
	return at, openToOthers(filepath.Dir(at)), nil
}

// openToOthers returns dir, or the first folder above it, in which someone
// other than the person or root can replace the next one down, and "" when there
// is none: everyone can write to it, or another user owns it. A folder that can't
// be read counts as one. A folder with the sticky bit above dir only lets a
// name's owner replace it. That a group can write to a folder is left alone:
// package managers' folders are often so.
func openToOthers(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		info, err := os.Stat(d)
		if err != nil || anothersFile(d, info) || info.Mode().Perm()&0o002 != 0 && (d == dir || info.Mode()&os.ModeSticky == 0) {
			return d
		}
		if d == filepath.Dir(d) {
			return ""
		}
	}
}

// ownerOf is the user who owns the file at path. A test replaces it, since only
// root can give a file away.
var ownerOf = func(_ string, info fs.FileInfo) (uid int, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

// anothersFile says that neither the user this process runs as nor root owns the
// file at path, or that niwa can't tell.
func anothersFile(path string, info fs.FileInfo) bool {
	uid, ok := ownerOf(path, info)
	return !ok || uid != 0 && uid != os.Getuid()
}

func isProgram(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// findProgram is the program name in the first absolute folder of env's PATH
// that has it. An env without one is refused.
func findProgram(name string, env []string) (string, error) {
	for _, dir := range filepath.SplitList(variable(env, "PATH")) {
		if path := filepath.Join(dir, name); filepath.IsAbs(dir) && isProgram(path) {
			return path, nil
		}
	}
	return "", enginebase.Refuse(clidoc.ReasonClaudeNotFound, "no %s in the absolute folders of the PATH in Env", name)
}

// openWorkspace checks that folder is a workspace root with a configuration
// niwa can use. The root it returns is spelled as every later command spells
// it.
func openWorkspace(folder string) (string, *config.WorkspaceConfig, error) {
	if !filepath.IsAbs(folder) {
		return "", nil, invalid("WorkspaceRoot isn't an absolute path")
	}
	root := workspace.CanonicalPath(folder)
	if unsafeInHooks(folder) || unsafeInHooks(root) {
		return "", nil, invalid("WorkspaceRoot holds a quote or a control character, which niwa won't put in a hook's command")
	}
	probed := sessionlist.ProbeWorkspaceRoot(root)
	if onDisk(folder) != folder {
		folder = unnamed("WorkspaceRoot", folder)
	}
	switch probed {
	case clidoc.RowOK:
	case clidoc.RowRootMissing:
		return "", nil, enginebase.Refuse(clidoc.ReasonFolderMissing, "%s doesn't exist", folder)
	case clidoc.RowMidRefresh:
		return "", nil, enginebase.Refuse(clidoc.ReasonMidRefresh, "%s was left partway through a configuration refresh", folder)
	case clidoc.RowRootUnreadable:
		return "", nil, enginebase.Refuse(clidoc.ReasonConfigUnreadable, "can't read the workspace configuration in %s", folder)
	default:
		return "", nil, enginebase.Refuse(clidoc.ReasonNotWorkspaceRoot, "%s isn't the root of a niwa workspace", folder)
	}
	configPath := filepath.Join(root, config.ConfigDir, config.ConfigFile)
	data, err := tomlread.ReadFile(configPath)
	// A file past a limit on size or nesting may be fine TOML, so it fails
	// niwa's checks rather than its syntax.
	var past *tomlread.LimitError
	if errors.As(err, &past) {
		return "", nil, enginebase.Refuse(clidoc.ReasonConfigInvalid, "the workspace configuration fails niwa's checks: %v", past)
	}
	if err != nil {
		return "", nil, enginebase.Refuse(clidoc.ReasonConfigUnreadable, "can't read the workspace configuration: %v", err)
	}
	var generic map[string]any
	if _, err := tomlread.Decode(configPath, data, &generic); errors.As(err, &past) {
		return "", nil, enginebase.Refuse(clidoc.ReasonConfigInvalid, "the workspace configuration fails niwa's checks: %v", past)
	} else if err != nil {
		return "", nil, enginebase.Refuse(clidoc.ReasonConfigSyntax, "the workspace configuration isn't valid TOML: %v", err)
	}
	parsed, err := config.ParseFrom(configPath, data)
	if err != nil {
		return "", nil, enginebase.Refuse(clidoc.ReasonConfigInvalid, "the workspace configuration fails niwa's checks: %v", err)
	}
	return root, parsed.Config, nil
}
