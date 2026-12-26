package niwa

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/callerplace"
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
// session in it will be started with. It holds the person's variables and the
// task, so printing it, encoding it as JSON or logging it leaves both out.
type PrepareOptions struct {
	// WorkspaceRoot is the workspace's root folder, an absolute path.
	WorkspaceRoot string
	// NiwaPath is the niwa the session's hooks run, an absolute path. During
	// the trial the hooks still look on the PATH first.
	NiwaPath string
	// Env is the environment of the person's login shell, as KEY=VALUE. The
	// session gets it with niwa's own changes. During the trial each variable
	// has to equal the calling process's.
	Env []string
	// Shell is the person's login shell, an absolute path.
	Shell string
	// PluginDirs are the program's own plugin folders. During the trial the
	// call refuses any.
	PluginDirs []string
	// Request is what the session is for.
	Request LaunchRequest
}

// LaunchRequest is what a launch is asked for. During the trial Purpose,
// Skill, Brief, Profile, Interactive and AcceptMessages are refused when set.
type LaunchRequest struct {
	// Task is the session's first message. It may be empty.
	Task string
	// Name becomes part of the instance's name and is the session's display
	// name.
	Name string
	// Purpose, Skill and Brief say what the session is for in its records.
	Purpose, Skill, Brief string
	// Model is a model's name or one of niwa's model categories. Empty: the
	// machine's setting, else Claude Code's own default.
	Model string
	// PermissionMode is as strict as or stricter than the mode the machine and
	// the workspace settle on. Empty: that mode.
	PermissionMode string
	// Profile names one of the workspace's dispatch profiles, and NoProfile
	// uses none though the workspace has a default.
	Profile   string
	NoProfile bool
	// Interactive records that a person is there to talk to.
	Interactive bool
	// AcceptMessages lets other sessions message this one without asking. Nil:
	// the person's and the workspace's settings decide.
	AcceptMessages *bool
	// Authority is refused when it isn't empty.
	Authority AuthorityRequest
}

// AuthorityRequest asks for a level or grants. No program can have either yet.
type AuthorityRequest struct {
	Level  string
	Grants []string
}

func (r AuthorityRequest) empty() bool { return r.Level == "" && len(r.Grants) == 0 }

// PreparedInstance is an instance created for a session that isn't registered
// yet. It's only useful in the process that got it.
type PreparedInstance struct {
	// Path is the instance's folder and Name its name.
	Path, Name string
	// PermissionMode is the mode the launch will have, and PermissionModeFrom
	// what set it: request, machine or workspace. Both are empty when nothing
	// set one, which leaves Claude Code's own default. PermissionModeFrom is a
	// trial name.
	PermissionMode, PermissionModeFrom string
	// Warnings are what the matching command would print to standard error.
	Warnings []string
	// StepFailures are the steps that failed and didn't fail the call, such as
	// a repository's setup script.
	StepFailures []*StepError

	made *prepared
}

// prepared is what the later calls need of a prepared instance. All of it is
// settled before PrepareInstance returns, so registering twice writes the same
// records.
type prepared struct {
	root, path string
	name       string
	at         time.Time // when the wait of the unregistered instance began
	dispatchID string
	callerKey  string
	mcpServers []string
	launch     workspace.LaunchRecord
	modeFrom   string // what set the launch's permission mode

	env     []string // the caller's variables
	shape   launchplan.EnvShape
	shell   string
	program string
	task    string
}

// now is the clock an instance's wait is measured from. A test sets it.
var now = time.Now

// mark says in the instance at path that a program had it prepared and that its
// wait begins now.
func (p *prepared) mark(path string) error {
	p.at = now().UTC().Truncate(time.Second)
	return launchreg.WritePrepared(path, p.dispatchID, p.at)
}

// folderVariables move the folders niwa and Claude Code keep their records in.
// niwa finds its records through the process's own, so setting one on one side
// only would write a session's records where no later command looks.
var folderVariables = []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "CLAUDE_CONFIG_DIR"}

// PrepareInstance creates an instance for a session the program will start.
// Until the session is registered, niwa takes the folder back after a wait.
//
// The reasons of its error are niwa-path-missing, niwa-path-invalid,
// not-workspace-root, folder-missing, mid-refresh, config-unreadable,
// config-syntax, config-invalid, global-config-unreadable,
// global-config-invalid, disk-floor (a *LowDiskError), claude-not-found,
// environment-mismatch (a *VariableError), github-api-url-invalid,
// inside-agent-session, caller-unplaced, permission-mode-unsupported and
// permission-mode-too-loose (a *PermissionModeError), authority-unsupported,
// request-invalid and failed (a *StepError when a child process failed).
// Every one but failed is given before anything is created, except that a
// create which refreshed the workspace's configuration can bring a mode the
// request may not have. A call that fails removes
// the instance it made. Its message names a folder or a link niwa couldn't
// remove, and a folder it kept since the removal rule found work in it.
func PrepareInstance(ctx context.Context, opts PrepareOptions) (*PreparedInstance, error) {
	inst, err := prepareInstance(ctx, opts)
	if err != nil {
		return nil, newError(err)
	}
	return inst, nil
}

