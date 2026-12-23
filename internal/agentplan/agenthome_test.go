package agentplan

import (
	"path/filepath"
	"testing"
)

func TestAgentDir(t *testing.T) {
	r := SessionRecords{HomeEnv: "AGENT_HOME", HomePath: []string{".agent", "sessions"}}
	home := filepath.FromSlash("/home/dev")
	abs := filepath.FromSlash("/srv/agent")

	cases := []struct {
		name    string
		r       SessionRecords
		home    string
		env     map[string]string
		want    string
		refused bool
	}{
		{name: "unset resolves under home", r: r, home: home, want: filepath.Join(home, ".agent")},
		{name: "blank is unset", r: r, home: home, env: map[string]string{"AGENT_HOME": "  "}, want: filepath.Join(home, ".agent")},
		{name: "absolute override wins", r: r, home: home, env: map[string]string{"AGENT_HOME": abs}, want: abs},
		{name: "absolute override is trimmed", r: r, home: home, env: map[string]string{"AGENT_HOME": " " + abs + " "}, want: abs},
		{name: "absolute override needs no home", r: r, env: map[string]string{"AGENT_HOME": abs}, want: abs},
		{name: "relative override is refused", r: r, home: home, env: map[string]string{"AGENT_HOME": "agent"}, refused: true},
		{name: "dot-relative override is refused", r: r, home: home, env: map[string]string{"AGENT_HOME": "./agent"}, refused: true},
		{name: "tilde override is refused", r: r, home: home, env: map[string]string{"AGENT_HOME": "~/.agent"}, refused: true},
		{name: "no home and no override", r: r},
		{name: "no declared path", r: SessionRecords{HomeEnv: "AGENT_HOME"}, home: home, env: map[string]string{"AGENT_HOME": abs}},
		{name: "no variable declared", r: SessionRecords{HomePath: []string{".agent"}}, home: home, env: map[string]string{"AGENT_HOME": "rel"}, want: filepath.Join(home, ".agent")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(k string) string { return tc.env[k] }
			if got := tc.r.AgentDir(tc.home, lookup); got != tc.want {
				t.Errorf("AgentDir = %q, want %q", got, tc.want)
			}
			if got := tc.r.HomeOverrideRefused(lookup); got != tc.refused {
				t.Errorf("HomeOverrideRefused = %v, want %v", got, tc.refused)
			}
		})
	}
}

func TestAgentDirWithNoLookup(t *testing.T) {
	r := SessionRecords{HomeEnv: "AGENT_HOME", HomePath: []string{".agent"}}
	home := filepath.FromSlash("/home/dev")
	if got := r.AgentDir(home, nil); got != filepath.Join(home, ".agent") {
		t.Errorf("AgentDir with no lookup = %q, want the default under home", got)
	}
	if r.HomeOverrideRefused(nil) {
		t.Error("HomeOverrideRefused with no lookup reported a refusal")
	}
}

func TestHomeOverride(t *testing.T) {
	r := SessionRecords{HomeEnv: "AGENT_HOME", HomePath: []string{".agent"}}
	if got := r.HomeOverride(func(string) string { return " ~/x " }); got != "~/x" {
		t.Errorf("HomeOverride = %q, want the trimmed value", got)
	}
	if got := r.HomeOverride(func(string) string { return "" }); got != "" {
		t.Errorf("HomeOverride = %q, want empty", got)
	}
}
