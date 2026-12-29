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
	if err := CheckRecordedHooks(json.RawMessage(good), name); err != nil {
		t.Errorf("the instance's own link is refused: %v", err)
	}
	for what, raw := range map[string]string{
		"another instance's link": render(workspace.HookNiwaLink("/home/someone/ws", "ws+b-bbbbbbbb")),
		"another niwa":            render("/usr/local/bin/niwa"),
		"another test before it":  strings.Replace(good, "[ -x '", "[ -x '/x' ] || [ -x '", 1),
		"another matcher":         strings.Replace(good, `"matcher":"startup|resume"`, `"matcher":"resume"`, 1),
	} {
		if raw == good {
			t.Fatalf("%s: the case changes nothing", what)
		}
		if err := CheckRecordedHooks(json.RawMessage(raw), name); err == nil {
			t.Errorf("%s: admitted %s", what, raw)
		}
	}
	if err := CheckRecordedHooks(json.RawMessage(good), ""); err == nil {
		t.Error("admitted for a record that names no instance")
	}
}
