package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestSessionDeclarationParses pins the authored shape of the agent-neutral
// session declaration: every key it documents decodes into a field, and none of
// them surfaces as an unknown one -- which is what a user would see if a key
// were named differently here than in the guide.
func TestSessionDeclarationParses(t *testing.T) {
	input := `
[workspace]
name = "test"

[[sources]]
org = "myorg"

[vault.providers.team]
kind = "fake"

[session.env]
promote = ["SHARED_TOKEN"]

[session.env.vars]
REGION = "eu-west-1"
API_TOKEN = "vault://team/api-token"

[session.posture]
approvals = "on-request"
sandbox = "workspace-write"
`
	result, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("parsing the declaration reported %v; every documented key must decode", result.Warnings)
	}

	env := result.Config.Session.Env
	if len(env.Promote) != 1 || env.Promote[0] != "SHARED_TOKEN" {
		t.Errorf("promote = %v, want [SHARED_TOKEN]", env.Promote)
	}
	if got := env.Vars.Values["REGION"].Plain; got != "eu-west-1" {
		t.Errorf("REGION = %q, want eu-west-1", got)
	}
	// The reference is carried, not resolved: resolution is the vault
	// pipeline's job and happens before anything is generated.
	if got := env.Vars.Values["API_TOKEN"].Plain; got != "vault://team/api-token" {
		t.Errorf("API_TOKEN = %q, want the reference carried through", got)
	}

	posture := result.Config.Session.Posture
	if posture.Approvals != "on-request" {
		t.Errorf("approvals = %q, want on-request", posture.Approvals)
	}
	if posture.Sandbox != "workspace-write" {
		t.Errorf("sandbox = %q, want workspace-write", posture.Sandbox)
	}
}

// TestPostureDeclarationsAreIndependentFields keeps the two posture keys apart
// at the declaration surface, which is where the separation starts. A workspace
// that declares one leaves the other empty, and empty is what every generator
// reads as "write nothing" -- so relaxing approvals cannot reach the sandbox
// even before a producer sees it.
func TestPostureDeclarationsAreIndependentFields(t *testing.T) {
	input := `
[workspace]
name = "test"

[[sources]]
org = "myorg"

[session.posture]
approvals = "never"
`
	result, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	posture := result.Config.Session.Posture
	if posture.Approvals != "never" {
		t.Errorf("approvals = %q, want never", posture.Approvals)
	}
	if posture.Sandbox != "" {
		t.Errorf("declaring approvals set sandbox = %q; the two are separate decisions", posture.Sandbox)
	}
	if posture.IsEmpty() {
		t.Error("a declaration with one posture key reports itself empty")
	}
	if !(SessionPostureConfig{}).IsEmpty() {
		t.Error("a zero posture declaration does not report itself empty")
	}
}

// TestEmptySessionDeclarationIsEmpty keeps the "declared nothing" case cheap to
// ask about: every generator branches on it before deciding to write anything.
func TestEmptySessionDeclarationIsEmpty(t *testing.T) {
	if !(SessionEnvConfig{}).IsEmpty() {
		t.Error("a zero session env declaration does not report itself empty")
	}
	declared := SessionEnvConfig{Vars: EnvVarsTable{Values: map[string]MaybeSecret{"A": {Plain: "b"}}}}
	if declared.IsEmpty() {
		t.Error("a declaration with one variable reports itself empty")
	}
}

// TestSessionEnvVaultRefsAreValidated puts the neutral table under the same
// same-file provider rule every other value slot obeys. Without it a reference
// to a provider this file never declares would fail at resolution time with no
// hint about where it came from.
func TestSessionEnvVaultRefsAreValidated(t *testing.T) {
	input := `
[workspace]
name = "test"

[[sources]]
org = "myorg"

[vault.providers.team]
kind = "fake"

[session.env.vars]
API_TOKEN = "vault://elsewhere/api-token"
`
	if _, err := Parse([]byte(input)); err == nil {
		t.Fatal("a reference to an undeclared provider parsed without complaint")
	}
}

// sessionConfigWith wraps a [session.*] fragment in the smallest workspace
// config Parse accepts.
func sessionConfigWith(fragment string) string {
	return `
[workspace]
name = "test"

[[sources]]
org = "myorg"
` + fragment
}

