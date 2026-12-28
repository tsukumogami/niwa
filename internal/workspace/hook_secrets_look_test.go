package workspace

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testutil/brokentoml"
	"github.com/tsukumogami/niwa/internal/vault"
)

const elsewhereValue = "fake-elsewhere-value"

// configFile is a file of the workspace's config directory.
func configFile(req *HookSecretsRequest, rel string) string {
	return filepath.Join(req.WorkspaceRoot, config.ConfigDir, rel)
}

func putText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func putMachineConfig(t *testing.T, text string) {
	t.Helper()
	path, err := config.GlobalConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	putText(t, path, text)
}

// useOverlay gives the workspace an overlay with body as its config.
func useOverlay(t *testing.T, req *HookSecretsRequest, body string) string {
	t.Helper()
	if err := SaveState(req.WorkspaceRoot, &InstanceState{OverlayURL: recordedOverlayURL}); err != nil {
		t.Fatal(err)
	}
	placeOverlayClone(t, recordedOverlayURL, body)
	dir, err := config.OverlayDir(recordedOverlayURL)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// A name anywhere in a file that can give a value, other than where it is
// described or asked for, may have one here: in a table a removal command's
// secrets don't come from, one of another workspace, or one niwa doesn't know.
// The words name the layer, and the line in a config file, never what is on it.
func TestOptionalSecretNamedElsewhereIsNotAbsent(t *testing.T) {
	const line = "OPT_KEY = \"" + elsewhereValue + "\"\n"
	type set = func(*testing.T, *HookSecretsRequest)
	inConfig := func(text string) set {
		return func(t *testing.T, req *HookSecretsRequest) { setHookConfig(t, req, text+optionalDecls) }
	}
	after := func(text string) set {
		return func(t *testing.T, req *HookSecretsRequest) { setHookConfig(t, req, optionalDecls+text) }
	}
	personal := func(text string) set {
		return func(t *testing.T, req *HookSecretsRequest) { req.GlobalConfigDir = writePersonalConfig(t, text) }
	}
	overlay := func(text string) set {
		return func(t *testing.T, req *HookSecretsRequest) { useOverlay(t, req, text) }
	}
	machine := func(text string) set {
		return func(t *testing.T, _ *HookSecretsRequest) { putMachineConfig(t, text) }
	}
	envFile := func(rel, text string) set {
		return func(t *testing.T, req *HookSecretsRequest) { putText(t, configFile(req, rel), text) }
	}
	const (
		inWorkspace = "the workspace config's workspace.toml, line "
		inOverlay   = "the workspace overlay's workspace-overlay.toml, line "
		inPersonal  = "the personal config's niwa.toml, line "
		inMachine   = "niwa's own config.toml, line "
	)
	for name, c := range map[string]struct {
		set   set
		where string
	}{
		"env vars":              {after("\n[env.vars]\n" + line), inWorkspace + "19"},
		"claude env vars":       {after("\n[claude.env.vars]\n" + line), inWorkspace + "19"},
		"session env vars":      {after("\n[session.env.vars]\n" + line), inWorkspace + "19"},
		"repo secrets":          {after("\n[repos.app.env.secrets]\n" + line), inWorkspace + "19"},
		"repo claude vars":      {after("\n[repos.app.claude.env.vars]\n" + line), inWorkspace + "19"},
		"instance vars":         {after("\n[instance.env.vars]\n" + line), inWorkspace + "19"},
		"instance claude":       {after("\n[instance.claude.env.secrets]\n" + line), inWorkspace + "19"},
		"inline table":          {after("\n[repos.app]\nenv = { vars = { OPT_KEY = \"x\" } }\n"), inWorkspace + "19"},
		"quoted name":           {after("\n[env.vars]\n\"OPT_KEY \" = \"x\"\n"), inWorkspace + "19"},
		"misspelled table":      {after("\n[env.secret]\n" + line), inWorkspace + "19"},
		"reference as text":     {after("\n[env.vars]\nOTHER = \"vault://team/OPT_KEY\"\n"), inWorkspace + "19"},
		"reference, described":  {inConfig("[claude.env.secrets.optional]\nOPT_KEY = \"vault://team/o\"\n"), inWorkspace + "8"},
		"value, described":      {inConfig("[env.vars.optional]\nOPT_KEY = \"" + elsewhereValue + "\"\n"), inWorkspace + "8"},
		"personal vars":         {personal("[global.env.vars]\n" + line), inPersonal + "2"},
		"personal block's vars": {personal("[workspaces.hooks.claude.env.vars]\n" + line), inPersonal + "2"},
		"another's block":       {personal("[workspaces.another-one.env.secrets]\n" + line), inPersonal + "2"},
		"personal, misspelled":  {personal("[global.env.secret]\n" + line), inPersonal + "2"},
		"overlay vars":          {overlay("[env.vars]\n" + line), inOverlay + "2"},
		"overlay repo secrets":  {overlay("[repos.app.env.secrets]\n" + line), inOverlay + "2"},
		"overlay claude":        {overlay("[claude.env.secrets]\n" + line), inOverlay + "2"},
		"machine vars":          {machine("[env.vars]\n" + line), inMachine + "2"},
		"machine claude vars":   {machine("[claude.env.vars]\n" + line), inMachine + "2"},
		"machine, misspelled":   {machine("[env.var]\n" + line), inMachine + "2"},
		"listed env file": {func(t *testing.T, req *HookSecretsRequest) {
			setHookConfig(t, req, "[env]\nfiles = [\"shared/team.env\"]\n"+optionalDecls)
			putText(t, configFile(req, "shared/team.env"), "OPT_KEY="+elsewhereValue+"\n")
		}, LayerEnvFile},
		"env file of another's block": {func(t *testing.T, req *HookSecretsRequest) {
			req.GlobalConfigDir = writePersonalConfig(t, "[workspaces.another-one.env]\nfiles = [\"shared/gone.env\", \"shared/own.env\"]\n")
			putText(t, configFile(req, "shared/own.env"), "OPT_KEY="+elsewhereValue+"\n")
		}, LayerEnvFile},
		"workspace env file":  {envFile("env/workspace.env", "# OPT_KEY goes here\nOPT_KEY="+elsewhereValue+"\n"), LayerEnvFile},
		"repo env file":       {envFile("env/repos/app.env", "OPT_KEY="+elsewhereValue+"\n"), LayerEnvFile},
		"misnamed env file":   {envFile("env/workspace.env.local", "OPT_KEY="+elsewhereValue+"\n"), LayerEnvFile},
		"exported":            {envFile("env/workspace.env", "\nexport OPT_KEY="+elsewhereValue+"\n"), LayerEnvFile},
		"spaces around equal": {envFile("env/workspace.env", "OPT_KEY = "+elsewhereValue+"\n"), LayerEnvFile},
		"byte order mark":     {envFile("env/workspace.env", "\ufeffOPT_KEY="+elsewhereValue+"\n"), LayerEnvFile},
		"return in a line":    {envFile("env/workspace.env", "OPT_KEY=\r"+elsewhereValue+"\n"), LayerEnvFile},
		"old Mac line ends":   {envFile("env/workspace.env", "# text\rOPT_KEY="+elsewhereValue+"\r"), LayerEnvFile},
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
			c.set(t, &req)
			h := ResolveHookSecrets(context.Background(), req)
			assertOptional(t, h, false, c.where, CauseSecretElsewhere)
			if strings.Contains(h.Problem+h.Describe(h.Missing), elsewhereValue) {
				t.Error("the value reached niwa's words")
			}
		})
	}
}