func prepareInstance(ctx context.Context, opts PrepareOptions) (*PreparedInstance, error) {
	if err := checkNiwaPath(opts.NiwaPath); err != nil {
		return nil, err
	}
	if err := checkRequest(opts); err != nil {
		return nil, err
	}
	env := slices.Clone(opts.Env)
	if err := checkEnv(env, os.LookupEnv); err != nil {
		return nil, err
	}
	if err := githubclient.Check(); err != nil {
		return nil, addressRefusal(err)
	}
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		return nil, errors.New("niwa has no launch description for Claude Code")
	}
	program, err := findProgram(spec.Binary, env)
	if err != nil {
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

	var warnings []string
	warn := func(format string, args ...any) {
		warnings = append(warnings, enginebase.Text(fmt.Sprintf(format, args...)))
	}
	posture, err := provision.DeclaredPosture(root, cfg, gc)
	if err != nil {
		return nil, fmt.Errorf("reading the workspace's permissions setting: %w", err)
	}
	if err := refuseInsideAgent(); err != nil {
		return nil, err
	}
	if _, _, err := launchPermissionMode(opts.Request.PermissionMode, gc, posture, spec); err != nil {
		return nil, err
	}
	asked := opts.Request.Model
	if asked == "" {
		asked = gc.Global.DispatchModel
	}
	model, unknown := launchplan.ResolveModel(spec, asked)
	// A resume checks the recorded model, so one it would refuse can't be started.
	if model != "" && !launchplan.ValidRecordModel(model) {
		if opts.Request.Model != "" {
			return nil, invalid("Request.Model isn't a model's name")
		}
		return nil, enginebase.Refuse(clidoc.ReasonGlobalConfigInvalid, "niwa's global config: dispatch_model isn't a model's name")
	}
	if unknown != "" {
		warn("%s", unknown)
	}
	if name := cfg.Session.DefaultDispatchProfile; name != "" && !opts.Request.NoProfile {
		warn("the workspace's default dispatch profile %q isn't applied: a program's launch can't use a profile yet", name)
	}
	if on := gc.Global.AcceptSessionMessagesOnDispatch; on != nil && *on {
		warn("the machine's accept_session_messages_on_dispatch isn't applied: a program's launch can't accept other sessions' messages yet")
	}

	readings := admission.Read(gc, root)
	if v, short := admission.FirstShort(readings); short {
		return nil, &LowDiskError{
			Path:           v.At,
			AvailableBytes: v.AvailableBytes,
			NeededBytes:    uint64(v.FloorGiB) << 30,
		}
	}
	for _, v := range readings {
		if v.Err != nil {
			warn("%s", strings.TrimPrefix(admission.SkipLine(v), "niwa: "))
		}
	}

	p := &prepared{
		root:  root,
		env:   env,
		shell: opts.Shell, program: program, task: opts.Request.Task,
	}
	slug := provision.Slug(opts.Request.Name)
	token, err := provision.NewToken()
	if err != nil {
		return nil, fmt.Errorf("generating the instance's name: %w", err)
	}
	if p.dispatchID, err = launchreg.NewDispatchID(provision.RandReader); err != nil {
		return nil, err
	}
	if p.callerKey, err = launchreg.NewCallerKey(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	res, err := provision.Instance(workspace.WithDisposableGit(ctx), provision.Options{
		WorkspaceRoot: root,
		Dir:           root,
		InstanceName: func(configName string) (string, bool, error) {
			return configName + "+" + provision.InstancePrefix(slug, token), false, nil
		},
		TakeLock: true,
		Collect:  true,
		Create: workspace.CreateOptions{
			NiwaPath:        opts.NiwaPath,
			PendingMarker:   p.mark,
			RemoveOnFailure: true,
			RecordAsWritten: true,
		},
	})
	if err != nil {
		return nil, addressRefusal(fmt.Errorf("creating the instance: %w", err))
	}
	p.path, p.name = res.Path, res.Name
	for _, w := range res.Warnings {
		warn("%s", w)
	}
	for _, text := range []string{keyreport.RenderText(res.Keys), res.Notices.RenderText()} {
		if text = strings.TrimSpace(text); text != "" {
			warn("%s", strings.TrimPrefix(text, "niwa: "))
		}
	}
	if err := p.settle(opts.Request, model, provision.SessionName(slug, token), launchplan.AttributeSlug(slug), cfg, gc, spec, warn); err != nil {
		return nil, p.remove(err)
	}

	inst := &PreparedInstance{
		Path: p.path, Name: p.name,
		PermissionMode: p.launch.PermissionMode, PermissionModeFrom: p.modeFrom,
		Warnings: warnings, made: p,
	}
	for _, f := range res.StepFailures {
		inst.StepFailures = append(inst.StepFailures, newStepError(f))
	}
	return inst, nil
}

// launchPermissionMode is the mode a launch gets on this machine, in a
// workspace whose permissions setting is posture, and what set it.
func launchPermissionMode(requested string, gc *config.GlobalConfig, posture string, spec agentplan.LaunchSpec) (mode, from string, err error) {
	host, err := gc.DispatchPermissionMode()
	if err != nil {
		return "", "", enginebase.Refuse(clidoc.ReasonGlobalConfigInvalid, "niwa's global config: %v", err)
	}
	return launchplan.ProgramPermissionMode(requested, host, posture, spec.Flags)
}

// refuseInsideAgent refuses a caller that runs in an agent's session, or may:
// the session it started could have a looser mode than the agent has. It reads
// the names of variables and never a value.
func refuseInsideAgent() error {
	const wayOut = "during the trial a session is prepared, let go or resumed only outside an agent's session"
	if name := callerplace.OwnAgentVariable(); name != "" {
		return enginebase.Refuse(clidoc.ReasonInsideAgentSession, "this program runs in an agent's session (%s is set); %s", name, wayOut)
	}
	switch above := callerplace.Ancestry(); above.Verdict {
	case callerplace.AncestryNone:
		return nil
	case callerplace.AncestryAgent:
		return enginebase.Refuse(clidoc.ReasonInsideAgentSession, "this program runs in an agent's session (%s); %s", above.Detail, wayOut)
	default:
		return enginebase.Refuse(clidoc.ReasonCallerUnplaced, "niwa can't tell whether this program runs in an agent's session (%s); %s", above.Detail, wayOut)
	}
}

// settle works out the launch from the instance as it was created.
func (p *prepared) settle(req LaunchRequest, model, sessionName, attributeSlug string, cfg *config.WorkspaceConfig, gc *config.GlobalConfig, spec agentplan.LaunchSpec, warn func(string, ...any)) error {
	state, err := workspace.LoadState(p.path)
	if err != nil {
		return fmt.Errorf("reading the instance's state: %w", err)
	}
	// The create may have refreshed the workspace's configuration, and the
	// state holds the posture it was made with.
	mode, from, err := launchPermissionMode(req.PermissionMode, gc, state.ClaudePermissions, spec)
	if err != nil {
		return err
	}
	p.modeFrom = from
	var plugins []string
	if state.LeaveUserConfig || cfg.LeavesUserConfig() {
		repos := make(map[string]bool, len(state.Repos))
		for name := range state.Repos {
			repos[name] = true
		}
		merged, err := launchplan.MergeDeclaredPlugins(nil, p.path, repos)
		if err != nil {
			return err
		}
		if merged != nil {
			plugins = merged.PluginDirs
		}
	}
	kept, dropped := launchplan.FilterMCPServerNames(state.ApprovedMCPServers)
	for _, name := range dropped {
		warn("MCP server %s left out of the launch approval: %s", launchplan.QuoteDroppedName(name), launchplan.DroppedNameReason(name))
	}
	p.mcpServers = kept

	brief := ""
	if req.Task != "" {
		brief = launchplan.BriefDigest([]byte(req.Task))
	}
	var said bytes.Buffer
	attributes := launchplan.AttributeEntries(launchplan.AttributeInputs{
		DispatchID:     p.dispatchID,
		Slug:           attributeSlug,
		BriefID:        brief,
		Workspace:      launchplan.AttributeWorkspace(cfg, &said),
		AuthorityLevel: launchreg.StrictRecord(p.dispatchID, kept).Level.String(),
		AuthorityGrant: "none",
	}, &said)
	for _, line := range strings.Split(strings.TrimSpace(said.String()), "\n") {
		if line != "" {
			warn("%s", strings.TrimPrefix(line, "niwa dispatch: "))
		}
	}
	name := cfg.Workspace.Name
	if name != "" && !launchplan.ValidDispatchIdentity(name) {
		warn("%s left out: the workspace name doesn't fit its alphabet", config.WorkspaceEnv)
		name = ""
	}
	p.shape = launchplan.EnvShape{
		KotoDispatcher:  true, // no dispatching session, so inherited names only go
		Lineage:         strings.Join(attributes, ","),
		Passthrough:     cfg.Session.DispatchEnv.Passthrough,
		Unset:           cfg.Session.DispatchEnv.Unset,
		ReapKey:         p.dispatchID,
		DispatchID:      p.dispatchID,
		Workspace:       name,
		Mode:            config.DispatchModeAuto,
		SessionStateDir: workspace.SessionStateDir(p.root),
		CallerKey:       p.callerKey,
		// WakeWatcherOn stays empty: niwa has no way to wake a session a
		// program holds.
	}

	// The settings file and the launch record are files, so they're made from
	// niwa's own values alone. The caller's are in the launch's Env.
	settings := map[string]any{
		"hooks": map[string]any{
			launchplan.ResumedHookEvent: launchplan.HeldHook(workspace.HookNiwaLink(p.root, p.name)),
		},
	}
	launchplan.ApplyEnv(spec, settings, nil, p.shape)
	if len(kept) > 0 {
		settings[config.EnabledMcpjsonServersKey] = launchplan.MCPApprovalList{Names: kept}
	}
	doc, _ := launchplan.RenderSettings(settings)
	p.launch = workspace.LaunchRecord{
		Agent:          string(agent.AgentClaude),
		PermissionMode: mode,
		SessionName:    sessionName,
		Model:          model,
		Settings:       doc,
		Env:            launchplan.EnvValues(nil, p.shape),
		DispatchMode:   config.DispatchModeAuto,
	}
	if len(plugins) > 0 {
		p.launch.Environment = &workspace.LaunchEnvironment{PluginDirs: plugins}
	}
	return nil
}

// remove takes back an instance nobody was given, and returns why. A setup
// script can have left work in it, so the removal rule is asked first. What the
// rule keeps stays as it is, its pending marker with it, for a later pass to
// judge.
func (p *prepared) remove(why error) error {
	release, err := provision.TakeLock(p.path, "create")
	if err != nil {
		return &workspace.LeftoverError{What: "folder", Path: p.path, Err: why, Remove: err}
	}
	defer release()
	if kept := p.keptByRule(); kept != "" {
		return &workspace.LeftoverError{What: "folder", Path: p.path, Err: why, Kept: kept}
	}
	if err := workspace.DestroyInstance(p.root, p.path); err != nil {
		return &workspace.LeftoverError{What: "folder", Path: p.path, Err: why, Remove: err}
	}
	if err := workspace.RemoveHookNiwa(p.root, p.name); err != nil {
		return &workspace.LeftoverError{What: "link", Path: workspace.HookNiwaLink(p.root, p.name), Err: why, Remove: err}
	}
	return why
}

// keptByRule is why the removal rule keeps the instance, or empty when it lets
// it go. A rule that can't be asked keeps it.
func (p *prepared) keptByRule() string {
	jobsRoot := func() (string, error) { return removal.ResolveJobsRoot(os.LookupEnv, enginebase.HomeDir()) }
	verdict, unasked := removalpass.JudgeByRule(p.root, removalpass.RollbackUnit{
		InstancePath: p.path, Liveness: removal.LivenessGone, LivenessReason: "no session was started in it",
	}, jobsRoot, io.Discard)
	if unasked != "" {
		return unasked
	}
	if verdict.Kind != removal.Reap {
		first, _ := verdict.First()
		return removalpass.KeptCheckLine(first)
	}
	if _, err := removalpass.RecordLeftoversLetGo(p.root, p.path, verdict.LetGo); err != nil {
		return err.Error()
	}
	return ""
}

// addressRefusal gives err its reason when it is about the server niwa's GitHub
// requests, and the person's token with them, would go to. provision checks the
// address again when it builds the client.
func addressRefusal(err error) error {
	var address *githubclient.AddressError
	if errors.As(err, &address) {
		return enginebase.Refuse(clidoc.ReasonGitHubAPIURLInvalid, "%v", address)
	}
	return err
}

func invalid(format string, args ...any) error {
	return enginebase.Refuse(clidoc.ReasonRequestInvalid, format, args...)
}

// checkRequest refuses what no launch, or no launch of the trial, can use.
func checkRequest(opts PrepareOptions) error {
	r := opts.Request
	if !r.Authority.empty() {
		return enginebase.Refuse(clidoc.ReasonAuthorityUnsupported, "a program's session has no authority and the strict level; leave Request.Authority empty")
	}
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"PluginDirs", len(opts.PluginDirs) > 0},
		{"Request.Purpose", r.Purpose != ""},
		{"Request.Skill", r.Skill != ""},
		{"Request.Brief", r.Brief != ""},
		{"Request.Profile", r.Profile != ""},
		{"Request.Interactive", r.Interactive},
		{"Request.AcceptMessages", r.AcceptMessages != nil},
	} {
		if f.set {
			return invalid("%s isn't supported yet; leave it unset", f.name)
		}
	}
	return checkShell(opts.Shell)
}

