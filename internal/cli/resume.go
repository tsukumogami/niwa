package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumeJSONFlag is the flag that makes resume print a document on standard
// output instead of its human lines.
const resumeJSONFlag = "json"

func init() {
	resumeCmd.Flags().Bool(resumeJSONFlag, false, "print a niwa.resume/v1 document, or a niwa.refusal/v1 document on a refusal")
	resumeCmd.SetFlagErrorFunc(documentingFlagError(verbResume, resumeJSONFlag))
	rootCmd.AddCommand(resumeCmd)
}

var resumeCmd = &cobra.Command{
	Use:         "resume [--json] <target> [prompt]",
	Annotations: map[string]string{applyPipelineAnnotation: "true"},
	Short:       "Bring a dispatched worker back in the posture it was dispatched with",
	Long: `Resume a worker niwa dispatch launched, from the launch record dispatch
wrote for it.

The target names the worker by its instance name, its full instance path, its
session id, its session name, its short id or its dispatch id, tried in that
order and matched exactly, never by prefix.

Resume owns a worker whose job entry Claude Code no longer lists, or whose
instance is gone. A worker whose instance is there and whose job entry is
still listed is niwa retask's, which hands it its next task in the same
session: resume refuses it, since a resume that passes the recorded flags
would make Claude Code start a copy of it.

When the instance was destroyed, resume
restores it under its original name and path first (with its Claude trust
grant when the workspace opts in), cloning each repository at its current
remote state: unpushed work from the destroyed instance isn't restored.

The worker is started again with the permission mode, session name, model,
settings and environment dispatch recorded, except that the permission mode is
never more permissive than the one current policy gives a new dispatch: when
the current one is stricter, resume launches with it and says so. An optional
prompt is passed to the resumed session.

The recorded model isn't always the one the session last ran on: a switch made
while it ran isn't in the record. Resume never refuses for that and doesn't
change it: it names both models, on a "model:" line or in the --json
document's models object, also when it can't tell whether the two are the
same. No such report means niwa can tell no difference, not that the two are
the same: a short name such as opus counts as any version in its family, a
suffix such as [1m] is ignored, and nothing is said when the record has no
model or the end of the transcript names none.

A hold the session set with niwa wait set is kept and printed: another session
can run resume, and starting a session again says nothing about whether its
question was answered. The session lifts its own hold with niwa wait clear, and
a person lifts it with niwa wait clear --session.

A resume that worked ends a niwa stop of the session: niwa wakes it by itself
again. One that was refused, or whose launch failed, leaves the stop standing.
When the session is running but the stop's note can't be removed, resume says
so and exits non-zero.

Resume refuses, before it restores or launches anything, when no record or
more than one matches, when the session's transcript is gone or the session is
still running, when another program has the session open (open-elsewhere:
close it there, then resume again), when something other than the instance
occupies its path, and when the record fails a check: it is read as input,
not trusted because niwa wrote it. It also refuses, without waiting, while
another command or program (a destroy, a reap or another resume, say) is
acting on the instance, and names the holder when it can.

--json prints one niwa.resume/v1 document on a resume and one
niwa.refusal/v1 document on a refusal. The lines about a restored instance
then go to standard error instead of standard output. Otherwise standard
error and the exit code are the same with or without it.`,
	Args: usageRefusingArgs(verbResume, resumeJSONFlag, cobra.RangeArgs(1, 2)),
	RunE: runResume,
}

// resumeDoc is the niwa.resume/v1 document. Session is the worker as it
// stands after the resume; ResumedFrom is the recorded session id when Claude
// Code reported the resumed conversation under a new one. Restored is true
// only when resume restored a destroyed instance. Models names the model the
// worker was started on and the one its session last ran on, and is left out
// when niwa can tell no difference between them.
type resumeDoc struct {
	Schema         string           `json:"schema"`
	Session        clidoc.Session   `json:"session"`
	ResumedFrom    string           `json:"resumed_from,omitempty"`
	Restored       bool             `json:"restored"`
	PermissionMode string           `json:"permission_mode,omitempty"`
	Models         *modelDifference `json:"models,omitempty"`
}

// resumeLaunchFunc starts the resumed worker: bin with args, from dir, with
// env. A package variable so a test can see the launch without a binary;
// the resume tests use the real one against a stub agent on PATH.
var resumeLaunchFunc = realResumeLaunch

// writeResumedMappingFunc writes the session mapping once the capture has
// named the resumed session's id. A package variable so a test can fail that
// one write and leave the one before the launch alone.
var writeResumedMappingFunc = workspace.WriteSessionMapping

// removeStopNoteFunc removes the stop note once the session is running. A
// package variable so a test can fail it.
var removeStopNoteFunc = workspace.RemoveStopNote

// resumeCaptureTimeout bounds the wait for the resumed worker's session
// record, as dispatchCaptureTimeout does for a dispatch.
var resumeCaptureTimeout = dispatchCaptureTimeout

// The bounds a record's values are checked against.
const (
	maxResumeTokenLen    = 128
	maxResumeEnvValueLen = 16 << 10
)