// What only describes a name, asks for it, comments on it or leaves it empty
// gives it no value, and neither does a longer name that holds it.
func TestOptionalSecretOnlyDescribedOrAskedForIsAbsent(t *testing.T) {
	const asks = `
[claude.env]
promote = ["OPT_KEY"]

[repos.app.claude.env]
promote = [
  "OPT_KEY",
]
[env.vars]
MY_OPT_KEY = "x" # OPT_KEY is another one
OPT_KEY_2 = "x"
# OPT_KEY = "x"

[env.vars.recommended]
OTHER = "goes together with OPT_KEY"

[repos.app.env.secrets.required]
OPT_KEY = "the app's own words for it"

[session.on_reap]
command = "KEY=$OPT_KEY true"
secrets = ["OPT_KEY"]

[session.before_remove]
command = '''
test -n "$OPT_KEY"
'''
optional_secrets = [
  "OPT_KEY",
]

[session.answers.mode]
command = "true"
secrets = ["OPT_KEY"]
`
	req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
	putText(t, configFile(&req, config.ConfigFile), hookConfigText(optionalDecls+asks))
	putText(t, configFile(&req, "env/workspace.env"), "# OPT_KEY=x\nMY_OPT_KEY=x\nOPT_KEY=\nexport OPT_KEY= \n")
	putText(t, configFile(&req, "hooks/tool.sh"), "echo OPT_KEY=x\n")
	useOverlay(t, &req, "[env.secrets.optional]\nOPT_KEY = \"a key from the overlay's side\"\n")
	req.GlobalConfigDir = writePersonalConfig(t, "[global.env.secrets.optional]\nOPT_KEY = \"see the team's notes\"\n")
	h := ResolveHookSecrets(context.Background(), req)
	if h.Problem != "" {
		t.Errorf("problem = %q", h.Problem)
	}
	assertOptional(t, h, true, "", CauseSecretNoValue)
}