func checkShell(shell string) error {
	if !filepath.IsAbs(shell) || strings.ContainsFunc(shell, unicode.IsControl) {
		return invalid("Shell has to be the absolute path of the person's shell")
	}
	return nil
}

// checkEnv refuses variables niwa can't use or that differ from this
// process's, which git, setup scripts and niwa's own reads still see. A value
// is in no message.
func checkEnv(env []string, lookup func(string) (string, bool)) error {
	has := map[string]bool{}
	for i, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" || strings.ContainsRune(kv, 0) {
			return invalid("entry %d of Env isn't KEY=VALUE", i)
		}
		if name == launchplan.ResourceAttributes {
			return invalid("Env holds %s: a person's own telemetry attributes aren't supported yet; leave it out", name)
		}
		if own, set := lookup(name); !set || own != value {
			return &VariableError{Name: name}
		}
		has[name] = true
	}
	for _, name := range folderVariables {
		if _, set := lookup(name); set && !has[name] {
			return &VariableError{Name: name}
		}
	}
	return nil
}

// unsafeInHooks reports a character that niwa won't put in, or behind, a
// hook's command.
func unsafeInHooks(path string) bool {
	return strings.ContainsFunc(path, func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune("'\"`", r) })
}

// checkNiwaPath checks the niwa the hooks will run, as it was given and as it
// resolves. A resume also checks that it isn't inside the instance; a prepare has
// none yet.
func checkNiwaPath(path string) error {
	if path == "" {
		return enginebase.Refuse(clidoc.ReasonNiwaPathMissing, "NiwaPath is empty: name the niwa the session's hooks run")
	}
	refuse := func(why string) error { return niwaPathRefusal(path, why) }
	if !filepath.IsAbs(path) {
		return refuse("isn't an absolute path")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return refuse("isn't there or can't be read")
	}
	if !isProgram(resolved) {
		return refuse("isn't a file that can be run")
	}
	for _, p := range []string{path, resolved} {
		if unsafeInHooks(p) {
			return refuse("holds a quote or a control character")
		}
		if dir := openToEveryone(filepath.Dir(p)); dir != "" {
			return refuse(fmt.Sprintf("is in %s, which everyone can write to", dir))
		}
	}
	return nil
}