// TestDispatchEnvAndOnReapParse pins the authored shape of the dispatch-time
// and reap-time tables: every documented key decodes, none surfaces as an
// unknown field, and the timeout reads back as a duration.
func TestDispatchEnvAndOnReapParse(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith(`
[session.dispatch_env]
passthrough = ["BUILD_LABEL", "HANDOFF_MARK"]
unset = ["STALE_MARK"]

[session.on_reap]
command = "true"
timeout = "2s"
env = ["HANDOFF_MARK", "STORE_DIR"]
`)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("parsing reported %v; every documented key must decode", result.Warnings)
	}
	s := result.Config.Session
	if got := s.DispatchEnv.Passthrough; len(got) != 2 || got[0] != "BUILD_LABEL" || got[1] != "HANDOFF_MARK" {
		t.Errorf("passthrough = %v", got)
	}
	if got := s.DispatchEnv.Unset; len(got) != 1 || got[0] != "STALE_MARK" {
		t.Errorf("unset = %v", got)
	}
	if s.OnReap.Command != "true" || s.OnReap.TimeoutDuration() != 2*time.Second {
		t.Errorf("on_reap = %+v (timeout %s)", s.OnReap, s.OnReap.TimeoutDuration())
	}
	if got := s.OnReap.Env; len(got) != 2 || got[1] != "STORE_DIR" {
		t.Errorf("on_reap env = %v", got)
	}
	// The dispatch-time lists count toward no apply-time declaration.
	if !s.Env.IsEmpty() {
		t.Error("the dispatch-time lists made [session.env] report itself declared")
	}
}

// TestOnReapTimeoutDefault covers the unset timeout.
func TestOnReapTimeoutDefault(t *testing.T) {
	if got := (SessionOnReapConfig{}).TimeoutDuration(); got != 10*time.Second {
		t.Errorf("default timeout = %s, want 10s", got)
	}
}

// TestNoDispatchDeclarationLoadsAsBefore: a config without either table
// loads with both empty and no warning.
func TestNoDispatchDeclarationLoadsAsBefore(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith("")))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.Config.Session.DispatchEnv.IsEmpty() || result.Config.Session.OnReap.Command != "" {
		t.Errorf("an undeclared table decoded to %+v", result.Config.Session)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("warnings = %v", result.Warnings)
	}
}

// TestSessionEnvListRefusals is every single-name load-time refusal, in each
// list that gets it. Each case must fail to load with an error giving the
// entry's place, without the entry itself.
func TestSessionEnvListRefusals(t *testing.T) {
	refused := []struct {
		name  string
		entry string
	}{
		{"niwa prefix", "NIWA_THING"},
		{"niwa prefix lowercase", "niwa_thing"},
		{"claude prefix", "CLAUDE_THING"},
		{"lineage variable", "OTEL_RESOURCE_ATTRIBUTES"},
		{"reap key", "NIWA_REAP_KEY"},
		{"suffix _KEY", "SERVICE_KEY"},
		{"suffix _APIKEY", "SERVICE_APIKEY"},
		{"suffix _SECRET", "CLIENT_SECRET"},
		{"suffix _TOKEN", "API_TOKEN"},
		{"suffix _PAT", "GH_PAT"},
		{"suffix _PAT lowercase", "gh_pat"},
		{"suffix _PASSWORD", "DB_PASSWORD"},
		{"suffix _PASSWD", "DB_PASSWD"},
		{"suffix _CREDENTIALS", "SERVICE_CREDENTIALS"},
		{"suffix mixed case", "Service_Token"},
		{"prefix AWS_", "AWS_REGION"},
		{"prefix AWS_ lowercase", "aws_profile"},
		{"not a name", "BAD-NAME"},
		{"leading digit", "1NAME"},
	}
	lists := map[string]struct{ list, place string }{
		"passthrough":       {"[session.dispatch_env]\npassthrough", "session.dispatch_env.passthrough[0]: "},
		"unset":             {"[session.dispatch_env]\nunset", "session.dispatch_env.unset[0]: "},
		"on_reap env":       {"[session.on_reap]\nenv", "session.on_reap.env[0]: "},
		"before_remove env": {"[session.before_remove]\nenv", "session.before_remove.env[0]: "},
		"over env":          {"[session.over]\nenv", "session.over.env[0]: "},
	}
	for listName, l := range lists {
		for _, tc := range refused {
			t.Run(listName+"/"+tc.name, func(t *testing.T) {
				_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("%s = [%q]\n", l.list, tc.entry))))
				if err == nil {
					t.Fatalf("%q loaded without complaint", tc.entry)
				}
				if !strings.Contains(err.Error(), l.place) {
					t.Errorf("error = %v, want it to give the place %q", err, l.place)
				}
				if strings.Contains(err.Error(), fmt.Sprintf("%q", tc.entry)) {
					t.Errorf("the error repeats the entry: %v", err)
				}
			})
		}
	}
}

