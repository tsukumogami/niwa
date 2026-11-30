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
func admitLaunch(w io.Writer, gc *config.GlobalConfig, workspaceRoot string) error {
	settings := admission.Settings{MachineDiskFloorGiB: gc.AdmissionDiskFloorGiB()}
	verdicts := admission.Check(settings, workspaceRoot)
	for _, v := range verdicts {
		if v.Err != nil {
			fmt.Fprintln(w, admission.SkipLine(v))
		}
	}
	if v, short := admission.FirstShort(verdicts); short {
		return errors.New(admission.RefusalText(v) + "\n" + wayOutBlock(workspaceRoot))
	}
	return nil
}