// A command rule of the gate is only matched against commands, so a key it
// names gets no value from it.
func TestOptionalSecretInACommandRuleIsAbsent(t *testing.T) {
	useWorkspace := func(text string) func(*testing.T, *HookSecretsRequest) {
		return func(t *testing.T, req *HookSecretsRequest) { setHookConfig(t, req, optionalDecls+text) }
	}
	for name, set := range map[string]func(*testing.T, *HookSecretsRequest){
		"ask":           useWorkspace("\n[gate.commands]\nask = [\"unset OPT_KEY\"]\n"),
		"deny":          useWorkspace("\n[gate.commands]\ndeny = [\"printenv OPT_KEY\"]\n"),
		"role_liftable": useWorkspace("\n[gate.commands]\nask = [\"unset\"]\nrole_liftable = [\"unset OPT_KEY\"]\n"),
		"authority":     useWorkspace("\n[gate.commands.authority]\n\"unset OPT_KEY\" = \"merge-pr\"\n"),
		"several lines": useWorkspace("\n[gate.commands]\nask = [\n  \"make x\",\n  \"unset OPT_KEY\",\n]\n"),
		"inline":        useWorkspace("\n[gate]\ncommands = { ask = [\"unset OPT_KEY\"], authority = { \"OPT_KEY=x make\" = \"cut-release\" } }\n"),
		"overlay": func(t *testing.T, req *HookSecretsRequest) {
			useOverlay(t, req, "[gate.commands]\nask = [\"unset OPT_KEY\"]\n[gate.commands.authority]\n\"echo OPT_KEY\" = \"close-issue\"\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
			set(t, &req)
			h := ResolveHookSecrets(context.Background(), req)
			if len(h.Missing) > 0 {
				t.Error(h.Describe(h.Missing))
			}
			assertOptional(t, h, true, "", CauseSecretNoValue)
		})
	}
}

// Beside a command rule, a place that may give the key a value still counts,
// and so does what the gate wouldn't read as a rule. The line shown is that
// place's, not the rule's, and there is none when it can't be told.
func TestOptionalSecretBesideACommandRuleIsNotAbsent(t *testing.T) {
	const (
		line  = "OPT_KEY = \"" + elsewhereValue + "\"\n"
		rules = "\n[gate.commands]\nask = [\n  \"unset OPT_KEY\",\n]\n" // lines 18 to 21

		inWorkspace = "the workspace config's workspace.toml"
		inOverlay   = "the workspace overlay's workspace-overlay.toml"
		inPersonal  = "the personal config's niwa.toml"
		inMachine   = "niwa's own config.toml"
	)
	type set = func(*testing.T, *HookSecretsRequest)
	after := func(text string) set {
		return func(t *testing.T, req *HookSecretsRequest) { setHookConfig(t, req, optionalDecls+text) }
	}
	// withRules puts text in another file, beside a workspace config with the rules.
	withRules := func(put set) set {
		return func(t *testing.T, req *HookSecretsRequest) {
			setHookConfig(t, req, optionalDecls+rules)
			put(t, req)
		}
	}
	overlay := func(text string) set {
		return withRules(func(t *testing.T, req *HookSecretsRequest) { useOverlay(t, req, text) })
	}
	personal := func(text string) set {
		return withRules(func(t *testing.T, req *HookSecretsRequest) { req.GlobalConfigDir = writePersonalConfig(t, text) })
	}
	machine := func(text string) set {
		return withRules(func(t *testing.T, _ *HookSecretsRequest) { putMachineConfig(t, text) })
	}
	for name, c := range map[string]struct {
		set   set
		where string
	}{
		"a source below":          {after(rules + "\n[env.vars]\n" + line), inWorkspace + ", line 24"},
		"a source above":          {after("\n[env.vars]\n" + line + rules), inWorkspace + ", line 19"},
		"the rule's own text":     {after(rules + "\n[env.vars]\nOTHER = \"unset OPT_KEY\"\n"), inWorkspace + ", line 24"},
		"below an authority rule": {after("\n[gate.commands.authority]\n\"unset OPT_KEY\" = \"merge-pr\"\n\n[env.vars]\n" + line), inWorkspace + ", line 22"},
		"below a comment":         {after("\n# OPT_KEY is set below\n[env.vars]\nOTHER = \"x\" # not OPT_KEY\n" + line), inWorkspace + ", line 21"},
		"below an empty entry":    {after("\n[env.vars]\nOPT_KEY = \"\"\n\n[claude.env.vars]\n" + line), inWorkspace + ", line 22"},
		"in a text of many lines": {after(rules + "\n[env.vars]\nOTHER = \"\"\"\n[gate.commands]\nask = [\"unset OPT_KEY\"]\n\"\"\"\n"), inWorkspace + ", line 26"},
		"written with an escape":  {after(rules + "\n[env.vars]\n\"OPT\\u005fKEY\" = \"" + elsewhereValue + "\"\n"), inWorkspace},
		"another key gets in the way": {
			after("\n[env.vars]\nOPT_KEY_ = \"x\"\n" + line), inWorkspace,
		},
		"in the overlay":         {overlay("[gate.commands]\ndeny = [\"unset OPT_KEY\"]\n[env.vars]\n" + line), inOverlay + ", line 4"},
		"in the personal config": {personal("[global.env.vars]\n" + line), inPersonal + ", line 2"},
		"in niwa's own config":   {machine("[env.vars]\n" + line), inMachine + ", line 2"},
		"in an env file": {withRules(func(t *testing.T, req *HookSecretsRequest) {
			putText(t, configFile(req, "env/workspace.env"), "OPT_KEY="+elsewhereValue+"\n")
		}), LayerEnvFile},
		"rules in the personal":     {personal("[gate.commands]\nask = [\"unset OPT_KEY\"]\n"), inPersonal + ", line 2"},
		"rules in niwa's own":       {machine("[gate.commands]\nask = [\"unset OPT_KEY\"]\n"), inMachine + ", line 2"},
		"rules of a repo":           {after("\n[repos.app.gate.commands]\nask = [\"unset OPT_KEY\"]\n"), inWorkspace + ", line 19"},
		"a rule that is text":       {after("\n[gate.commands]\nask = \"unset OPT_KEY\"\n"), inWorkspace + ", line 19"},
		"a list with a number":      {after("\n[gate.commands]\nask = [\"unset OPT_KEY\", 1]\n"), inWorkspace + ", line 19"},
		"a list with a blank entry": {after("\n[gate.commands]\ndeny = [\"unset OPT_KEY\", \" \"]\n"), inWorkspace + ", line 19"},
		"a list of lists":           {after("\n[gate.commands]\nrole_liftable = [[\"unset OPT_KEY\"]]\n"), inWorkspace + ", line 19"},
		"a list the gate lacks":     {after("\n[gate.commands]\nallow = [\"unset OPT_KEY\"]\n"), inWorkspace + ", line 19"},
		"no authority":              {after("\n[gate.commands.authority]\nOPT_KEY = \"" + elsewhereValue + "\"\n"), inWorkspace + ", line 19"},
		"an authority as a list":    {after("\n[gate.commands.authority]\n\"unset OPT_KEY\" = [\"merge-pr\"]\n"), inWorkspace + ", line 19"},
		"authority as a list":       {after("\n[gate.commands]\nauthority = [\"unset OPT_KEY\"]\n"), inWorkspace + ", line 19"},
		"another table of the gate": {after("\n[gate.release]\nworkflows = [\"OPT_KEY\"]\n"), inWorkspace + ", line 19"},
		"many gates":                {after("\n[[gate]]\n[gate.commands]\nask = [\"unset OPT_KEY\"]\n"), inWorkspace + ", line 20"},
		"many command tables":       {after("\n[[gate.commands]]\nask = [\"unset OPT_KEY\"]\n"), inWorkspace + ", line 19"},
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
			c.set(t, &req)
			h := ResolveHookSecrets(context.Background(), req)
			assertOptional(t, h, false, c.where, CauseSecretElsewhere)
			if strings.Contains(h.Problem+h.Describe(h.Missing), elsewhereValue) {
				t.Error("the value reached niwa's words")
			}
		})
	}
}