// resumeTokenRe is the plain-token shape a recorded session name must have: a
// letter or digit first, then letters, digits, '.', '_' and '-'.
var resumeTokenRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// resumeModelRe is the shape a recorded model must have. Dispatch forwards an
// unrecognized model as given, so a full model id with a context suffix
// ("[1m]"), a provider prefix or a path ("vendor/model:tag", "a@b") has to
// resume too. The first character is still a letter or digit, and the value
// rides one "--model=" element, so it can't be read as a flag.
var resumeModelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\[\]-]*$`)

// The two verbs that act on a dispatched worker through its launch record.
// They split the worker's states between them: retask owns a worker whose
// instance is there and whose job entry Claude Code still lists, resume owns
// one whose job entry or instance is gone. Each one's refusal names the other.
const (
	verbResume = "resume"
	verbRetask = "retask"
)

// workerRefusal is a refusal by resume or retask that names what was asked
// for. A retask refusal carries one of retask's stable state words right after
// the target (see retaskStateWords), so a script can tell which state refused;
// a resume refusal carries none, as it always has.
//
// DocDetail, when set, is the detail a niwa.refusal/v1 document carries in
// place of Detail. A refusal whose Detail can quote a value read from a launch
// record sets it to text that names what failed and quotes no value, since the
// record's environment and settings document can hold values that must not
// reach standard output. The refusal's own text, Error(), is unchanged by it.
type workerRefusal struct {
	Verb      string
	Target    string
	State     string
	Detail    string
	DocDetail string
}

func (e *workerRefusal) Error() string {
	// Retask, and the two commands that read or set a session's facts, name
	// the word in the line too, so a person sees the same word a program does.
	if (e.Verb == verbRetask || e.Verb == verbSessions || e.Verb == modeSetCommand) && e.State != "" {
		return fmt.Sprintf("niwa: error: cannot %s %q: %s: %s", e.Verb, e.Target, e.State, e.Detail)
	}
	return fmt.Sprintf("niwa: error: cannot %s %q: %s", e.Verb, e.Target, e.Detail)
}

// workerRefuse is a refusal by verb naming arg, in state (a retask state word;
// resume leaves it out of its text).
func workerRefuse(verb, arg, state, format string, args ...any) error {
	return &workerRefusal{Verb: verb, Target: arg, State: state, Detail: fmt.Sprintf(format, args...)}
}

// launchRecordRefusal is the invalid-record refusal by verb naming arg for the
// launch record dispatchID, whose field failed a check with err. Its text is
// the check's own, as it always has been, and may quote the recorded value;
// the detail its --json document carries names the field and never a value.
func launchRecordRefusal(verb, arg, dispatchID, field string, err error) error {
	return &workerRefusal{
		Verb:      verb,
		Target:    arg,
		State:     retaskInvalidRecord,
		Detail:    fmt.Sprintf("launch record %s: %v", dispatchID, err),
		DocDetail: fmt.Sprintf("launch record %s: its %s fails a check niwa %s makes before it acts on the record", dispatchID, field, verb),
	}
}

// launchRecordFieldError is a launch record check that failed on field. Its
// text is the check's own, which may quote the recorded value; field names
// what failed without quoting it.
type launchRecordFieldError struct {
	field string
	err   error
}

func (e *launchRecordFieldError) Error() string { return e.err.Error() }

func (e *launchRecordFieldError) Unwrap() error { return e.err }

// recordFieldError is err, from the check of a launch record's field.
func recordFieldError(field string, err error) error {
	return &launchRecordFieldError{field: field, err: err}
}

// resumeRefusal is a refusal by verb that names what was asked for and
// carries no state word: the shape of every resume refusal.
func resumeRefusal(verb, arg, format string, args ...any) error {
	return workerRefuse(verb, arg, "", format, args...)
}

// workerTarget is what resolveWorkerTarget found for a verb's argument: the
// workspace, the machine's dispatch permission mode, the launch record and the
// agent's declaration, with the instance path derived from the record.
type workerTarget struct {
	Root         string
	HostMode     string
	WSConfig     *config.WorkspaceConfig
	Record       workspace.LaunchRecord
	Agent        agent.Agent
	Spec         agentplan.LaunchSpec
	Passthrough  []string
	Unset        []string
	InstancePath string
}

// resolveWorkerTarget is the preamble resume and retask share, run before
// either takes the instance's lock: the workspace and machine configuration,
// the launch record arg names (resolveLaunchRecord), the agent's declaration
// and the record's checks. The instance checks that need the lock are
// checkWorkerInstance's, which each verb calls once it holds it.
func resolveWorkerTarget(cmd *cobra.Command, verb, arg string) (workerTarget, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return workerTarget{}, fmt.Errorf("niwa: error: getting working directory: %w", err)
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return workerTarget{}, fmt.Errorf("niwa: error: classifying working directory: %w", err)
	}
	if class.WorkspaceRoot == "" {
		// The text is the one these commands always printed; under --json
		// the reason is not-in-workspace, the word stop and cleanup give.
		return workerTarget{}, enginebase.Refuse(clidoc.ReasonNotInWorkspace, "not inside a niwa workspace; run %s from within a workspace", verb)
	}
	root := class.WorkspaceRoot

	hostMode, err := machineHostMode()
	if err != nil {
		return workerTarget{}, err
	}

	wsConfig, err := loadWorkerWorkspaceConfig(root, verb, arg)
	if err != nil {
		return workerTarget{}, err
	}
	t, err := resolveWorkerAt(root, wsConfig, verb, arg)
	if err != nil {
		return workerTarget{}, err
	}
	if err := applyHostMode(&t, verb, arg, hostMode); err != nil {
		return workerTarget{}, err
	}
	return t, nil
}

// machineHostMode is the machine half of the host-mode step resume and retask
// share, the checks dispatch makes at its (2a) with the same refusals: the
// configuration loads, its dispatch permission mode is one Claude Code
// accepts, and its authority keys hold valid values. It returns the mode.
func machineHostMode() (string, error) {
	cfgPath := globalConfigPathForError()
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return "", fmt.Errorf("niwa: error: loading %s: %w", cfgPath, err)
	}
	hostMode, err := gc.DispatchPermissionMode()
	if err != nil {
		return "", fmt.Errorf("niwa: error: %w (in %s)", err, cfgPath)
	}
	if err := checkMachineAuthority(gc, cfgPath); err != nil {
		return "", err
	}
	return hostMode, nil
}

// applyHostMode is the worker half of the host-mode step: it sets t's host
// mode and refuses one the agent's declaration can't order against the
// recorded mode.
func applyHostMode(t *workerTarget, verb, arg, hostMode string) error {
	t.HostMode = hostMode
	if hostMode != "" && !slices.Contains(t.Spec.PermissionModes, hostMode) {
		return workerRefuse(verb, arg, retaskPolicyTightened,
			"the current [global] dispatch_permission_mode %q can't be ordered against the recorded mode; %s orders only %s",
			hostMode, verb, strings.Join(t.Spec.PermissionModes, ", "))
	}
	return nil
}

// loadWorkerWorkspaceConfig loads the workspace configuration, which decides
// which environment names a record may carry and the permissions posture, so
// a configuration that can't be read refuses rather than checking against
// nothing.
func loadWorkerWorkspaceConfig(root, verb, arg string) (*config.WorkspaceConfig, error) {
	path := filepath.Join(root, workspace.StateDir, workspace.WorkspaceConfigFile)
	loaded, err := config.Load(path)
	if err != nil {
		return nil, workerRefuse(verb, arg, retaskStateUnknown, "loading the workspace configuration %s: %v", path, err)
	}
	return loaded.Config, nil
}

// resolveWorkerAt resolves arg to its launch record under root and checks the
// record against the agent's declaration and the workspace's passthrough list.
// The agent must declare the verb: a resume-launch for resume, a retask
// delivery for retask.
func resolveWorkerAt(root string, wsConfig *config.WorkspaceConfig, verb, arg string) (workerTarget, error) {
	rec, err := resolveLaunchRecord(root, verb, arg)
	if err != nil {
		return workerTarget{}, err
	}
	ag, err := agent.ParseAgent(rec.Agent)
	if err != nil {
		// The agent name is unchecked record text, so the document names the
		// record and not the value.
		return workerTarget{}, &workerRefusal{
			Verb:      verb,
			Target:    arg,
			State:     retaskAgentUnsupported,
			Detail:    fmt.Sprintf("the launch record names agent %q, which niwa doesn't know", rec.Agent),
			DocDetail: fmt.Sprintf("launch record %s: it names an agent niwa doesn't know", rec.DispatchID),
		}
	}
	spec, ok := enginebase.DispatchLaunchSpec(ag)
	switch verb {
	case verbRetask:
		if !ok || spec.RetaskDelivery == agentplan.RetaskNone || len(spec.ResumeLaunchArgs) == 0 {
			return workerTarget{}, workerRefuse(verb, arg, retaskAgentUnsupported,
				"niwa can't retask a %s worker: the agent declares no way to hand a worker its next task in the same session", ag)
		}
	default:
		// Resume leaves the state word out of its text, so the word reaches
		// only the --json document.
		if !ok || len(spec.ResumeLaunchArgs) == 0 || len(spec.PermissionModes) == 0 {
			return workerTarget{}, workerRefuse(verb, arg, retaskAgentUnsupported, "niwa can't resume a %s worker", ag)
		}
	}
	passthrough, unset := dispatchEnvLists(wsConfig)
	// A record that fails a check refuses with the check's text, which may
	// quote a recorded value; its --json document names only the field.
	profile, err := resolveRecordProfile(rec, wsConfig, ag)
	if err != nil {
		return workerTarget{}, launchRecordRefusal(verb, arg, rec.DispatchID, "dispatch profile", err)
	}
	if err := validateLaunchRecord(rec, spec, passthrough, profile); err != nil {
		// Every failure validateLaunchRecord returns today names its field;
		// contents covers one that doesn't, so the refusal still names no
		// recorded value.
		field := "contents"
		var fe *launchRecordFieldError
		if errors.As(err, &fe) {
			field = fe.field
		}
		return workerTarget{}, launchRecordRefusal(verb, arg, rec.DispatchID, field, err)
	}
	if err := checkRecordedSessionStateDir(rec); err != nil {
		return workerTarget{}, launchRecordRefusal(verb, arg, rec.DispatchID, "session-state directory", err)
	}
	if err := checkRecordedEnvironmentDirs(verb, arg, filepath.Join(root, rec.InstanceName), rec); err != nil {
		return workerTarget{}, err
	}
	return workerTarget{
		Root:        root,
		WSConfig:    wsConfig,
		Record:      rec,
		Agent:       ag,
		Spec:        spec,
		Passthrough: passthrough,
		Unset:       unset,
		// The instance path is derived, never read from the record.
		InstancePath: filepath.Join(root, rec.InstanceName),
	}, nil
}

// checkRecordedEnvironmentDirs runs dispatch's directory and plugin checks
// again on the launch environment rec carries, so a PATH or plugin directory
// that was removed, replaced or opened to everyone since the dispatch refuses
// before verb launches or wakes anything. A record with no environment passes
// unchecked, as it did before the field existed. The refusal carries
// dispatch's environment-unusable word and its text names the directory; the
// flag dispatch's text starts with is left out, since nobody passed it here.
// Its --json document names no recorded value, as the other record checks'
// documents don't.
//
// A recorded plugin directory under the instance, or under the workspace
// root's managed copies of marketplaces, is a declared plugin's copy as apply
// listed it, so it gets dispatch's check on that copy again
// (checkRecordedDeclaredCopies) and is followed to wherever it resolves now.
func checkRecordedEnvironmentDirs(verb, arg, instancePath string, rec workspace.LaunchRecord) error {
	env := rec.Environment
	if env == nil {
		return nil
	}
	names, err := checkEnvironmentDirs(env.PathDirs, env.PluginDirs)
	if err == nil {
		err = checkRecordedDeclaredCopies(instancePath, env.PluginDirs, names)
	}
	if err == nil {
		return nil
	}
	problem := err.Error()
	var unusable *launchplan.UnusableError
	if errors.As(err, &unusable) {
		problem = unusable.Problem()
	}
	return &workerRefusal{
		Verb:      verb,
		Target:    arg,
		State:     clidoc.ReasonEnvironmentUnusable,
		Detail:    fmt.Sprintf("launch record %s: its launch environment can't be used: %s", rec.DispatchID, problem),
		DocDetail: fmt.Sprintf("launch record %s: a PATH or plugin directory its launch environment holds fails the checks niwa dispatch makes", rec.DispatchID),
	}
}

// checkRecordedDeclaredCopies runs dispatch's check on a declared plugin's
// copy (launchplan.DeclaredCopyCheck) over each recorded plugin directory that is one:
// a path under the instance, or under the workspace root's managed copies of
// marketplaces, as written. The record keeps the path apply listed, so the
// check resolves it as it stands now, the way the launch will. names are the
// plugin names the directories' manifests give, in the same order. A
// caller's own plugin directory lies elsewhere and gets only the checks
// checkEnvironmentDirs made. Every refusal is an *launchplan.UnusableError
// naming the plugin.
func checkRecordedDeclaredCopies(instancePath string, pluginDirs, names []string) error {
	managedRoot := workspace.InstanceManagedMarketplacesRoot(filepath.Clean(instancePath))
	var instanceRepos map[string]bool
	if state, err := workspace.LoadState(instancePath); err == nil {
		instanceRepos = make(map[string]bool, len(state.Repos))
		for repo := range state.Repos {
			instanceRepos[repo] = true
		}
	}
	for i, dir := range pluginDirs {
		if !launchplan.UnderInstance(instancePath, dir) && (managedRoot == "" || !launchplan.WithinDir(managedRoot, dir)) {
			continue
		}
		if _, err := launchplan.CheckPluginCopy(launchplan.DeclaredCopyCheck(names[i], dir, instancePath, instanceRepos)); err != nil {
			return launchplan.DeclaredPluginsUnusable("plugin %s: %v", launchplan.QuoteEntry(names[i]), err)
		}
	}
	return nil
}

// checkWorkerInstance is the instance check both verbs make once they hold
// the instance's lock: whether the instance is there (present), refusing when
// something else occupies its path, and where the session's transcript is
// (findWorkerTranscript). sessionID is the id the session runs under, jobID
// the one its job state is kept under.
func checkWorkerInstance(verb, arg, instancePath, instanceName, sessionID, jobID string) (bool, sessiontranscript.Found, error) {
	present, err := instancePresent(instancePath, instanceName)
	if err != nil {
		return false, sessiontranscript.Found{}, workerRefuse(verb, arg, retaskInstanceOccupied, "%v", err)
	}
	home := enginebase.HomeDir()
	if home == "" {
		return false, sessiontranscript.Found{}, workerRefuse(verb, arg, retaskStateUnknown, "the home directory can't be resolved, so the session's transcript can't be checked")
	}
	found, err := findWorkerTranscript(verb, arg, home, instancePath, sessionID, jobID)
	if err != nil {
		return false, found, err
	}
	return present, found, nil
}

func runResume(cmd *cobra.Command, args []string) error {
	arg := args[0]
	stderr := cmd.ErrOrStderr()
	out := cmd.OutOrStdout()
	// A command without the flag (a test's bare cobra.Command) reads false.
	jsonOut, _ := cmd.Flags().GetBool(resumeJSONFlag)
	request := map[string]string{"target": arg}
	// refuse prints the refusal document under --json and returns err
	// itself, so standard error and the exit code don't change.
	refuse := func(err error) error {
		return emitRefusalIfJSON(jsonOut, out, verbResume, request, err)
	}
	// Under --json standard output holds the document alone, so the lines
	// about a restored instance go to standard error.
	restoreOut := out
	if jsonOut {
		restoreOut = stderr
	}

	prompt := ""
	if len(args) == 2 {
		prompt = args[1]
		promptErr := validateDispatchPrompt(prompt)
		if promptErr == nil && (len(prompt) > maxArgStringBytes || strings.ContainsRune(prompt, 0)) {
			promptErr = resumeRefusal(verbResume, arg, "the prompt must fit in one argument and hold no NUL byte")
		}
		if promptErr != nil {
			_ = emitRefusalIfJSON(jsonOut, out, verbResume, request, &commandLineError{err: promptErr})
			return promptErr
		}
	}

	t, err := resolveWorkerTarget(cmd, verbResume, arg)
	if err != nil {
		return refuse(err)
	}
	root, rec, spec, ag := t.Root, t.Record, t.Spec, t.Agent
	wsConfig, hostMode, unset, instancePath := t.WSConfig, t.HostMode, t.Unset, t.InstancePath

	// The instance's lock comes before every check about the instance and is
	// held until resume returns, through the restore, the mapping write, the
	// launch and the capture. A destroy, a reap or another resume can't act on
	// the instance between resume finding the session not running and
	// launching into it. A restore that fails later is rolled back under this
	// same hold, which is why the lock is never taken inside the destroy seam.
	release, err := instancelock.Take(instancePath, "resume")
	if err != nil {
		return refuse(resumeRefusal(verbResume, arg, "%s", instancelock.Reason(err)))
	}
	defer release()

	// An earlier resume may have stopped part way through moving the
	// session's records to a new id. That move is finished before anything
	// else, so every check below reads the id the session has now.
	settleCtx := cmd.Context()
	if settleCtx == nil {
		settleCtx = context.Background()
	}
	settledFrom := rec.SessionID
	rec, settled, err := settleRekey(settleCtx, root, arg, instancePath, rec)
	if err != nil {
		return refuse(err)
	}
	// The refusals below name a command to run next, and after the move the
	// old id no longer names the session. retaskWouldTake judges the record t
	// holds, so t gets the moved one: the old id has no session record now.
	target, settledNote := arg, ""
	if settled {
		t.Record = rec
		target = rec.InstanceName
		settledNote = fmt.Sprintf("niwa finished moving session %s's records to %s, the id an earlier resume continued it under; ", settledFrom, rec.SessionID)
		fmt.Fprintf(stderr, "niwa resume: finished moving session %s's records to %s, the id an earlier resume continued it under\n", settledFrom, rec.SessionID)
	}
	next := shellword.Token(target)

	present, transcript, err := checkWorkerInstance(verbResume, arg, instancePath, rec.InstanceName, rec.SessionID, rec.SessionID)
	if err != nil {
		return refuse(err)
	}
	// Claude Code finds a session from the directory its transcript belongs
	// to: the instance root, or the worktree its transcript was moved to.
	launchDir := transcript.Dir
	home := enginebase.HomeDir()

	rows, err := removalpass.ListClaudeSessionsFunc(cmd.Context())
	if err != nil {
		return refuse(resumeRefusal(verbResume, arg, "could not list Claude Code's sessions to check whether session %s is running (%v)", rec.SessionID, err))
	}
	// A session its agent resumed under a new id is listed under that id, and
	// a row under either is this session's.
	running := removalpass.ResumedRunningID(rec.SessionID, instancePath, root)
	jobID := ""
	if m, err := workspace.ReadSessionMapping(root, rec.SessionID); err == nil {
		jobID = m.Handle
	}
	for _, id := range []string{rec.SessionID, running} {
		if sessionOpenElsewhere(rows, id, jobID) {
			return refuse(workerRefuse(verbResume, arg, retaskOpenElsewhere, "%s%s", settledNote, openElsewhereReason(id)))
		}
	}
	for _, r := range rows {
		if r.SessionID != rec.SessionID && r.SessionID != running {
			continue
		}
		if r.Running() {
			// A worker retask refuses as it is now isn't sent there: one whose
			// job state can't be read or reads failed, say, or one on hold.
			reason := settledNote + removalpass.RunningSessionReason(r, workspace.SessionMapping{SessionID: rec.SessionID, SessionName: rec.SessionName})
			lastMessage := fmt.Sprintf("read what it said last with niwa sessions %s --last-message", next)
			if !present {
				return refuse(resumeRefusal(verbResume, arg, "%s, and its instance is gone; %s", reason, lastMessage))
			}
			if err := retaskWouldTake(cmd.Context(), t, target, rows); err != nil {
				return refuse(resumeNorRetask(arg, reason+"; "+lastMessage, err))
			}
			return refuse(resumeRefusal(verbResume, arg, "%s; hand it its next task with niwa retask %s <prompt> once its turn ends, or %s",
				reason, next, lastMessage))
		}
		// Claude Code still lists the stopped session's job entry and keeps
		// its launch options with it, so a resume that passes flags of its
		// own starts a copy rather than continuing it (#461). Continuing it in
		// place is retask's job, which the refusal names only when retask
		// would take the session. An instance that is gone is still resume's:
		// it restores the instance and launches into it.
		if present {
			if err := retaskWouldTake(cmd.Context(), t, target, rows); err != nil {
				return refuse(resumeNorRetask(arg, fmt.Sprintf("%sClaude Code still lists the job entry of session %s, which is stopped, and a resume would start a copy of it", settledNote, rec.SessionID), err))
			}
			return refuse(resumeRefusal(verbResume, arg,
				"%sClaude Code still lists the job entry of session %s, which is stopped, and a resume would start a copy of it; hand it its next task in the same session with niwa retask %s <prompt>",
				settledNote, rec.SessionID, next))
		}
	}
	if err := refuseUnplacedRunning(root, arg, instancePath, rec, rows, rec.SessionID, running); err != nil {
		return refuse(err)
	}

	bin, err := lookAgentBinary(spec.Binary)
	if err != nil {
		return refuse(resumeRefusal(verbResume, arg, "%s binary not found in PATH", spec.Binary))
	}

	// Every check has passed. From here on the work is restoring, mapping
	// and launching.
	restored := false
	posture := ""
	if present {
		// An instance resume didn't provision: its posture counts only when
		// the one it recorded equals the one the configuration gives now, so
		// the workspace rung (which reads "bypass") applies only when both
		// say it and neither can loosen the other.
		if st, err := workspace.LoadState(instancePath); err == nil && st.ClaudePermissions == workspace.PermissionsPosture(wsConfig) {
			posture = st.ClaudePermissions
		}
	} else {
		// Only a restore builds a GitHub client; resuming into an instance
		// that is there never reads the address.
		if err := githubclient.Check(); err != nil {
			return refuse(workerRefuse(verbResume, arg, clidoc.ReasonGitHubAPIURLInvalid, "%v", err))
		}
		res, err := provisionInstanceNamedFunc(cmd.Context(), root, rec.InstanceName)
		fmt.Fprint(stderr, keyreport.RenderText(res.Keys))
		renderNotices(stderr, res.Notices)
		if err != nil {
			return refuse(resumeRefusal(verbResume, arg, "restoring instance %s: %v", rec.InstanceName, err))
		}
		restored = true
		// Provisioned moments ago by this process, so its recorded posture
		// is the current one, overlay included.
		if st, err := workspace.LoadState(instancePath); err == nil {
			posture = st.ClaudePermissions
		}
		fmt.Fprintf(restoreOut, "Restored instance %s\n", instancePath)
		for _, line := range restoredCommits(instancePath) {
			fmt.Fprintf(restoreOut, "  %s\n", line)
		}
		fmt.Fprintln(restoreOut, "  unpushed work from the destroyed instance isn't restored: each repository is cloned at its current remote state")
		// The instance's authority record went with it; the root copy
		// still holds it, every change and its history included. It goes
		// back before the notice step below, which then advances noticed
		// in both copies, and before anything can roll the restore back.
		restoreAuthorityRecord(stderr, root, instancePath, rec.DispatchID)
	}
	// rollback destroys the instance without asking the removal rule, unlike
	// dispatch's rollback and watch's. That is safe because it only ever
	// removes an instance this process restored moments ago, whose clones are
	// at their remote state, and every call comes before a launch succeeded:
	// a resume command that can't be built, a failed mapping or ledger write,
	// and a launch whose launcher exited with an error, which starts no
	// worker. No session has worked there, so nothing in it is unique. A call
	// added after a successful launch would break that and has to go through
	// keptByRule first.
	rollback := func() {
		if restored {
			_ = destroyInstanceFunc(instancePath)
		}
	}

	// A change to the session's authority it hasn't been told of goes ahead
	// of the prompt, or is the prompt when none was given, taken the way the
	// retask core takes it: under the record's lock, inside the instance lock
	// held above, advancing change.noticed in both copies. untell puts
	// noticed back on every path that ends without a launched worker, so the
	// notice stays pending for the next wake. A record that can't be read or
	// rewritten costs the notice, not the resume. The root copy is read
	// first, without the record's lock, so a record with nothing pending, or
	// a dispatch that never wrote one, takes no lock and warns of nothing.
	untell := func() {}
	if authority.ValidDispatchID(rec.DispatchID) && authorityNoticePending(root, rec.DispatchID) {
		room := maxArgStringBytes
		if prompt != "" {
			room -= len(prompt) + len("\n\n")
		}
		notice, undo, err := takeAuthorityNotice(root, instancePath, rec.DispatchID, room)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "niwa: warning: the authority change notice for session %s wasn't taken (%v), so it stays pending for the next wake\n", rec.SessionID, err)
		case undo != nil:
			untell = undo
			if prompt == "" {
				prompt = notice
			} else {
				prompt = notice + "\n\n" + prompt
			}
		}
	}
	undoLaunch := func() {
		untell()
		rollback()
	}

	current, _ := launchplan.DerivePermissionMode("", hostMode, posture, spec.Flags)
	mode, downgraded := stricterPermissionMode(spec.PermissionModes, rec.PermissionMode, current)
	if downgraded {
		fmt.Fprintf(stderr, "niwa resume: launching with --permission-mode %s, the mode current policy gives, instead of the recorded %s, which is more permissive\n",
			mode, displayMode(rec.PermissionMode))
	}

	// An agent with no hook to hand the session its authority block again
	// gets it ahead of the prompt, rendered for the mode it relaunches with.
	sent := authorityWakePrompt(spec, root, instancePath, rec.DispatchID, mode, prompt)
	// A Claude session started at the instance root gets its block from the
	// resume hook there. A retask wake shortly before may have left the
	// marker that tells that hook to stay quiet, so the marker goes.
	if !spec.AuthorityInPrompt {
		_ = workspace.ClearWakeAuthority(root, rec.SessionID)
		if launchDir != filepath.Clean(instancePath) {
			// That hook is only in the instance root's settings, so a
			// session started in a worktree gets no block from it. The
			// prompt carries the block there instead, rendered for the mode
			// it relaunches with. With no prompt there is nothing to carry
			// it: sending the block alone would start a turn nobody asked
			// for, so the person is told instead.
			if sent != "" {
				sent = dispatchAuthorityPrompt(spec, renderAuthorityBlock(root, instancePath, rec.DispatchID, mode)) + sent
			} else {
				fmt.Fprintf(stderr, "niwa: warning: session %s starts in %s, where no hook hands it its authority block, and there is no prompt to carry it; the session can read its grant with niwa authority check\n", rec.SessionID, launchDir)
			}
		}
	}
	if len(sent) > maxArgStringBytes {
		undoLaunch()
		return refuse(resumeRefusal(verbResume, arg, "the prompt must fit in one argument with the authority block ahead of it"))
	}

	// The command is built before the mapping is written, so a record it
	// can't carry leaves no mapping behind. It needs the mode, and the mode
	// needs a restored instance's posture, so it can't come before the
	// restore; the agent check above already refuses an agent with no
	// resume-launch arguments before anything is restored.
	argv := reentryResumeArgs(spec, resumeLaunch{
		SessionID:      rec.SessionID,
		Workdir:        launchDir,
		PermissionMode: mode,
		SessionName:    rec.SessionName,
		Model:          rec.Model,
		Settings:       rec.Settings,
		PluginDirs:     recordedPluginDirs(rec),
		Prompt:         sent,
	})
	if argv == nil {
		undoLaunch()
		return refuse(resumeRefusal(verbResume, arg, "niwa can't build a resume command for a %s worker with this record", ag))
	}

	// The mapping goes in before the launch, so the reaper's backstop never
	// sees a restored dispatch instance as an unmapped orphan.
	mapping := workspace.SessionMapping{
		SessionID:    rec.SessionID,
		InstanceName: rec.InstanceName,
		InstancePath: instancePath,
		Agent:        string(ag),
		Ephemeral:    true,
		Origin:       workspace.MappingOriginDispatch,
		SessionName:  rec.SessionName,
		DispatchID:   rec.DispatchID,
		// The record's profile, checked against the current config above, so
		// a mapping rewritten after a reap still shows what the worker runs.
		DispatchProfile: rec.DispatchProfile,
		DispatchMode:    rec.DispatchMode,
		// The purpose the worker was launched with, checked above with the
		// rest of the record's environment.
		Purpose: rec.Env[config.DispatchPurposeEnv],
		// The role the worker was dispatched in, from the record dispatch
		// wrote, so a resumed session keeps it.
		DispatchRole: rec.DispatchRole,
		Created:      time.Now().UTC(),
	}
	prev, prevErr := workspace.ReadSessionMapping(root, rec.SessionID)
	if prevErr == nil {
		mapping.Handle = prev.Handle
		mapping.Label = prev.Label
		mapping.ParentSessionID = prev.ParentSessionID
	}
	// The relaunch passes the recorded settings document, so the worker keeps
	// the caller key it was dispatched with, and the mapping keeps its hash.
	mapping.CallerKeySHA256 = recordedCallerKeyHash(rec.Settings)
	// unmap undoes the mapping write when the launch doesn't happen: the
	// mapping that was there before goes back, or none.
	unmap := func() {
		if prevErr == nil {
			_ = workspace.WriteSessionMapping(root, prev)
			return
		}
		_ = workspace.DeleteSessionMapping(root, rec.SessionID)
	}
	if err := workspace.WriteSessionMapping(root, mapping); err != nil {
		undoLaunch()
		return refuse(resumeRefusal(verbResume, arg, "writing the session mapping: %v", err))
	}
	// A mapped session is one a wake pass may have to end a wait for. A
	// resume that is undone below leaves the stamp, which only starts a wake
	// daemon that finds nothing and exits.
	touchWakeNeeded(cmd.ErrOrStderr(), "niwa resume")

	// A prompt goes into the transcript labelled like a person's typing, so
	// it is recorded in the session-state ledger first, and a prompt that
	// can't be recorded isn't sent. A resume with no prompt adds no turn and
	// no entry.
	if prompt != "" {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		if err := workspace.AppendSessionLedger(ctx, root, rec.SessionID, "niwa resume", workspace.LedgerKindResume, time.Now()); err != nil {
			unmap()
			undoLaunch()
			if errors.Is(err, workspace.ErrSessionStateBusy) {
				return refuse(workerRefuse(verbResume, arg, retaskConcurrency, "another niwa command held session %s's state lock, so the prompt couldn't be recorded and nothing was launched", rec.SessionID))
			}
			return refuse(resumeRefusal(verbResume, arg, "the prompt couldn't be recorded in session %s's state (%v), so nothing was launched", rec.SessionID, err))
		}
	}

	env := resumeEnv(os.Environ(), unset, resumeRecordedEnv(root, rec.Env))
	if prompt != "" {
		// Claude Code picks the id the resumed session runs under at launch,
		// and niwa learns it only from the capture below, after the prompt is
		// already in the session. Until the state file moves to that id, the
		// entry just written is readable only under the recorded id, so the
		// session is told which id that is. resumeEnv dropped any inherited
		// value, and the record check refuses a record that carries one.
		env = append(env, config.ResumedFromEnv+"="+rec.SessionID)
	}
	// A downgraded mode goes into the launch record before the launch: the
	// record is what `niwa authority check` and the session-start hook read
	// the session's permission mode from, and the relaunched worker's own
	// hooks can run before this process gets back from the launch, so they
	// must never read the wider mode it no longer has. A launch that fails
	// puts the recorded mode back, since no worker runs in the narrower one.
	// A write that fails here is tried again after the launch, as before.
	recordChanged := false
	unrecordMode := func() {}
	if downgraded {
		narrowed := rec
		narrowed.PermissionMode = mode
		if err := writeLaunchRecordFunc(root, narrowed); err != nil {
			recordChanged = true
		} else {
			recorded := rec
			unrecordMode = func() { _ = writeLaunchRecordFunc(root, recorded) }
		}
		rec.PermissionMode = mode
	}
	// Read before the launch, since the resumed session writes to the same
	// transcript.
	models := readModelDifference(rec.Model, transcript.Path, spec.KnownModels)
	if err := resumeLaunchFunc(cmd.Context(), bin, argv, launchDir, env); err != nil {
		unrecordMode()
		unmap()
		undoLaunch()
		// The error carries what the agent printed, which the document
		// leaves to standard error.
		if launchDir != filepath.Clean(instancePath) && strings.Contains(err.Error(), claudeNotTrusted) {
			trust := fmt.Sprintf("Claude Code doesn't trust %s, the directory the session has to start in; to have it trusted, %s", launchDir, startDirTrustRemedy(instancePath, launchDir))
			return refuse(&documentedError{
				err:    fmt.Errorf("niwa: error: launching the resumed worker: %w\n%s", err, trust),
				detail: "launching the resumed worker failed: " + trust,
			})
		}
		return refuse(&documentedError{
			err:    fmt.Errorf("niwa: error: launching the resumed worker: %w", err),
			detail: "launching the resumed worker failed; the agent's own message is on standard error",
		})
	}

	// The worker now runs in the mode it was launched with. A downgraded mode
	// whose write before the launch failed is written again here, with the
	// capture's below when the id moves and on its own otherwise: a later
	// resume or retask compares against the record too, and neither may read
	// the wider mode the worker no longer has.

	// Capture the job the way dispatch does. Claude Code may report the
	// conversation under a new id; the mapping and the launch record follow
	// it, in the order resume_rekey.go gives. A capture that fails leaves the
	// session mapped under the recorded id, since the worker was started
	// either way; the next resume then finds it in the listing.
	recordedID := rec.SessionID
	sessionID := rec.SessionID
	// shortID is the short id this resume's capture returned. A capture that
	// fails leaves it empty, so the document leaves short_id out rather than
	// report the previous session record's handle, which the relaunch made
	// stale.
	shortID := ""
	recordsRoot := removal.RecordStoreRoot(spec.Records, home, os.Getenv)
	if id, handle, err := dispatchCapture(spec.Records, recordsRoot, launchDir, resumeCaptureTimeout, nil, 0); err != nil {
		fmt.Fprintf(stderr, "niwa: warning: could not confirm the resumed session's id, so it stays mapped as %s: %v\n", rec.SessionID, err)
	} else {
		if id != rec.SessionID {
			// The session's state file follows it to the new id before
			// anything else is re-keyed, so its mode, ledger and checkpoint
			// read the same under the id it now runs as. A move that can't be
			// made would leave the ledger, the resume's own entry included,
			// under an id the session no longer has for the rest of its life,
			// so the resume fails closed instead: the job it just started is
			// stopped and removed, the mapping and the launch record keep the
			// recorded id, and the session can be resumed again.
			//
			// The resumed hook (instance_resumed_hook.go) can fire while this
			// runs. Before the move its entry lands under the recorded id and
			// moves with the file; once the mapping below names the new id it
			// lands there. Between the move and that write it follows the
			// resume tie to the recorded id and makes a new state file there
			// holding only its entry. Nothing reads that file once the move
			// is whole: the old mapping goes and the launch record moves to
			// the new id. The resumed turn then reads as niwa's, claimed by
			// this resume's own entry, never as a person's. And if the
			// mapping write then fails, the move back below finds that file
			// in the way, refuses, and the state stays under the new id,
			// which the refusal says. If the move stops while both ids have
			// a session record, the next resume goes by the running session
			// first, and refuses once that has ended, since both ids then
			// have a state file too.
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if err := workspace.MoveSessionState(ctx, root, rec.SessionID, id, "niwa resume"); err != nil {
				// The mapping that was there before goes back. With none
				// before (a restored instance, say), the one written above
				// stays, under the recorded id, so the instance is still
				// mapped and the next resume finds it.
				left, stopped, kept := withdrawResumedJob(ctx, root, instancePath, id, handle)
				untell()
				if prevErr == nil {
					unmap()
				}
				return refuse(resumeRekeyRefusal(arg, rec.SessionID, id, handle, resumeMoveWhy(err), left, stopped, kept, ""))
			}
		}
		mapping.Handle = handle
		shortID = handle
		if id != rec.SessionID {
			mapping.SessionID = id
			sessionID = id
		}
		if err := writeResumedMappingFunc(root, mapping); err != nil {
			if id == rec.SessionID {
				fmt.Fprintf(stderr, "niwa: warning: could not update the session mapping for %s: %v\n", id, err)
			} else {
				// The state is under the new id now, but the mapping, the
				// launch record and the hold would stay on the recorded one,
				// so the resume fails closed here too: the job is withdrawn,
				// the state goes back to the recorded id and the mapping
				// that was there before is put back, as for a failed move.
				ctx := cmd.Context()
				if ctx == nil {
					ctx = context.Background()
				}
				left, stopped, kept := withdrawResumedJob(ctx, root, instancePath, id, handle)
				untell()
				after := fmt.Sprintf("Its state was moved back to %s, and the session stays resumable under it", rec.SessionID)
				if backErr := workspace.MoveSessionState(ctx, root, id, rec.SessionID, "niwa resume"); backErr != nil {
					after = fmt.Sprintf("Its state couldn't be moved back to %s (%v), so it is still under %s", rec.SessionID, backErr, id)
				}
				if prevErr == nil {
					unmap()
				}
				return refuse(resumeRekeyRefusal(arg, rec.SessionID, id, handle, fmt.Sprintf("its session mapping couldn't be written under the new id (%v)", err), left, stopped, kept, after))
			}
		} else if id != rec.SessionID {
			// A step that fails here only warns, since the session runs.
			// The launch record then stays on the recorded id, which is how
			// the next resume knows the move isn't finished.
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			moved, err := finishRekey(ctx, root, rec, id)
			if err != nil {
				fmt.Fprintf(stderr, "niwa: warning: %v; session %s runs under %s now, and niwa retask refuses it until its records say so; run niwa resume %s again, which finishes moving them and starts nothing while the session runs\n",
					err, rec.SessionID, id, shellword.Token(rec.InstanceName))
			} else {
				rec, recordChanged = moved, false
			}
		}
	}
	if recordChanged {
		if err := writeLaunchRecordFunc(root, rec); err != nil {
			fmt.Fprintf(stderr, "niwa: warning: could not update the launch record %s, so it still holds the permission mode %s rather than %s, the one the session runs in: %v; once that file can be written, the next niwa resume that starts the session works the mode out again and records it\n",
				launchRecordPath(root, rec), displayMode(t.Record.PermissionMode), displayMode(rec.PermissionMode), err)
		}
	}

	// The watcher drops a session's marker once it has recorded the session
	// gone, so it is handed the session again. Nothing here can fail the
	// resume: what goes wrong is one line on stderr.
	watchResumedSession(stderr, home, spec,
		observerMarker(sessionID, rec.DispatchID, root, instancePath, time.Now()), recordedID)

	// The session is running again because somebody asked for it, so a niwa
	// stop of it is over. A resume with no prompt leaves nothing else that
	// says so: it adds no turn and no ledger entry. The note is under the
	// recorded id, and it goes only here, past every refusal and failed
	// launch, which leave the stop standing. One that can't be removed is
	// reported below, once the resume itself has been.
	noteErr := removeStopNoteFunc(root, recordedID)

	// A resume keeps the hold. It can be run by another session, and starting
	// a session again says nothing about whether its question was answered, so
	// the hold ends only when the session or a person lifts it. It is read
	// under the id the resumed session ended up with, where a re-key moved
	// it, or under the recorded id when that move failed.
	hold := sessionlist.Hold(root, sessionID)
	holdID := sessionID
	if hold == nil && recordedID != sessionID {
		hold = sessionlist.Hold(root, recordedID)
		holdID = recordedID
	}
	// The checkpoint is saved where the ledger is. A state move that failed
	// refused the resume above, so here the ledger is always under sessionID,
	// and the refresh can't save niwa's own resume prompt as a person's turn.
	refreshCtx := cmd.Context()
	if refreshCtx == nil {
		refreshCtx = context.Background()
	}
	refreshActivityCheckpointByID(refreshCtx, root, sessionID, "resume", stderr)
	// noteLeft is the error of a resume that worked and couldn't end the niwa
	// stop: the session runs, but no part of niwa that acts by itself wakes it
	// once it is down, so it isn't reported as a plain success.
	noteLeft := func() error {
		return &documentedError{
			err: fmt.Errorf("niwa: error: session %s was resumed and is running, but the note niwa stop left for it couldn't be removed (%w), so niwa still treats it as stopped on purpose and won't wake it by itself; a turn a person types in it ends that, and so does removing %s",
				sessionID, noteErr, filepath.Join(workspace.StopNoteDir(root), recordedID+".json")),
			detail: fmt.Sprintf("session %s was resumed and is running, but the note niwa stop left for it couldn't be removed, so niwa still treats it as stopped on purpose and won't wake it by itself; a turn a person types in it ends that, and so does removing the note", sessionID),
		}
	}
	if jsonOut && noteErr != nil {
		return refuse(noteLeft())
	}
	if jsonOut {
		doc := resumeDoc{
			Schema: clidoc.KindResume,
			// Built from the record's fields and the capture alone, never
			// from the recorded environment or settings document.
			Session: sessionlist.Identity(sessionlist.Candidate{
				DispatchID:    rec.DispatchID,
				SessionID:     sessionID,
				ShortID:       shortID,
				SessionName:   rec.SessionName,
				InstanceName:  rec.InstanceName,
				InstancePath:  instancePath,
				WorkspaceRoot: root,
				Agent:         string(ag),
			}),
			Restored:       restored,
			PermissionMode: mode,
			Models:         models,
		}
		doc.Session.HeldForPerson = hold
		if sessionID != recordedID {
			doc.ResumedFrom = recordedID
		}
		return clidoc.Encode(out, doc)
	}
	fmt.Fprintf(out, "Resumed session %s\n", sessionID)
	fmt.Fprintf(out, "  instance: %s\n", instancePath)
	if rec.SessionName != "" {
		fmt.Fprintf(out, "  session name: %s\n", rec.SessionName)
	}
	fmt.Fprintf(out, "  permission mode: %s\n", displayMode(mode))
	printModelDifference(out, models)
	if hold != nil {
		fmt.Fprintf(out, "  held for a person: %s. Resume kept the hold. %s\n",
			holdPhrase(root, holdID, hold, time.Now()), holdLiftText(holdID))
	}
	if noteErr != nil {
		return noteLeft()
	}
	return nil
}

// resolveLaunchRecord finds the one launch record arg names, for verb. It
// matches six identifiers, each exactly and never by prefix, in this order,
// taking the first that matches anything: the instance name, the full
// instance path (an absolute path whose parent is the workspace root), the
// session id, the session name, the short id (the handle a session mapping
// records for the record's session) and the dispatch id. When none matches,
// a session id the dispatched session runs under after its agent resumed it
// under a new id names that session's record (resumedLaunchRecord). No match
// refuses naming the argument, as unknown-target, or as invalid-record when
// the store holds records that fail their file checks
// (uncheckedRecordsRefusal); more than one refuses listing them. The record
// it returns has been read again just before it is acted on
// (ReadLaunchRecordChecked), from a store that passed CheckLaunchStore.
func resolveLaunchRecord(root, verb, arg string) (workspace.LaunchRecord, error) {
	if err := workspace.CheckLaunchStore(root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return workspace.LaunchRecord{}, workerRefuse(verb, arg, retaskUnknownTarget, "no launch record names it")
		}
		return workspace.LaunchRecord{}, workerRefuse(verb, arg, retaskInvalidRecord, "%v", err)
	}
	entries, err := workspace.ListLaunchRecords(root)
	if err != nil {
		return workspace.LaunchRecord{}, workerRefuse(verb, arg, retaskInvalidRecord, "reading the launch store %s: %v", workspace.LaunchDir(root), err)
	}

	// A full instance path names the instance only when its parent is the
	// workspace root, so a path inside an instance, or one outside the
	// workspace that ends in an instance's name, names nothing.
	pathName := ""
	if filepath.IsAbs(arg) {
		clean := filepath.Clean(arg)
		if workspace.CanonicalPath(filepath.Dir(clean)) == workspace.CanonicalPath(root) {
			pathName = filepath.Base(clean)
		}
	}
	// The short id is the handle a session mapping recorded for a session.
	// An unreadable store answers nothing for this identifier rather than
	// refusing the others.
	handleSessions := map[string]bool{}
	if arg != "" {
		if mappings, err := workspace.ListSessionMappings(root); err == nil {
			for _, m := range mappings {
				if m.Handle == arg && m.SessionID != "" {
					handleSessions[m.SessionID] = true
				}
			}
		}
	}

	var matches []workspace.LaunchRecord
	for _, match := range []func(workspace.LaunchRecord) bool{
		func(r workspace.LaunchRecord) bool { return r.InstanceName == arg },
		func(r workspace.LaunchRecord) bool { return pathName != "" && r.InstanceName == pathName },
		func(r workspace.LaunchRecord) bool { return r.SessionID == arg },
		func(r workspace.LaunchRecord) bool { return r.SessionName == arg },
		func(r workspace.LaunchRecord) bool { return handleSessions[r.SessionID] },
		func(r workspace.LaunchRecord) bool { return r.DispatchID == arg },
	} {
		for _, e := range entries {
			if e.Err == nil && arg != "" && match(e.Record) {
				matches = append(matches, e.Record)
			}
		}
		if len(matches) > 0 {
			break
		}
	}
	if len(matches) == 0 {
		matches = resumedLaunchRecord(root, arg, entries)
	}
	switch len(matches) {
	case 0:
		if err := uncheckedRecordsRefusal(verb, arg, uncheckedRecords(entries)); err != nil {
			return workspace.LaunchRecord{}, err
		}
		return workspace.LaunchRecord{}, workerRefuse(verb, arg, retaskUnknownTarget, "no launch record names it")
	case 1:
	default:
		// The human text quotes each record as it reads; the document's
		// detail lists only the values that pass their format checks.
		header := fmt.Sprintf("%d launch records match it:", len(matches))
		var b strings.Builder
		b.WriteString(header)
		checked := make([]sessionlist.Candidate, 0, len(matches))
		for _, m := range matches {
			fmt.Fprintf(&b, "\n  dispatch %s: instance %s, session %s", m.DispatchID, m.InstanceName, m.SessionID)
			if m.SessionName != "" {
				fmt.Fprintf(&b, ", session name %s", m.SessionName)
			}
			checked = append(checked, sessionlist.Candidate{
				SessionID:    m.SessionID,
				DispatchID:   m.DispatchID,
				SessionName:  m.SessionName,
				InstanceName: m.InstanceName,
			})
		}
		return workspace.LaunchRecord{}, &workerRefusal{
			Verb:      verb,
			Target:    arg,
			State:     retaskAmbiguousTarget,
			Detail:    b.String(),
			DocDetail: ambiguousMatchLines(header, checked),
		}
	}
	rec, err := workspace.ReadLaunchRecordChecked(root, matches[0].DispatchID)
	if err != nil {
		return workspace.LaunchRecord{}, strictReadRefusal(verb, arg, matches[0].DispatchID, err)
	}
	return rec, nil
}

// strictReadRefusal is the invalid-record refusal by verb naming arg when the
// second read (ReadLaunchRecordChecked) of the launch record
// dispatchID fails with err. Its text is err's, as it always has been, and
// may quote the record's schema or dispatch id; the detail its --json
// document carries quotes neither. dispatchID is the store's file name, which
// passed the dispatch id check before the read.
func strictReadRefusal(verb, arg, dispatchID string, err error) error {
	return &workerRefusal{
		Verb:      verb,
		Target:    arg,
		State:     retaskInvalidRecord,
		Detail:    fmt.Sprintf("launch record %s: %v", dispatchID, err),
		DocDetail: fmt.Sprintf("launch record %s: it fails the checks niwa %s makes when it reads the record again before acting on it", dispatchID, verb),
	}
}

// uncheckedRecord is a launch store file the listing refused before reading
// it (ErrLaunchRecordUnchecked): id is its file name without ".json", err
// the check it failed.
type uncheckedRecord struct {
	id  string
	err error
}

// uncheckedRecords is every entry the listing refused before reading it, in
// listing order.
func uncheckedRecords(entries []workspace.LaunchRecordEntry) []uncheckedRecord {
	var bad []uncheckedRecord
	for _, e := range entries {
		if errors.Is(e.Err, workspace.ErrLaunchRecordUnchecked) {
			bad = append(bad, uncheckedRecord{strings.TrimSuffix(e.Name, ".json"), e.Err})
		}
	}
	return bad
}

// uncheckedRecordRefusal is the invalid-record refusal by verb naming arg for
// the one launch record bad, which the listing refused before reading it. Its
// text is the failed check's, which quotes nothing from inside the record;
// the detail its --json document carries says the record fails the checks
// made before any read.
func uncheckedRecordRefusal(verb, arg string, bad uncheckedRecord) error {
	return &workerRefusal{
		Verb:      verb,
		Target:    arg,
		State:     retaskInvalidRecord,
		Detail:    fmt.Sprintf("launch record %s: %v", bad.id, bad.err),
		DocDetail: fmt.Sprintf("launch record %s: it fails the checks niwa %s makes before reading a record", bad.id, verb),
	}
}

// uncheckedRecordsRefusal is the invalid-record refusal for an argument no
// checked launch record names while the store holds the records bad, which
// failed the file checks (uncheckedRecords). The listing never reads such a
// record's contents, so the caller can't tell whether it is the one arg
// names; it refuses naming them rather than saying no record names arg,
// which would hide a record left unsafe to read. One such record gives
// uncheckedRecordRefusal; several are listed by dispatch id. It returns nil
// when bad is empty.
func uncheckedRecordsRefusal(verb, arg string, bad []uncheckedRecord) error {
	switch len(bad) {
	case 0:
		return nil
	case 1:
		return uncheckedRecordRefusal(verb, arg, bad[0])
	}
	var detail, doc strings.Builder
	fmt.Fprintf(&detail, "no launch record that passes its checks names it, and %d launch records fail them:", len(bad))
	fmt.Fprintf(&doc, "no launch record that passes its checks names it, and %d launch records fail the checks niwa %s makes before reading a record:", len(bad), verb)
	for _, b := range bad {
		fmt.Fprintf(&detail, "\n  launch record %s: %v", b.id, b.err)
		fmt.Fprintf(&doc, " %s", b.id)
	}
	return &workerRefusal{
		Verb:      verb,
		Target:    arg,
		State:     retaskInvalidRecord,
		Detail:    detail.String(),
		DocDetail: doc.String(),
	}
}

// resolveRecordProfile resolves the dispatch profile rec names against the
// workspace's current config, the zero profile when it names none. A profile
// the config no longer declares, or one that no longer applies to the agent,
// refuses naming the profile: the recorded settings and env were made for it,
// and nothing current says what they should be.
func resolveRecordProfile(rec workspace.LaunchRecord, wsConfig *config.WorkspaceConfig, ag agent.Agent) (dispatchLaunchProfile, error) {
	if rec.DispatchProfile == "" {
		return dispatchLaunchProfile{}, nil
	}
	if !config.ValidProfileName(rec.DispatchProfile) {
		return dispatchLaunchProfile{}, fmt.Errorf("dispatch profile %q is not a profile name", rec.DispatchProfile)
	}
	profile, err := resolveDispatchProfile(rec.DispatchProfile, wsConfig, ag)
	if err != nil {
		return dispatchLaunchProfile{}, fmt.Errorf("the recorded dispatch profile %q doesn't resolve in the current config: %w", rec.DispatchProfile, err)
	}
	// The compaction window is the one profile key a relaunch takes from the
	// record rather than the current config: a worker keeps the window it
	// launched with when the profile's auto_compact_window is added, changed
	// or removed since. It leaves the comparison here, and checkResumeEnv
	// checks the recorded value on its own.
	for _, n := range agentplan.SettingsOnlyProfileEnvNames() {
		delete(profile.Env, n)
	}
	return profile, nil
}

// validateLaunchRecord checks every field of rec a resume acts on, against
// the agent's declaration, the workspace's current passthrough list, and the
// record's dispatch profile as it resolves now (the zero profile when the
// record names none). An error it returns is a *launchRecordFieldError naming
// the field that failed.
func validateLaunchRecord(rec workspace.LaunchRecord, spec agentplan.LaunchSpec, passthrough []string, profile dispatchLaunchProfile) error {
	if profile.Name != rec.DispatchProfile {
		return recordFieldError("dispatch profile", fmt.Errorf("internal: the resolved dispatch profile %q is not the recorded %q", profile.Name, rec.DispatchProfile))
	}
	if !workspace.ValidSessionID(rec.SessionID) {
		return recordFieldError("session id", fmt.Errorf("session id %q is not a session id", rec.SessionID))
	}
	if !enginebase.ValidInstanceName(rec.InstanceName) || !removalpass.IsDispatchInstanceName(rec.InstanceName) {
		return recordFieldError("instance name", fmt.Errorf("instance name %q is not a dispatch instance's name", rec.InstanceName))
	}
	if rec.PermissionMode != "" && !slices.Contains(spec.PermissionModes, rec.PermissionMode) {
		return recordFieldError("permission mode", fmt.Errorf("permission mode %q is not one resume can order (%s)", rec.PermissionMode, strings.Join(spec.PermissionModes, ", ")))
	}
	for _, f := range []struct {
		name, value string
		re          *regexp.Regexp
		chars       string
	}{
		{"model", rec.Model, resumeModelRe, "'.', '_', ':', '/', '@', '+', '[', ']' and '-'"},
		{"session name", rec.SessionName, resumeTokenRe, "'.', '_' and '-'"},
	} {
		if f.value == "" {
			continue
		}
		if len(f.value) > maxResumeTokenLen || !f.re.MatchString(f.value) {
			return recordFieldError(f.name, fmt.Errorf("%s %q must start with a letter or digit and hold only letters, digits, %s (at most %d)", f.name, f.value, f.chars, maxResumeTokenLen))
		}
	}
	if err := checkRecordedLaunchEnvironment(rec.Environment); err != nil {
		return recordFieldError("launch environment", err)
	}
	if rec.DispatchMode != "" && !config.ValidDispatchMode(rec.DispatchMode) {
		return recordFieldError("dispatch mode", fmt.Errorf("dispatch mode %q is neither %q nor %q", rec.DispatchMode, config.DispatchModeInteractive, config.DispatchModeAuto))
	}
	launchPath := recordedLaunchPath(rec)
	allowed := func(name string) bool {
		return slices.Contains(config.LaunchSettingsEnvNames, name) || slices.Contains(passthrough, name)
	}
	if err := checkResumeEnv(rec.Env, allowed, profile, rec.DispatchMode, launchPath, false); err != nil {
		return recordFieldError("environment", err)
	}
	if rec.Settings != "" {
		if err := checkResumeSettings(rec.Settings, allowed, profile, rec.DispatchMode, launchPath); err != nil {
			return recordFieldError("settings document", fmt.Errorf("settings: %w", err))
		}
	} else if profile.Name != "" {
		return recordFieldError("settings document", fmt.Errorf("the record names dispatch profile %q but holds no settings document", profile.Name))
	}
	return nil
}

// checkRecordedLaunchEnvironment refuses a recorded launch environment whose
// directories a dispatch would have refused by shape: every one must be a
// non-empty absolute path with no ':' and no control character, and none may
// repeat within its list. A record without one passes.
func checkRecordedLaunchEnvironment(env *workspace.LaunchEnvironment) error {
	if env == nil {
		return nil
	}
	for _, list := range []struct {
		field string
		dirs  []string
	}{
		{"path_dirs", env.PathDirs},
		{"plugin_dirs", env.PluginDirs},
	} {
		seen := make(map[string]bool, len(list.dirs))
		for _, dir := range list.dirs {
			if err := launchplan.CheckEnvironmentEntry(list.field, dir); err != nil {
				return err
			}
			if seen[dir] {
				return fmt.Errorf("%s entry %s is listed more than once", list.field, launchplan.QuoteEntry(dir))
			}
			seen[dir] = true
		}
	}
	return nil
}

// recordedLaunchPath is the PATH a record's launch environment admits: its
// directories joined by ":", then ":", then its base PATH. A record with no
// PATH directories admits none, and its PATH is checked as it always was.
func recordedLaunchPath(rec workspace.LaunchRecord) string {
	if rec.Environment == nil || len(rec.Environment.PathDirs) == 0 {
		return ""
	}
	return launchplan.ComposePath(rec.Environment.PathDirs, rec.Environment.BasePath)
}

// recordedPluginDirs is the plugin directories a record's launch environment
// holds, nil for none.
func recordedPluginDirs(rec workspace.LaunchRecord) []string {
	if rec.Environment == nil {
		return nil
	}
	return rec.Environment.PluginDirs
}

// checkResumeEnv refuses an environment holding a name allowed refuses, or a
// value that is too long or holds a control character. The allowlist is the
// names niwa sets itself and the ones the workspace's current
// [session.dispatch_env] still passes, so a name the workspace stopped
// passing, or one planted in the record, never reaches the worker.
//
// The profile marker and the names a profile sets are admitted only as
// profile resolves now: the marker equal to its name, each profile name equal
// to its value, and every one of them present. With the zero profile none of
// them is admitted, so a record that names no profile can't carry a profile's
// switch to a resumed worker.
//
// The compaction window is checked apart from the profile, since a relaunch
// keeps the recorded one whatever the profile sets now (resolveRecordProfile
// leaves it out of profile). It is admitted only in the settings document's
// env object (inSettings), only on a record that names a profile, and only as
// a decimal integer config.ValidateAutoCompactWindow accepts.
//
// PATH, when the record holds launch-environment PATH directories, is
// admitted only as launchPath exactly: those directories, ":", and the
// recorded base PATH. Nothing else stands in for it, neither an added tail
// nor a passthrough declaration. With launchPath empty PATH is checked like
// any other name.
//
// The dispatch mode is admitted only as the record's mode says: equal to it,
// and present, when the record has one; refused whatever its value when the
// record has none, which is a record written before dispatch set the mode. A
// planted or edited mark never reaches a resumed worker.
func checkResumeEnv(env map[string]string, allowed func(string) bool, profile dispatchLaunchProfile, mode, launchPath string, inSettings bool) error {
	names := make([]string, 0, len(env))
	for n := range env {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		v := env[n]
		switch {
		case n == "PATH" && launchPath != "":
			if v != launchPath {
				return fmt.Errorf("environment variable PATH isn't the recorded launch environment's directories followed by its base PATH")
			}
		case n == config.AutoCompactWindowEnv:
			if !inSettings {
				return fmt.Errorf("environment variable %s is in the record's environment; niwa sets it only in the settings document's env object", n)
			}
			if profile.Name == "" {
				return fmt.Errorf("environment variable %s is one only a dispatch profile sets, and the record names none", n)
			}
			if err := config.ValidateAutoCompactWindow(v); err != nil {
				return fmt.Errorf("environment variable %s is %q, which is %v", n, v, err)
			}
		case n == config.DispatchModeEnv:
			if mode == "" {
				return fmt.Errorf("environment variable %s is set, but the record holds no dispatch mode", n)
			}
			if v != mode {
				return fmt.Errorf("environment variable %s is %q, but the record's dispatch mode is %q", n, v, mode)
			}
		case n == config.CallerKeyEnv:
			// The key dispatch minted for this worker. It rides the settings
			// document alone; the record's Env never holds it.
			if !inSettings {
				return fmt.Errorf("environment variable %s is in the record's environment; niwa sets it only in the settings document's env object", n)
			}
			if !validCallerKey(v) {
				return fmt.Errorf("environment variable %s isn't a caller key niwa dispatch mints", n)
			}
		case n == config.KotoDispatcherAnchorEnv:
			if !config.ValidKotoSessionName(v) {
				return fmt.Errorf("environment variable %s is %q, which isn't a koto session name", n, v)
			}
		case n == config.KotoDispatcherPrefixEnv:
			if !config.ValidKotoWorkspacePrefix(v) {
				return fmt.Errorf("environment variable %s is %q, which isn't 16 lowercase hex digits", n, v)
			}
			if _, ok := env[config.KotoDispatcherAnchorEnv]; !ok {
				return fmt.Errorf("environment variable %s is set, but %s isn't", n, config.KotoDispatcherAnchorEnv)
			}
		case n == config.KotoWakeWatcherEnv:
			if v != config.KotoWakeWatcherNiwa {
				return fmt.Errorf("environment variable %s is %q; niwa sets it only to %q", n, v, config.KotoWakeWatcherNiwa)
			}
		case n == config.KotoWakeWatcherOnEnv:
			if !recordedWakeWatcherOnShape(v) {
				return fmt.Errorf("environment variable %s isn't the absolute path of a wake switch marker (.niwa/wake/on)", n)
			}
			if env[config.KotoWakeWatcherEnv] != config.KotoWakeWatcherNiwa {
				return fmt.Errorf("environment variable %s is set, but %s isn't %q", n, config.KotoWakeWatcherEnv, config.KotoWakeWatcherNiwa)
			}
		case n == config.DispatchPurposeEnv:
			if !lineage.ValidPurpose(v) {
				return fmt.Errorf("environment variable %s is %q, which is neither %q nor %q", n, v, lineage.PurposeDelivery, lineage.PurposeEvaluation)
			}
		case n == config.DispatchProfileEnv:
			if profile.Name == "" {
				return fmt.Errorf("environment variable %s is set, but the record names no dispatch profile", n)
			}
			if v != profile.Name {
				return fmt.Errorf("environment variable %s is %q, but the record names dispatch profile %q", n, v, profile.Name)
			}
		case slices.Contains(config.ProfileEnvNames, n):
			if profile.Name == "" {
				return fmt.Errorf("environment variable %s is one only a dispatch profile sets, and the record names none", n)
			}
			want, ok := profile.Env[n]
			if !ok {
				return fmt.Errorf("environment variable %s is set, but dispatch profile %q doesn't set it now", n, profile.Name)
			}
			if v != want {
				return fmt.Errorf("environment variable %s is %q, but dispatch profile %q sets it to %q now", n, v, profile.Name, want)
			}
		case !allowed(n):
			return fmt.Errorf("environment variable %s is neither one niwa sets nor one the workspace's [session.dispatch_env] passes now", n)
		}
		if len(v) > maxResumeEnvValueLen {
			return fmt.Errorf("environment variable %s is longer than %d bytes", n, maxResumeEnvValueLen)
		}
		if strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return fmt.Errorf("environment variable %s holds a control character", n)
		}
	}
	if _, ok := env[config.DispatchModeEnv]; mode != "" && !ok {
		return fmt.Errorf("the record's dispatch mode is %q, but environment variable %s isn't set", mode, config.DispatchModeEnv)
	}
	if profile.Name == "" {
		return nil
	}
	if _, ok := env[config.DispatchProfileEnv]; !ok {
		return fmt.Errorf("the record names dispatch profile %q, but environment variable %s isn't set", profile.Name, config.DispatchProfileEnv)
	}
	for _, n := range slices.Sorted(maps.Keys(profile.Env)) {
		if _, ok := env[n]; !ok {
			return fmt.Errorf("dispatch profile %q sets environment variable %s now, and the record doesn't hold it", profile.Name, n)
		}
	}
	return nil
}

// checkResumeSettings refuses a settings document holding anything dispatch
// doesn't emit: the remote-control key (true), the cross-session acceptance
// key ("accept"), the MCP approval list (names matching
// authority.MCPServerNamePattern), the env object (checked like the record's own
// environment) and the hooks key holding only the resumed hook
// (checkResumeHooks). Any other key, another hook or a permission rule,
// refuses it.
//
// A dispatch profile's keys are admitted only as profile resolves now, and
// every one of them must be there: the permissions key as a lone deny list of
// names in the tool-name grammar equal to the profile's drop_tools, and each
// other key equal to the profile's value. With the zero profile none of them
// is admitted.
func checkResumeSettings(doc string, allowed func(string) bool, profile dispatchLaunchProfile, mode, launchPath string) error {
	dec := json.NewDecoder(strings.NewReader(doc))
	var keys map[string]json.RawMessage
	if err := dec.Decode(&keys); err != nil {
		return fmt.Errorf("not a JSON object: %v", err)
	}
	if dec.More() {
		return errors.New("trailing data after the JSON object")
	}
	if !strings.HasPrefix(strings.TrimSpace(doc), "{") {
		return errors.New("not a JSON object")
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		raw := keys[k]
		switch k {
		case config.RemoteControlAtStartupKey:
			if !bytes.Equal(bytes.TrimSpace(raw), []byte("true")) {
				return fmt.Errorf("%s must be true", k)
			}
		case config.CrossSessionInboundKey:
			var v string
			if json.Unmarshal(raw, &v) != nil || v != crossSessionInboundAccept {
				return fmt.Errorf("%s must be %q", k, crossSessionInboundAccept)
			}
		case config.EnabledMcpjsonServersKey, config.DisabledMcpjsonServersKey:
			var list []string
			if err := json.Unmarshal(raw, &list); err != nil {
				return fmt.Errorf("%s must be a list of names", k)
			}
			if len(list) > launchplan.MaxMCPServers {
				return fmt.Errorf("%s holds more than %d names", k, launchplan.MaxMCPServers)
			}
			for _, n := range list {
				if !authority.MCPServerNamePattern.MatchString(n) {
					return fmt.Errorf("%s name %q must match %s", k, n, authority.MCPServerNamePattern)
				}
			}
		case "env":
			var env map[string]string
			if err := json.Unmarshal(raw, &env); err != nil {
				return errors.New("env must be an object of string values")
			}
			if err := checkResumeEnv(env, allowed, profile, mode, launchPath, true); err != nil {
				return err
			}
		case profilePermissionsKey:
			if err := checkResumeDenyList(raw, profile); err != nil {
				return err
			}
		case launchHooksKey:
			if err := checkResumeHooks(raw); err != nil {
				return err
			}
		default:
			want, ok := profile.Keys[k]
			if !ok {
				if profile.Name != "" {
					return fmt.Errorf("key %q is not one dispatch emits, and dispatch profile %q doesn't set it now", k, profile.Name)
				}
				return fmt.Errorf("key %q is not one dispatch emits", k)
			}
			if !sameJSON(raw, want) {
				return fmt.Errorf("key %q differs from what dispatch profile %q sets now", k, profile.Name)
			}
		}
	}
	if _, ok := keys["env"]; mode != "" && !ok {
		return fmt.Errorf("the record's dispatch mode is %q, but the document has no env object to carry %s", mode, config.DispatchModeEnv)
	}
	if profile.Name == "" {
		return nil
	}
	if _, ok := keys["env"]; !ok {
		return fmt.Errorf("the record names dispatch profile %q, but the document has no env object to carry %s", profile.Name, config.DispatchProfileEnv)
	}
	for _, k := range slices.Sorted(maps.Keys(profile.Keys)) {
		if _, ok := keys[k]; !ok {
			return fmt.Errorf("dispatch profile %q sets key %q now, and the recorded document doesn't hold it", profile.Name, k)
		}
	}
	return nil
}

// checkResumeDenyList checks a recorded settings document's permissions value.
// Its shape is checked first, whatever the profile says: only a lone deny list
// of names in the tool-name grammar is ever admitted, so an allow list or a
// planted rule never reaches a resumed worker. The list must then equal the
// deny list profile resolves to now, in order.
func checkResumeDenyList(raw json.RawMessage, profile dispatchLaunchProfile) error {
	var perms map[string]json.RawMessage
	if err := json.Unmarshal(raw, &perms); err != nil {
		return fmt.Errorf("%s must be an object holding only a deny list", profilePermissionsKey)
	}
	denyRaw, ok := perms["deny"]
	if !ok || len(perms) != 1 {
		return fmt.Errorf("%s must hold only a deny list", profilePermissionsKey)
	}
	var deny []string
	if err := json.Unmarshal(denyRaw, &deny); err != nil || deny == nil {
		return fmt.Errorf("%s deny must be a list of tool names", profilePermissionsKey)
	}
	for _, n := range deny {
		if err := config.ValidateProfileToolName(n); err != nil {
			return fmt.Errorf("%s deny name %q: %w", profilePermissionsKey, n, err)
		}
	}
	if profile.Name == "" {
		return fmt.Errorf("key %q is one only a dispatch profile emits, and the record names no dispatch profile", profilePermissionsKey)
	}
	want, ok := profile.Keys[profilePermissionsKey].(profileDenyList)
	if !ok {
		return fmt.Errorf("%s holds a deny list, but dispatch profile %q drops no tools now", profilePermissionsKey, profile.Name)
	}
	if !slices.Equal(deny, want.names) {
		return fmt.Errorf("%s deny %q differs from dispatch profile %q's drop_tools now (%q)", profilePermissionsKey, deny, profile.Name, want.names)
	}
	return nil
}

// sameJSON reports whether raw decodes to the same value want encodes to.
func sameJSON(raw json.RawMessage, want any) bool {
	encoded, err := json.Marshal(want)
	if err != nil {
		return false
	}
	var got, exp any
	if json.Unmarshal(raw, &got) != nil || json.Unmarshal(encoded, &exp) != nil {
		return false
	}
	return reflect.DeepEqual(got, exp)
}

// instancePresent reports whether the instance is at path (true), or nothing
// is (false). Anything else there -- a file, a symlink, a directory that
// doesn't hold this instance's state -- is an error: resume never restores
// over it or launches into it.
func instancePresent(path, name string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking %s: %v", path, err)
	}
	occupied := fmt.Errorf("something other than instance %s occupies %s", name, path)
	if !info.IsDir() {
		return false, occupied
	}
	if workspace.ValidateInstanceDir(path) != nil {
		return false, occupied
	}
	st, err := workspace.LoadState(path)
	if err != nil || (st.InstanceName != "" && st.InstanceName != name) {
		return false, occupied
	}
	return true, nil
}

// stricterPermissionMode returns the mode to launch with, and whether it is
// current rather than recorded. order is strictest first. An empty mode is
// the agent's default, which ranks as "default" when the order holds it.
// Both modes must be in order or empty: the caller checks the recorded mode
// and the host's, and launchplan.DerivePermissionMode adds only "bypassPermissions" from
// the posture. A mode outside order would rank as the most permissive.
//
// A downgrade to an empty current mode launches with "default" spelled out
// rather than with no flag: with no flag the agent falls back to whatever
// default mode its own settings name, which could be the permissive mode the
// downgrade exists to take away.
func stricterPermissionMode(order []string, recorded, current string) (string, bool) {
	rank := func(m string) int {
		if m == "" {
			m = "default"
		}
		if i := slices.Index(order, m); i >= 0 {
			return i
		}
		return len(order)
	}
	if rank(current) < rank(recorded) {
		if current == "" && slices.Contains(order, "default") {
			return "default", true
		}
		return current, true
	}
	return recorded, false
}

// displayMode names a permission mode for a message, "none" when no mode is
// passed.
func displayMode(m string) string {
	if m == "" {
		return "none (the agent's default)"
	}
	return m
}

// recordedWakeWatcherOnShape reports whether v has the shape of the
// KOTO_WAKE_WATCHER_ON value a launch sets: an absolute, clean path koto
// would record, ending in .niwa/wake/on. Its home isn't compared with the one
// a resume runs under, for the reason recordedSessionStateDirShape gives: the
// record is relaunched as written, and its settings carry the same value.
func recordedWakeWatcherOnShape(v string) bool {
	return config.ValidWakeWatcherOn(v) && hostdir.IsWakeOnPathShape(v)
}

// resumeEnv is the resumed worker's environment: the parent's, less the
// workspace's unset names, the reap key and an inherited compaction window,
// with the recorded names set to their recorded values. A recorded window
// rides the recorded settings document, never this environment.
//
// The caller's KOTO_DISPATCHER_ANCHOR and KOTO_DISPATCHER_PREFIX are
// removed too: the worker's dispatcher is the one its launch record names,
// and a record that names none (or, written before dispatch set the prefix,
// names the anchor alone) gets nothing from the shell that resumes it.
func resumeEnv(base, unset []string, recorded map[string]string) []string {
	return resumeEnvShaped(base, launchplan.EnvShape{Unset: unset, KotoDispatcher: true, WakeWatcherOn: launchplan.WakeWatcherOnPath()}, recorded)
}

// resumeEnvShaped is resumeEnv with the shaping of base given whole, for a
// wake that removes more than the unset names (a niwa watch continuation
// withholds credentials too). The recorded names are set after the shaping.
func resumeEnvShaped(base []string, shape launchplan.EnvShape, recorded map[string]string) []string {
	proc, _ := launchplan.ShapeEnv(base, shape)
	out := make([]string, 0, len(proc)+len(recorded))
	for _, kv := range proc {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := recorded[name]; ok {
			continue
		}
		out = append(out, kv)
	}
	names := make([]string, 0, len(recorded))
	for n := range recorded {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		out = append(out, n+"="+recorded[n])
	}
	return out
}

// withdrawResumedJob stops and removes the job a resume just started under
// newID, so a resume that can't finish re-keying leaves nothing running. It
// returns "" once the job is stopped and removed, or Claude Code no longer
// lists it, and otherwise why it was left, with whether it had been stopped by
// then. A stopped job whose job directory holds unsaved work, or can't be
// checked for it, is returned instead: it stays, since the removal would
// delete that directory. So is a job that is gone but whose job directory
// stayed (removedDirLeft).
//
// The listing must show newID under the short id the capture returned before
// anything is stopped, the check retask makes, so a short id that now names
// another session is never stopped. The job is then stopped, waited on until
// Claude Code shows it stopped and its process has exited, judged by its job
// directory as the other removals judge one, removed through the same checked
// claude rm every niwa removal uses, and the listing is read once more to
// confirm it's gone.
func withdrawResumedJob(ctx context.Context, root, instancePath, newID, handle string) (left string, stopped bool, kept *keptSession) {
	// unjudged leaves the job before anything looked at its job directory.
	unjudged := func(why string) (string, bool, *keptSession) { return why + lookFirst, stopped, nil }
	if !safeRetaskHandle(handle) || !workspace.ValidSessionID(newID) {
		return unjudged("Claude Code reported it under an id niwa won't pass to a command")
	}
	cc := newClaudeCalls(root)
	defer cc.Close()
	ctx = removalpass.WithClaudeCalls(ctx, cc)
	rows, err := removalpass.ListClaudeSessionsFunc(ctx)
	if err != nil {
		return unjudged("Claude Code's sessions could not be listed before the stop")
	}
	row, ok := findSessionRow(rows, newID)
	if !ok {
		return "", false, nil
	}
	if row.ID == handle {
		row, ok = sightExtraProcess(ctx, row)
	}
	if row.ID != handle {
		return unjudged(fmt.Sprintf("Claude Code lists session %s under another short id than %s, so niwa didn't stop it", newID, handle))
	}
	if !ok {
		return "", false, nil
	}
	// Read before the stop: the stopped row no longer shows the pid.
	proc := observeExtraProcess(row.PID)
	if err := stopSessionFunc(ctx, handle); err != nil {
		return unjudged("Claude Code's stop failed on it")
	}
	list := func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		return removalpass.ListClaudeSessionsFunc(ctx)
	}
	var dirLeft *keptSession
	// afterRemoval is why the job was left once claude rm ran.
	afterRemoval := func(why string) (string, bool, *keptSession) {
		if dirLeft != nil {
			why += "; " + dirLeft.found[0]
		}
		return why, stopped, nil
	}
	settled := waitSessionStopped(ctx, list, newID, handle, retaskSettleBound, retaskSettlePoll)
	switch settled {
	case waitTimedOut:
		return unjudged("its stop didn't settle")
	case waitGone:
		stopped = true
	case waitSettled:
		stopped = true
		if row.PID == 0 {
			return "", stopped, unseenSession(ctx, row)
		}
		if kept := waitExtraExited(ctx, row, proc); kept != nil {
			return "", stopped, kept
		}
		kept, err := judgeExtraSession(ctx, root, instancePath, row)
		if kept != nil {
			return "", stopped, kept
		}
		if err != nil {
			return copyVetRefused(err.Error()), stopped, nil
		}
		if _, err := removalpass.RemoveClaudeSessionFunc(removalpass.WithRemovalSession(ctx, newID), handle); err != nil {
			if kept := inUseSession(ctx, handle, err); kept != nil {
				return "", stopped, kept
			}
			if dirLeft = removedDirLeft(handle, err); dirLeft == nil {
				return claudeRemovalFailed(err), stopped, nil
			}
		}
	}
	rows, err = removalpass.ListClaudeSessionsFunc(ctx)
	if err != nil {
		if settled == waitGone {
			return unjudged("Claude Code's sessions could not be listed after its stop")
		}
		return afterRemoval("Claude Code's sessions could not be listed after its removal")
	}
	if row, still := findSessionRow(rows, newID); still {
		if settled == waitGone {
			// It left the listing after the stop, so nothing was removed.
			stopped = !row.Running()
			return unjudged("Claude Code listed it differently after the stop, so niwa didn't remove it")
		}
		return afterRemoval("Claude Code still lists it after its removal")
	}
	return "", stopped, dirLeft
}

// resumeRekeyRefusal is the refusal for a resume whose job Claude Code ran
// under newID and that couldn't finish re-keying from recordedID: why says
// what failed, left, stopped and kept are withdrawResumedJob's answer, and after, when
// set, is a further sentence on what was put back. With a kept job the refusal
// is copy-kept and carries what the job holds, unless the job is gone and only
// its directory stayed, which the refusal then names.
func resumeRekeyRefusal(arg, recordedID, newID, handle, why, left string, stopped bool, kept *keptSession, after string) error {
	detail := fmt.Sprintf("Claude Code resumed session %s as %s, and %s", recordedID, newID, why)
	if kept != nil {
		if after == "" {
			after = fmt.Sprintf("The session stays resumable under %s", recordedID)
		}
		if kept.dirLeft != "" {
			return resumeRefusal(verbResume, arg, "%s; the resumed job was stopped and removed. %s. %s", detail, kept.dirLeft, after)
		}
		err := workerRefuse(verbResume, arg, retaskCopyKept, "%s; the resumed job was stopped and left in place, because %s. %s Remove that job before resuming again. %s",
			detail, kept.why(), kept.wayOut(), after)
		return withKept(err, []*keptSession{kept})
	}
	switch {
	case left == "" && stopped:
		detail += "; the resumed job was stopped and removed"
	case left == "":
		detail += "; Claude Code no longer lists the resumed job, so niwa had nothing to stop or remove"
	default:
		was, does := "left running", "stops and removes it"
		if stopped {
			was, does = "stopped but not removed", "removes it"
		}
		detail += fmt.Sprintf("; the resumed job was %s because %s. No niwa command reaches it, since no session record names its new id, so a person %s in Claude Code", was, left, does)
		if safeRetaskHandle(handle) {
			detail += fmt.Sprintf(" (short id %s)", handle)
		}
		detail += ", then resumes again"
	}
	if after != "" {
		detail += ". " + after
	} else if left == "" {
		detail += fmt.Sprintf(", and the session stays resumable under %s", recordedID)
	}
	return resumeRefusal(verbResume, arg, "%s", detail)
}

// resumeMoveWhy is what a state move from the recorded id that failed with
// err says in the refusal.
func resumeMoveWhy(err error) string {
	if errors.Is(err, workspace.ErrSessionStateBusy) {
		return "another niwa command held the session's state lock, so its state couldn't be moved to the new id"
	}
	return fmt.Sprintf("its state couldn't be moved to the new id (%v)", err)
}

// restoredCommits lists each repository of a restored instance with the
// commit it was cloned at, as "<group>/<repo> at <commit>".
func restoredCommits(instancePath string) []string {
	gits, _ := filepath.Glob(filepath.Join(instancePath, "*", "*", ".git"))
	sort.Strings(gits)
	var lines []string
	for _, g := range gits {
		repo := filepath.Dir(g)
		rel, err := filepath.Rel(instancePath, repo)
		if err != nil || strings.HasPrefix(filepath.Base(filepath.Dir(repo)), ".") {
			continue
		}
		head, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
		commit := strings.TrimSpace(string(head))
		if err != nil || commit == "" {
			commit = "an unknown commit"
		}
		lines = append(lines, fmt.Sprintf("%s at %s", filepath.ToSlash(rel), commit))
	}
	return lines
}

// realResumeLaunch runs the agent's binary, which backgrounds its own worker
// and exits, so this waits for the hand-off and reads its exit status.
func realResumeLaunch(ctx context.Context, bin string, args []string, dir string, env []string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 2048 {
			msg = msg[len(msg)-2048:]
		}
		if msg != "" {
			return fmt.Errorf("launching %s: %w: %s", filepath.Base(bin), err, msg)
		}
		return fmt.Errorf("launching %s: %w", filepath.Base(bin), err)
	}
	return nil
}