// TestSessionEnvListStructuralRefusals covers the refusals that depend on
// more than one name: duplicates, a name in both dispatch lists, and a name
// [session.env] already declares.
func TestSessionEnvListStructuralRefusals(t *testing.T) {
	cases := map[string]struct{ fragment, place string }{
		"duplicate passthrough": {`
[session.dispatch_env]
passthrough = ["SAME_NAME", "SAME_NAME"]
`, "session.dispatch_env.passthrough[1]: "},
		"duplicate unset": {`
[session.dispatch_env]
unset = ["SAME_NAME", "SAME_NAME"]
`, "session.dispatch_env.unset[1]: "},
		"duplicate on_reap env": {`
[session.on_reap]
env = ["SAME_NAME", "SAME_NAME"]
`, "session.on_reap.env[1]: "},
		"passthrough and unset": {`
[session.dispatch_env]
passthrough = ["SAME_NAME"]
unset = ["SAME_NAME"]
`, "session.dispatch_env.unset[0]: "},
		"also in session.env vars": {`
[session.env.vars]
SAME_NAME = "x"

[session.dispatch_env]
passthrough = ["SAME_NAME"]
`, "session.dispatch_env.passthrough[0]: "},
		"also in session.env promote": {`
[session.env]
promote = ["SAME_NAME"]

[session.dispatch_env]
unset = ["SAME_NAME"]
`, "session.dispatch_env.unset[0]: "},
		"on_reap env also in session.env": {`
[session.env]
promote = ["SAME_NAME"]

[session.on_reap]
env = ["SAME_NAME"]
`, "session.on_reap.env[0]: "},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(sessionConfigWith(tc.fragment)))
			if err == nil {
				t.Fatal("loaded without complaint")
			}
			if !strings.Contains(err.Error(), tc.place) || strings.Contains(err.Error(), "SAME_NAME") {
				t.Errorf("error = %v, want it to give the place %q without the entry", err, tc.place)
			}
		})
	}

	// A name may sit in [session.dispatch_env] and [session.on_reap] env both.
	if _, err := Parse([]byte(sessionConfigWith(`
[session.dispatch_env]
passthrough = ["SHARED_NAME"]

[session.on_reap]
env = ["SHARED_NAME"]
`))); err != nil {
		t.Errorf("a name in both the pass-through and the on-reap list was refused: %v", err)
	}
}

// TestBeforeRemoveEnvRefusesSessionsEnded: niwa's removal rule alone sets
// NIWA_REMOVE_SESSIONS_ENDED, so a configuration that lists it for the
// before_remove command fails to load, giving the entry's place and the reason.
func TestBeforeRemoveEnvRefusesSessionsEnded(t *testing.T) {
	_, err := Parse([]byte(sessionConfigWith(`
[session.before_remove]
command = "exit 0"
env = ["OTHER_NAME", "NIWA_REMOVE_SESSIONS_ENDED"]
`)))
	if err == nil {
		t.Fatal("a before_remove env listing NIWA_REMOVE_SESSIONS_ENDED loaded without complaint")
	}
	for _, want := range []string{"session.before_remove.env[1]: ", "names starting NIWA_ are reserved"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q does not name %s", err, want)
		}
	}
}

// TestRemovalCommandsEnvRefusesVersion: a command reads a missing NIWA_VERSION
// as a niwa too old to set it, which holds only while no configuration can pass
// the name on from niwa's own environment.
func TestRemovalCommandsEnvRefusesVersion(t *testing.T) {
	for _, table := range []string{"session.before_remove", "session.over"} {
		_, err := Parse([]byte(sessionConfigWith("[" + table + "]\ncommand = \"true\"\nenv = [\"NIWA_VERSION\"]\n")))
		if err == nil {
			t.Errorf("[%s] env listing NIWA_VERSION loaded without complaint", table)
			continue
		}
		for _, want := range []string{table + ".env[0]: ", "names starting NIWA_ are reserved"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error %q does not name %s", err, want)
			}
		}
	}
}

// TestBeforeRemoveParse pins the authored shape of [session.before_remove]:
// every documented key decodes, none surfaces as an unknown field, and an
// empty timeout reads as the default.
func TestBeforeRemoveParse(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith(`
[session.before_remove]
command = "exit 0"
timeout = "3s"
env = ["STORE_DIR"]
`)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("parsing reported %v; every documented key must decode", result.Warnings)
	}
	b := result.Config.Session.BeforeRemove
	if b.Command != "exit 0" || b.TimeoutDuration() != 3*time.Second {
		t.Errorf("before_remove = %+v (timeout %s)", b, b.TimeoutDuration())
	}
	if len(b.Env) != 1 || b.Env[0] != "STORE_DIR" {
		t.Errorf("before_remove env = %v", b.Env)
	}
	if got := (SessionBeforeRemoveConfig{}).TimeoutDuration(); got != DefaultBeforeRemoveTimeout {
		t.Errorf("default timeout = %s, want %s", got, DefaultBeforeRemoveTimeout)
	}
}

