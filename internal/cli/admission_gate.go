package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// admitLaunch runs the admission check for a launch that creates a new
// instance under workspaceRoot. A short reading returns an error carrying the
// refusal text, so the caller stops before it creates anything. A failed
// reading prints one skip line to w and lets the launch go ahead, whichever
// level set the floor.
//
// The floor is the machine's when set, else the workspace's
// [session.admission] disk_floor_gib, else the built-in default. A machine
// with [global.admission] enabled = false reads nothing and prints nothing,
// with or without skip. A workspace config that can't be read counts as
// setting no floor here. Every caller must refuse a workspace config that
// doesn't load before calling this; dispatch does so in
// resolveDispatchAuthority and create in admitCreate.
//
// skip is the --skip-admission flag. The check still reads: a short reading
// under skip prints one bypass line and lets the launch go ahead, with no
// refusal and no way-out block (so the verdict-only pass doesn't run). Over the
// floor, or on a failed reading, skip changes nothing.
func admitLaunch(w io.Writer, gc *config.GlobalConfig, workspaceRoot string, skip bool) error {
	return admitLaunchFor(admission.CommandDispatch, w, gc, workspaceRoot, skip)
}

// admitLaunchFor is admitLaunch for the named command (dispatch or create),
// which the machine's admission record names on the line it appends. A refusal
// and a bypass under the floor each leave one line; a bypass over the floor,
// the off switch, a failed reading and a launch over the floor leave none.
func admitLaunchFor(command string, w io.Writer, gc *config.GlobalConfig, workspaceRoot string, skip bool) error {
	if v, short := readAdmission(w, gc, workspaceRoot); short {
		if skip {
			fmt.Fprintln(w, admission.BypassLine(v))
			recordAdmission(command, admission.EventBypassed, v)
			return nil
		}
		err := errors.New(refusalMessage(v, wayOutBlock(workspaceRoot)))
		recordAdmission(command, admission.EventRefused, v)
		return err
	}
	return nil
}

// recordAdmission appends one line to the machine's admission record. A failed
// write is dropped on purpose: it never changes a verdict or a launch, and it
// prints nothing, so stdout, stderr and the exit code are what they are without
// the record.
func recordAdmission(command, event string, v admission.Verdict) {
	_ = admission.Record(command, event, v)
}

// readAdmission resolves the floor, level and off switch and takes the reading,
// for every caller of the check. A failed reading prints the one skip line to w
// and counts as not short. The returned verdict is the first short one, when
// there is one. With the check turned off nothing is read or printed.
func readAdmission(w io.Writer, gc *config.GlobalConfig, workspaceRoot string) (admission.Verdict, bool) {
	settings := admission.Settings{
		MachineDiskFloorGiB: gc.AdmissionDiskFloorGiB(),
		Disabled:            !gc.AdmissionEnabled(),
	}
	if !settings.Disabled {
		if cfg, err := sessionlist.LoadWorkspaceConfig(workspaceRoot); err == nil && cfg != nil {
			settings.WorkspaceDiskFloorGiB = cfg.Session.Admission.DiskFloorGiB
		}
	}
	verdicts := admission.Check(settings, workspaceRoot)
	for _, v := range verdicts {
		if v.Err != nil {
			fmt.Fprintln(w, admission.SkipLine(v))
		}
	}
	return admission.FirstShort(verdicts)
}

// underLaunchFloor reports whether free disk is under the floor a launch in
// workspaceRoot would be held to. It is a reading ahead of the check itself:
// it prints and records nothing, and one that fails, the check turned off, or
// a machine config that doesn't load, is not under it. It knows nothing of
// --skip-admission, which is the caller's to weigh.
func underLaunchFloor(workspaceRoot string) bool {
	gc, err := config.LoadGlobalConfig()
	if err != nil || gc == nil {
		return false
	}
	_, short := readAdmission(io.Discard, gc, workspaceRoot)
	return short
}

// errAdmissionDeferred is the sentinel a watch stage returns when the reading
// is under the floor. The error carries the verdict as an *admissionDeferred.
var errAdmissionDeferred = errors.New("admission deferred")

// admissionDeferred is the error behind errAdmissionDeferred. It carries the
// verdict the defer line prints.
type admissionDeferred struct {
	Verdict admission.Verdict
}

func (e *admissionDeferred) Error() string {
	return fmt.Sprintf("%s: %s %.1f GiB available, floor %d GiB",
		errAdmissionDeferred, e.Verdict.Input, e.Verdict.AvailableGiB(), e.Verdict.FloorGiB)
}

// Is makes errors.Is(err, errAdmissionDeferred) true for the carrier.
func (e *admissionDeferred) Is(target error) bool { return target == errAdmissionDeferred }

// admitWatchStage is the gate for one watch stage. Under the floor it returns
// an *admissionDeferred and prints nothing but a failed reading's skip line,
// to w: no refusal block, no way-out pass, and no bypass.
func admitWatchStage(w io.Writer, gc *config.GlobalConfig, workspaceRoot string) error {
	if v, short := readAdmission(w, gc, workspaceRoot); short {
		recordAdmission(admission.CommandWatch, admission.EventDeferred, v)
		return &admissionDeferred{Verdict: v}
	}
	return nil
}

// admitHookStart is the gate for the SessionStart provisioner. It never
// refuses: under the floor it returns the short verdict and the warning text
// for the session's context, and the caller provisions anyway. A failed reading
// prints the skip line to w, which the hook passes as stderr so stdout stays one
// JSON document. A machine config that doesn't load means no check, no output
// and no verdict; provisioning ignores that error itself. A workspace config
// that doesn't load counts as setting no floor, as in admitLaunch. With the
// check turned off nothing is read.
func admitHookStart(w io.Writer, workspaceRoot string) (admission.Verdict, string, bool) {
	gc, err := config.LoadGlobalConfig()
	if err != nil || gc == nil {
		return admission.Verdict{}, "", false
	}
	v, short := readAdmission(w, gc, workspaceRoot)
	if !short {
		return admission.Verdict{}, "", false
	}
	return v, admission.WarningText(v, scrubWayOutHint(workspaceWayOutHint(workspaceRoot))), true
}

// deferLine is the stdout line for a PR the watch pass deferred.
func deferLine(pr int, v admission.Verdict) string {
	return fmt.Sprintf("niwa watch: deferred PR #%d: %s %.1f GiB available, floor %d GiB",
		pr, v.Input, v.AvailableGiB(), v.FloorGiB)
}

// admitCreate is the gate for `niwa create`. admitLaunch reads the workspace
// config itself and treats one that fails to load as setting no floor, and a
// machine config that fails to load would leave it without the machine's floor
// or off switch, so this refuses both before it calls admitLaunch. A negative
// disk_floor_gib at either level is such a load failure, and the error names
// the key and the file.
func admitCreate(w io.Writer, workspaceConfigPath, workspaceRoot string, skip bool) error {
	if _, err := config.Load(workspaceConfigPath); err != nil {
		return err
	}
	cfgPath := globalConfigPathForError()
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return fmt.Errorf("niwa: error: loading %s: %w", cfgPath, err)
	}
	return admitLaunchFor(admission.CommandCreate, w, gc, workspaceRoot, skip)
}

// refusalMessage joins the refusal text, the way-out block and the two closing
// lines. Both closing lines sit at column 0, launch-anyway first.
func refusalMessage(v admission.Verdict, wayOut string) string {
	return admission.RefusalText(v) + "\n" + wayOut + "\n" +
		admission.LaunchAnywayLine + "\n" + admission.TurnOffLine
}