// A place that is there and can't be read isn't one that isn't there.
func TestOptionalSecretIsNotAbsentBesideABrokenPlace(t *testing.T) {
	link := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("nowhere", path); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		set     func(*testing.T, *HookSecretsRequest)
		problem string
		layer   string
	}{
		"workspace.env link": {func(t *testing.T, req *HookSecretsRequest) {
			link(t, configFile(req, "env/workspace.env"))
		}, "an env file could not be read", LayerEnvFile},
		"repo env file link": {func(t *testing.T, req *HookSecretsRequest) {
			link(t, configFile(req, "env/repos/app.env"))
		}, "an env file could not be read", LayerEnvFile},
		"env directory link": {func(t *testing.T, req *HookSecretsRequest) {
			link(t, configFile(req, "env"))
		}, "the workspace's env files could not be looked for", LayerEnvFile},
		"env repos link": {func(t *testing.T, req *HookSecretsRequest) {
			link(t, configFile(req, "env/repos"))
		}, "the workspace's env files could not be looked for", LayerEnvFile},
		"env file in another encoding": {func(t *testing.T, req *HookSecretsRequest) {
			putText(t, configFile(req, "env/workspace.env"), "O\x00P\x00T\x00")
		}, "isn't plain text", LayerEnvFile},
		"no workspace.toml": {func(t *testing.T, req *HookSecretsRequest) {
			if err := os.Remove(configFile(req, config.ConfigFile)); err != nil {
				t.Fatal(err)
			}
		}, "the workspace config's workspace.toml could not be read", LayerWorkspace},
		"no config directory": {func(t *testing.T, req *HookSecretsRequest) {
			dir := configFile(req, "")
			if err := os.Rename(dir, dir+".prev"); err != nil {
				t.Fatal(err)
			}
		}, "the workspace config could not be read", LayerWorkspace},
		"personal config without its file": {func(t *testing.T, req *HookSecretsRequest) {
			req.GlobalConfigDir = t.TempDir()
		}, "the personal config's niwa.toml could not be read", LayerPersonal},
		"personal config's file a link": {func(t *testing.T, req *HookSecretsRequest) {
			req.GlobalConfigDir = t.TempDir()
			link(t, filepath.Join(req.GlobalConfigDir, GlobalConfigOverrideFile))
		}, "the personal config's niwa.toml could not be read", LayerPersonal},
		"personal config a link": {func(t *testing.T, req *HookSecretsRequest) {
			req.GlobalConfigDir = filepath.Join(t.TempDir(), "global")
			link(t, req.GlobalConfigDir)
		}, "the personal config could not be read", LayerPersonal},
		"machine config a link": {func(t *testing.T, _ *HookSecretsRequest) {
			path, err := config.GlobalConfigPath()
			if err != nil {
				t.Fatal(err)
			}
			link(t, path)
		}, "niwa's own config.toml could not be read", LayerMachine},
		"overlay of another repository": {func(t *testing.T, req *HookSecretsRequest) {
			recordOverlayFrom(t, useOverlay(t, req, "[env.vars]\nX = \"x\"\n"), "https://git.example.com/acme/recorded-overlay.git")
		}, "is of another repository", LayerOverlay},
		"overlay with no record": {func(t *testing.T, req *HookSecretsRequest) {
			if err := os.Remove(filepath.Join(useOverlay(t, req, "[env.vars]\nX = \"x\"\n"), ProvenanceFile)); err != nil {
				t.Fatal(err)
			}
		}, "has no record of where niwa fetched it from", LayerOverlay},
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
			c.set(t, &req)
			h := ResolveHookSecrets(context.Background(), req)
			if !slices.Equal(h.Missing, []string{"OPT_KEY"}) || len(h.Absent) != 0 {
				t.Errorf("missing = %v and absent = %v, want OPT_KEY missing", h.Missing, h.Absent)
			}
			if got, want := h.Describe([]string{"OPT_KEY"}), "OPT_KEY ("+c.layer+": "+string(CauseSecretUnreadable)+")"; got != want {
				t.Errorf("described as %q, want %q", got, want)
			}
			if !strings.Contains(h.Problem, c.problem) {
				t.Errorf("problem = %q, want it to say %q", h.Problem, c.problem)
			}
		})
	}
}

