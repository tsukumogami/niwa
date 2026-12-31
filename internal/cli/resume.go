package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/modecap"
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
settings and environment dispatch recorded, except when current policy doesn't
let it go on in the recorded permission mode. Then resume launches it in the
mode policy gives, or in default when that one isn't stricter than the recorded
mode, and says so. An optional prompt is passed to the resumed session.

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
close it there, then resume again), while a program that hosts Claude Code
holds the session or its instance (held-by-program: the program ends its hold,
or a person does with niwa hold end), when something other than the instance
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
	// NoProcess is set on a refusal of a worker that reads as mid-turn while
	// Claude Code shows no process for it, so no turn is there to interrupt.
	NoProcess bool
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
	t.HostMode = hostMode
	return t, nil
}

// machineHostMode is the machine's permission mode, which resume and retask
// compare a worker's recorded one with (launchplan.ModeAtWake), after the
// checks dispatch makes at its (2a) with the same refusals: the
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
	profile, err := launchplan.RecordProfile(rec, wsConfig, ag)
	if err != nil {
		return workerTarget{}, launchRecordRefusal(verb, arg, rec.DispatchID, "dispatch profile", err)
	}
	if err := launchplan.CheckRecord(rec, spec, passthrough, profile); err != nil {
		// Every failure launchplan.CheckRecord returns today names its field;
		// contents covers one that doesn't, so the refusal still names no
		// recorded value.
		field := "contents"
		var fe *launchplan.RecordFieldError
		if errors.As(err, &fe) {
			field = fe.Field
		}
		return workerTarget{}, launchRecordRefusal(verb, arg, rec.DispatchID, field, err)
	}
	if err := launchplan.CheckRecordedSessionStateDir(rec); err != nil {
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
// (launchplan.CheckRecordedCopies) and is followed to wherever it resolves now.
func checkRecordedEnvironmentDirs(verb, arg, instancePath string, rec workspace.LaunchRecord) error {
	env := rec.Environment
	if env == nil {
		return nil
	}
	names, err := launchplan.CheckEnvironmentDirs(env.PathDirs, env.PluginDirs)
	if err == nil {
		err = launchplan.CheckRecordedCopies(instancePath, env.PluginDirs, names)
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

	// The hold comes before settleRekey, which writes. No flag waives it.
	if err := refuseHeldStart(verbResume, arg, root, instancePath, rec.DispatchID, rec.SessionID,
		removalpass.ResumedRunningID(rec.SessionID, instancePath, root)); err != nil {
		return refuse(err)
	}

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
	// keptByRule first. The list of protected instances is asked all the same,
	// under the lock held above: an entry can name an instance that was gone.
	rollback := func() {
		if restored && !protectedStays(stderr, root, instancePath) {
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
	mode, kept := launchplan.ModeAtWake(rec.PermissionMode, current)
	modeChanged := mode != rec.PermissionMode
	if modeChanged {
		fmt.Fprintf(stderr, "niwa resume: launching with --permission-mode %s%s\n", mode, resumedModeWhy(rec.PermissionMode, current, mode, kept))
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
				sent = dispatchAuthorityPrompt(spec, renderAuthorityBlock(root, instancePath, rec.DispatchID, mode, nil)) + sent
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
		PluginDirs:     launchplan.RecordedPluginDirs(rec),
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
	// mapping that was there before goes back, or none. A restored instance
	// that stays because the workspace protects it keeps the new one, so it
	// is still mapped and the next resume finds it.
	unmap := func() {
		if prevErr == nil {
			_ = workspace.WriteSessionMapping(root, prev)
			return
		}
		if restored && workspace.CheckProtected(root, instancePath) != nil {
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

	env := launchplan.ResumeEnv(os.Environ(), unset, launchplan.RecordedEnv(root, rec.Env))
	if prompt != "" {
		// Claude Code picks the id the resumed session runs under at launch,
		// and niwa learns it only from the capture below, after the prompt is
		// already in the session. Until the state file moves to that id, the
		// entry just written is readable only under the recorded id, so the
		// session is told which id that is. launchplan.ResumeEnv dropped any inherited
		// value, and the record check refuses a record that carries one.
		env = append(env, config.ResumedFromEnv+"="+rec.SessionID)
	}
	// A changed mode goes into the launch record before the launch: the
	// record is what `niwa authority check` and the session-start hook read
	// the session's permission mode from, and the relaunched worker's own
	// hooks can run before this process gets back from the launch, so they
	// must never read the wider mode it no longer has. A launch that fails
	// puts the recorded mode back, since no worker runs in the narrower one.
	// A write that fails here is tried again after the launch, as before.
	recordChanged := false
	unrecordMode := func() {}
	if modeChanged {
		narrowed := rec
		narrowed.PermissionMode = mode
		if err := launchreg.WriteLaunchRecord(root, narrowed); err != nil {
			recordChanged = true
		} else {
			recorded := rec
			unrecordMode = func() { _ = launchreg.WriteLaunchRecord(root, recorded) }
		}
		rec.PermissionMode = mode
	}
	// Read before the launch, since the resumed session writes to the same
	// transcript.
	models := readModelDifference(rec.Model, transcript.Path, spec.KnownModels)
	before := lookBeforeResume(spec.Records, home, root, instancePath, launchDir, rec.SessionID, rows)
	if err := resumeLaunchFunc(cmd.Context(), bin, argv, launchDir, env); err != nil {
		unrecordMode()
		unmap()
		undoLaunch()
		// The error carries what the agent printed, which the document
		// leaves to standard error.
		if launchDir != filepath.Clean(instancePath) && strings.Contains(childoutput.Text(err), claudeNotTrusted) {
			trust := fmt.Sprintf("Claude Code doesn't trust %s, the directory the session has to start in; to have it trusted, %s", launchDir, launchplan.StartDirTrustRemedy(instancePath, launchDir))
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

	// The worker now runs in the mode it was launched with. A changed mode
	// whose write before the launch failed is written again here, with the
	// capture's below when the id moves and on its own otherwise: a later
	// resume or retask compares against the record too, and neither may read
	// the wider mode the worker no longer has.

	// Capture the job by what the launch changed (resume_capture.go). Claude
	// Code may report the conversation under a new id; the mapping and the
	// launch record follow it, in the order resume_rekey.go gives. A capture
	// that fails leaves the session mapped under the recorded id, since the
	// worker was started either way; the next resume then finds it in the
	// listing.
	recordedID := rec.SessionID
	sessionID := rec.SessionID
	// shortID is the short id this resume's capture returned. A capture that
	// fails leaves it empty, so the document leaves short_id out rather than
	// report the previous session record's handle, which the relaunch made
	// stale.
	shortID := ""
	if id, handle, err := resumeCapture(cmd.Context(), before, resumeCaptureTimeout); err != nil {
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
		if err := launchreg.WriteLaunchRecord(root, rec); err != nil {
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

// displayMode names a permission mode for a message, "none" when no mode is
// passed.
func displayMode(m string) string {
	if m == "" {
		return "none (the agent's default)"
	}
	return m
}

// policyStricter is policyAgainst's answer where current policy is simply the
// tighter of the two.
const policyStricter = "which is stricter"

// policyAgainst says how current, the mode current policy gives, stands to a
// recorded one retask won't keep, in words that follow current's name. mode is
// what a resume launches with instead (launchplan.ModeAtWake).
func policyAgainst(recorded, current, mode string) string {
	switch {
	case current == "dontAsk" && recorded != modecap.Bypass:
		return "which never asks"
	case current == mode || current == "" && mode == modecap.Default:
		return policyStricter
	}
	return "which niwa can't rank against " + displayMode(recorded)
}

// resumedModeWhy is the rest of resume's line about a mode other than the
// recorded one.
func resumedModeWhy(recorded, current, mode string, kept bool) string {
	if kept {
		return ", since the worker has no recorded mode and Claude Code's own settings could name another"
	}
	against := policyAgainst(recorded, current, mode)
	if against == policyStricter {
		return fmt.Sprintf(", the mode current policy gives, instead of the recorded %s, which is more permissive", displayMode(recorded))
	}
	return fmt.Sprintf(" instead of the recorded %s, because current policy gives %s, %s",
		displayMode(recorded), displayMode(current), against)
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
		msg := strings.TrimSpace(childoutput.Scrub(childoutput.Handed(ctx, cmd), string(out)))
		if len(msg) > 2048 {
			msg = msg[len(msg)-2048:]
		}
		err = fmt.Errorf("launching %s: %w", filepath.Base(bin), err)
		if msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
		return childoutput.Said(err, string(out))
	}
	return nil
}
