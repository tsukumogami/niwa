package removalpass

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe"
)

// A gate built with no reader for niwa's own facts can't fill a mode request,
// so the two asks that need that reader leave the session as it is and run no
// command. The command here would answer auto, which lets a session go on.
func TestAGateWithNoOwnFactsLeavesTheSession(t *testing.T) {
	root := t.TempDir()
	ran := filepath.Join(root, "ran")
	m := observe.Marker{SessionID: "11111111-1111-4111-8111-111111111111", WorkspaceRoot: root}
	d := observe.Dialog{Kind: observe.DialogPermission, CallID: "call"}
	now := time.Now()
	for _, finalSay := range []bool{false, true} {
		g := NewAnswerGate(t.TempDir(), time.Minute, io.Discard, nil)
		l := answersLoad{Ws: &config.WorkspaceConfig{}}
		l.Cfg.Mode = config.SessionAnswerCommand{Command: "touch '" + ran + "'; echo '{\"answer\":\"auto\"}'", FinalSay: finalSay}
		g.configs[root] = l

		for name, a := range map[string]observe.ModeAnswer{
			"on a dialog": g.SessionMode(m, &d, now),
			"on none":     g.SessionMode(m, nil, now),
		} {
			if !a.Configured || a.Fail != observe.WhyModeUnreadable || a.Mode != "" || a.Decides() {
				t.Errorf("final_say %v, SessionMode %s = %+v, want a can't tell", finalSay, name, a)
			}
			// What a removal makes of it is a can't tell too, which keeps.
			if r := RemovalModeAnswer(a, now); r == nil || r.CantTell == "" || r.Mode != "" {
				t.Errorf("final_say %v, SessionMode %s for a removal = %+v, want a can't tell", finalSay, name, r)
			}
		}
		if finalSay {
			continue // Decide leaves the mode question to FinalSayMode
		}
		if v := g.Decide(m, d, observe.UnstickState{}, now); !v.Leave || v.Reason != observe.WhyModeUnreadable {
			t.Errorf("Decide = %+v, want the session left", v)
		}
	}
	if _, err := os.Lstat(ran); err == nil {
		t.Error("the command ran without niwa's own facts")
	}
}