// putLayerConfig has, for each config the look for optional secrets reads, a
// function that puts content in its place and returns the file's path.
func putLayerConfig(content string) map[string]func(*testing.T, *HookSecretsRequest) string {
	return map[string]func(*testing.T, *HookSecretsRequest) string{
		LayerMachine: func(t *testing.T, _ *HookSecretsRequest) string {
			putMachineConfig(t, content)
			path, err := config.GlobalConfigPath()
			if err != nil {
				t.Fatal(err)
			}
			return path
		},
		LayerPersonal: func(t *testing.T, req *HookSecretsRequest) string {
			req.GlobalConfigDir = t.TempDir()
			path := filepath.Join(req.GlobalConfigDir, GlobalConfigOverrideFile)
			putText(t, path, content)
			return path
		},
		// No secret resolves from this one, so only the look reads it.
		LayerPersonal + ", skipped": func(t *testing.T, req *HookSecretsRequest) string {
			req.SkippedGlobalConfigDir = t.TempDir()
			path := filepath.Join(req.SkippedGlobalConfigDir, GlobalConfigOverrideFile)
			putText(t, path, content)
			return path
		},
		LayerOverlay: func(t *testing.T, req *HookSecretsRequest) string {
			path := filepath.Join(useOverlay(t, req, "[env.vars]\nX = \"x\"\n"), config.OverlayConfigFile)
			putText(t, path, content)
			return path
		},
		LayerWorkspace: func(t *testing.T, req *HookSecretsRequest) string {
			path := configFile(req, config.ConfigFile)
			putText(t, path, content)
			return path
		},
	}
}

// A config past a limit wasn't read, so a name it may give a value isn't absent.
func TestOptionalSecretIsNotAbsentBesideAConfigPastALimit(t *testing.T) {
	for limit, tc := range pastTOMLLimits {
		for layer, put := range putLayerConfig(tc.content) {
			t.Run(limit+"/"+layer, func(t *testing.T) {
				req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
				// Reading 16 MiB under the race detector can take over a second.
				req.Timeout = time.Minute
				path := put(t, &req)
				h := ResolveHookSecrets(context.Background(), req)
				if !slices.Contains(h.Missing, "OPT_KEY") || len(h.Absent) != 0 {
					t.Errorf("missing = %v and absent = %v, want OPT_KEY missing", h.Missing, h.Absent)
				}
				from, _, _ := strings.Cut(layer, ",")
				if got, want := h.Describe([]string{"OPT_KEY"}), "OPT_KEY ("+from+": "+string(CauseSecretUnreadable)+")"; got != want {
					t.Errorf("described as %q, want %q", got, want)
				}
				checkLimitText(t, h.Problem, path+tc.words)
			})
		}
	}
}

