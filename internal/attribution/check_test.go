package attribution

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	valid := func(s string) bool { return s == "s1" }
	for name, tc := range map[string]struct {
		a  Attribution
		ok bool
	}{
		"identified agent":       {Attribution{Kind: Agent, Session: "s1", Evidence: "caller key"}, true},
		"unidentified agent":     {Attribution{Kind: Agent, Evidence: "ancestor 4211 is claude"}, true},
		"person":                 {Attribution{Kind: Person, Evidence: "controlling terminal, no agent ancestor"}, true},
		"unknown":                {Attribution{Kind: Unknown, Evidence: "no controlling terminal"}, true},
		"no kind":                {Attribution{Evidence: "e"}, false},
		"kind in another case":   {Attribution{Kind: "Agent", Evidence: "e"}, false},
		"person with a session":  {Attribution{Kind: Person, Session: "s1", Evidence: "e"}, false},
		"unknown with a session": {Attribution{Kind: Unknown, Session: "s1", Evidence: "e"}, false},
		"session not accepted":   {Attribution{Kind: Agent, Session: "s2", Evidence: "e"}, false},
		"no evidence":            {Attribution{Kind: Agent, Session: "s1"}, false},
		"evidence too long":      {Attribution{Kind: Person, Evidence: strings.Repeat("a", MaxEvidenceBytes+1)}, false},
		"evidence line break":    {Attribution{Kind: Person, Evidence: "a\nb"}, false},
		"evidence escape":        {Attribution{Kind: Person, Evidence: "a\x1b[2Jb"}, false},
		"evidence bidi control":  {Attribution{Kind: Person, Evidence: "a‮b"}, false},
		"evidence not utf-8":     {Attribution{Kind: Person, Evidence: "a\xffb"}, false},
	} {
		if err := tc.a.Check(valid); (err == nil) != tc.ok {
			t.Errorf("%s: Check = %v; want ok %v", name, err, tc.ok)
		}
	}
	if (Attribution{Kind: Agent, Session: "s1", Evidence: "e"}).Check(nil) == nil {
		t.Error("a session passed with no validator")
	}
}
