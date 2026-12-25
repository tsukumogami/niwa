package niwa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ResumeOptions names a registered session to start again. Nothing the first
// start's calls returned is needed, so a program that was restarted can call
// ComposeResume. It holds the person's variables and may hold the task, so
// printing it, encoding it as JSON or logging it leaves both out.
type ResumeOptions struct {
	// InstancePath and SessionID are the registration's.
	InstancePath, SessionID string
	// Env and Shell are as in PrepareOptions, and as they are now: a resume
	// doesn't keep the caller's earlier variables.
	Env   []string
	Shell string
	// NiwaPath is the niwa the session's hooks run from now on, by the rules of
	// PrepareOptions.NiwaPath. Empty: the last one.
	NiwaPath string
	// PluginDirs are the program's own plugin folders. During the trial the
	// call refuses any.
	PluginDirs []string
	// NotStarted says that the session is registered and its process never ran,
	// or never got to a conversation. The launch is then a first start. Say it
	// only once the earlier process has ended.
	NotStarted bool
	// Task is the first message of a session that's NotStarted. niwa keeps no
	// copy of the first one. It may be empty, and has to be without NotStarted.
	Task string
}

// ComposeResume returns the launch that continues a registered session, in this
// process or a later one. What the session was started with comes from niwa's
// records: settings, model, name and niwa's own variables. The rest of the
// variables are the ones in Env. The permission mode is the stricter of the
// recorded one and the one the machine and the workspace settle on now, and a
// narrower one is recorded and stays.
//
// It restores no instance and checks no disk. A refused call changes nothing.
//
// The reasons of its error are inside-agent-session, caller-unplaced,
// request-invalid, session-id-invalid, niwa-path-invalid, environment-mismatch
// (a *VariableError), claude-not-found, instance-gone, session-not-registered,
// invalid-record, session-started, transcript-gone, state-unknown,
// transcript-dir-gone, hooks-missing, dir-not-trusted, instance-locked and
// failed.
func ComposeResume(ctx context.Context, opts ResumeOptions) (*Launch, error) {
	l, err := composeResume(ctx, opts)
	if err != nil {
		return nil, newError(err)
	}
	return l, nil
}