// Nothing the look says about a config that isn't TOML repeats what is in it.
func TestTheLookQuotesNothingFromABrokenConfig(t *testing.T) {
	for _, tc := range brokentoml.Cases {
		for layer, put := range putLayerConfig(tc.Content) {
			t.Run(tc.Name+"/"+layer, func(t *testing.T) {
				req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
				req.Timeout = time.Minute
				put(t, &req)
				h := ResolveHookSecrets(context.Background(), req)
				if !slices.Contains(h.Missing, "OPT_KEY") || len(h.Absent) != 0 {
					t.Errorf("missing = %v and absent = %v, want OPT_KEY missing", h.Missing, h.Absent)
				}
				checkBrokenText(t, h.Problem+"\n"+h.Describe([]string{"OPT_KEY"}), "could not be parsed (line 2)", tc.Value)
			})
		}
	}
}

// openDoes is a provider that does something when it's opened, which is after
// the first look and before the last.
type openDoes struct{ do func() }

func (openDoes) Kind() string { return "hookdoes" }

func (o openDoes) Open(context.Context, vault.ProviderConfig) (vault.Provider, error) {
	o.do()
	return nil, errors.New("gone")
}

// swapDir puts a copy of a layer's directory in its place, as apply does.
func swapDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.CopyFS(dir+".next", os.DirFS(dir)); err != nil {
		t.Error(err)
	}
	if err := os.Rename(dir, dir+".prev"); err != nil {
		t.Error(err)
	}
	if err := os.Rename(dir+".next", dir); err != nil {
		t.Error(err)
	}
}

// A look whose layer was replaced on the way may have read half of each, so it
// doesn't stand, even when the texts are the same.
func TestLookNoticesALayerReplacedWhileItReads(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "layer")
	putText(t, filepath.Join(dir, "x.toml"), "[env.vars]\n")
	l := &look{files: map[string][]byte{}, dirs: map[string]os.FileInfo{}, named: map[string]string{}}
	if _, err := l.layer(dir, "x.toml", "the layer", nil); err != nil {
		t.Fatal(err)
	}
	if !l.sameDirs() {
		t.Error("an untouched layer counts as replaced")
	}
	swapDir(t, dir)
	if l.sameDirs() {
		t.Error("a replaced layer counts as the same")
	}
}

// A change, between the looks, of a file the answer rests on leaves the name in
// Missing. What niwa writes beside those files changes nothing.
func TestOptionalSecretWhenTheConfigurationChangesMeanwhile(t *testing.T) {
	const changed = "the configuration changed while niwa looked at it"
	overlayDir := func(t *testing.T) string {
		dir, err := config.OverlayDir(recordedOverlayURL)
		if err != nil {
			t.Error(err)
		}
		return dir
	}
	drop := func(t *testing.T, path string) {
		t.Helper()
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
		if err := os.RemoveAll(path); err != nil {
			t.Error(err)
		}
	}
	for name, c := range map[string]struct {
		do func(*testing.T, *HookSecretsRequest)
		// problem is what niwa says, "" when the name may be missing.
		problem string
	}{
		"nothing": {func(*testing.T, *HookSecretsRequest) {}, ""},
		"a fresh copy of the config directory": {func(t *testing.T, req *HookSecretsRequest) {
			swapDir(t, configFile(req, ""))
		}, ""},
		"another config directory": {func(t *testing.T, req *HookSecretsRequest) {
			swapDir(t, configFile(req, ""))
			putText(t, configFile(req, "env/workspace.env"), "X=2\n")
		}, changed},
		"config directory moved aside": {func(t *testing.T, req *HookSecretsRequest) {
			if err := os.Rename(configFile(req, ""), configFile(req, "")+".prev"); err != nil {
				t.Error(err)
			}
		}, "the workspace config could not be read"},
		"workspace.toml gone": {func(t *testing.T, req *HookSecretsRequest) {
			drop(t, configFile(req, config.ConfigFile))
		}, "the workspace config's workspace.toml could not be read"},
		"overlay gone": {func(t *testing.T, _ *HookSecretsRequest) {
			drop(t, overlayDir(t))
		}, "the workspace overlay could not be looked for"},
		"overlay's config gone": {func(t *testing.T, _ *HookSecretsRequest) {
			drop(t, filepath.Join(overlayDir(t), config.OverlayConfigFile))
		}, "the workspace overlay's workspace-overlay.toml could not be read"},
		"personal config gone": {func(t *testing.T, req *HookSecretsRequest) {
			drop(t, req.GlobalConfigDir)
		}, changed},
		"personal config's file gone": {func(t *testing.T, req *HookSecretsRequest) {
			drop(t, filepath.Join(req.GlobalConfigDir, GlobalConfigOverrideFile))
		}, "the personal config's niwa.toml could not be read"},
		"env file gone": {func(t *testing.T, req *HookSecretsRequest) {
			drop(t, configFile(req, "env/workspace.env"))
		}, changed},
		"another overlay": {func(t *testing.T, _ *HookSecretsRequest) {
			swapDir(t, overlayDir(t))
			putText(t, filepath.Join(overlayDir(t), config.OverlayConfigFile), "[env.vars]\nX = \"y\"\n")
		}, changed},
		"unreadable at first": {func(t *testing.T, req *HookSecretsRequest) {
			if err := os.Remove(configFile(req, "env/repos")); err != nil {
				t.Error(err)
			}
		}, "env files could not be looked for"},
		"env file came":    {func(t *testing.T, req *HookSecretsRequest) { putText(t, configFile(req, "env/repos/app.env"), "X=1\n") }, changed},
		"env file changed": {func(t *testing.T, req *HookSecretsRequest) { putText(t, configFile(req, "env/workspace.env"), "X=2\n") }, changed},
		"env file rewritten": {func(t *testing.T, req *HookSecretsRequest) {
			putText(t, configFile(req, "env/workspace.env"), "X=1\n")
		}, ""},
		"state, sessions, instances and the registry": {func(t *testing.T, req *HookSecretsRequest) {
			if err := SaveState(req.WorkspaceRoot, &InstanceState{OverlayURL: recordedOverlayURL, InstanceName: "x"}); err != nil {
				t.Error(err)
			}
			putText(t, configFile(req, "sessions/one.json"), "{}")
			putText(t, filepath.Join(req.WorkspaceRoot, "hooks-2", config.ConfigDir, "instance.json"), "{}")
			putMachineConfig(t, "[registry.other]\nroot = \"/nowhere\"\n")
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var req HookSecretsRequest
			text := optionalDecls + "\n[vault.providers.does]\nkind = \"hookdoes\"\n"
			text = strings.Replace(text, "[env.secrets]\n", "[env.secrets]\nWAIT_KEY = \"vault://does/w\"\n", 1)
			req = optionalRequest(t, projectVault{"team": teamAnswers}, text)
			req.Names, req.Optional = nil, []string{"OPT_KEY", "WAIT_KEY"}
			req.Timeout = 5 * time.Second
			if err := req.Registry.Register(openDoes{func() { c.do(t, &req) }}); err != nil {
				t.Fatal(err)
			}
			useOverlay(t, &req, "[env.vars]\nX = \"x\"\n")
			putText(t, configFile(&req, "env/workspace.env"), "X=1\n")
			req.GlobalConfigDir = writePersonalConfig(t, "[global.env.vars]\nX = \"x\"\n")
			if name == "unreadable at first" {
				if err := os.Symlink("nowhere", configFile(&req, "env/repos")); err != nil {
					t.Fatal(err)
				}
			}

			h := ResolveHookSecrets(context.Background(), req)
			if got := slices.Contains(h.Absent, "OPT_KEY"); got != (c.problem == "") {
				t.Errorf("absent = %v and missing = %v (%s)", h.Absent, h.Missing, h.Problem)
			}
			if !strings.Contains(h.Problem, c.problem) {
				t.Errorf("problem = %q, want it to say %q", h.Problem, c.problem)
			}
		})
	}
}

