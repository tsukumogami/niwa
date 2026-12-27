package niwa_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
)

// plantedIn is every variable whose value could reach a message of
// PrepareInstance: those the source of its packages reads
// (TestEveryVariableIsPlanted holds the list to it), and those that Go's own
// libraries and the programs it runs read, which no scan of niwa's source
// shows. The value is what TestPrepareInstanceShowsNoVariablesValue plants in
// it beside all the others. With an empty one here the variable would stop that
// call, so it's planted in a call of its own.
var plantedIn = map[string]string{
	"CLAUDE_CODE_PLUGIN_CACHE_DIR":   "planted-cache",
	"CLAUDE_CODE_TMPDIR":             "planted-tmp",
	"CLAUDE_CODE_USE_COWORK_PLUGINS": "planted-yes",
	"CLAUDE_CONFIG_DIR":              "",
	"CLAUDE_PROJECT_DIR":             "planted-project",
	"CLAUDE_SESSION_ID":              "planted-session",
	"CODEX_HOME":                     "",
	"CODEX_THREAD_ID":                "",
	"GH_TOKEN":                       "planted-token",
	"GITHUB_TOKEN":                   "planted-token",
	"GIT_CONFIG_GLOBAL":              "planted-global",
	"GIT_CONFIG_NOSYSTEM":            "",
	"GIT_CONFIG_SYSTEM":              "planted-system",
	"HOME":                           "",
	"INFISICAL_TOKEN":                "planted-token",
	"KOTO_HOME":                      "planted-koto",
	"NIWA_CALLER_KEY":                "",
	"NIWA_DISPATCH_MODE":             "planted-mode",
	"NIWA_GITHUB_API_URL":            "",
	"NIWA_INFISICAL_API_URL":         "",
	"NIWA_REAP_IDLE_GRACE":           "planted-grace",
	"NIWA_RESPONSE_FILE":             "planted-response",
	"NIWA_TEST_FAULT":                "",
	"NIWA_TEST_VAULT_TIMEOUT":        "planted-timeout",
	"NIWA_WORKTREE_REPO":             "planted-repo",
	"PATH":                           "",
	"SSL_CERT_FILE":                  "planted-certificates",
	"XDG_CONFIG_HOME":                "",
	"XDG_STATE_HOME":                 "planted-state",

	// Read by names internal/agentplan holds: what an agent's session sets.
	"CLAUDECODE":             "",
	"CLAUDE_CODE_ENTRYPOINT": "",
	"CLAUDE_CODE_SESSION_ID": "",
	"CLAUDE_JOB_DIR":         "",

	// Read only in the functional tests' build of niwa.
	"NIWA_TEST_ANCESTRY_STOP_PID":    "planted-pid",
	"NIWA_TEST_CALLER_RECORDS_HOME":  "planted-records",
	"NIWA_TEST_CALLER_TERMINAL":      "planted-terminal",
	"NIWA_TEST_GIT_ENV_PROBE":        "planted-probe",
	"NIWA_TEST_MIRROR_LOCK_WAIT":     "planted-wait",
	"NIWA_TEST_REMOVAL_CA_FILE":      "planted-ca",
	"NIWA_TEST_REMOVAL_FILE_REMOTES": "planted-remotes",
	"NIWA_TEST_REMOVAL_PLANT_AT":     "planted-at",
	"NIWA_TEST_REMOVAL_PLANT_CMD":    "planted-cmd",

	// By hand: what Go's libraries read. net/http reads the proxies once in a
	// process, so a process of its own has them.
	"HTTP_PROXY": "", "HTTPS_PROXY": "", "NO_PROXY": "",
	"http_proxy": "", "https_proxy": "", "no_proxy": "",
	"TMPDIR":         "",
	"GODEBUG":        "planted=1",
	"LOCALDOMAIN":    "planted-domain",
	"REQUEST_METHOD": "planted-method",
	"RES_OPTIONS":    "planted-option",
	"SSL_CERT_DIR":   "planted-certificates",
	"TZ":             "planted-zone",
	"ZONEINFO":       "planted-zones",

	// By hand: what git, ssh, gh and infisical read. What they print is kept
	// apart from a message; an address git makes out of its settings isn't
	// printed by git alone.
	"ALL_PROXY": "", "all_proxy": "",
	"GIT_COMMON_DIR":            "",
	"GIT_CONFIG_PARAMETERS":     "",
	"GIT_DIR":                   "",
	"GIT_WORK_TREE":             "",
	"GH_CONFIG_DIR":             "planted-gh",
	"GH_ENTERPRISE_TOKEN":       "planted-token",
	"GH_HOST":                   "planted-host",
	"GIT_ASKPASS":               "planted-askpass",
	"GIT_CONFIG_COUNT":          "1",
	"GIT_CONFIG_KEY_0":          "url.https://planted-host/planted-path/.insteadOf",
	"GIT_CONFIG_VALUE_0":        "planted-prefix:",
	"GIT_SSH":                   "planted-ssh",
	"GIT_SSH_COMMAND":           "planted-ssh",
	"GIT_SSH_VARIANT":           "planted-variant",
	"GIT_PROXY_COMMAND":         "planted-proxy",
	"GIT_SSL_CAINFO":            "planted-certificates",
	"GIT_SSL_CAPATH":            "planted-certificates",
	"GIT_SSL_NO_VERIFY":         "planted-verify",
	"GIT_HTTP_PROXY_AUTHMETHOD": "planted-method",
	"INFISICAL_API_URL":         "https://planted-host/planted-path",
	"SSH_ASKPASS":               "planted-askpass",

	// By hand: the other addresses and credentials internal/envtext guards.
	"ANTHROPIC_API_KEY":                      "planted-token",
	"ANTHROPIC_AUTH_TOKEN":                   "planted-token",
	"ANTHROPIC_BASE_URL":                     "https://planted-host/planted-path",
	"CLAUDE_CODE_OAUTH_TOKEN":                "planted-token",
	"GITHUB_ENTERPRISE_TOKEN":                "planted-token",
	"INFISICAL_DOMAIN":                       "https://planted-host/planted-path",
	"INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN":  "planted-token",
	"INFISICAL_UNIVERSAL_AUTH_CLIENT_ID":     "planted-id",
	"INFISICAL_UNIVERSAL_AUTH_CLIENT_SECRET": "planted-secret",
	"NIWA_INFISICAL_OPERATOR_TOKEN":          "planted-token",
}

