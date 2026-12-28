package launchplan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// A launch is never looser than the machine and the workspace allow, over every
// mode the machine can set, both postures and every request.
func TestProgramPermissionMode(t *testing.T) {
	flags := agentplan.LaunchFlags{PermissionMode: "--permission-mode"}
	order := []string{"plan", "default", "acceptEdits", "bypassPermissions"}
	const (
		loose       = clidoc.ReasonPermissionModeTooLoose
		unsupported = clidoc.ReasonPermissionModeUnsupported
	)
	// want is the mode given, or the reason of the refusal after "!".
	check := func(host, posture, requested, want string, allowed []string) {
		t.Helper()
		got, from, err := ProgramPermissionMode(requested, host, posture, flags)
		var refused *ProgramModeError
		if errors.As(err, &refused) {
			got = "!" + refused.Reason
			if !slices.Equal(refused.Allowed, allowed) {
				t.Errorf("machine %q, workspace %q, request %q: may name %v, want %v", host, posture, requested, refused.Allowed, allowed)
			}
		}
		if got != want {
			t.Errorf("machine %q, workspace %q, request %q: got %q, want %q", host, posture, requested, got, want)
		}
		wantFrom := ""
		switch {
		case err != nil:
		case requested != "":
			wantFrom = "request"
		case host != "":
			wantFrom = "machine"
		case posture == "bypass":
			wantFrom = "workspace"
		}
		if from != wantFrom {
			t.Errorf("machine %q, workspace %q, request %q: it's from %q, want %q", host, posture, requested, from, wantFrom)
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
	// A mode of the machine's that has no place in the order is never launched
	// with, and one niwa doesn't know is taken for none of the others.
	for _, host := range []string{"dontAsk", "yolo", "Plan"} {
		for _, posture := range []string{"", "bypass"} {
			for _, requested := range append([]string{"", "auto", "dontAsk", "yolo"}, order...) {
				check(host, posture, requested, "!"+unsupported, nil)
			}
		}
	}
	// Any posture but bypass counts as none.
	for _, posture := range []string{"ask", "Bypass", "bypassPermissions"} {
		check("", posture, "", "", nil)
		check("", posture, "default", "default", nil)
		check("", posture, "acceptEdits", "!"+loose, two)
		check("", posture, "bypassPermissions", "!"+loose, two)
	}
	check("", "", "Plan", "!"+clidoc.ReasonRequestInvalid, two)
}

func TestValidRecordModel(t *testing.T) {
	longest := strings.Repeat("m", MaxRecordTokenLen)
	for model, want := range map[string]bool{
		"opus":                  true,
		"claude-sonnet-4-5[1m]": true,
		"vendor/model:tag@b+c":  true,
		longest:                 true,
		longest + "m":           false,
		"":                      false,
		"--model":               false,
		"a b":                   false,
		"a\n":                   false,
	} {
		if got := ValidRecordModel(model); got != want {
			t.Errorf("ValidRecordModel(%q) = %v, want %v", model, got, want)
		}
	}
}
