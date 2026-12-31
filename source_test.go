package niwa_test

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa"
)

// library is the packages the library is made of, the exported one and every
// package of this module it reaches on any platform or build tag. Each is a
// directory of this module.
func library(t *testing.T) []string {
	t.Helper()
	dirs := []string{"."}
	for i := 0; i < len(dirs); i++ {
		for _, f := range parseDir(t, dirs[i], false) {
			for _, spec := range f.Imports {
				p, err := strconv.Unquote(spec.Path.Value)
				must(t, err)
				if dir, ours := strings.CutPrefix(p, module+"/"); ours && !slices.Contains(dirs, dir) {
					dirs = append(dirs, dir)
				}
			}
		}
	}
	return dirs
}

// neverSkip is the packages whose tests report a check that can't run
// through checkrun and never skip.
var neverSkip = []string{
	".", "compat/check", "internal/apisurface", "internal/authcheck", "internal/checkrun", "internal/enginebase", "internal/filelock", "internal/formatcheck", "internal/formatdef",
	"internal/instancelock", "internal/modserve", "internal/removalpass", "internal/sessionlist", "internal/testutil/fixturews",
}

// parsed keeps what parseDir returned.
var parsed = map[string]map[string]*ast.File{}

// parseDir parses dir's Go files, the tests or the rest.
func parseDir(t *testing.T, dir string, tests bool) map[string]*ast.File {
	t.Helper()
	key := fmt.Sprint(dir, " ", tests)
	if files, done := parsed[key]; done {
		return files
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	must(t, err)
	files := map[string]*ast.File{}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") != tests {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
		must(t, err)
		files[p] = f
	}
	parsed[key] = files
	return files
}

// notALibrarys is what a package has that belongs to the process a caller
// runs, by the package's import path: these names, or every one for nil.
var notALibrarys = map[string][]string{
	"os":       {"Stdin", "Stdout", "Stderr", "Exit", "Executable"},
	"fmt":      {"Print", "Printf", "Println"},
	"syscall":  {"Exit"},
	"log":      nil, // its default logger prints to standard error
	"log/slog": nil, // as log's does
}

// allowed is what a library may use of a package notALibrarys names whole:
// these hold a value to log, and log nothing.
var allowed = []string{"slog.Value", "slog.StringValue"}

// processWide lists what in f belongs to the process a caller runs, and not
// to a library in it, each with the declaration that holds it.
func processWide(f *ast.File) []string {
	var found []string
	for _, d := range f.Decls {
		in := "var"
		if fn, ok := d.(*ast.FuncDecl); ok {
			in = fn.Name.Name
		}
		add := func(what string) { found = append(found, in+": "+what) }
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				x, ok := n.X.(*ast.Ident)
				if !ok {
					break
				}
				for from, names := range notALibrarys {
					if x.Name == path.Base(from) && !slices.Contains(allowed, x.Name+"."+n.Sel.Name) && (names == nil || slices.Contains(names, n.Sel.Name)) {
						add(x.Name + "." + n.Sel.Name)
					}
				}
			case *ast.CallExpr:
				if fn, ok := n.Fun.(*ast.Ident); ok && (fn.Name == "print" || fn.Name == "println") {
					add(fn.Name)
				}
			case *ast.Ident:
				// The constant that holds the name, inside its package or out.
				if strings.EqualFold(n.Name, "NiwaBinEnv") {
					add(n.Name)
				}
			case *ast.ImportSpec:
				p, err := strconv.Unquote(n.Path.Value)
				if _, listed := notALibrarys[p]; err == nil && listed && n.Name != nil {
					found = append(found, "import: "+p+" under another name")
				}
			case *ast.BasicLit:
				if s, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil && strings.Contains(s, "NIWA_BIN") {
					add("NIWA_BIN")
				}
			}
			return true
		})
	}
	return found
}

// notRunByTheLibrary lists the places processWide finds in a package of the
// library, each with the reason it is let be. A second use of one name in one
// declaration is a place of its own, with (2) after it.
var notRunByTheLibrary = func() map[string]string {
	const (
		apply    = "niwa apply and niwa init, which the library doesn't call"
		create   = "the writer when there is no collecting reporter; PrepareInstance creates and destroys with one"
		named    = "run when no program named the hooks' niwa; PrepareInstance names one"
		worktree = "niwa's worktree commands, which the library doesn't call"
		hooks    = "logs a worktree record it can't read; an instance PrepareInstance creates has none, and the library calls neither apply nor the worktree hooks"
		restored = "written to when a change to the session store puts a configuration back; the library makes no such change"
		fallback = "the writer when a caller gives none; PrepareInstance's create gives its reporter's, and only niwa's commands make worktrees"
	)
	return map[string]string{
		"compose.go startEnv: NiwaBinEnv":                                        "the name of a variable it drops; it isn't read",
		"internal/config/discover.go Discover: os.Stderr":                        "written to when it puts a configuration back; the library looks with config.DiscoverReadOnly",
		"internal/workspace/snapshot.go SwapSnapshotAtomic: os.Stderr":           create,
		"internal/workspace/snapshotwriter.go restoreInterruptedSwap: os.Stderr": create,
		"internal/workspace/session_map.go restoreSessionStore: os.Stderr":       restored,
		// The library does call what may print here.
		"internal/launchplan/record.go niwaBinaryName: os.Executable": "read for a base name, to check a recorded launch; it isn't run",
		"internal/vault/infisical/bounds.go var: os.Stderr":           "written to only after AllowTestTimeout, which only niwa's main calls",

		"internal/watch/containment.go var: os.Executable":                                  "names niwa to a review session's guard hook, which niwa watch installs",
		"internal/workspace/apply.go NewApplier: os.Stderr":                                 create,
		"internal/workspace/apply.go renderUnwiredNotices: os.Stderr":                       create,
		"internal/workspace/harness_compat.go WorktreeDelegationFor: os.Executable":         named,
		"internal/workspace/materialize.go emitReports: os.Stderr":                          fallback,
		"internal/workspace/materialize.go stderr: os.Stderr":                               fallback,
		"internal/workspace/materialize.go stderr: os.Stderr (2)":                           fallback,
		"internal/workspace/materialize.go warnPromoteUnsupplied: os.Stderr":                fallback,
		"internal/workspace/materialize.go var: NIWA_BIN":                                   "the name apply writes niwa's path under in a settings document; it isn't read",
		"internal/watch/containment.go settingsEnvNames: NiwaBinEnv":                        "the name a review's settings may keep; only niwa's commands that stage, open, wake or decide a review or a document run this, which the library doesn't call",
		"internal/workspace/destroy.go removeInstanceReleases: os.Stderr":                   create,
		"internal/workspace/destroy_workspace.go DestroyWorkspace: os.Stderr":               "the writer when a caller gives no output; only niwa's command that removes a workspace runs this, which the library doesn't call",
		"internal/workspace/materialize.go buildSettingsDoc: niwaBinEnv":                    "written, not read",
		"internal/workspace/materialize.go var: niwaBinEnv":                                 "the constant that holds the name",
		"internal/workspace/materialize.go var: niwaBinEnv (2)":                             "the value of the exported constant",
		"internal/workspace/materialize.go var: NiwaBinEnv":                                 "the exported constant, for niwa watch",
		"internal/workspace/root_materializer.go MaterializeWorkspaceRoot: os.Executable":   apply,
		"internal/workspace/session_context.go rootContextNiwaPath: os.Executable":          named,
		"internal/workspace/worktree_content.go reporterFor: os.Stderr":                     fallback,
		"internal/workspace/worktree_content.go reportWorktreeWarnings: os.Stderr":          fallback,
		"internal/workspace/worktree_content.go runWorktreeHooks: os.Stderr":                worktree,
		"internal/worktree/attach_state.go ReadAttachState: log.Printf":                     worktree,
		"internal/worktree/session_discovery.go DiscoverClaudeSessionID: os.Stderr":         worktree,
		"internal/worktree/session_lifecycle.go ListSessionLifecycleStates: log.Printf":     hooks,
		"internal/worktree/session_lifecycle.go ListSessionLifecycleStates: log.Printf (2)": hooks,
	}
}()