// TestSessionAnswersTimeout: an answering command's timeout loads up to
// 20s and is refused at load, naming the key, when it is zero, negative or
// over the maximum. An empty one reads as 5s.
func TestSessionAnswersTimeout(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith("[session.answers.leave_standing]\ncommand = \"true\"\ntimeout = \"20s\"\n")))
	if err != nil {
		t.Fatalf("20s refused: %v", err)
	}
	if got := result.Config.Session.Answers.LeaveStanding.TimeoutDuration(); got != 20*time.Second {
		t.Errorf("20s reads as %s", got)
	}
	for _, v := range []string{"0s", "-1s", "21s"} {
		t.Run(v, func(t *testing.T) {
			_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.answers.leave_standing]\ncommand = \"true\"\ntimeout = %q\n", v))))
			if err == nil {
				t.Fatalf("timeout %q loaded without complaint", v)
			}
			if !strings.Contains(err.Error(), "session.answers.leave_standing.timeout") {
				t.Errorf("the error does not name the key: %v", err)
			}
		})
	}
	if got := (SessionAnswerCommand{}).TimeoutDuration(); got != 5*time.Second {
		t.Errorf("default timeout = %s, want 5s", got)
	}
}

// TestSessionAnswersParse pins the authored shape of [session.answers]: every
// documented key of the four tables decodes with no warning, and an unknown
// key, or a table for a question niwa doesn't ask, is refused at load naming
// it.
func TestSessionAnswersParse(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith(`
[session.answers.mode]
command = "m"
[session.answers.leave_standing]
command = "l"
timeout = "3s"
path = "/opt/engine/bin:/usr/bin"
env = ["ENGINE_URL"]
[session.answers.reason_gone]
command = "r"
[session.answers.question_owner]
command = "q"
timeout = "8s"
[session.answers.needs]
command = "n"
timeout = "4s"
[session.answers.waits]
command = "scripts/koto-wait-read"
timeout = "5s"
`)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("parsing reported %v", result.Warnings)
	}
	a := result.Config.Session.Answers
	if a.Needs.Command != "n" || a.Needs.TimeoutDuration() != 4*time.Second || !a.Needs.Configured() {
		t.Errorf("needs = %+v", a.Needs)
	}
	// The needs read's answer is a list, not an answer word, so a
	// workspace with only it configures no dialog command.
	if (SessionAnswersConfig{Needs: a.Needs}).Any() {
		t.Error("a needs table alone counts as a dialog command")
	}
	// The waits read's answer is koto's document, so it configures no
	// dialog command either.
	if a.Waits.Command != "scripts/koto-wait-read" || a.Waits.TimeoutDuration() != 5*time.Second || !a.Waits.Configured() {
		t.Errorf("waits = %+v", a.Waits)
	}
	if (SessionAnswersConfig{Waits: a.Waits}).Any() {
		t.Error("a waits table alone counts as a dialog command")
	}
	if a.Mode.Command != "m" || a.ReasonGone.Command != "r" || a.LeaveStanding.PathValue() != "/opt/engine/bin:/usr/bin" ||
		a.LeaveStanding.TimeoutDuration() != 3*time.Second || len(a.LeaveStanding.Env) != 1 || a.Mode.PathValue() != DefaultAnswerPath ||
		a.QuestionOwner.Command != "q" || a.QuestionOwner.TimeoutDuration() != 8*time.Second {
		t.Errorf("answers = %+v", a)
	}
	// question_owner isn't a dialog question, so a workspace with only it
	// configures no dialog command.
	if (SessionAnswersConfig{QuestionOwner: a.QuestionOwner}).Any() {
		t.Error("a question_owner table alone counts as a dialog command")
	}
	for name, body := range map[string]string{
		"session.answers.needs.comand":          "[session.answers.needs]\ncomand = \"x\"\n",
		"session.answers.needs.final_say":       "[session.answers.needs]\ncommand = \"x\"\nfinal_say = true\n",
		"session.answers.waits.final_say":       "[session.answers.waits]\ncommand = \"x\"\nfinal_say = true\n",
		"session.answers.waits.timeout":         "[session.answers.waits]\ncommand = \"x\"\ntimeout = \"soon\"\n",
		"session.answers.leave_standing.comand": "[session.answers.leave_standing]\ncomand = \"x\"\n",
		"session.answers.leave-standing":        "[session.answers.leave-standing]\ncommand = \"x\"\n",
		"session.answers.question-owner":        "[session.answers.question-owner]\ncommand = \"x\"\n",
		"session.answers.due_question":          "[session.answers.due_question]\ncommand = \"x\"\n",
	} {
		_, err := Parse([]byte(sessionConfigWith(body)))
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v, want a refusal naming it", name, err)
		}
	}
}