func niwaPathRefusal(path, why string) error {
	return enginebase.Refuse(clidoc.ReasonNiwaPathInvalid, "NiwaPath %s %s", launchplan.QuoteEntry(path), why)
}

// openToEveryone returns dir, or the first folder above it, in which anyone
// can replace the next one down, and "" when there is none. A folder with the
// sticky bit above dir only lets a name's owner replace it.
func openToEveryone(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		info, err := os.Stat(d)
		if err != nil || info.Mode().Perm()&0o002 != 0 && (d == dir || info.Mode()&os.ModeSticky == 0) {
			return d
		}
		if d == filepath.Dir(d) {
			return ""
		}
	}
}

func isProgram(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// findProgram looks for name in the absolute folders of env's PATH.
func findProgram(name string, env []string) (string, error) {
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if p := filepath.Join(dir, name); filepath.IsAbs(dir) && isProgram(p) {
			return p, nil
		}
	}
	return "", enginebase.Refuse(clidoc.ReasonClaudeNotFound, "no %s in the absolute folders of the PATH in Env", name)
}

// openWorkspace checks that folder is a workspace root with a configuration
// niwa can use.
func openWorkspace(folder string) (string, *config.WorkspaceConfig, error) {
	if !filepath.IsAbs(folder) {
		return "", nil, invalid("WorkspaceRoot isn't an absolute path")
	}
	root := workspace.CanonicalPath(folder)
	if unsafeInHooks(folder) || unsafeInHooks(root) {
		return "", nil, invalid("WorkspaceRoot holds a quote or a control character, which niwa won't put in a hook's command")
	}
	switch sessionlist.ProbeWorkspaceRoot(root) {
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
