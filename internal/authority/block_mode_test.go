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

// TestPermissionModeIsUnknownDecidesEveryReader: one predicate decides
// "unknown" for check's line, the block rendered from a check answer and the
// block rendered from a launch permission, so each says unknown exactly where
// the predicate does.
func TestPermissionModeIsUnknownDecidesEveryReader(t *testing.T) {
	cases := []struct {
		mode, source string
		unknown      bool
	}{
		{"", authority.PermissionSourceUnrecorded, true},
		{"plan", authority.PermissionSourceUnrecorded, true},
		{"", authority.PermissionSourceLaunchRecord, true},
		{authority.PermissionModeNone, authority.PermissionSourceLaunchRecord, false},
		{"plan", authority.PermissionSourceLaunchRecord, false},
	}
	for _, c := range cases {
		if got := authority.PermissionModeIsUnknown(c.mode, c.source); got != c.unknown {
			t.Errorf("PermissionModeIsUnknown(%q, %q) = %v, want %v", c.mode, c.source, got, c.unknown)
		}
		line := authority.PermissionModeLine(c.mode, c.source)
		if got := line == "permission mode: "+authority.PermissionModeUnknown; got != c.unknown {
			t.Errorf("PermissionModeLine(%q, %q) = %q, unknown %v", c.mode, c.source, line, c.unknown)
		}
		ans := authority.CheckDoc{PermissionMode: c.mode, PermissionModeSource: c.source}
		if got := authority.AnswerPermissionMode(ans) == authority.PermissionModeUnknown; got != c.unknown {
			t.Errorf("AnswerPermissionMode(%q, %q) unknown = %v, want %v", c.mode, c.source, got, c.unknown)
		}
	}
	for _, c := range []struct {
		name string
		p    authority.LaunchPermission
		want string
	}{
		{"no record", authority.LaunchPermission{}, authority.PermissionModeUnknown},
		{"record with no mode", authority.LaunchPermission{Found: true}, authority.PermissionModeNone},
		{"record with a mode", authority.LaunchPermission{Found: true, Mode: "plan"}, "plan"},
	} {
		if got := authority.LaunchPermissionMode(c.p); got != c.want {
			t.Errorf("%s: LaunchPermissionMode = %q, want %q", c.name, got, c.want)
		}
		if got, want := authority.LaunchPermissionMode(c.p) == authority.PermissionModeUnknown, authority.PermissionModeText(c.p) == "permission mode: "+authority.PermissionModeUnknown; got != want {
			t.Errorf("%s: LaunchPermissionMode unknown = %v, check's line unknown = %v", c.name, got, want)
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