// unnamed is the reads whose variable the source doesn't name where it reads
// it, each with what it reads.
var unnamed = map[string]string{
	"internal/agentplan/agenthome.go homeOverride: lookupEnv(r.HomeEnv)":                   "what the test below takes from internal/agentplan",
	"internal/callerplace/act.go Find: lookupEnv(name)":                                    "what the test below takes from internal/agentplan, and NIWA_CALLER_KEY; a message gives the name",
	"internal/callerplace/act.go agentVariableName: get(n)":                                "the same",
	"internal/enginebase/childenv.go LookupChildEnv: os.LookupEnv(name)":                   "what its callers name, and they are in this list",
	"internal/envtext/envtext.go Set: os.Getenv(name)":                                     "what its callers name; it gives back the name and not the value",
	"internal/gate/runs.go ResolveRuns: lookup(…)":                                         "a program's file, no variable",
	"internal/lineage/walk.go Walk: get(parent)":                                           "a session's entry, no variable",
	"internal/removalpass/answers.go answerEnv: enginebase.LookupChildEnv(name)":           "what the workspace's own command of a removal gets; a message gives the name",
	"internal/removalpass/hook_settings.go callerSetting: enginebase.LookupChildEnv(name)": "what the workspace's own command of a removal gets; a message gives the name",
	"internal/removalpass/on_reap.go onReapEnv: enginebase.LookupChildEnv(name)":           "what the workspace's own command of a removal gets; a message gives the name",
	"internal/removalpass/over.go overEnv: enginebase.LookupChildEnv(name)":                "what the workspace's own command of a removal gets; a message gives the name",
	"internal/removalpass/removal_gate.go removalGateEnv: enginebase.LookupChildEnv(name)": "what the workspace's own command of a removal gets; a message gives the name",
	"internal/removalpass/over.go overEnv: os.LookupEnv(name)":                             "PATH and HOME, for the same command",
	"internal/testhook/enable_functional.go getenv: os.Getenv(name)":                       "the NIWA_TEST_ variables above, in the functional tests' build",
	"internal/testhook/enable_functional.go lookupenv: os.LookupEnv(name)":                 "the same",
	"prepare.go checkEnv: os.Getenv(name)":                                                 "HOME and XDG_CONFIG_HOME; the message gives the name",
	"prepare.go checkEnv: os.LookupEnv(name)":                                              "each variable of Env, to compare the two; the message gives the name",
}

