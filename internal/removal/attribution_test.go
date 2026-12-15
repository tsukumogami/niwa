package removal

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
)

const (
	attrHeldSession  = "01a40000-0000-7000-8000-00000000dead"
	attrAgentSession = "d4444444-4444-4444-8444-444444444444"
)

// The mode keep's line names who set the mode: the agent session an agent's
// attribution identifies, "unverified" for a person's mode recorded without
// an attribution, and the setter alone otherwise.
func TestModeKeepLineNamesTheSetter(t *testing.T) {
	set := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := set.Add(time.Hour)
	agent := attribution.Attribution{Kind: attribution.Agent, Session: attrAgentSession, Evidence: "caller key"}
	unidentified := attribution.Attribution{Kind: attribution.Agent, Evidence: "ancestor 4211 is claude"}
	person := attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"}
	for name, tc := range map[string]struct {
		mode SessionMode
		want string
	}{
		"agent, identified":       {SessionMode{Value: "interactive", SetBy: "agent", Attribution: &agent}, "mode interactive, set by agent " + attrAgentSession + ";"},
		"agent, unidentified":     {SessionMode{Value: "interactive", SetBy: "agent", Attribution: &unidentified}, "mode interactive, set by agent;"},
		"agent, no attribution":   {SessionMode{Value: "interactive", SetBy: "agent"}, "mode interactive, set by agent;"},
		"person, legacy":          {SessionMode{Value: "interactive", SetBy: "person"}, "mode interactive, set by person, unverified;"},
		"person, placed":          {SessionMode{Value: "interactive", SetBy: "person", Attribution: &person}, "mode interactive, set by person;"},
		"dispatch, person caller": {SessionMode{Value: "interactive", SetBy: "dispatch", Attribution: &person}, "mode interactive, set by dispatch;"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.mode.SetAt = set
			keeps := SessionKeeps([]SessionFacts{{ID: attrHeldSession, Mode: tc.mode}}, now)
			if len(keeps) != 1 {
				t.Fatalf("keeps = %+v; want one", keeps)
			}
			want := "held by session " + attrHeldSession + ": " + tc.want
			if !strings.HasPrefix(keeps[0].Evidence, want) {
				t.Errorf("evidence %q; want it to start %q", keeps[0].Evidence, want)
			}
			if keeps[0].Due {
				t.Errorf("an agent's or an unverified mode keep is due before its review: %+v", keeps[0])
			}
		})
	}
}

// A mark carries the attribution it was written with, and reads back with it
// and still counts; one written without reads as before.
func TestMarkCarriesItsAttribution(t *testing.T) {
	agent := attribution.Attribution{Kind: attribution.Agent, Session: attrAgentSession, Evidence: "caller key"}
	f := newMarkFixture(t)
	m, err := NewMark(f.instance, WriterRetire, "v1", nil, nil, markNow)
	if err != nil {
		t.Fatal(err)
	}
	m.Attribution = &agent
	if err := WriteMark(f.ledger, f.instance, m); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f.markPath())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	attr, _ := doc["attribution"].(map[string]any)
	if len(attr) != 3 || attr["kind"] != "agent" || attr["session"] != attrAgentSession || attr["evidence"] != "caller key" {
		t.Errorf("attribution = %v", doc["attribution"])
	}
	st := f.read(nil)
	wantMark(t, st, MarkValid, "")
	if st.Mark.Attribution == nil || *st.Mark.Attribution != agent {
		t.Errorf("mark read back = %+v", st.Mark.Attribution)
	}

	g := newMarkFixture(t)
	g.writeValidMark(t, nil)
	if data, _ := os.ReadFile(g.markPath()); strings.Contains(string(data), "attribution") {
		t.Errorf("a mark written without an attribution holds one: %s", data)
	}
	if st := g.read(nil); st.Kind != MarkValid || st.Mark.Attribution != nil {
		t.Errorf("mark = %s %+v", st.Kind, st.Mark)
	}
}

// A mark whose attribution can't stand in a record isn't written.
func TestWriteMarkRefusesABadAttribution(t *testing.T) {
	f := newMarkFixture(t)
	m, err := NewMark(f.instance, WriterRetire, "v1", nil, nil, markNow)
	if err != nil {
		t.Fatal(err)
	}
	m.Attribution = &attribution.Attribution{Kind: attribution.Person, Session: attrAgentSession, Evidence: "e"}
	if err := WriteMark(f.ledger, f.instance, m); err == nil {
		t.Fatal("wrote a person's attribution naming a session")
	}
	if _, err := os.Stat(f.markPath()); !os.IsNotExist(err) {
		t.Errorf("a mark is there: %v", err)
	}
}