// The files the look reads past --no-overlay and --skip-global count as a
// change like any other.
func TestOptionalSecretWhenALeftOutLayerChangesMeanwhile(t *testing.T) {
	const (
		source    = "https://github.com/myorg/dot-niwa.git"
		unrelated = "[env.vars]\nX = \"x\"\n"
		other     = "[env.vars]\nX = \"y\"\n"
		changed   = "the configuration changed while niwa looked at it"
	)
	derived, _ := config.DeriveOverlayURL(source)
	for name, c := range map[string]struct {
		copied  bool
		do      func(*testing.T, *HookSecretsRequest)
		problem string
	}{
		"nothing": {true, func(*testing.T, *HookSecretsRequest) {}, ""},
		"overlay copy changed": {true, func(t *testing.T, _ *HookSecretsRequest) {
			placeOverlayClone(t, derived, other)
		}, changed},
		"overlay copy came": {false, func(t *testing.T, _ *HookSecretsRequest) {
			placeOverlayClone(t, derived, unrelated)
		}, changed},
		"personal config changed": {true, func(t *testing.T, req *HookSecretsRequest) {
			putText(t, filepath.Join(req.SkippedGlobalConfigDir, GlobalConfigOverrideFile), other)
		}, changed},
		"instance applied with another overlay": {true, func(t *testing.T, req *HookSecretsRequest) {
			placeOverlayClone(t, recordedOverlayURL, unrelated)
			putInstance(t, req, recordedOverlayURL)
		}, changed},
		"instance applied with the same overlay": {true, func(t *testing.T, req *HookSecretsRequest) {
			putInstance(t, req, derived)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var req HookSecretsRequest
			text := optionalDecls + "\n[vault.providers.does]\nkind = \"hookdoes\"\n"
			text = strings.Replace(text, "[env.secrets]\n", "[env.secrets]\nWAIT_KEY = \"vault://does/w\"\n", 1)
			req = optionalRequest(t, projectVault{"team": teamAnswers}, text)
			req.Names, req.Optional = nil, []string{"OPT_KEY", "WAIT_KEY"}
			req.Timeout = 5 * time.Second
			req.ConfigSourceURL = source
			req.SkippedGlobalConfigDir = writePersonalConfig(t, unrelated)
			if err := req.Registry.Register(openDoes{func() { c.do(t, &req) }}); err != nil {
				t.Fatal(err)
			}
			if err := SaveState(req.WorkspaceRoot, &InstanceState{NoOverlay: true, SkipGlobal: true}); err != nil {
				t.Fatal(err)
			}
			if c.copied {
				placeOverlayClone(t, derived, unrelated)
			}

			h := ResolveHookSecrets(context.Background(), req)
			if got := slices.Contains(h.Absent, "OPT_KEY"); got != (c.problem == "") {
				t.Errorf("absent = %v and missing = %v (%s)", h.Absent, h.Missing, h.Problem)
			}
			if !strings.Contains(h.Problem, c.problem) {
				t.Errorf("problem = %q, want it to say %q", h.Problem, c.problem)
			}
		})
	}
}

