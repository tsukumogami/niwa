package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/config"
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
// resolveDispatchAuthority.
//
// skip is the --skip-admission flag. The check still reads: a short reading
// under skip prints one bypass line and lets the launch go ahead, with no
// refusal and no way-out block (so the verdict-only pass doesn't run). Over the
// floor, or on a failed reading, skip changes nothing.
func admitLaunch(w io.Writer, gc *config.GlobalConfig, workspaceRoot string, skip bool) error {
	settings := admission.Settings{
		MachineDiskFloorGiB: gc.AdmissionDiskFloorGiB(),
		Disabled:            !gc.AdmissionEnabled(),
	}
	if !settings.Disabled {
		if cfg, err := loadWorkspaceConfig(workspaceRoot); err == nil && cfg != nil {
			settings.WorkspaceDiskFloorGiB = cfg.Session.Admission.DiskFloorGiB
		}
	}
	verdicts := admission.Check(settings, workspaceRoot)
	for _, v := range verdicts {
		if v.Err != nil {
			fmt.Fprintln(w, admission.SkipLine(v))
		}
	}
	if v, short := admission.FirstShort(verdicts); short {
		if skip {
			fmt.Fprintln(w, admission.BypassLine(v))
			return nil
		}
		return errors.New(refusalMessage(v, wayOutBlock(workspaceRoot)))
	}
	return nil
}

// refusalMessage joins the refusal text, the way-out block and the two closing
// lines. Both closing lines sit at column 0, launch-anyway first.
func refusalMessage(v admission.Verdict, wayOut string) string {
	return admission.RefusalText(v) + "\n" + wayOut + "\n" +
		admission.LaunchAnywayLine + "\n" + admission.TurnOffLine
}
