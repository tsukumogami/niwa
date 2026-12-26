package watch

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
)

// ReviewPermissionMode is the Claude Code permission mode of every review and
// document session. The launch passes it as a flag, the instance's settings
// name it, and a continuation refuses a session whose saved options don't. In
// this mode Claude Code refuses a call that needs approval instead of asking,
// so a session nobody is watching never waits on a prompt; niwa's hooks
// approve the calls a session needs.
const ReviewPermissionMode = "dontAsk"

// permissionModeFlag is Claude Code's option for the permission mode, as a
// launch passes it and a job saves it.
const permissionModeFlag = "--permission-mode"

// SettingSourcesFlag is Claude Code's option for the settings a session loads
// besides the file its launch names, and SettingSources what niwa gives it:
// the person's own. The instance's stay out, so everything that holds a
// session to its limits is in the launch's file (ReviewLaunchSettings).
const (
	SettingSourcesFlag = "--setting-sources"
	SettingSources     = "user"
)

// sessionOptions are the options every session has once, with their value.
var sessionOptions = map[string]string{
	permissionModeFlag: ReviewPermissionMode,
	SettingSourcesFlag: SettingSources,
}

// sessionTools is the one list of tools a review or document session may call.
// guard-tools refuses any other name, so a tool Claude Code adds later is
// refused until it is named here. Being on the list approves nothing: the
// other hooks still judge the call. The tools that read and write files are
// off it, so a session does its file work with Bash.
var sessionTools = []string{
	"Bash",
	"TaskCreate", "TaskGet", "TaskList", "TaskUpdate", "TodoWrite",
	// A background shell left running keeps a review from being continued,
	// and TaskStop is how the session ends one.
	"TaskStop",
	// ToolSearch only loads a tool's definition. The tool it finds is checked
	// by its own name when it is called.
	"ToolSearch",
}

// documentTools are the tools a document session may call besides
// sessionTools. guard-skill judges each Skill call.
var documentTools = []string{"Skill"}

// agentTools are the names Claude Code has given the tool that starts an
// agent. They are off the list, which is meant to be everything a session can
// use: an agent can bring tools and a permission mode of its own. A document
// session gets its own reason.
var agentTools = []string{"Agent", "Task"}

// SessionTools returns, sorted, the tools a review may call, or a document
// session when document is true. Without the sandbox nothing limits what a
// command reads, so Bash is off the list there.
func SessionTools(document, sandbox bool) []string {
	tools := slices.Clone(sessionTools)
	if !sandbox {
		tools = slices.DeleteFunc(tools, func(t string) bool { return t == "Bash" })
	}
	if document {
		tools = append(tools, documentTools...)
	}
	slices.Sort(tools)
	return tools
}

// AttachmentsOffEnv is set in the env of every session's settings file. With
// it Claude Code adds no files or other context to a session by itself, so a
// file's content comes to a session through its commands.
const AttachmentsOffEnv = "CLAUDE_CODE_DISABLE_ATTACHMENTS"

// WithheldNamesEnv is set there too, for the tool hook: the names in
// ReadPlaces.Withheld, a space between them, and no value.
const WithheldNamesEnv = "NIWA_WATCH_WITHHELD"

// AttachmentsOff reports whether value turns attachments off, judged as Claude
// Code judges it: these four words do, and any other value, 0 too, doesn't.
func AttachmentsOff(value any) bool {
	s, _ := value.(string)
	return slices.Contains([]string{"1", "true", "yes", "on"}, strings.ToLower(strings.TrimSpace(s)))
}