func composeResume(ctx context.Context, opts ResumeOptions) (*Launch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := refuseInsideAgent(); err != nil {
		return nil, err
	}
	if err := checkResume(opts); err != nil {
		return nil, err
	}
	env := slices.Clone(opts.Env)
	if err := checkEnv(env, os.LookupEnv); err != nil {
		return nil, err
	}
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok || len(spec.ResumeLaunchArgs) == 0 {
		return nil, errors.New("niwa has no launch description for Claude Code")
	}
	program, err := findProgram(spec.Binary, env)
	if err != nil {
		return nil, err
	}

	r, err := settleResume(opts, env, spec)
	if err != nil {
		return nil, err
	}
	if r.narrowed || r.link {
		// What was read may have changed before the lock was taken.
		release, err := launchreg.Lock(r.path, "resume")
		if err != nil {
			return nil, err
		}
		defer release()
		if r, err = settleResume(opts, env, spec); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s := start{
		root: r.root, instance: r.path, dir: r.dir, program: program, shell: opts.Shell,
		env: r.env, rec: r.rec, modeFrom: r.modeFrom, session: append(slices.Clone(spec.ResumeLaunchArgs), opts.SessionID),
	}
	if opts.NotStarted {
		s.session, s.message = []string{sessionIDFlag, opts.SessionID}, opts.Task
	}
	l, err := s.compose(spec)
	if err != nil {
		return nil, err
	}
	l.Warnings = append(r.warnings, l.Warnings...)
	// Each of these is one file or link replaced by a rename, so a call that
	// ends between them leaves each old or new, and the same call made again
	// finishes the work.
	if r.narrowed {
		if err := launchreg.WriteLaunchRecord(r.root, r.rec); err != nil {
			return nil, fmt.Errorf("recording the session's narrower permission mode: %w", err)
		}
	}
	if r.link {
		if _, err := workspace.WriteHookNiwa(r.root, filepath.Base(r.path), opts.NiwaPath, r.state.Created); err != nil {
			return nil, err
		}
	}
	launchreg.RemoveOldMarks(r.root, now())
	return l, nil
}

// checkResume refuses what no resume, or no resume of the trial, can use.
func checkResume(opts ResumeOptions) error {
	if !filepath.IsAbs(opts.InstancePath) {
		return invalid("InstancePath isn't an absolute path")
	}
	if err := launchreg.CheckSessionID(opts.SessionID); err != nil {
		return err
	}
	if len(opts.PluginDirs) > 0 {
		return invalid("PluginDirs isn't supported yet; leave it unset")
	}
	if opts.Task != "" && !opts.NotStarted {
		return invalid("Task is the first message of a session that never started; set NotStarted, or leave Task empty")
	}
	if err := checkShell(opts.Shell); err != nil {
		return err
	}
	if opts.NiwaPath != "" {
		return checkNiwaPath(opts.NiwaPath)
	}
	return nil
}

// resume is a resume with everything that can refuse it behind it.
type resume struct {
	root, path string
	state      *workspace.InstanceState
	rec        workspace.LaunchRecord // with the mode to launch in
	modeFrom   string                 // what set that mode
	dir        string
	env        []string
	warnings   []string
	// narrowed and link are what has to be written under the instance's lock:
	// the record's narrower mode, and another niwa for the hooks.
	narrowed, link bool
}

// settleResume reads the session's records and the settings as they are now,
// and refuses what can't be started. It writes nothing.
func settleResume(opts ResumeOptions, env []string, spec agentplan.LaunchSpec) (*resume, error) {
	path := filepath.Clean(opts.InstancePath)
	root := workspace.CanonicalPath(filepath.Dir(path))
	path = filepath.Join(root, filepath.Base(path))
	rec, state, err := launchreg.ResumableLaunch(root, path, opts.SessionID)
	if err != nil {
		return nil, err
	}
	r := &resume{root: root, path: path, state: state, rec: rec, dir: path}
	// The words prepare has for a configuration niwa can't use aren't among a
	// resume's, so only the messages stay.
	_, cfg, err := openWorkspace(root)
	if err != nil {
		return nil, errors.New(enginebase.Message(err))
	}
	gc, err := enginebase.LoadRegistry()
	if err != nil {
		return nil, errors.New(enginebase.Message(err))
	}
	key, err := checkResumedRecord(root, path, rec, cfg, spec)
	if err != nil {
		return nil, err
	}

	host, err := gc.DispatchPermissionMode()
	if err != nil {
		return nil, fmt.Errorf("niwa's global config: %w", err)
	}
	declared, err := provision.DeclaredPosture(root, cfg, gc)
	if err != nil {
		return nil, fmt.Errorf("reading the workspace's permissions setting: %w", err)
	}
	// The workspace's setting counts only when the instance was made with it, as
	// for niwa resume, so neither can loosen the other.
	posture := ""
	if r.state.ClaudePermissions == declared {
		posture = declared
	}
	var setAside string
	r.rec.PermissionMode, r.modeFrom, r.narrowed, setAside = launchplan.ProgramResumeMode(rec.PermissionMode, host, posture, spec)
	if setAside != "" {
		r.warn("this machine's dispatch_permission_mode is now %s, which a program's session can't use: the session keeps the mode it had", setAside)
	}

	if err := r.settleNiwa(opts.NiwaPath); err != nil {
		return nil, err
	}
	if err := r.settleDir(opts, cfg); err != nil {
		return nil, err
	}

	recorded := maps.Clone(launchplan.RecordedEnv(root, rec.Env))
	if recorded == nil {
		recorded = map[string]string{}
	}
	// niwa has no way to wake a session a program holds.
	delete(recorded, config.KotoWakeWatcherEnv)
	delete(recorded, config.KotoWakeWatcherOnEnv)
	recorded[config.CallerKeyEnv] = key
	r.env = launchplan.ResumeEnvShaped(env, launchplan.EnvShape{Unset: cfg.Session.DispatchEnv.Unset, KotoDispatcher: true}, recorded)
	return r, nil
}

func (r *resume) warn(format string, args ...any) {
	r.warnings = append(r.warnings, enginebase.Text(fmt.Sprintf(format, args...)))
}

// checkResumedRecord makes the checks niwa resume makes of a launch record, and
// one more: its hook names this instance's own link. It returns the session's
// caller key. A message names the field and never what it holds.
func checkResumedRecord(root, path string, rec workspace.LaunchRecord, cfg *config.WorkspaceConfig, spec agentplan.LaunchSpec) (key string, err error) {
	bad := func(field string) error {
		return enginebase.Refuse("invalid-record", "the session's launch record fails the check of its %s", field)
	}
	field := func(err error, name string) string {
		var f *launchplan.RecordFieldError
		if errors.As(err, &f) {
			return f.Field
		}
		return name
	}
	if ag, err := agent.ParseAgent(rec.Agent); err != nil || ag != agent.AgentClaude {
		return "", bad("agent")
	}
	profile, err := launchplan.RecordProfile(rec, cfg, agent.AgentClaude)
	if err != nil {
		return "", bad(field(err, "dispatch profile"))
	}
	link := workspace.HookNiwaLink(root, filepath.Base(path))
	if err := launchplan.CheckRecord(rec, spec, cfg.Session.DispatchEnv.Passthrough, profile, "", link); err != nil {
		return "", bad(field(err, "contents"))
	}
	if err := launchplan.CheckRecordedSessionStateDir(rec); err != nil {
		return "", bad("session-state directory")
	}
	if err := launchplan.CheckLinkedHooks(rec, link); errors.Is(err, launchplan.ErrResumeOnlyHook) {
		return "", enginebase.Refuse("invalid-record", "the session's launch record was written by an earlier niwa, whose start hook runs only on a resume: niwa can't confirm such a session's starts, so it can't be started again; prepare a new instance for its work")
	} else if err != nil {
		return "", bad(field(err, "contents"))
	}
	if e := rec.Environment; e != nil {
		// The check of the whole list cuts a long path short.
		for _, dir := range e.PluginDirs {
			if err := launchplan.CheckEnvironmentDir(dir); err != nil {
				return "", fmt.Errorf("the plugin folder %s, which niwa gives the session, %w", dir, err)
			}
		}
		names, err := launchplan.CheckEnvironmentDirs(e.PathDirs, e.PluginDirs)
		if err == nil {
			err = launchplan.CheckRecordedCopies(path, e.PluginDirs, names)
		}
		if err != nil {
			return "", fmt.Errorf("a plugin folder niwa gives the session can't be used: %w", err)
		}
	}
	var doc struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(rec.Settings), &doc); err != nil || !callerplace.ValidKey(doc.Env[config.CallerKeyEnv]) {
		return "", bad("settings document")
	}
	return doc.Env[config.CallerKeyEnv], nil
}

