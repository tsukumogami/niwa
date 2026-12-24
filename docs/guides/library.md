# niwa as a Go library

A Go program that hosts agent sessions can ask niwa what it knows without
running the `niwa` command and parsing what it prints. The module's root
package, `github.com/tsukumogami/niwa`, is that library. It runs the same code
as the matching command, so the two give the same answer.

`ListSessions` is the sessions listing. `PrepareInstance`, `RegisterSession` and
`ComposeLaunch` start a session whose process your program keeps. Those three are
a trial: read [its limits](#limits-of-the-trial) first.

## The sessions listing

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/tsukumogami/niwa"
)

func main() {
	list, err := niwa.ListSessions(context.Background(), niwa.SessionsOptions{})
	if err != nil {
		var e *niwa.Error
		if errors.As(err, &e) {
			log.Fatalf("%s: %v", e.Reason, err)
		}
		log.Fatal(err)
	}
	for _, s := range list.Sessions {
		fmt.Println(s.WorkspaceRoot, s.InstanceName, s.Exists)
	}
}
```

`ListSessions` lists what `niwa sessions` lists: every workspace in niwa's
registry with the names registered for it, and each one's sessions. It reads
the registry itself, from `$XDG_CONFIG_HOME/niwa/config.toml` or
`~/.config/niwa/config.toml`, so a program run with another `HOME` gets what a
`niwa` command run that way would print. It writes nothing.

Set `SessionsOptions.Workspace` to list one workspace, by the absolute path of
its root. A root that isn't registered is refused, and so is a relative path.

Several goroutines may call `ListSessions` at once.

`WriteJSON` writes the listing as the document `niwa sessions --json` prints:

- For a listing of every workspace, the document equals the command's, run by
  the same account in the same environment.
- For a listing of one workspace, it is the command's document without the
  other workspaces' entries and sessions. It equals the command's only when no
  other workspace is registered.

The exported fields are a reading of that document, and a few members that only
describe it have no field. Changing a field doesn't change what `WriteJSON`
writes.

### Errors and warnings

Every error is a `*niwa.Error`. Its `Reason` is the reason value
`niwa sessions --json` gives for the same refusal:

| Reason | When |
|--------|------|
| `workspace-unknown` | `Workspace` isn't registered, or isn't an absolute path |
| `global-config-unreadable` | the registry file can't be read |
| `global-config-invalid` | the registry file doesn't parse |
| `failed` | anything else, an ended context included |

A workspace that is registered but can't be read isn't an error. It is in
`Workspaces` with a `State` that says what is wrong. One whose path holds
a control character, invalid UTF-8 or a character that changes the direction of
text is left out, as the command leaves it out.

The library never writes to your program's standard output or standard error
and never ends the process. A warning the command prints to standard error
comes back in `Warnings`. Error messages, warnings and names have credentials
and terminal escapes removed and are cut to a fixed length. Paths and ids come
back as they are, and so does everything in the document `WriteJSON` writes,
which has to equal the command's.

A later release may add a field to any exported struct. Don't compare results
with `==`, and name the fields when you write a struct literal.

## Starting a session

A program that shows Claude Code sessions in its own windows keeps each one's
process, so it can't use `niwa dispatch`, which starts the session itself. Three
calls give it the same launch to start:

1. `PrepareInstance` creates an instance and works out the launch.
2. `RegisterSession` ties the session id your program chose to the instance, and
   holds the instance: no removal takes it until a person ends the hold.
3. `ComposeLaunch` says what to run, where, and with which arguments and
   variables.

```go
func start(ctx context.Context, env []string, sessionID string) (*exec.Cmd, error) {
	inst, err := niwa.PrepareInstance(ctx, niwa.PrepareOptions{
		WorkspaceRoot: "/srv/work",
		NiwaPath:      "/usr/local/bin/niwa",
		Env:           env,
		Shell:         "/bin/zsh",
		Request:       niwa.LaunchRequest{Task: "Fix the login page", Name: "login"},
	})
	if err != nil {
		return nil, err
	}
	reg, err := niwa.RegisterSession(ctx, inst, niwa.RegisterOptions{
		SessionID: sessionID,
		Holder:    niwa.Holder{Program: "example-host", CopyID: "b3f1c2"},
	})
	if err != nil {
		return nil, err
	}
	l, err := niwa.ComposeLaunch(ctx, reg)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, l.Program, l.Args...)
	cmd.Dir, cmd.Env = l.Dir, l.Env
	// Once it runs, send l.FirstMessage when it isn't empty.
	return cmd, nil
}
```

**Always pass `Env` on.** A program that hands a launch to other code has to hand
`Env` over too. With none, Go starts the process with your program's own
variables, credentials included, and without the ones niwa's hooks and records
need.

The task isn't in `Args`. `FirstMessage` holds it byte for byte, and your program
sends it the way it talks to Claude Code. `Args` has no `--`, so you can add the
flags that choose that way before or after them.

Show the person the `Warnings` of each call. `PreparedInstance.StepFailures`
lists the steps that failed and didn't stop the create, such as a repository's
setup script.

### Which variables to pass

`PrepareOptions.Env` is the environment of the person's login shell. An app
opened from the desktop doesn't have it. Before its first call, such a program
reads those variables and sets them in its own process.

`HOME`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME` and `CLAUDE_CONFIG_DIR` move the
folders niwa and Claude Code keep their records in. niwa finds its records
through the process's variables, in code every command shares. A call given other
values would write a session's records where no later command looks. So each of
the four has to be the same in `Env` and in the process, or unset in both.

