package authority_test

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestAnswerPermissionMode: an answer that read no launch record renders as
// unknown, in check's words; one that read a record keeps its mode, and a
// record that passed no mode still reads "none passed".
func TestAnswerPermissionMode(t *testing.T) {
	cases := []struct {
		name string
		ans  authority.CheckDoc
		want string
	}{
		{"unrecorded", authority.CheckDoc{State: authority.StateBound, PermissionModeSource: authority.PermissionSourceUnrecorded}, "Permission mode: unknown from unrecorded"},
		{"recorded none", authority.CheckDoc{State: authority.StateBound, PermissionMode: authority.PermissionModeNone, PermissionModeSource: authority.PermissionSourceLaunchRecord}, "Permission mode: none passed"},
		{"recorded mode", authority.CheckDoc{State: authority.StateBound, PermissionMode: "plan", PermissionModeSource: authority.PermissionSourceLaunchRecord}, "Permission mode: plan"},
	}
	for _, c := range cases {
		block := authority.RenderBlock(c.ans, authority.AnswerPermissionMode(c.ans))
		if !strings.Contains(block, "\n"+c.want+"\n") {
			t.Errorf("%s: block lacks %q:\n%s", c.name, c.want, block)
		}
		if got := authority.PermissionModeLine(c.ans.PermissionMode, c.ans.PermissionModeSource); c.name == "unrecorded" && got != "permission mode: "+authority.PermissionModeUnknown {
			t.Errorf("check's line %q no longer matches the block's unknown wording", got)
		}
	}
}
