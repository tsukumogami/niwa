package launchplan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/dispatchmode"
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
		mode, err := ProgramPermissionMode(requested, host, posture, flags, ProgramLimit{})
		got, from := mode.Mode, mode.From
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

// A launch is never looser than the dispatch the program runs under, for every
// mode that dispatch can be in, everything the machine and the workspace can
// set and every request. The dispatch has the same say there as in niwa
// dispatch, which takes its limit from the same Held.
func TestProgramPermissionModeUnderADispatch(t *testing.T) {
	flags := agentplan.LaunchFlags{PermissionMode: "--permission-mode"}
	under := func(mode string) ProgramLimit {
		return ProgramLimit{Instance: "work+x", Held: &dispatchmode.Held{Dispatchers: []dispatchmode.Dispatcher{{DispatchID: "the-id", Mode: mode}}}}
	}
	for _, running := range []string{"", "plan", "default", "acceptEdits", "bypassPermissions", "auto", "dontAsk"} {
		limit := under(running)
		for _, host := range []string{"", "plan", "default", "acceptEdits", "bypassPermissions", "auto", "dontAsk"} {
			for _, posture := range []string{"", "bypass"} {
				for _, requested := range []string{"", "plan", "default", "acceptEdits", "bypassPermissions", "auto", "dontAsk", "yolo"} {
					name := "dispatch " + running + ", machine " + host + ", workspace " + posture + ", request " + requested
					free, freeErr := ProgramPermissionMode(requested, host, posture, flags, ProgramLimit{})
					got, err := ProgramPermissionMode(requested, host, posture, flags, limit)
					var refused, freely *ProgramModeError
					if errors.As(err, &refused) {
						for _, mode := range refused.Allowed {
							if _, err := ProgramPermissionMode(mode, host, posture, flags, limit); err != nil {
								t.Errorf("%s: the refusal says a request may name %s, which gives %v", name, mode, err)
							}
						}
					}
					switch {
					case errors.As(freeErr, &freely):
						if refused == nil || refused.Reason != freely.Reason {
							t.Errorf("%s: got %v, %v, want the settings' refusal %v", name, got, err, freeErr)
						}
					case refused != nil:
						if requested != "" && limit.Held.Permits(requested) || !strings.Contains(refused.Detail, "the-id") {
							t.Errorf("%s: refused with %q", name, refused.Detail)
						}
					case !limit.Held.Permits(got.Mode):
						t.Errorf("%s: got %q, which that dispatch doesn't allow", name, got.Mode)
					case got.Mode == "" && !limit.Held.Permits("bypassPermissions"):
						t.Errorf("%s: got no mode, which Claude Code's settings could make a wider one", name)
					case got.Mode == free.Mode && got != free, got.Mode != free.Mode && (got.From != "dispatcher" || !strings.Contains(got.Narrowed, "the-id")):
						t.Errorf("%s: got %+v, and with no dispatch %+v", name, got, free)
					}
				}
			}
		}
	}

	const loose, unsupported = clidoc.ReasonPermissionModeTooLoose, clidoc.ReasonPermissionModeUnsupported
	for _, c := range []struct{ running, requested, want string }{
		{"default", "", "default"},
		{"acceptEdits", "", "acceptEdits"},
		{"plan", "", "plan"},
		{"default", "plan", "plan"},
		{"default", "acceptEdits", loose},
		{"auto", "", unsupported},
		{"auto", "default", unsupported},
		{"dontAsk", "plan", "plan"},
	} {
		got, err := ProgramPermissionMode(c.requested, "", "bypass", flags, under(c.running))
		var refused *ProgramModeError
		if errors.As(err, &refused) {
			got.Mode = refused.Reason
		}
		if got.Mode != c.want {
			t.Errorf("under a dispatch in %s, request %q: got %q, want %q", c.running, c.requested, got.Mode, c.want)
		}
	}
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