// The names niwa's code gives a function that reads one variable of an
// environment, and those of a package's function or a field that does.
var (
	readsEnv   = regexp.MustCompile(`(?i)^(getenv|lookup(child)?env|expandenv|lookup|env|get)$`)
	readsEnvOf = regexp.MustCompile(`(?i)^(getenv|lookup(child)?env|expandenv)$`)
)

// variablesRead finds what the files of folders read from an environment: the
// variables, each with one place that reads it, and the reads whose variable
// the source doesn't name, by their place.
func variablesRead(folders map[string]map[string]*ast.File) (read map[string]string, others []string) {
	// texts is what a constant or a variable of a package holds, by the
	// package's folder and the name. "=" goes before another one's name.
	texts := map[string]string{}
	lists := map[string][]string{} // the same, for a list of them
	found := func(name string) string {
		for strings.HasPrefix(name, "=") {
			name = texts[name[1:]]
		}
		return name
	}
	named := func(dir string, f *ast.File, e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			text, _ := strconv.Unquote(e.Value)
			return text
		case *ast.Ident:
			return "=" + dir + " " + e.Name
		case *ast.SelectorExpr:
			if x, ok := e.X.(*ast.Ident); ok {
				return "=" + importedAs(f, x.Name) + " " + e.Sel.Name
			}
		}
		return ""
	}
	for dir, files := range folders {
		for _, f := range files {
			for _, d := range f.Decls {
				if g, ok := d.(*ast.GenDecl); ok && (g.Tok == token.CONST || g.Tok == token.VAR) {
					for _, s := range g.Specs {
						v := s.(*ast.ValueSpec)
						for i, value := range v.Values {
							if i >= len(v.Names) {
								continue
							}
							texts[dir+" "+v.Names[i].Name] = named(dir, f, value)
							list, ok := value.(*ast.CompositeLit)
							if !ok {
								continue
							}
							for _, e := range list.Elts {
								if kv, ok := e.(*ast.KeyValueExpr); ok {
									e = kv.Key
								}
								lists[dir+" "+v.Names[i].Name] = append(lists[dir+" "+v.Names[i].Name], named(dir, f, e))
							}
						}
					}
				}
			}
		}
	}
	read = map[string]string{}
	for dir, files := range folders {
		for file, f := range files {
			for _, d := range f.Decls {
				in := "a declaration"
				if fn, ok := d.(*ast.FuncDecl); ok {
					in = fn.Name.Name
				}
				// A function that takes KEY=VALUE apart may pick those of a list
				// out of what it found, with no call that has a name.
				splits := false
				ast.Inspect(d, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					splits = splits || ok && asWritten(call.Fun) == "strings.Cut" && named(dir, f, call.Args[1]) == "="
					return true
				})
				ast.Inspect(d, func(n ast.Node) bool {
					if each, ok := n.(*ast.RangeStmt); ok && splits && each.Value != nil {
						ast.Inspect(each.Body, func(n ast.Node) bool {
							if at, ok := n.(*ast.IndexExpr); ok && asWritten(at.Index) == asWritten(each.Value) {
								for _, name := range lists[strings.TrimPrefix(named(dir, f, each.X), "=")] {
									read[found(name)] = file + " " + in
								}
							}
							return true
						})
					}
					// A reader kept under another name would hide its calls.
					if a, ok := n.(*ast.AssignStmt); ok && len(a.Lhs) == len(a.Rhs) {
						for i, r := range a.Rhs {
							sel, ok := r.(*ast.SelectorExpr)
							if to, isName := a.Lhs[i].(*ast.Ident); ok && isName && readsEnvOf.MatchString(sel.Sel.Name) && !readsEnv.MatchString(to.Name) {
								others = append(others, fmt.Sprintf("%s %s: %s = %s", file, in, to.Name, asWritten(r)))
							}
						}
					}
					call, ok := n.(*ast.CallExpr)
					if !ok || len(call.Args) != 1 {
						return true
					}
					switch fn := call.Fun.(type) {
					case *ast.Ident:
						ok = readsEnv.MatchString(fn.Name)
					case *ast.SelectorExpr:
						ok = readsEnvOf.MatchString(fn.Sel.Name)
					default:
						ok = false
					}
					if !ok {
						return true
					}
					name := found(named(dir, f, call.Args[0]))
					if name == "" {
						others = append(others, fmt.Sprintf("%s %s: %s", file, in, asWritten(call)))
					} else {
						read[name] = file + " " + in
					}
					return true
				})
			}
		}
	}
	slices.Sort(others)
	return read, slices.Compact(others)
}