// GuardToolsDecision is the hook that holds a session to its tool list. It
// reads a PreToolUse payload and returns 0 for a tool on the list and 2 for
// any other. A payload it can't read, and a missing or empty name, are
// refused, and so is every call an agent makes, whatever the tool: Claude Code
// puts an agent_id in the input of those calls. Names compare exactly. It
// prints no decision on a pass, so a listed tool is still subject to every
// other check.
func GuardToolsDecision(stdin io.Reader, stderr io.Writer, document, sandbox bool) int {
	data, err := readHookInput(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-tools: reading hook input: %v\n", err)
		return 2
	}
	var in struct {
		ToolName string `json:"tool_name"`
		// Raw, so that a null or an empty value still counts as present.
		AgentID json.RawMessage `json:"agent_id"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-tools: parsing hook input: %v\n", err)
		return 2
	}
	if in.ToolName == "" {
		fmt.Fprintln(stderr, "niwa watch guard-tools: the hook input names no tool; denying")
		return 2
	}
	if in.AgentID != nil {
		fmt.Fprintln(stderr, "niwa watch: an agent made this call, and no agent may use a tool in this session. Make no other call. Answer that the agent was refused, and that the session must not do the agent's part itself: it keeps what it has written, says that the work needs an agent, and stops.")
		return 2
	}
	if slices.Contains(SessionTools(document, sandbox), in.ToolName) {
		return 0
	}
	if document && slices.Contains(agentTools, in.ToolName) {
		fmt.Fprintf(stderr, "niwa watch: %s isn't on the list of tools a document session may use, so this stage can't start an agent. Don't do the agent's part yourself. Keep what you have written, say that the stage needs an agent, and stop.\n", in.ToolName)
		return 2
	}
	fmt.Fprintf(stderr, "niwa watch: %s isn't on the list of tools this session may use. Don't look for another way to do the same thing. Finish what you can without it and say in what you write what you couldn't do. If you can't go on, keep the draft, give the reason and stop.\n", in.ToolName)
	return 2
}

// skillCommandPattern is the form of a skill's name after its plugin's.
var skillCommandPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// GuardSkillDecision judges a document session's Skill call. It approves
// `<plugin>:<name>` for the one plugin the session was launched with, and
// refuses every other name with exit 2, and arguments with an "@".
//
// Claude Code also names a skill kept in a folder's own .claude after that
// folder. A folder with the plugin's name would make the two alike, and the
// session can create one after it starts, so every call looks for one in the
// instance, the working directory and each directory between them, without
// regard to case, and refuses when it finds one.
func GuardSkillDecision(stdin io.Reader, stdout, stderr io.Writer, root, plugin string) int {
	refuse := func(format string, args ...any) int {
		fmt.Fprintf(stderr, "niwa watch guard-skill: "+format+"\n", args...)
		return 2
	}
	if root == "" || !filepath.IsAbs(root) || !config.DocumentPluginPattern.MatchString(plugin) {
		return refuse("the hook names no usable instance and plugin; denying")
	}
	data, err := readHookInput(stdin)
	if err != nil {
		return refuse("reading hook input: %v", err)
	}
	var in struct {
		ToolInput struct {
			Skill string `json:"skill"`
			Args  string `json:"args"`
		} `json:"tool_input"`
		Cwd string `json:"cwd"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return refuse("parsing hook input: %v", err)
	}
	in.ToolInput.Skill, in.ToolInput.Args = "", ""
	if err := readToolInput(data, &in.ToolInput, "skill", "args"); err != nil {
		return refuse("%v; denying", err)
	}
	// An "@" names a file, and a session reads files with commands only.
	if strings.Contains(in.ToolInput.Args, "@") {
		return refuse("a skill's arguments may not contain \"@\" in this session. Leave it out, and read the file with a command")
	}
	name, ok := strings.CutPrefix(in.ToolInput.Skill, plugin+":")
	if !ok || !skillCommandPattern.MatchString(name) {
		return refuse("this session runs only skills named %s:<name>, not %q", plugin, in.ToolInput.Skill)
	}
	dirs, err := skillFolders(root, in.Cwd)
	if err != nil {
		return refuse("%v; denying", err)
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return refuse("can't list %s to check the skill's name; denying", dir)
		}
		for _, e := range entries {
			if strings.EqualFold(e.Name(), plugin) {
				return refuse("%s has the plugin's name, so %q could name a skill from it; denying", filepath.Join(dir, e.Name()), in.ToolInput.Skill)
			}
		}
	}
	emitAllow(stdout, "skill of the session's own plugin, permitted by niwa watch")
	return 0
}

// skillFolders lists the directories GuardSkillDecision looks in: the
// instance root, the working directory and, when that is inside the instance,
// each directory between them.
func skillFolders(root, cwd string) ([]string, error) {
	if !filepath.IsAbs(cwd) {
		return nil, fmt.Errorf("the hook input names no absolute working directory")
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("can't resolve the instance root")
	}
	cwdReal, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, fmt.Errorf("can't resolve the working directory")
	}
	dirs := []string{rootReal}
	if !withinDir(cwdReal, rootReal) {
		return append(dirs, cwdReal), nil
	}
	for dir := cwdReal; dir != rootReal; dir = filepath.Dir(dir) {
		dirs = append(dirs, dir)
	}
	return dirs, nil
}

// CheckSessionOptions checks that a session's options, as a launch passes them
// or a job saved them, hold each of sessionOptions exactly once and with its
// value, and no option that skips permissions. Both "--x v" and "--x=v" are
// read. The refusal never quotes a value.
func CheckSessionOptions(opts []string) error {
	seen := map[string]bool{}
	for i := 0; i < len(opts); i++ {
		name, value, joined := strings.Cut(opts[i], "=")
		if savedOptionNamePattern.MatchString(name) && strings.Contains(name, "dangerously") {
			return &SavedOptionsError{Flag: name, Why: "turns permission checks off"}
		}
		want, ok := sessionOptions[name]
		if !ok {
			continue
		}
		if seen[name] {
			return &SavedOptionsError{Flag: name, Why: "is set more than once"}
		}
		seen[name] = true
		if !joined {
			if i+1 >= len(opts) {
				return &SavedOptionsError{Flag: name, Why: "has no value"}
			}
			i++
			value = opts[i]
		}
		if value != want {
			return &SavedOptionsError{Flag: name, Why: "names something other than " + want}
		}
	}
	for _, name := range []string{permissionModeFlag, SettingSourcesFlag} {
		if !seen[name] {
			return &SavedOptionsError{Flag: name, Why: "is missing, and every session niwa watch starts or continues runs with " + sessionOptions[name]}
		}
	}
	return nil
}
