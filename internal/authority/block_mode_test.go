package authority_test

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestAnswerPermissionMode: an answer whose mode check calls unknown (no
// launch record read, or no mode at all) renders as unknown, in check's
// words; one that read a record keeps its mode, and a record that passed no
// mode still reads "none passed".
func TestAnswerPermissionMode(t *testing.T) {
	cases := []struct {
		name string
		ans  authority.CheckDoc
		want string
	}{
		{"unrecorded", authority.CheckDoc{State: authority.StateBound, PermissionModeSource: authority.PermissionSourceUnrecorded}, "Permission mode: unknown from unrecorded"},
		{"no mode", authority.CheckDoc{State: authority.StateBound}, "Permission mode: unknown from unrecorded"},
		{"recorded none", authority.CheckDoc{State: authority.StateBound, PermissionMode: authority.PermissionModeNone, PermissionModeSource: authority.PermissionSourceLaunchRecord}, "Permission mode: none passed"},
		{"recorded mode", authority.CheckDoc{State: authority.StateBound, PermissionMode: "plan", PermissionModeSource: authority.PermissionSourceLaunchRecord}, "Permission mode: plan"},
	}
	for _, c := range cases {
		block := authority.RenderBlock(c.ans, authority.AnswerPermissionMode(c.ans))
		if !strings.Contains(block, "\n"+c.want+"\n") {
			t.Errorf("%s: block lacks %q:\n%s", c.name, c.want, block)
		}
	}
}

// TestPermissionModeUnknownIsChecksWording: the block's unknown line and
// check's line say the same words, so a change to either shows here.
func TestPermissionModeUnknownIsChecksWording(t *testing.T) {
	for _, src := range []string{authority.PermissionSourceUnrecorded, authority.PermissionSourceLaunchRecord} {
		got := authority.PermissionModeLine("", src)
		if want := "permission mode: " + authority.PermissionModeUnknown; got != want {
			t.Errorf("check's line for an unknown mode (source %q) is %q, want %q", src, got, want)
		}
	}
}