// importedAs is the folder of the package a file calls name.
func importedAs(f *ast.File, name string) string {
	for _, spec := range f.Imports {
		p, _ := strconv.Unquote(spec.Path.Value)
		if as := spec.Name; as != nil && as.Name == name || as == nil && path.Base(p) == name {
			return strings.TrimPrefix(p, "github.com/tsukumogami/niwa/")
		}
	}
	return "no import " + name
}

// asWritten is a name or a call as the source has it. A part that is neither is
// left out.
func asWritten(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return asWritten(e.X) + "." + e.Sel.Name
	case *ast.CallExpr:
		args := make([]string, len(e.Args))
		for i, a := range e.Args {
			args[i] = asWritten(a)
		}
		return asWritten(e.Fun) + "(" + strings.Join(args, ", ") + ")"
	}
	return "…"
}

// Every variable the library's packages read is in the list a test plants, and
// a read whose variable the source doesn't name has its reason here.
func TestEveryVariableIsPlanted(t *testing.T) {
	folders := map[string]map[string]*ast.File{}
	for _, dir := range library(t) {
		folders[dir] = parseDir(t, dir, false)
	}
	faults := func(folders map[string]map[string]*ast.File) []string {
		var found []string
		read, others := variablesRead(folders)
		for _, name := range slices.Sorted(maps.Keys(read)) {
			if _, listed := plantedIn[name]; !listed {
				found = append(found, fmt.Sprintf("%s reads %s: add it to the list named plantedIn, so that a test plants a value in it. If the value then shows, keep it out of the message with internal/envtext, and add an address or a credential to the list named guarded there", read[name], name))
			}
		}
		for _, r := range others {
			if unnamed[r] == "" {
				found = append(found, fmt.Sprintf("%q doesn't name the variable: say in the list named unnamed what it reads", r))
			}
		}
		return found
	}
	for _, f := range faults(folders) {
		t.Error(f)
	}
	_, others := variablesRead(folders)
	for r := range unnamed {
		if !slices.Contains(others, r) {
			t.Errorf("the list named unnamed has %q, which no source has", r)
		}
	}
	for _, ag := range agent.All() {
		spec, ok := agentplan.For(ag).LaunchSpec()
		if !ok {
			continue
		}
		for _, name := range append([]string{spec.Records.HomeEnv, spec.Lineage.ParentSessionEnv, spec.Lineage.SessionRecordEnv}, spec.Lineage.SessionMarkerEnv...) {
			if _, listed := plantedIn[name]; name != "" && !listed {
				t.Errorf("%s's sessions have %s: add it to the list named plantedIn", ag, name)
			}
		}
	}

	// The scan finds each way to read one.
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", `package p
import "os"
const named = "NEW_NAMED"
const again = named
const third = "NEW_THIRD"
var list = []string{"NEW_LISTED", third}
func pick(environ []string) {
	vals := map[string]string{}
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		vals[name] = value
	}
	for _, name := range list {
		_, _ = vals[name]
	}
}
type o struct { Getenv func(string) string }
func f(getenv func(string) string, get func(string) (string, bool), in o, name string) {
	os.Getenv("NEW_PLAIN")
	os.LookupEnv(again)
	getenv("NEW_PARAMETER")
	get("NEW_GOT")
	in.Getenv("NEW_FIELD")
	os.Getenv(name)
	ask := os.Getenv
	ask("NEW_KEPT")
}`, 0)
	must(t, err)
	said := strings.Join(faults(map[string]map[string]*ast.File{"p": {"p.go": f}}), "\n")
	for _, want := range []string{"NEW_PLAIN", "NEW_NAMED", "NEW_PARAMETER", "NEW_GOT", "NEW_FIELD", "NEW_LISTED", "NEW_THIRD", "f: os.Getenv(name)", "f: ask = os.Getenv"} {
		if !strings.Contains(said, want) {
			t.Errorf("the scan misses %s:\n%s", want, said)
		}
	}
}