// TestSessionAnswersFinalSay: final_say decodes on the mode table and is
// refused, naming the key, on any other.
func TestSessionAnswersFinalSay(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith("[session.answers.mode]\ncommand = \"m\"\nfinal_say = true\n")))
	if err != nil {
		t.Fatalf("final_say on mode refused: %v", err)
	}
	if !result.Config.Session.Answers.Mode.FinalSay {
		t.Error("final_say didn't decode")
	}
	for _, key := range []string{"leave_standing", "reason_gone", "question_owner"} {
		_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.answers.%s]\ncommand = \"x\"\nfinal_say = true\n", key))))
		if err == nil || !strings.Contains(err.Error(), "session.answers."+key+".final_say") {
			t.Errorf("%s: err = %v, want a refusal naming final_say", key, err)
		}
	}
}

// TestBeforeRemoveEnvRefusalNamesTheField: a refused name in
// [session.before_remove] env is reported under that table's field.
func TestBeforeRemoveEnvRefusalNamesTheField(t *testing.T) {
	for _, name := range []string{"API_TOKEN", "NIWA_THING"} {
		_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.before_remove]\ncommand = \"true\"\nenv = [%q]\n", name))))
		if err == nil {
			t.Fatalf("%q loaded without complaint", name)
		}
		if !strings.Contains(err.Error(), "session.before_remove.env") {
			t.Errorf("the error for %q does not name the field: %v", name, err)
		}
	}
}

// TestBeforeRemoveTimeoutRefusals: an unparsable or non-positive timeout is
// refused at load, naming the key.
func TestBeforeRemoveTimeoutRefusals(t *testing.T) {
	for _, v := range []string{"soon", "10", "0s", "-1s"} {
		t.Run(v, func(t *testing.T) {
			_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.before_remove]\ncommand = \"true\"\ntimeout = %q\n", v))))
			if err == nil {
				t.Fatalf("timeout %q loaded without complaint", v)
			}
			if !strings.Contains(err.Error(), "session.before_remove.timeout") {
				t.Errorf("the error does not name the key: %v", err)
			}
		})
	}
}

// TestOverParse pins the authored shape of [session.over]: every key decodes,
// an empty timeout reads as the default, and a workspace without the table
// declares no command.
func TestOverParse(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith(`
[session.over]
command = 'exec over-check "$NIWA_REMOVE_PATH"'
timeout = "5s"
env = ["STORE_DIR"]
`)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("parsing reported %v; every documented key must decode", result.Warnings)
	}
	o := result.Config.Session.Over
	if !o.Configured() || o.Command != `exec over-check "$NIWA_REMOVE_PATH"` || o.TimeoutDuration() != 5*time.Second {
		t.Errorf("over = %+v (timeout %s)", o, o.TimeoutDuration())
	}
	if len(o.Env) != 1 || o.Env[0] != "STORE_DIR" {
		t.Errorf("over env = %v", o.Env)
	}
	if got := (SessionOverConfig{}).TimeoutDuration(); got != 20*time.Second {
		t.Errorf("default timeout = %s, want 20s", got)
	}

	none, err := Parse([]byte(sessionConfigWith("")))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if none.Config.Session.Over.Configured() {
		t.Errorf("a workspace with no [session.over] declares a command: %+v", none.Config.Session.Over)
	}
}

// TestOverRefusalsNameTheField: a refused env name or timeout in
// [session.over] fails the load with that table's field named.
func TestOverRefusalsNameTheField(t *testing.T) {
	for _, name := range []string{"API_TOKEN", "NIWA_THING", "BAD-NAME"} {
		_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.over]\ncommand = \"true\"\nenv = [%q]\n", name))))
		if err == nil {
			t.Fatalf("env %q loaded without complaint", name)
		}
		if !strings.Contains(err.Error(), "session.over.env") {
			t.Errorf("the error for %q does not name the field: %v", name, err)
		}
	}
	for _, v := range []string{"soon", "10", "0s", "-1s"} {
		_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.over]\ncommand = \"true\"\ntimeout = %q\n", v))))
		if err == nil {
			t.Fatalf("timeout %q loaded without complaint", v)
		}
		if !strings.Contains(err.Error(), "session.over.timeout") {
			t.Errorf("the error for timeout %q does not name the key: %v", v, err)
		}
	}
}