// settleNiwa decides whether the link the hooks run niwa by has to change.
func (r *resume) settleNiwa(niwaPath string) error {
	link, err := workspace.PreparedHookNiwa(r.path)
	switch {
	case errors.Is(err, workspace.ErrLaunchStoreRefused):
		return fmt.Errorf("reading which niwa the session's hooks run: %w", err)
	case err != nil && niwaPath == "":
		return fmt.Errorf("reading which niwa the session's hooks run: %w; name one in NiwaPath to have it written again", err)
	}
	// With NiwaPath any other error stops nothing: link is empty then, so the
	// folder is written again.
	if niwaPath == "" {
		if link == "" || !isProgram(link) {
			r.warn("the niwa the session's hooks were given is gone, so they run the one on the PATH; name another in NiwaPath")
		}
		return nil
	}
	resolved, err := filepath.EvalSymlinks(niwaPath)
	if err != nil {
		return niwaPathRefusal(niwaPath, "isn't there or can't be read")
	}
	if launchplan.UnderInstance(r.path, filepath.Clean(niwaPath)) || launchplan.UnderInstance(r.path, resolved) {
		return niwaPathRefusal(niwaPath, "is inside the instance, where the session can replace it")
	}
	if link != "" {
		if now, err := os.Readlink(link); err == nil && now == niwaPath {
			return nil
		}
	}
	r.link = true
	return nil
}

// settleDir finds the folder to start in: the instance for a session that never
// started, else the one its conversation is in. Either has to have the hook
// whose mark ConfirmHooks waits for.
func (r *resume) settleDir(opts ResumeOptions, cfg *config.WorkspaceConfig) error {
	home := enginebase.HomeDir()
	// Claude Code reads a relative folder from wherever it starts.
	if home == "" || claudeconfig.IgnoredRelative(os.Getenv) {
		return enginebase.Refuse("state-unknown", "the folder Claude Code keeps its data in can't be told, so niwa can't look for the session's conversation")
	}
	if opts.NotStarted {
		if err := launchplan.NoConversation(home, r.path, opts.SessionID); err != nil {
			return err
		}
	} else {
		found, err := launchplan.FindTranscript("resume", home, r.path, opts.SessionID, "")
		if err != nil {
			return err
		}
		r.dir = found.Dir
	}
	if err := launchplan.CheckStartHook(cfg, r.path, r.dir, workspace.HookNiwaLink(r.root, filepath.Base(r.path))); err != nil {
		return enginebase.Refuse("hooks-missing", "session %s starts in %s, and niwa couldn't confirm that its hooks ran there: %v", opts.SessionID, r.dir, err)
	}
	return nil
}
