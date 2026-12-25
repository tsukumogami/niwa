package launchplan

import (
	"errors"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

func TestProgramPermissionMode(t *testing.T) {
	flags := agentplan.LaunchFlags{PermissionMode: "--permission-mode"}
	order := []string{"plan", "default", "acceptEdits", "bypassPermissions"}
	const (
		loose       = clidoc.ReasonPermissionModeTooLoose
		unsupported = clidoc.ReasonPermissionModeUnsupported
	)
	// want is the mode given, or the reason of the refusal after "!".
	check := func(host, recorded, requested, want string, allowed []string) {
		t.Helper()
		got, from, err := ProgramPermissionMode(requested, host, recorded, flags)
		var refused *ProgramModeError
		if errors.As(err, &refused) {
			got = "!" + refused.Reason
			if !slices.Equal(refused.Allowed, allowed) {
				t.Errorf("machine %q, workspace %q, request %q: may name %v, want %v", host, recorded, requested, refused.Allowed, allowed)
			}
		}
		if got != want {
			t.Errorf("machine %q, workspace %q, request %q: got %q, want %q", host, recorded, requested, got, want)
		}
		wantFrom := ""
		switch {
		case err != nil:
		case requested != "":
			wantFrom = "request"
		case host != "":
			wantFrom = "machine"
		case recorded == "bypass":
			wantFrom = "workspace"
		}
		if from != wantFrom {
			t.Errorf("machine %q, workspace %q, request %q: it's from %q, want %q", host, recorded, requested, from, wantFrom)
		}
	}

	for settled, mode := range order {
		allowed := order[:settled+1]
		check(mode, "", "", mode, nil)
		for i, requested := range order {
			want := requested
			if i > settled {
				want = "!" + loose
			}
			check(mode, "bypass", requested, want, allowed)
			if mode == "bypassPermissions" {
				check("", "bypass", requested, want, allowed)
			}
			if mode == "default" {
				check("", "", requested, want, allowed)
			}
		}
		check(mode, "", "auto", "!"+unsupported, allowed)
		check(mode, "", "dontAsk", "!"+unsupported, allowed)
		check(mode, "", "yolo", "!"+clidoc.ReasonRequestInvalid, allowed)
	}
	check("", "", "", "", nil)
	check("", "bypass", "", "bypassPermissions", nil)

	two := order[:2]
	check("auto", "bypass", "", "!"+unsupported, two)
	check("auto", "", "plan", "plan", nil)
	check("auto", "", "default", "default", nil)
	check("auto", "", "acceptEdits", "!"+unsupported, two)
	check("auto", "", "bypassPermissions", "!"+unsupported, two)
	check("auto", "", "auto", "!"+unsupported, two)
	for _, requested := range append([]string{"", "dontAsk"}, order...) {
		check("dontAsk", "bypass", requested, "!"+unsupported, nil)
	}
}

// Over every pair of a recorded and a current mode, a launch with no mode has no
// source either.
func TestProgramResumeModeWithoutAModeHasNoSource(t *testing.T) {
	modes := []string{"", "plan", "default", "acceptEdits", "bypassPermissions"}
	spec := agentplan.LaunchSpec{Flags: agentplan.LaunchFlags{PermissionMode: "--permission-mode"}, PermissionModes: modes[1:]}
	empty := 0
	for _, recorded := range modes {
		for _, host := range append([]string{"auto", "dontAsk"}, modes...) {
			for _, posture := range []string{"", "bypass"} {
				mode, from, _, _ := ProgramResumeMode(recorded, host, posture, spec)
				if mode != "" {
					continue
				}
				empty++
				if from != "" {
					t.Errorf("recorded %q, machine %q, workspace %q: no mode, and it's from %q", recorded, host, posture, from)
				}
			}
		}
	}
	if empty == 0 {
		t.Error("no pair gives a launch without a mode")
	}
}