// TestWorkspaceAdmissionFloor: [session.admission] disk_floor_gib parses, 0 and
// absent are unset, and a negative value is refused at load naming the key.
func TestWorkspaceAdmissionFloor(t *testing.T) {
	res, err := Parse([]byte(sessionConfigWith("[session.admission]\ndisk_floor_gib = 40\n")))
	if err != nil {
		t.Fatalf("a positive floor must load: %v", err)
	}
	if got := res.Config.Session.Admission.DiskFloorGiB; got != 40 {
		t.Errorf("floor = %d, want 40", got)
	}
	for _, body := range []string{"[session.admission]\ndisk_floor_gib = 0\n", "[session.admission]\nway_out = \"x\"\n", ""} {
		res, err := Parse([]byte(sessionConfigWith(body)))
		if err != nil {
			t.Fatalf("%q must load: %v", body, err)
		}
		if got := res.Config.Session.Admission.DiskFloorGiB; got != 0 {
			t.Errorf("%q: floor = %d, want 0 (unset)", body, got)
		}
	}
	_, err = Parse([]byte(sessionConfigWith("[session.admission]\ndisk_floor_gib = -1\n")))
	if err == nil || !strings.Contains(err.Error(), "disk_floor_gib") {
		t.Fatalf("a negative floor must be refused naming the key: %v", err)
	}
}

// TestWorkspaceAdmissionEnabledKeyIsIgnored: a workspace can't turn the check
// off, so an enabled key in [session.admission] is not a setting.
func TestWorkspaceAdmissionEnabledKeyIsIgnored(t *testing.T) {
	res, err := Parse([]byte(sessionConfigWith("[session.admission]\nenabled = false\ndisk_floor_gib = 40\n")))
	if err != nil {
		t.Fatalf("an unknown key is a warning, not a refusal: %v", err)
	}
	if got := res.Config.Session.Admission.DiskFloorGiB; got != 40 {
		t.Errorf("floor = %d, want 40", got)
	}
}

// TestOnReapTimeoutRefusals: an unparsable or non-positive timeout is refused
// at load.
func TestOnReapTimeoutRefusals(t *testing.T) {
	for _, v := range []string{"soon", "10", "0s", "-1s"} {
		t.Run(v, func(t *testing.T) {
			_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.on_reap]\ncommand = \"true\"\ntimeout = %q\n", v))))
			if err == nil {
				t.Fatalf("timeout %q loaded without complaint", v)
			}
			if !strings.Contains(err.Error(), "session.on_reap.timeout") {
				t.Errorf("the error does not name the key: %v", err)
			}
		})
	}
}

// coordinatorProfile is the coordinator profile the design gives as its
// example.
const coordinatorProfile = `
[session.dispatch_profiles.coordinator]
drop_tools = ["Artifact", "Workflow", "SendFeedback", "ReportFindings",
              "EnterWorktree", "AskUserQuestion", "Skill"]
drop_bundled_skills = true
drop_account_connectors = true
`

// TestDispatchProfileParses pins the authored shape of
// [session.dispatch_profiles.<name>]: the design's coordinator profile loads
// with its seven tools in declared order and both switches on, and no key
// surfaces as an unknown field.
func TestDispatchProfileParses(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith(coordinatorProfile)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("parsing reported %v; every documented key must decode", result.Warnings)
	}
	p, ok := result.Config.Session.DispatchProfiles["coordinator"]
	if !ok {
		t.Fatalf("no coordinator profile in %+v", result.Config.Session.DispatchProfiles)
	}
	want := []string{"Artifact", "Workflow", "SendFeedback", "ReportFindings", "EnterWorktree", "AskUserQuestion", "Skill"}
	if strings.Join(p.DropTools, ",") != strings.Join(want, ",") {
		t.Errorf("drop_tools = %v, want %v", p.DropTools, want)
	}
	if !p.DropBundledSkills || !p.DropAccountConnectors {
		t.Errorf("switches = %+v, want both true", p)
	}
	// The profiles are dispatch-time only and count toward no apply-time
	// declaration.
	if !result.Config.Session.Env.IsEmpty() || !result.Config.Session.DispatchEnv.IsEmpty() {
		t.Error("a dispatch profile made another [session] table report itself declared")
	}
}

