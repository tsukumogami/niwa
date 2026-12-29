package launchplan

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestCheckRecordedHooksOfAProgramsLaunch: the hook of a composed launch is
// admitted for the record's own instance, and nothing near it is.
// TestCheckResumeHooks in internal/cli has a dispatch's.
func TestCheckRecordedHooksOfAProgramsLaunch(t *testing.T) {
	const name = "ws+a-aaaaaaaa"
	link := workspace.HookNiwaLink("/home/someone/ws", name)
	render := func(link string) string {
		raw, err := json.Marshal(map[string]any{ResumedHookEvent: NamedStartHook(link)})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	good := render(link)
	matcher := func(raw, matcher string) string {
		return strings.Replace(raw, `"matcher":"startup|resume"`, `"matcher":"`+matcher+`"`, 1)
	}
	older := matcher(good, "resume")
	if older == good {
		t.Fatal("the older record is no other one")
	}
	for what, raw := range map[string]string{"this version's": good, "an earlier version's, at a resume only": older} {
		if err := CheckRecordedHooks(json.RawMessage(raw), name); err != nil {
			t.Errorf("%s hook with the instance's own link is refused: %v", what, err)
		}
		if err := CheckRecordedHooks(json.RawMessage(raw), ""); err == nil {
			t.Errorf("%s hook is admitted for a record that names no instance", what)
		}
	}
	for what, raw := range map[string]string{
		"another instance's link":           render(workspace.HookNiwaLink("/home/someone/ws", "ws+b-bbbbbbbb")),
		"another niwa":                      render("/usr/local/bin/niwa"),
		"another test before it":            strings.Replace(good, "[ -x '", "[ -x '/x' ] || [ -x '", 1),
		"a first start only":                matcher(good, "startup"),
		"every start":                       matcher(good, ""),
		"an older record with another link": matcher(render(workspace.HookNiwaLink("/home/someone/ws", "ws+b-bbbbbbbb")), "resume"),
	} {
		if raw == good {
			t.Fatalf("%s: the case changes nothing", what)
		}
		if err := CheckRecordedHooks(json.RawMessage(raw), name); err == nil {
			t.Errorf("%s: admitted %s", what, raw)
		}
	}
}