// ownChildren lists where a package of the library starts a program without
// internal/childproc, or through it with a context no caller gave, each with
// why PrepareInstance doesn't get there. A test checks that the list is whole, as
// far as a call shows it: a context held in a variable, or handed down by a
// caller, isn't followed. None checks the reasons: a person reads the code for
// those.
var ownChildren = func() map[string]string {
	const (
		configured = "runs a command the workspace configures, for a pass or RemovalVerdict; the check of an instance nobody was given asks for none"
		sessions   = "lists Claude Code's sessions for niwa destroy, niwa reset and a pass"
		worktree   = "for worktrees, and a new instance has none"
		initOnly   = "niwa init's"
		watch      = "niwa watch's"
		observed   = "asks tmux and the like about a running session"
		functional = "a hook of the functional tests' build"
	)
	return map[string]string{
		"internal/childproc/childproc.go Command": "the one place",

		"internal/observe/runner/runner.go run":                                 observed,
		"internal/removalpass/destroy_session.go RealListClaudeSessions":        sessions,
		"internal/removalpass/on_reap.go exec":                                  configured,
		"internal/removalpass/over.go exec":                                     configured,
		"internal/removalpass/workspace_command.go runConfiguredCommand":        configured,
		"internal/testhook/removal_status_functional.go RemovalAfterRecord":     functional,
		"internal/testhook/removal_status_functional.go RemovalAtTombstoneLock": functional,
		"internal/testhook/removal_status_functional.go RemovalBeforeDelete":    functional,
		"internal/testhook/removal_status_functional.go RemovalBeforeStatus":    functional,
		"internal/watch/containment.go committedAsIs":                           watch,
		"internal/watch/fetch.go runGit":                                        watch,
		"internal/watch/kotostore.go var":                                       watch,
		"internal/workspace/apply.go gitRegistersWorktree":                      worktree,
		"internal/workspace/bootstrap.go CommandContext":                        initOnly,
		"internal/workspace/worktree_content.go runWorktreeHooks":               worktree,
		"internal/worktree/worktree.go CommandContext":                          worktree,
	}
}()

// childFaults lists the places in f that ownChildren has to list.
func childFaults(f *ast.File) []string {
	isSel := func(n ast.Node, x string, names ...string) bool {
		s, ok := n.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		id, ok := s.X.(*ast.Ident)
		return ok && id.Name == x && slices.Contains(names, s.Sel.Name)
	}
	var found []string
	for _, d := range f.Decls {
		in := "var"
		if fn, ok := d.(*ast.FuncDecl); ok {
			in = fn.Name.Name
		}
		ast.Inspect(d, func(n ast.Node) bool {
			if isSel(n, "exec", "Command", "CommandContext") || isSel(n, "os", "StartProcess") {
				found = append(found, in)
			}
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			fn, _ := call.Fun.(*ast.Ident)
			if !isSel(call.Fun, "childproc", "Command") && (fn == nil || fn.Name != "gitCommand") {
				return true
			}
			if ctx, ok := call.Args[0].(*ast.CallExpr); ok && isSel(ctx.Fun, "context", "Background", "TODO") {
				found = append(found, in)
			}
			return true
		})
	}
	return found
}