// TestDispatchProfileRefusals is every load-time refusal of a profile. Each
// must fail to load with an error naming the profile and the entry.
func TestDispatchProfileRefusals(t *testing.T) {
	cases := []struct {
		name     string
		fragment string
		mentions []string
	}{
		{"name with uppercase", "[session.dispatch_profiles.Coordinator]\ndrop_bundled_skills = true\n", []string{`"Coordinator"`}},
		{"name with underscore", "[session.dispatch_profiles.my_profile]\ndrop_bundled_skills = true\n", []string{`"my_profile"`}},
		{"name starting with a dash", "[session.dispatch_profiles.-x]\ndrop_bundled_skills = true\n", []string{`"-x"`}},
		{"lowercase tool", "[session.dispatch_profiles.coord]\ndrop_tools = [\"advisor\"]\n", []string{"coord", `"advisor"`}},
		{"scoped rule", "[session.dispatch_profiles.coord]\ndrop_tools = [\"Bash(git *)\"]\n", []string{"coord", `"Bash(git *)"`}},
		{"mcp prefix alone", "[session.dispatch_profiles.coord]\ndrop_tools = [\"mcp__\"]\n", []string{"coord", `"mcp__"`}},
		{"duplicate tool", "[session.dispatch_profiles.coord]\ndrop_tools = [\"Skill\", \"Skill\"]\n", []string{"coord", `"Skill"`}},
		{"no drop at all", "[session.dispatch_profiles.coord]\ndrop_tools = []\ndrop_bundled_skills = false\n", []string{"coord"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(sessionConfigWith(tc.fragment)))
			if err == nil {
				t.Fatal("loaded without complaint")
			}
			for _, m := range tc.mentions {
				if !strings.Contains(err.Error(), m) {
					t.Errorf("the error does not name %s: %v", m, err)
				}
			}
		})
	}
}

// TestValidateProfileToolName is the grammar on its own: whole built-in tool
// names and MCP tool names pass, everything else is refused.
func TestValidateProfileToolName(t *testing.T) {
	for _, ok := range []string{"Artifact", "AskUserQuestion", "Skill", "X", "Tool2", "mcp__claude_ai_Example", "mcp__server-name__tool"} {
		if err := ValidateProfileToolName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "advisor", "skill", "Bash(git *)", "Bash(*)", "mcp__", "mcp__a b", "Mcp__x", "Tool-Name", "Tool_Name", "*", " Skill"} {
		if err := ValidateProfileToolName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TestDispatchProfileAcceptsMCPToolNames: an MCP tool name is a whole tool
// and loads.
func TestDispatchProfileAcceptsMCPToolNames(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith("[session.dispatch_profiles.slim]\ndrop_tools = [\"mcp__claude_ai_Example\"]\n")))
	if err != nil {
		t.Fatalf("an MCP tool name was refused: %v", err)
	}
	if got := result.Config.Session.DispatchProfiles["slim"].DropTools; len(got) != 1 || got[0] != "mcp__claude_ai_Example" {
		t.Errorf("drop_tools = %v", got)
	}
}

// TestDispatchProfileSingleDropLoads: each drop on its own is a profile.
func TestDispatchProfileSingleDropLoads(t *testing.T) {
	for name, fragment := range map[string]string{
		"tools only":      "[session.dispatch_profiles.a]\ndrop_tools = [\"Skill\"]\n",
		"skills only":     "[session.dispatch_profiles.b]\ndrop_bundled_skills = true\n",
		"connectors only": "[session.dispatch_profiles.c-2]\ndrop_account_connectors = true\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(sessionConfigWith(fragment))); err != nil {
				t.Errorf("refused: %v", err)
			}
		})
	}
}

// TestProfileEnvNamesRefusedInDispatchEnv: a name a dispatch profile owns
// can't be declared in [session.dispatch_env], in either list and in any
// letter case, and the refusal gives the entry's place and says a profile owns
// the name.
func TestProfileEnvNamesRefusedInDispatchEnv(t *testing.T) {
	if want := []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "ENABLE_CLAUDEAI_MCP_SERVERS"}; !slices.Equal(ProfileEnvNames, want) {
		t.Fatalf("ProfileEnvNames = %v, want %v", ProfileEnvNames, want)
	}
	for _, list := range []string{"passthrough", "unset"} {
		for _, entry := range []string{"ENABLE_CLAUDEAI_MCP_SERVERS", "enable_claudeai_mcp_servers"} {
			t.Run(list+"/"+entry, func(t *testing.T) {
				_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.dispatch_env]\n%s = [%q]\n", list, entry))))
				if err == nil {
					t.Fatal("loaded without complaint")
				}
				for _, m := range []string{"session.dispatch_env." + list + "[0]: ", "a dispatch profile owns ENABLE_CLAUDEAI_MCP_SERVERS"} {
					if !strings.Contains(err.Error(), m) {
						t.Errorf("the error does not say %s: %v", m, err)
					}
				}
			})
		}
	}
	// The on-reap list reaches only the reap command's environment, never a
	// launched worker, so the name is not refused there.
	if _, err := Parse([]byte(sessionConfigWith("[session.on_reap]\ncommand = \"true\"\nenv = [\"ENABLE_CLAUDEAI_MCP_SERVERS\"]\n"))); err != nil {
		t.Errorf("the on-reap list refused a profile env name: %v", err)
	}
}