During the trial that goes for every variable in `Env`, `PATH` included.
`PrepareInstance` refuses with `environment-mismatch` before it writes anything,
and `*niwa.VariableError` names the variable, never its value.

niwa reads `NIWA_GITHUB_API_URL` from the process, and the GitHub token from the
process or, when it has none, from `gh`. So an address niwa refuses stays refused
when `Env` leaves the variable out.

A variable of the program's own that `Env` leaves out doesn't reach the session.
Leave out `OTEL_RESOURCE_ATTRIBUTES` during the trial: the call refuses it.

niwa changes what you pass as it does for a dispatch. It drops the variables
another session left, sets its own, sets `SHELL` to `PrepareOptions.Shell`, and
applies the workspace's `[session.dispatch_env]` table. It leaves out
`CLAUDE_CODE_SIMPLE`, with a warning, because that turns off Claude Code's hooks.
The values that table passes through are in `Env` only, not in the settings file.

### The permission mode

A request that names no mode gets the one the machine's settings and then the
workspace's settle on. It may name that mode or a stricter one, in the order
`plan`, `default`, `acceptEdits`, `bypassPermissions`. A looser one is refused
with `permission-mode-too-loose`.

`auto` and `dontAsk` can't be used. On a machine set to `auto`, name `plan` or
`default`. On one set to `dontAsk`, no request is accepted. In each of these
errors, `*niwa.PermissionModeError` has the modes the request may name in
`Allowed`.

### Why a call refused

Every error is a `*niwa.Error`. Have a default case: a later release can add a
word.

| Reason | Call | When |
|--------|------|------|
| `niwa-path-missing` | prepare | no `NiwaPath` |
| `niwa-path-invalid` | prepare | `NiwaPath` isn't an absolute path to a program that runs, has a character a hook can't carry, or can be replaced by any user |
| `not-workspace-root` | prepare | the folder holds no niwa configuration |
| `folder-missing` | prepare | the folder isn't there |
| `mid-refresh` | prepare | the workspace's configuration is being refreshed |
| `config-unreadable` | prepare | the workspace's configuration can't be read |
| `config-syntax` | prepare | it doesn't parse |
| `config-invalid` | prepare | it says something niwa refuses |
| `global-config-unreadable` | prepare | the machine's configuration can't be read |
| `global-config-invalid` | prepare | it doesn't parse, or says something niwa refuses |
| `disk-floor` | prepare | too little room. `*niwa.LowDiskError` has both amounts |
| `claude-not-found` | prepare | no Claude Code on the `PATH` in `Env` |
| `environment-mismatch` | prepare | a variable isn't the same as the process's. `*niwa.VariableError` names it |
| `github-api-url-invalid` | prepare | `NIWA_GITHUB_API_URL` is set, but isn't an address niwa sends a GitHub token to ([Another GitHub server](workspace-config-sources.md#github-api-url)) |
| `inside-agent-session` | prepare | the program runs in an agent's session |
| `caller-unplaced` | prepare | niwa can't tell whether it does |
| `permission-mode-unsupported` | prepare | the launch would use `auto` or `dontAsk` |
| `permission-mode-too-loose` | prepare | the request names a looser mode than it may |
| `authority-unsupported` | prepare | the request asks for a level or grants. No program can have either yet |
| `request-invalid` | prepare | something else in the request, which the message names |
| `session-id-invalid` | register | the id isn't a lowercase UUID |
| `holder-name-invalid` | register | `Holder.Program` or `Holder.CopyID` has a character or a length niwa doesn't take |
| `session-id-in-use` | register | another instance, holder, session or conversation has the id |
| `instance-in-use` | register | another session is registered for the instance |
| `state-unknown` | register | niwa can't tell whether a conversation has the id |
| `concurrency` | register | another registration or a removal is at work there |
| `instance-gone` | register, compose | the folder isn't there, or isn't the one that was prepared |
| `session-not-registered` | compose | the registration wasn't finished |
| `failed` | prepare, register, compose | anything else, an ended context included |