// A program is started through internal/childproc, with a context somebody gave,
// or its place is listed. This reads how the code is written and follows no
// call. What the children PrepareInstance does start are told is seen by
// TestPrepareInstanceKeepsItsChildrensOutputApart.
func TestTheLibraryStartsItsChildrenInOnePlace(t *testing.T) {
	seen := map[string]bool{}
	for _, dir := range library(t) {
		for path, f := range parseDir(t, dir, false) {
			for _, in := range childFaults(f) {
				seen[filepath.ToSlash(path)+" "+in] = true
			}
		}
	}
	for place := range seen {
		if ownChildren[place] == "" {
			t.Errorf("%s starts a program of its own, and ownChildren doesn't say why it may", place)
		}
	}
	for place := range ownChildren {
		if !seen[place] {
			t.Errorf("ownChildren lists %s, which is gone", place)
		}
	}
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", `package p

func a() { exec.Command("git") }
func b() { x := exec.CommandContext; x(ctx, "git") }
func c() { childproc.Command(context.Background(), "git") }
func d() { gitCommand(context.TODO(), "status") }
func e() { childproc.Command(context.WithoutCancel(ctx), "git"); gitCommand(ctx) }
`, 0)
	must(t, err)
	if got := childFaults(f); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Errorf("childFaults found %q", got)
	}
}

// The library never prints for its caller, ends its caller's process or
// looks for a niwa binary.
func TestTheLibraryLeavesTheProcessAlone(t *testing.T) {
	seen := map[string]bool{}
	for _, dir := range library(t) {
		files := parseDir(t, dir, false)
		if len(files) == 0 {
			t.Errorf("%s holds no Go file", dir)
		}
		for path, f := range files {
			times := map[string]int{}
			for _, name := range processWide(f) {
				if times[name]++; times[name] > 1 {
					name += fmt.Sprintf(" (%d)", times[name])
				}
				seen[filepath.ToSlash(path)+" "+name] = true
			}
		}
	}
	for place := range seen {
		if why, listed := notRunByTheLibrary[place]; !listed || why == "" {
			t.Errorf("%s, and notRunByTheLibrary doesn't say why it may", place)
		}
	}
	for place := range notRunByTheLibrary {
		if !seen[place] {
			t.Errorf("notRunByTheLibrary lists %s, which is gone", place)
		}
	}
	const planted = `package p

import (
	"log"
	"log/slog"
	other "os"
)

func f() {
	fmt.Print(os.Stdin, os.Stdout, os.Stderr, os.Getenv("NIWA_BIN"), os.Getenv(workspace.NiwaBinEnv))
	fmt.Printf("")
	fmt.Println()
	print()
	println()
	log.Print()
	slog.Info("", slog.StringValue(""))
	os.Executable()
	os.Exit(1)
	syscall.Exit(1)
}
`
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, 0)
	must(t, err)
	got := processWide(f)
	slices.Sort(got)
	if want := []string{
		"f: NIWA_BIN", "f: NiwaBinEnv", "f: fmt.Print", "f: fmt.Printf", "f: fmt.Println", "f: log.Print", "f: os.Executable", "f: os.Exit",
		"f: os.Stderr", "f: os.Stdin", "f: os.Stdout", "f: print", "f: println", "f: slog.Info", "f: syscall.Exit", "import: os under another name",
	}; !slices.Equal(got, want) {
		t.Errorf("in a file with one of each, the test finds %q, want %q", got, want)
	}
}

// The setting that lets some of niwa's commands run with no terminal is for
// those commands. Comments aside, in the library's code only internal/config,
// which defines it for them, and the text of a refusal in internal/clidoc name
// it, so no answer can take account of it.
func TestTheLibraryLeavesTheUnattendedSettingAlone(t *testing.T) {
	may := map[string]string{
		"internal/config": "defines the setting and reads it for the commands",
		"internal/clidoc": "names it in the text of a refusal",
	}
	dirs := library(t)
	for _, dir := range dirs {
		if may[dir] != "" {
			continue
		}
		for path, f := range parseDir(t, dir, false) {
			if names := unattended(f); len(names) != 0 {
				t.Errorf("%s names niwa's setting for unattended commands: %q; the library's answers must not depend on it, so read it in internal/cli", path, names)
			}
		}
	}
	for dir := range may {
		if !slices.Contains(dirs, dir) {
			t.Errorf("%s isn't a package of the library", dir)
		}
	}
	const planted = "package p\n\nvar a, _ = g.UnattendedPersonCommand(\"destroy\")\n\nvar b = g.Global.UnattendedPersonCommands\n\nvar c = doc[\"unattended_person_commands\"]\n"
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, parser.SkipObjectResolution)
	must(t, err)
	if got := unattended(f); len(got) != 3 {
		t.Errorf("in a file with three ways to read it, the test finds %q", got)
	}
}

// unattended lists where f names niwa's setting for unattended commands, by
// its Go names or by its key.
func unattended(f *ast.File) []string {
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if strings.HasPrefix(n.Name, "UnattendedPerson") {
				found = append(found, n.Name)
			}
		case *ast.BasicLit:
			if strings.Contains(n.Value, "unattended_person") {
				found = append(found, n.Value)
			}
		}
		return true
	})
	return found
}

// parts are the functions, methods and variables one package owns, for niwa's
// commands and the library to share.
type parts struct {
	// names is every one the package exports but those in left, and a few it
	// doesn't. .Name is a method no type of the command package may have.
	// Where another type there has one of that name, Type.Name says that only
	// such a type's counts.
	names string
	// was is the name a part had in the command package, when that was another.
	// Each key is spelled as in names.
	was map[string]string
	// left is what the package exports and the command package isn't searched
	// for, each with the reason.
	left map[string]string
}

var sharedParts = map[string]parts{
	"internal/authcheck": {
		names: `
			addGateOperations addPassOn addRoleFacts Answer Bind Check checkDispatchMarker checkParent
			LaunchPermission LoadPolicy LoadPolicyLayers MachineIdentity MachineRoleReads MatchRecordByCwd NewBindReader
			ReadCopy ReadLineage ReadRecord RecordLaunchPermission resumedDispatch rootSessionFact ScanLineageFor
			SessionNameRe TakesClaudeModes TakesPermissionMode .CapturePending .CaptureRunning .ChangerShare .ChildShare
			.DispatchersCap .DispatchersOf .DispatcherShare .Grant .Held .LaunchPermission .Lineage .NoRecordLevel .Passable .RecordShare
			.RecordsMatch .ResumedDispatch .RightDispatcherShare .RootRecord .ScanLineage .SessionMapping BindReader.Parent
			BindReader.Record`,
		was: map[string]string{
			"Check":         "checkSessionIn",
			"Bind":          "bindFound",
			"NewBindReader": "newCLIBindReader",
			"SessionNameRe": "dispatchSessionNameRe",
		},
	},
	"internal/enginebase": {
		names: `
			ChildEnviron Detail DispatchLaunchSpec GroupRegistryRoots HomeDir LoadRegistry LookupChildEnv Message Reason Text
			ValidInstanceName ValidSessionID Version .RefusalRoot Refusal.Error Refusal.RefusalReason`,
		was: map[string]string{
			"HomeDir": "userHomeDir",
		},
		left: map[string]string{
			"Refuse": "internal/cli's refuse is another function, for a refused authority",
		},
	},
	"internal/instancelock": {
		names: `
			Holder HolderLine Path Reason Take Try TryFunc`,
		was: map[string]string{
			"TryFunc": "tryInstanceLockFunc",
			"Try":     "tryInstanceLock",
			"Take":    "takeInstanceLock",
			"Holder":  "instanceLockHolder",
			"Reason":  "instanceLockReason",
		},
	},
	"internal/githubclient": {
		names: `
			APIURL Check LoopbackHTTP New`,
		was: map[string]string{
			"APIURL":       "checkedGitHubAPIURL",
			"Check":        "checkGitHubAPIURL",
			"LoopbackHTTP": "releaseAPIURLLoopbackHTTP",
			"New":          "newGitHubClient",
		},
	},
	"internal/launchplan": {
		names: `
			ApplyEnv AttributeEntries AttributeNames AttributeSlug AttributeWorkspace BasePath BriefDigest
			CheckEnvironmentDir CheckEnvironmentDirs CheckEnvironmentEntry CheckPluginCopy CheckRecord
			CheckRecordedCopies CheckRecordedEnv CheckRecordedHooks CheckRecordedSessionStateDir CheckStartDirHooks
			CheckStartDirTrust ComposePath ComposeResourceAttributes DeclaredCopyCheck DerivePermissionMode
			DroppedNameReason EnvValues EnvironmentUnusable FilterMCPServerNames FindTranscript HostPluginStoreDir
			InWritableArea IsEnvironmentControl MergeDeclaredPlugins ModeAtWake NamedDifferences NamedStartHook NiwaOwnTreeResolved
			PathErrCause PluginDirArgs PluginManifestPath ProgramAttributes ProgramPermissionMode QuoteDroppedName QuoteEntry ReachedThroughLink
			ReadPluginName ReadRegularFile RecordModelRe RecordProfile RecordedEnv RecordedPluginDirs RenderSettings
			ResolveModel ResolveProfile ResumeEnv ResumeEnvShaped ResumedHook SameJSON ShapeEnv
			StartDirTrustRemedy UserSettingsAttributes ValidDispatchIdentity ValidRecordModel
			WakeWatcherOnPath WithinDir DenyList.MarshalJSON EnvObject.Len
			EnvObject.MarshalJSON EnvObject.Set InheritedAttributesError.Error MCPApprovalList.MarshalJSON Profile.AddTo Profile.Denies ProgramModeError.Error RecordFieldError.Error
			RecordFieldError.Unwrap UnusableError.Error UnusableError.Problem UnusableError.RefusalReason
			UnusableError.Unwrap
			attributeParserSafe attributeValuePattern checkRecordedDenyList checkRecordedEnvironment checkRecordedSettings
			hookEntries identityPattern niwaBinaryName notRegularError.Error recordTokenRe recordedPath resumedHook sessionStateDirShape
			splitInheritedAttributes tooLargeError.Error wakeWatcherOnShape workerWritableAreas`,
		was: map[string]string{
			"ApplyEnv":                    "applyLaunchEnv",
			"AttributeEntries":            "lineageEntries",
			"AttributeNames":              "lineageAttributeNames",
			"AttributeSlug":               "lineageSlug",
			"AttributeWorkspace":          "lineageWorkspace",
			"BasePath":                    "launchBasePath",
			"CheckPluginCopy":             "checkLaunchPluginCopy",
			"CheckRecord":                 "validateLaunchRecord",
			"CheckRecordedCopies":         "checkRecordedDeclaredCopies",
			"CheckRecordedEnv":            "checkResumeEnv",
			"CheckRecordedHooks":          "checkResumeHooks",
			"ComposePath":                 "composeLaunchPath",
			"DenyList.MarshalJSON":        "profileDenyList.MarshalJSON",
			"EnvObject.Len":               "launchEnv.Len",
			"EnvObject.MarshalJSON":       "launchEnv.MarshalJSON",
			"EnvObject.Set":               "launchEnv.Set",
			"EnvValues":                   "launchEnvValues",
			"Profile.AddTo":               "dispatchLaunchProfile.addTo",
			"ReadRegularFile":             "readBoundedRegularFile",
			"RecordFieldError.Error":      "launchRecordFieldError.Error",
			"RecordFieldError.Unwrap":     "launchRecordFieldError.Unwrap",
			"RecordModelRe":               "resumeModelRe",
			"RecordProfile":               "resolveRecordProfile",
			"RecordedEnv":                 "resumeRecordedEnv",
			"RenderSettings":              "renderLaunchSettings",
			"ResolveModel":                "resolveDispatchModel",
			"ResolveProfile":              "resolveDispatchProfile",
			"ResumedHook":                 "resumedHookHooks",
			"ShapeEnv":                    "shapeLaunchEnv",
			"UnusableError.Error":         "errEnvironmentUnusable.Error",
			"UnusableError.Problem":       "errEnvironmentUnusable.Problem",
			"UnusableError.RefusalReason": "errEnvironmentUnusable.RefusalReason",
			"UnusableError.Unwrap":        "errEnvironmentUnusable.Unwrap",
			"attributeValuePattern":       "lineageValuePattern",
			"checkRecordedDenyList":       "checkResumeDenyList",
			"checkRecordedEnvironment":    "checkRecordedLaunchEnvironment",
			"checkRecordedSettings":       "checkResumeSettings",
			"hookEntries":                 "preToolUseEntries",
			"identityPattern":             "dispatchIdentityPattern",
			"niwaBinaryName":              "resumedHookBinaryName",
			"recordTokenRe":               "resumeTokenRe",
			"recordedPath":                "recordedLaunchPath",
			"sessionStateDirShape":        "recordedSessionStateDirShape",
			"wakeWatcherOnShape":          "recordedWakeWatcherOnShape",
			"workerWritableAreas":         "dispatchWorkerWritableAreas",

			"InheritedAttributesError.Error": "errInheritedAttributes.Error",
		},
	},
	"internal/launchreg": {
		names: `
			CheckHolder Compose CreateLineageEntry EndAnyHold EndHold LineageEntry ListHolders ListProcesses MarkStart MissingMarks NewCallerKey MarkerClock NewDispatchID NewStartID
			ReadHolder RefuseRunning Register RemoveDrafts RemoveHolder RemovePending SettingsPath StrictRecord TryMark ValidStartID WriteAuthorityRecord WriteLaunchRecord WritePending WriteSessionMapping HolderRecord.Holds
			FolderError.Error FolderError.Unwrap`,
		was: map[string]string{
			"CreateLineageEntry":   "createLineageEntryFunc",
			"RemovePending":        "removeDispatchMarker",
			"WriteAuthorityRecord": "writeAuthorityRecordFunc",
			"WriteLaunchRecord":    "writeLaunchRecordFunc",
			"WritePending":         "writeDispatchMarker",
		},
	},
	"internal/provision": {
		names: `
			BusyError ConfigureDeveloperHome ConfigurePluginInstall DeclaredPosture GitHubToken Instance InstancePrefix
			IsDeclaredSourceConflict LookClaude NameSuffix NewToken PrewarmDeclaredPluginsWith
			RandReader ReadInstanceSettings RegisteredMarketplaces RunClaudePluginCmd SessionName Slug TakeLock
			TakeRealLock
			ThrowawaySlug newApplier`,
		was: map[string]string{
			"BusyError":              "busyInstanceError",
			"ConfigurePluginInstall": "configurePluginAutoInstall",
			"GitHubToken":            "resolveGitHubToken",
			"Instance":               "provisionInstance",
			"InstancePrefix":         "dispatchInstancePrefix",
			"NameSuffix":             "dispatchNameSuffix",
			"NewToken":               "newDispatchToken",
			"RandReader":             "dispatchRandReader",
			"SessionName":            "dispatchSessionName",
			"Slug":                   "sanitizeInstanceSlug",
			"TakeLock":               "takeInstanceLockWait",
			"newApplier":             "newProvisionApplier",
		},
		left: map[string]string{
			"LockWait": "how long TakeLock waits, which tests shorten; niwa watch has a wait of its own under the name",
			"LockPoll": "how often TakeLock tries, which tests shorten",
		},
	},
	"internal/removalpass": {
		names: `
			AddJobVerdict AnswerActBudget AnswerNow AnyProgramHold AtFlipFunc AuthorityReadSessionMapping BackstopMapped BeginRemoval
			BudgetedClient BuildUnitRecord CallerRecordOwnerUID CallerRecordsHome CallerRecordsRoot CallerRunningID ChangeKeep
			CheckEvidenceMax ClassifyHeadPulls ClaudeCallsFrom ClaudeOwners ClaudeRemovalCause ClaudeRmNeverRan CleanupGitDir CleanupScanWalk
			CloneURLListFromConfig CloneURLsFromConfig CollapsePaths CombineAnswers ConfigAnswer ConfiguredCommandPATH
			ConfiguredCommandStarts DecodeClaudeRows DefaultRemovalGateBudget DestroyForceScanDeadline DestroyPasteCommand
			DestroyScanWalk DestroyWay DirectoryAnswer DisagreementReason DispatchInstanceAge DispatchInstanceNameRe EncodeVerdicts ErrText
			EvaluateFunc ExtraScanOptions FailedWhy FindWorktreesFunc FirstEphemeral FirstLine ForceDestroyStep GateAnswerOf
			GlobalConfigPathUnder GoneInstanceHold GoneReviewHold GuardLiveness HeldByProgram HeldWhy InstanceHasLiveJob InstancePasteCommand InstanceSessions
			IsDispatchInstanceName JobDirFor JobPaths JobsRoot JobsRootReason JudgedWorktreePaths JudgeJobDir KeptCheckLine
			JobDirLeftWait JobDirLeftError.Error JobDirKeptError.Error JobDirKeptError.Unwrap JobDirFinisher.Find
			JobDirFinisher.CheckProcesses JobDirFinisher.Finish JobDirFinisher.LeftSessions JobDirFinisher.Remove JobDirFinisher.RemoveSession
			KeptDiskFloor KeptRestoreWindow KeptUnitLines KeptWord KillConfiguredCommand KotoWaitFact LabelJobChecks
			LastActivity LastLine LetGoNotIn ListClaudeSessionsFunc ListedRemovals ListJobsRoot ListProcessesFunc
			LoadReviewHeads LookupStopText MappedSessionRow MappingNamesInstance MappingsByInstance MarkRemovingFunc
			MissingConfigReason
			ModeActivityFor ModeRecordFor MountRefusal NamedReason NewClaudeEnvFunc NewDestroyForge NewDestroyWorktrees NewOnReapStep NewOpenRecords
			NewRemovalEnv NewRemovalGate NewScrubLineWriter NormalizePath ObservedAgentMapping ObservedRunningID OnReapShell OnReapStepBudget
			OpenHold OrderByReached OrderStoredMappings OverKillWait OwedWakeItems OwedWakeItemsAt PassDeadline PassReviewKeeps PathWithin PreflightKept
			ProtectedAnswer ProtectedWhy
			PrintVerdictsJSON ProgramHold ProvisionedNamesFromConfig QuestionItems ReadNeeds ReadOpenRecordsFunc ReadReviewKeeps ReadSessionRecordDoc ReadSessionsEnded
			RealListClaudeSessions RealRemoveClaudeSession ReapKeyFor ReapKeyPattern RecordedSessionAnswer RecordLeftoversLetGo RefusalAnswerOf
			RegisteredConfigSourceURL ReleasedDocs RemedySentence RemovalActivity RemovalAPIURL RemovalGateNow
			RemovalGitHubClient RemovalMode RemovalModeAnswer RemovalPolicy RemovalPrelude RemovalRecordStays
			RemovalSessionFrom RemovalSettingsInvalid RemovalUnattributed RemovalWait RemoveClaudeSessionFunc
			RemoveInstanceFunc RemoveStepAnswer RepairRecordStep ReportInstanceLockKept ReportReapKept ReportSparedInstances
			RereadLiveness ResolveEffectiveWorkspaceName ResolveHookSecrets RestoreLifecycleFunc ResumedOriginal ResumedRunningID
			ResumedTie Run
			RunDestroyScan RunningHereWhy RunningSessionReason RunningSessionsIn SameSessionMapping SanitizeOnReapText
			SanitizeRemovalGateText ScrubDisagreement ScrubGateText ScrubOnReapText SelectBackstopTargets SelectReapTargets
			SelectStoppedUnits SelectStoredMappingTargets SessionDeleted SessionIDsByInstance SessionJobDirs SessionOwnsProcessFunc SessionsEnded SessionWorks
			SessionsRootedAtInstance SettleSession SettleStoredMapping SettleStoredMappings SettleWait StagedRemainsReason StagedReviewLabel StatesUnlisted
			StoppedActivity StoppedLiveness StoppedLivenessOf StoppedSessionRow StringAt SweepLaunchRecords TrimTreeFunc
			TryApplyLockFunc UnitSessionFacts UnitSessionFactsFunc UnownedWhy UnplacedDirectory UnplacedMapping
			UnplacedRunningSession UnreadMayName UnrecordedSessionWhy ValidReapKey ValidSessionIDs VerbDestroy VerdictAnswer VerdictMarkJSON
			VerdictPassFunc VerdictRequestLimit Verdicts VerdictsDocument VerdictUnitDeadline VetAnswer VetBeforeRemoval
			VetRemedy WaysOnFromWake WithAnswer WithClaudeCalls WithContinuedRemovalSession WithheldReason WithRemovalSession WithStagedRemains WorkspaceKeptSet
			WorktreeRemover WriteRemovalRecord WriteRemovalRecordFunc .Act .Ask .askQuestion .Backstop .Candidate .Check
			.ConfirmsSession
			.CheckEnded .Declared .DeleteMapping .FinalSayMode .Flush .HeadPR .Keeps .KnownAs .Label .LastMarkedSessionCheck
			.LastSessionCheck .Load .MarkedSessions .NotReached .Open .PlaceJobDirs .Recheck .RecheckJobDirs .RecordUnit
			.Remaining .RemoveChecked .RepoForkInfo .RoundTrip .SessionMode .SessionStep .Setup .Stopped .TakeUnit .ToRemove
			.TurnedAway .VerdictLabel .Vet .Waits .WaitsConnected .Warn .WithJobDirs AnsweredRefusal.Error
			AnsweredRefusal.RefusalAnswer AnsweredRefusal.RefusalChecks AnsweredRefusal.Unwrap AnswerGate.Active
			AnswerGate.Decide AnswerGate.Mode AnswerGate.Needs AnswerGate.NeedsConnected AnswerGate.Owner AnswerGate.Spend
			AnswerGate.Unasked
			AskBudget.Settle CapBuffer.Write ClaudeCalls.Close ClaudeRemovalRefusal.Error ClaudeSessionRow.Running
			DestroyWorktrees.Close DestroyWorktrees.Scan GithubForge.Api JobsRootUnlistedError.Error
			JobsRootUnlistedError.Unwrap KeptUnit.Answer MarkerLeftError.Error MarkerLeftError.RefusalDetail
			MarkerLeftError.Unwrap onceWriter.Write OnReapStep.Run OnReapStep.Settle overAnswer.String
			PassActor.Close RemovalGate.Active ScrubLineWriter.Write SettingsInvalidError.Error SettingsInvalidError.Unwrap
			TailBuffer.String TailBuffer.Write unitForge.ListPullsByHead`,
		left: map[string]string{
			"JudgeByRule":   "internal/cli's judgeByRule calls it, with the commands' own jobs folder and warnings",
			"NewAnswerGate": "internal/cli's newAnswerGate calls it, with the commands' own warnings and facts",
		},
		was: map[string]string{
			".Label":          "rollbackUnit.name",
			"VerdictPassFunc": "runPassFunc",
		},
	},
	"internal/shellword": {
		names: `
			Quote Token`,
		was: map[string]string{
			"Token": "shellToken",
		},
	},
	"internal/worktree": {
		names: `
			AttachLockPath AttachStatePath BaselineMatcher BranchProofDeadline CanonicalPath CreateSession
			DestroySession DestroySessionProving DiscardingGitWorktreeRemover.RemoveWorktree
			DiscoverClaudeSessionID ErrSessionAttached ErrSessionUnknownRole ErrWorktreeDirty
			FindRepoInWorkspace FingerprintDiff.Empty FingerprintDiff.First FingerprintIgnoredFiles
			GoneWorktreeRemover.RemoveWorktree IsPIDAlive IsProcessAlive ListIgnoredFiles
			ListSessionLifecycleStates LiveAt NewSessionID NewSessionLifecycleState NewUUID PIDStartedAt
			PIDStartTime PPIDChain ReadAttachState ReadSessionLifecycleState
			RemoveAttachState ReserveID SessionLifecycleState.EffectiveBranchName
			ValidateRecordFields ValidClaudeSessionID ValidRecordBranchName ValidSessionID
			WorktreeFingerprint.Diff WorktreeUnchanged WriteAttachState WriteSessionLifecycleState`,
		was: map[string]string{
			"CanonicalPath": "canonicalizeWorktreePath",
		},
		left: map[string]string{
			"FingerprintWorktree":          "the command package's variable of that name holds this one, for a test to replace",
			"RecordIgnoredBaseline":        "the command package's own prints this one's error as a warning",
			"RefreshIgnoredBaseline":       "the command package's own prints this one's error as a warning",
			"StdGitInvoker.CommandContext": "it runs git, which other types there may do under that name",
		},
	},
	"internal/sessionlist": {
		names: `
			Activity ActivityApartFromRetasks ActivityDoc ActivityLedger CheckedLaunchRecords DecodeJobState Encode ErrDraftNotBeneath
			ErrDraftUnreadable ErrInstanceDir FirstNonEmpty HasReviewNeedFields Hold Identity JobEntryGone JobStateOwnerUID
			JoinCandidates LastPersonTurn LaunchModeFact List ListWorkspaceSessions LivenessEnv LoadWorkspaceConfig
			ModeAnswered ModeAnswers.For ModeFact NewCandidate NewModeAnswers OpenDraftWalk OpenInstanceFile OpenReviewDraft
			OpenReviewDraftFile ProbeConfigFile ProbeWorkspaceRoot ReadHoldFunc ReadJobStateFileChecked ReadReviewDraft ReadStagedReviewRecords ReapIdleGrace
			ReapIdleGraceFloor ResolveActivity ReviewAnswerNoteText ReviewDraftReader ReviewNeedNoteText ReviewSessionRow
			ScanPersonTurn ScanSessionTranscript StagedReviewRecords StagedSessionRecords State StateModeFact TranscriptPath TranscriptPathFor
			WakeFact WorkspaceConfigPath WorkspaceModeCommand`,
		was: map[string]string{
			"State":          "sessionState",
			"Activity":       "sessionActivity",
			"JoinCandidates": "joinSessionCandidates",
			"NewCandidate":   "newSessionCandidate",
			"Identity":       "sessionIdentity",
			"List":           "listSessions",
			"ModeFact":       "sessionModeFact",
			"Hold":           "sessionHold",
			"WakeFact":       "sessionWakeFact",
			"TranscriptPath": "sessionTranscriptPath",
		},
	},
}

// faults compares p with what its owner and the command package define.
func (p parts) faults(owner, commands []string) []string {
	var found []string
	names := strings.Fields(p.names)
	for _, d := range owner {
		typ, name, method := strings.Cut(d, ".")
		if !method {
			name = typ
		}
		if ast.IsExported(name) && !slices.Contains(names, d) && !(method && slices.Contains(names, "."+name)) && p.left[d] == "" {
			found = append(found, "it exports "+d+", which its list in sharedParts lacks: add it to names, or to left with the reason")
		}
	}
	for _, name := range names {
		is := func(d string) bool { return isPart(d, name) }
		if !slices.ContainsFunc(owner, is) {
			found = append(found, "it doesn't define "+name+", which its list in sharedParts has")
		}
		for _, d := range commands {
			if is(d) || d == p.was[name] {
				found = append(found, "internal/cli defines "+d+", and this package owns "+name+"; if it is a method of another type, write the entry as Type.Name")
			}
		}
	}
	for name := range p.left {
		if !slices.Contains(owner, name) {
			found = append(found, "left has "+name+", which it doesn't export")
		}
	}
	for name := range p.was {
		if !slices.Contains(names, name) {
			found = append(found, "was has "+name+", which names lacks")
		}
	}
	return found
}

// isPart reports whether d, as defined gives it, is the part a list calls
// name. Moving a part changed the case of its name, so case doesn't count.
func isPart(d, name string) bool {
	if strings.HasPrefix(name, ".") {
		_, method, _ := strings.Cut(d, ".")
		d = "." + method
	}
	return strings.EqualFold(d, name)
}

// Each part that several of niwa's commands and the library share is defined
// in the package that owns it, and nowhere in the command package, where a
// second definition would come back.
func TestSharedPartsHaveOneOwner(t *testing.T) {
	commands := definedIn(t, "internal/cli")
	for owner, p := range sharedParts {
		for _, f := range p.faults(definedIn(t, owner), commands) {
			t.Errorf("%s: %s", owner, f)
		}
	}
	if slices.Contains(commands, "recordStoreRoot") {
		t.Error("internal/cli defines recordStoreRoot, which internal/removal owns")
	}

	const owner = "internal/removalpass"
	p, owns := sharedParts[owner], definedIn(t, owner)
	for _, second := range []string{"RunDestroyScan", "runDestroyScan", "destroyWorktrees.toRemove", "destroyWorktrees.scan"} {
		if got := p.faults(owns, append(slices.Clone(commands), second)); len(got) != 1 || !strings.Contains(got[0], "defines "+second+",") {
			t.Errorf("with a second definition, %s, the test finds %q", second, got)
		}
	}
	if got := sharedParts["internal/sessionlist"].faults(definedIn(t, "internal/sessionlist"), []string{"sessionHold"}); len(got) != 1 {
		t.Errorf("with a second definition under a part's old name, the test finds %q", got)
	}
	for listed, defined := range map[string]string{"RunDestroyScan": "RunDestroyScan", ".ToRemove": "DestroyWorktrees.ToRemove", "DestroyWorktrees.Scan": "DestroyWorktrees.Scan"} {
		short := p
		short.names = strings.Join(slices.DeleteFunc(strings.Fields(p.names), func(n string) bool { return n == listed }), " ")
		if got := short.faults(owns, commands); len(got) != 1 || !strings.Contains(got[0], "exports "+defined+",") {
			t.Errorf("with %s off the list, the test finds %q", listed, got)
		}
	}
	stale := p
	stale.left = map[string]string{"JudgeByRule": p.left["JudgeByRule"], "NewAnswerGate": p.left["NewAnswerGate"], "Gone": "a reason that outlived its export"}
	stale.was = map[string]string{"VerdictPassFunc": "runPassFunc", "VerdictPasFunc": "mistyped"}
	if got := stale.faults(owns, commands); !slices.Equal(got, []string{"left has Gone, which it doesn't export", "was has VerdictPasFunc, which names lacks"}) {
		t.Errorf("with a stale entry of left and a mistyped key of was, the test finds %q", got)
	}
}

// definedIn is what dir's files, tests left out, define at package level.
func definedIn(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	for _, f := range parseDir(t, dir, false) {
		names = append(names, defined(f)...)
	}
	return names
}

// defined is the functions, methods and variables f defines at package level,
// a method as Type.Name.
func defined(f *ast.File) []string {
	var names []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				names = append(names, d.Name.Name)
				continue
			}
			typ := d.Recv.List[0].Type
			if p, ok := typ.(*ast.StarExpr); ok {
				typ = p.X
			}
			if g, ok := typ.(*ast.IndexExpr); ok {
				typ = g.X
			}
			names = append(names, fmt.Sprint(typ, ".", d.Name.Name))
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, s := range d.Specs {
				if v, ok := s.(*ast.ValueSpec); ok {
					for _, id := range v.Names {
						names = append(names, id.Name)
					}
				}
			}
		}
	}
	return names
}

// surfaceBreaks lists what f exports that would keep a later release from
// adding a field freely: an alias, an interface, a variable that isn't an
// error value, and a field or signature that names an internal package's type.
func surfaceBreaks(f *ast.File) []string {
	internal := map[string]bool{}
	for _, i := range f.Imports {
		p, err := strconv.Unquote(i.Path.Value)
		if err != nil || !strings.Contains(p, "/internal/") {
			continue
		}
		name := path.Base(p)
		if i.Name != nil {
			name = i.Name.Name
		}
		internal[name] = true
	}
	var found []string
	check := func(of string, n ast.Node) {
		ast.Inspect(n, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && internal[x.Name] {
					found = append(found, of+" names "+x.Name+"."+sel.Sel.Name)
				}
			}
			return true
		})
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Name.IsExported() {
				check(d.Name.Name, d.Type)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					if !s.Name.IsExported() {
						continue
					}
					if s.Assign.IsValid() {
						found = append(found, s.Name.Name+" is an alias")
					}
					switch typ := s.Type.(type) {
					case *ast.InterfaceType:
						found = append(found, s.Name.Name+" is an interface")
					case *ast.StructType:
						for _, field := range typ.Fields.List {
							if len(field.Names) == 0 || slices.ContainsFunc(field.Names, (*ast.Ident).IsExported) {
								check(s.Name.Name, field.Type)
							}
						}
					default:
						check(s.Name.Name, typ)
					}
				case *ast.ValueSpec:
					for _, id := range s.Names {
						if d.Tok == token.VAR && id.IsExported() && !isError(s) {
							found = append(found, id.Name+" is a variable")
						}
					}
				}
			}
		}
	}
	return found
}

// isError reports whether v's variables are of type error: declared so, or
// each set to what errors.New returns.
func isError(v *ast.ValueSpec) bool {
	if v.Type != nil {
		typ, ok := v.Type.(*ast.Ident)
		return ok && typ.Name == "error"
	}
	for _, value := range v.Values {
		call, ok := value.(*ast.CallExpr)
		if !ok {
			return false
		}
		if fn, ok := call.Fun.(*ast.SelectorExpr); !ok || fmt.Sprint(fn.X, ".", fn.Sel) != "errors.New" {
			return false
		}
	}
	return true
}

// Every exported struct is this package's own, and a caller reads it or names
// the fields it sets, so a later release can add a field to one.
func TestTheExportedSurfaceCanGrow(t *testing.T) {
	for path, f := range parseDir(t, ".", false) {
		for _, b := range surfaceBreaks(f) {
			t.Errorf("%s: %s", path, b)
		}
	}
	const planted = "package p\n\nimport \"example.com/m/internal/x\"\n\ntype A = x.T\n\ntype I interface{}\n\ntype S struct {\n\tF x.T\n\tkept x.T\n}\n\nvar V int\n\nvar ErrV error\n\nvar ErrNew = errors.New(\"\")\n\nvar ErrInt = 1\n\nvar ErrMade = made()\n\nfunc F(x.T) {}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, parser.SkipObjectResolution)
	must(t, err)
	want := []string{"A is an alias", "A names x.T", "I is an interface", "S names x.T", "V is a variable", "ErrInt is a variable", "ErrMade is a variable", "F names x.T"}
	if got := surfaceBreaks(f); !slices.Equal(got, want) {
		t.Errorf("in a file with one of each, the test finds %q, want %q", got, want)
	}
}

// A test of these packages that can't make its check says so through
// checkrun, so it can't go unmade in CI undeclared.
func TestNoTestSkipsItself(t *testing.T) {
	for _, dir := range neverSkip {
		files := parseDir(t, dir, true)
		if len(files) == 0 {
			t.Errorf("%s has no test file, so its line in neverSkip holds nothing", dir)
		}
		for path, f := range files {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && slices.Contains([]string{"Skip", "Skipf", "SkipNow"}, sel.Sel.Name) {
					t.Errorf("%s calls %s", path, sel.Sel.Name)
				}
				return true
			})
		}
	}
}

// uses is what a program outside this module does with the library.
type uses struct {
	calls  []string // the library's functions it calls
	breaks []string // what a release that keeps the promise could break
}

// usesOf reads the files of a program outside this module.
func usesOf(files map[string]*ast.File) uses {
	var found uses
	ours := func(e ast.Expr) (string, bool) {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		x, ok := sel.X.(*ast.Ident)
		return sel.Sel.Name, ok && x.Name == path.Base(module)
	}
	for _, f := range files {
		for _, i := range f.Imports {
			p, err := strconv.Unquote(i.Path.Value)
			if err != nil || strings.Contains(p, "/internal/") {
				found.breaks = append(found.breaks, "imports "+i.Path.Value)
			}
			if p == module && i.Name != nil {
				found.breaks = append(found.breaks, "imports the library as "+i.Name.Name)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if name, ok := ours(call.Fun); ok {
					found.calls = append(found.calls, name)
				}
			}
			return true
		})
	}
	return found
}

// The outside program calls every function the library exports, so the
// compatibility check builds a caller of each, and imports nothing a release
// may break without breaking its promise.
func TestTheOutsideProgramCallsEverything(t *testing.T) {
	got := usesOf(parseDir(t, "compat/consumer", false))
	for _, name := range niwa.ExportedCalls(t) {
		if !slices.Contains(got.calls, name) {
			t.Errorf("the outside program doesn't call %s", name)
		}
	}
	for _, b := range got.breaks {
		t.Errorf("the outside program %s", b)
	}
	const planted = `package main

import (
	"` + module + `"
	_ "` + module + `/internal/x"
	other "` + module + `"
)

var _ = niwa.Named

func main() { niwa.Called(called()) }
`
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, parser.SkipObjectResolution)
	must(t, err)
	got = usesOf(map[string]*ast.File{"planted.go": f})
	if !slices.Equal(got.calls, []string{"Called"}) || !slices.Equal(got.breaks, []string{
		`imports "` + module + `/internal/x"`, "imports the library as other",
	}) {
		t.Errorf("in a program with each, the test finds %+v", got)
	}
}

// params is the parameters of f's function name, each as its name and type.
func params(f *ast.File, name string) []string {
	var found []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != name {
			continue
		}
		for _, field := range fn.Type.Params.List {
			for _, id := range field.Names {
				found = append(found, fmt.Sprint(id.Name, " ", field.Type))
			}
		}
	}
	return found
}

// CallerStanding takes a root and a claim. Anything else a caller could pass
// in, such as a home, a process or a terminal, could make its answer wider.
func TestCallerStandingTakesARootAndAClaim(t *testing.T) {
	var got []string
	for _, f := range parseDir(t, ".", false) {
		got = append(got, params(f, "CallerStanding")...)
	}
	if want := []string{"workspaceRoot string", "claim Claim"}; !slices.Equal(got, want) {
		t.Errorf("CallerStanding takes %q, want %q", got, want)
	}
}

// platformTags are the build tags that name an operating system or an
// architecture niwa's files are built for.
var platformTags = []string{"linux", "darwin", "windows", "unix", "amd64", "arm64"}

// hostSwitches lists what in the file named path, whose source is src, would
// let a build tag or a test variable of a host program into the code that
// places a caller.
func hostSwitches(t *testing.T, path, src string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ParseComments|parser.SkipObjectResolution)
	must(t, err)
	var found []string
	for _, group := range f.Comments {
		for _, c := range group.List {
			if c.Pos() > f.Package || !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			must(t, err)
			expr.Eval(func(tag string) bool {
				if !slices.Contains(platformTags, tag) {
					found = append(found, "is built by the tag "+tag)
				}
				return true
			})
		}
	}
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		must(t, err)
		if p == module+"/internal/testhook" {
			found = append(found, "imports internal/testhook")
		}
	}
	return found
}

// No build tag and no test variable reaches the code that places a caller.
// Only niwa's own test build stops the walk of its ancestors.
func TestNoSwitchReachesACallersPlacement(t *testing.T) {
	const installer = "internal/cli/testhook_functional.go"
	var namers []string
	placement := 0
	must(t, filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != "." && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		path = filepath.ToSlash(path)
		src := string(contents(t, path))
		if strings.Contains(src, "StopAncestryAt") && path != "source_test.go" {
			namers = append(namers, path)
		}
		if strings.HasPrefix(path, "internal/callerplace/") {
			placement++
			for _, s := range hostSwitches(t, path, src) {
				t.Errorf("%s %s", path, s)
			}
		}
		return nil
	}))
	// The caller program's tests stop the walk at the suite's own process. A
	// _test.go file is in no build of niwa and in no program that uses it.
	if want := []string{"internal/callerplace/ancestry.go", "internal/cli/caller_program_test.go", installer}; placement == 0 || !slices.Equal(namers, want) {
		t.Errorf("among %d files that place a caller and the rest, %q name StopAncestryAt, want its definition, one test file and its one caller outside tests, %q", placement, namers, want)
	}
	if src := string(contents(t, installer)); !strings.HasPrefix(src, "//go:build niwa_functional\n") {
		t.Errorf("%s isn't built by the tag niwa_functional alone", installer)
	}
	for _, quote := range []string{"\"", "`"} {
		planted := "//go:build linux && !fast\n\npackage p\n\nimport hook " + quote + module + "/internal/testhook" + quote + "\n"
		if got := hostSwitches(t, "planted.go", planted); !slices.Equal(got, []string{"is built by the tag fast", "imports internal/testhook"}) {
			t.Errorf("in a file with both, the test finds %q:\n%s", got, planted)
		}
	}
}
