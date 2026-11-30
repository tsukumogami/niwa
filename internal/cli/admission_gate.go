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
// reading prints one skip line to w and lets the launch go ahead.
//
// skip is the --skip-admission flag. The check still reads: a short reading
// under skip prints one bypass line and lets the launch go ahead, with no
// refusal and no way-out block (so the verdict-only pass doesn't run). Over the
// floor, or on a failed reading, skip changes nothing.
func admitLaunch(w io.Writer, gc *config.GlobalConfig, workspaceRoot string, skip bool) error {
	settings := admission.Settings{MachineDiskFloorGiB: gc.AdmissionDiskFloorGiB()}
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
		return errors.New(admission.RefusalText(v) + "\n" + wayOutBlock(workspaceRoot) + "\n  " + admission.LaunchAnywayLine)
	}
	return nil
}