`PrepareInstance` gives every reason but `failed` before it creates anything, with
one exception: making the instance can refresh the workspace's configuration, and
when the new one changes the permission mode, a mode reason comes after. Either way
a call that fails leaves no instance. If niwa can't remove a folder or a link it
made, the error's message names it. After a refused or failed registration the
same instance can be registered again, unless the reason is `instance-gone`.
Registering the same session, instance and holder twice gives the same
registration.

When a program niwa ran failed, such as `git`, the error is also a
`*niwa.StepError` with the step, the program and its exit status. What the
program printed is in no message. `Output()` returns the last 64 KiB of it. It
can hold the person's secrets and is untrusted text. Show it to the person with
control sequences removed, and don't log, store or send it.

### What not to log

`PrepareOptions`, `LaunchRequest`, `PreparedInstance`, `Registration` and
`Launch` hold the person's variables, the task or both. Printed with `fmt`,
encoded as JSON or logged with `log/slog`, they leave both out. Four things get
past that:

- a field you read yourself, such as `l.Env`;
- `%p`, and `%w` with a value that isn't an error, which `go vet` refuses;
- another encoder, such as `encoding/gob` or a YAML package;
- a value in an unexported field of your own struct, whose methods `fmt` can't
  call.

So don't log or store them. The JSON of a launch isn't a way to save it either,
since it lacks `Env` and the task.

### Who ends a hold

`Holder.Program` and `Holder.CopyID` tell a person which program an instance is
for. They prove nothing and give nothing: any program can write any name.

A registered instance stays until a person ends its hold by deleting
`.niwa/dispatch-retain` in it. That is so when the start failed and when the
program is uninstalled too. The next removal then judges the folder like any
other, and a file niwa didn't write or an unpushed commit still keeps it.

An instance that was never registered is taken by the first removal pass that
runs more than 30 minutes after `PrepareInstance` returned.

| The program is killed | What it leaves | What takes it |
|-----------------------|----------------|---------------|
| while cloning | a folder with the clones it got, a half-made one included | a pass after the wait |
| late in the create | a folder with niwa's files | a pass after the wait. A person, when it holds a file niwa has no record of writing, such as one a setup script left, or one changed since niwa wrote it |
| after `PrepareInstance` returned | the instance | a pass after the wait |
| while registering | the instance, perhaps held, and some records | registering the same id and holder with a new instance clears the records and the hold. Otherwise a person deletes the hold |

A pass takes nothing when it can't tell which sessions are alive. On a machine
where Claude Code never ran a background session, its jobs folder doesn't exist,
so a pass says so and keeps every instance.

`PrepareInstance` never reuses a folder. When something is already at the path it
picked, it changes nothing there and fails with an error that names the path.

### Limits of the trial

The three calls are for throwaway sessions in a workspace of their own.

- **Some niwa commands could start a second copy of a session.** `niwa resume`,
  `niwa retask`, `niwa wake run`, an armed session watcher and a change to a
  session's authority don't check yet whether a program holds the session.
- **Give the trial a workspace root of its own, where an installed niwa never
  runs.** An installed niwa runs its removal pass, and its sweep of the worktrees
  niwa's worktree hook made, before every create, dispatch and staged review in a
  workspace, and the sweep doesn't look at the hold. Make the root first, with
  the build you try. Check that no folder above it has a `.niwa/workspace.toml`,
  and that nobody runs the installed niwa there or with that workspace's name.
- **A quiet session can lose its worktree to the build you try, too.** It has the
  same sweep. A worktree niwa's worktree hook made is removed while it is
  unchanged, even while its session runs, once its record is a day old and, for a
  session with no Claude Code job entry, the transcript has been quiet for a day.
  The session can't be resumed after that. No work is lost, since a changed
  worktree is kept. Don't leave such a session quiet for 24 hours if you mean to
  resume it, or run no `niwa create`, `niwa dispatch`, staged review or
  `niwa reap` in that root meanwhile.