// TestDispatchProfileMarkerRefusedInDispatchEnv: the profile marker is a name
// niwa sets on a profiled launch, so it is one of the launch settings env
// names and a workspace that declares it in [session.dispatch_env], in either
// list, doesn't load.
func TestDispatchProfileMarkerRefusedInDispatchEnv(t *testing.T) {
	if !slices.Contains(LaunchSettingsEnvNames, DispatchProfileEnv) || DispatchProfileEnv != "NIWA_DISPATCH_PROFILE" {
		t.Fatalf("LaunchSettingsEnvNames = %v, want it to hold NIWA_DISPATCH_PROFILE", LaunchSettingsEnvNames)
	}
	for _, list := range []string{"passthrough", "unset"} {
		t.Run(list, func(t *testing.T) {
			_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.dispatch_env]\n%s = [\"NIWA_DISPATCH_PROFILE\"]\n", list))))
			if err == nil {
				t.Fatal("loaded without complaint")
			}
			if want := "session.dispatch_env." + list + "[0]: names starting NIWA_ are reserved"; !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v, want it to contain %q", err, want)
			}
		})
	}
}

// TestDispatchModeRefusedInDispatchEnv: the dispatch mode is a name niwa sets
// on every dispatch, so it is one of the launch settings env names and a
// workspace that declares it in [session.dispatch_env], in either list,
// doesn't load.
func TestDispatchModeRefusedInDispatchEnv(t *testing.T) {
	if !slices.Contains(LaunchSettingsEnvNames, DispatchModeEnv) || DispatchModeEnv != "NIWA_DISPATCH_MODE" {
		t.Fatalf("LaunchSettingsEnvNames = %v, want it to hold NIWA_DISPATCH_MODE", LaunchSettingsEnvNames)
	}
	if err := ValidateSessionEnvName(DispatchModeEnv); err == nil {
		t.Fatal("ValidateSessionEnvName accepted NIWA_DISPATCH_MODE")
	}
	for _, list := range []string{"passthrough", "unset"} {
		t.Run(list, func(t *testing.T) {
			_, err := Parse([]byte(sessionConfigWith(fmt.Sprintf("[session.dispatch_env]\n%s = [\"NIWA_DISPATCH_MODE\"]\n", list))))
			if err == nil {
				t.Fatal("loaded without complaint")
			}
			if want := "session.dispatch_env." + list + "[0]: names starting NIWA_ are reserved"; !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v, want it to contain %q", err, want)
			}
		})
	}
}

// TestValidProfileName: the recorded-name check accepts exactly the names
// config load accepts.
func TestValidProfileName(t *testing.T) {
	for _, ok := range []string{"coordinator", "a", "0-lean", "co-ord-1"} {
		if !ValidProfileName(ok) {
			t.Errorf("ValidProfileName(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "-lead", "Coordinator", "co ord", "co_ord", "co\nord", "\x1b[31m"} {
		if ValidProfileName(bad) {
			t.Errorf("ValidProfileName(%q) = true, want false", bad)
		}
	}
}

// TestLoadForPolicyWarnsOnRefusedKeys: the unknown keys Load refuses under
// [session.answers] and the document source's layout are warnings under
// LoadForPolicy, which the gate and authority readers use, so a config
// written for a newer niwa doesn't fail them.
func TestLoadForPolicyWarnsOnRefusedKeys(t *testing.T) {
	for _, body := range []string{
		"[session.answers.mode]\ncommand = \"m\"\nadded_later = true\n",
		"[session.answers.added_later]\ncommand = \"x\"\n",
	} {
		path := filepath.Join(t.TempDir(), "workspace.toml")
		if err := os.WriteFile(path, []byte(sessionConfigWith(body)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "added_later") {
			t.Errorf("Load: err = %v, want a refusal naming added_later\n%s", err, body)
		}
		res, err := LoadForPolicy(path)
		if err != nil {
			t.Errorf("LoadForPolicy: %v\n%s", err, body)
			continue
		}
		found := false
		for _, w := range res.Warnings {
			found = found || strings.Contains(w, "added_later")
		}
		if !found {
			t.Errorf("LoadForPolicy warnings %q lack added_later", res.Warnings)
		}
	}
}