// putInstance makes an instance that was applied with the overlay at url.
func putInstance(t *testing.T, req *HookSecretsRequest, url string) string {
	t.Helper()
	dir := filepath.Join(req.WorkspaceRoot, "hooks-2")
	if err := SaveState(dir, &InstanceState{InstanceName: "hooks-2", OverlayURL: url}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// An instance made before `niwa create` recorded --skip-global and --no-overlay
// has neither in its state, so an apply there reads both layers for its sessions.
// A name one of them holds has a value then, whatever the workspace chose.
func TestOptionalSecretInALayerTheWorkspaceLeftOut(t *testing.T) {
	const (
		source    = "https://github.com/myorg/dot-niwa.git"
		naming    = "[env.vars]\nOPT_KEY = \"" + elsewhereValue + "\"\n"
		unrelated = "[env.vars]\nX = \"x\"\n"
		inOverlay = "the workspace overlay's workspace-overlay.toml, line 2"
	)
	derived, _ := config.DeriveOverlayURL(source)
	for name, c := range map[string]struct {
		set func(*testing.T, *HookSecretsRequest)
		// layer and cause are why the name is kept, "" when it may be missing.
		layer   string
		cause   MissingSecretCause
		problem string
	}{
		"personal config names it": {func(t *testing.T, req *HookSecretsRequest) {
			req.SkippedGlobalConfigDir = writePersonalConfig(t, "[global.env.secrets]\nOPT_KEY = \""+elsewhereValue+"\"\n")
		}, "the personal config's niwa.toml, line 2", CauseSecretElsewhere, ""},
		"personal config doesn't": {func(t *testing.T, req *HookSecretsRequest) {
			req.SkippedGlobalConfigDir = writePersonalConfig(t, unrelated)
		}, "", "", ""},
		"no personal config": {func(t *testing.T, req *HookSecretsRequest) {
			req.SkippedGlobalConfigDir = filepath.Join(t.TempDir(), "none")
		}, "", "", ""},
		"overlay copy names it": {func(t *testing.T, _ *HookSecretsRequest) {
			placeOverlayClone(t, derived, naming)
		}, inOverlay, CauseSecretElsewhere, ""},
		"overlay copy doesn't": {func(t *testing.T, _ *HookSecretsRequest) {
			placeOverlayClone(t, derived, unrelated)
		}, "", "", ""},
		"no overlay copy": {func(*testing.T, *HookSecretsRequest) {}, "", "", ""},
		"an instance's own overlay names it": {func(t *testing.T, req *HookSecretsRequest) {
			placeOverlayClone(t, recordedOverlayURL, naming)
			putInstance(t, req, recordedOverlayURL)
		}, inOverlay, CauseSecretElsewhere, ""},
		"an instance's overlay copy gone": {func(t *testing.T, req *HookSecretsRequest) {
			putInstance(t, req, derived)
		}, LayerOverlay, CauseSecretUnreadable, "the instance hooks-2 was applied with an overlay: the workspace overlay could not be looked for"},
		"an instance's state unreadable": {func(t *testing.T, req *HookSecretsRequest) {
			putText(t, filepath.Join(putInstance(t, req, ""), StateDir, StateFile), "{")
		}, LayerOverlay, CauseSecretUnreadable, "the state of the instance hooks-2 could not be read"},
		"an instance's state out of reach": {func(t *testing.T, req *HookSecretsRequest) {
			dir := filepath.Join(putInstance(t, req, ""), StateDir)
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			if _, err := os.ReadDir(dir); err == nil {
				t.Skip("this user can read any directory")
			}
		}, LayerOverlay, CauseSecretUnreadable, "the workspace's instances could not be looked for"},
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
			req.ConfigSourceURL = source
			if err := SaveState(req.WorkspaceRoot, &InstanceState{NoOverlay: true, SkipGlobal: true}); err != nil {
				t.Fatal(err)
			}
			c.set(t, &req)
			h := ResolveHookSecrets(context.Background(), req)
			assertOptional(t, h, c.cause == "", c.layer, cmp.Or(c.cause, CauseSecretNoValue))
			if !strings.Contains(h.Problem, c.problem) {
				t.Errorf("problem = %q, want it to say %q", h.Problem, c.problem)
			}
			if strings.Contains(h.Problem+h.Describe(h.Missing), elsewhereValue) {
				t.Error("the value reached niwa's words")
			}
		})
	}
}