- **A program that runs in an agent's session is refused**, and so is one niwa
  can't place. niwa looks at the names of the process's variables, then at the
  processes above it. A test an agent runs is refused too, unless it starts your
  program detached and without the agent's variables.
- **git and setup scripts see your program's own variables**, the ones `Env`
  leaves out included, so the process must hold no credentials.
- **Hooks run the first niwa on the `PATH`**, and `NiwaPath` only when there is
  none. Put the niwa you name first.
- **`niwa apply` on a prepared instance replaces `NiwaPath`** in its hooks and its
  `NIWA_BIN` with the niwa that ran the apply. Don't apply to one yet.
- **Some requests are refused** with `request-invalid`: any that sets `Purpose`,
  `Skill`, `Brief`, `Profile`, `Interactive`, `AcceptMessages` or `PluginDirs`.
  The workspace's default profile and the machine's
  `accept_session_messages_on_dispatch` aren't applied, and a warning says so.
- **The person's own telemetry attributes aren't carried**, whether they are in a
  variable or in Claude Code's settings file. The session has niwa's only.
- **The session holds no authority, at the strict level**, so it can't dispatch.
  Nothing tells it so at its start.
- **Another niwa command can act between two calls.** Each call takes the
  instance's lock only while it writes.
- **The three calls run no removal pass and no worktree sweep.** Finished
  instances wait for the next niwa command that runs one.
- **Some records of a removed instance stay**: the holder record, and the folder
  under `.niwa-launch/hook-niwa/`.

## Published formats

A definition of a file niwa writes is under `formats/`, as a JSON Schema
document for each version. `formats/index.json` lists them with the string a
file of each version holds in its `schema` member, and says whether niwa writes
that version or only reads it. One format is defined so far, the
[session-state file](ephemeral-session-instances.md)
`<workspace root>/.niwa-launch/session-state/<session id>.json`, in versions 1
and 2. Read `schema` first: a file may be of a version later than the ones you
know.

## Running the checks by hand

Run both from the root of a clone of niwa.

The compatibility check needs the full history and the release tags:

```bash
go run ./compat/check compatibility
```

It serves the files git tracks to `compat/consumer`, a program in a module of
its own, as a published version of niwa. There is no `replace` directive and no
Go workspace file. It then builds and vets that program with cgo off for
`linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64`, and exits with
an error when that fails. A new file counts once you `git add` it.

The format check is a Go test:

```bash
go test -count=1 -v ./internal/formatcheck/
```

It has niwa's own code write a session-state file of each version, and holds
each file to its definition.

### When a check doesn't run

A check that can't do its work says so in one line,
`<check>: did not run: <reason>`, and the reason is `no-earlier-release`,
`release-unfetchable`, `tool-missing` or `no-pty`. No check gives the last two
yet. With `CI` set that is a
failure, unless `compat/did-not-run.txt` declares the check with that reason.
Until a release holds `compat/consumer`, the compatibility check prints
`compat-last-release: did not run: no-earlier-release`, which is declared.
The file also declares `formats-frozen`, the name kept for a check that doesn't
exist yet: that a definition is unchanged since the last release.

### What the checks don't cover yet

- The compatibility check builds this checkout's outside program only. It
  doesn't build the last release's, doesn't compare the exported names with
  the last release's, and has no way to declare a break. Once a release holds
  the outside program, the check fails until that comparison exists.
- The format check covers the session-state file. The session mapping and the
  lineage entry aren't defined yet. It doesn't show that niwa's files between
  them use every member and value a definition lists, that niwa's reader takes
  every version, or that a definition is unchanged since the last release.
- No workflow runs the compatibility check. `go test ./...` runs the format
  check and the tests that compare the outside program with the command.

## Changing the library

- A new member in the `niwa sessions --json` document fails
  `TestEveryDocumentMemberIsProjectedOrListed` until it has an exported field
  or is on the `documentOnly` list in `sessions_test.go`. Give it a field when a
  program needs it to act on the answer correctly. List it, with the reason,
  when it only describes the document.
- A new module in the library's build fails `TestOutsideProgramModules`, which
  names it. Add it to `compat/consumer/modules.txt` only when the library can't
  do without it: every caller compiles it.
- The library's packages don't name the process's standard streams, exit or
  look for a niwa binary. An engine writes its warnings to a writer its caller
  passes.
- To change what niwa writes in a published format, add a version. Don't edit
  the definition of one a release has shipped.
