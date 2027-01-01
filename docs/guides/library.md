# niwa as a Go library

A Go program that hosts agent sessions can ask niwa what it knows without
running the `niwa` command and parsing what it prints. The module's root
package, `github.com/tsukumogami/niwa`, is that library. It runs the same code
as the matching command, so the two give the same answer.

These calls exist so far:

- `ListSessions` lists sessions, as `niwa sessions` does.
- `LockInstance` takes the lock niwa's commands take on an instance.
- `RemovalVerdict` says whether anything still needs an instance, as
  `niwa reap --verdict-only` does.
- `SessionAuthority` says what a session may settle, as `niwa authority check`
  does.
- `ReadLaunchRecords` reads which sessions niwa dispatched in a workspace, and
  which ones a program composed a launch for.
- `ReadGateRecord` reads what niwa's gate decided about a session's guarded
  steps, as `niwa gate record` does.
- `CallerStanding` says who is running your program: a person, an agent, or
  neither that niwa can tell.
- `PrepareInstance` creates an instance for a session your program will start, as
  `niwa dispatch` does for its own.
- `RegisterSession` ties that session to the instance and holds it, so niwa removes
  neither while your program needs them.
- `ComposeLaunch` says how to start that session, and writes the records niwa keeps
  of a launch.
- `ConfirmHooks` says whether niwa's hooks ran in the session you started from it.
- `EndHold` ends the hold once the session is over.

`*SessionList`, `*Verdict`, `*Authority` and `*GateRecord`, the answers of
`ListSessions`, `RemovalVerdict`, `SessionAuthority` and `ReadGateRecord`, each
have the method `WriteJSON(w io.Writer) error`, which writes the answer as the
matching command's JSON document. `*LaunchRecords`, `Standing`,
`*PreparedInstance`, `*Registration` and `*Launch`, the answers of the other calls
that give one, have none.

Several goroutines may make any of these calls at once. They may also share an
answer: several can read one `SessionList`, `Verdict`, `Authority`,
`LaunchRecords`, `GateRecord`, `PreparedInstance`, `Registration` or `Launch`, and
write it out as JSON where it has a `WriteJSON`, as long as none of them changes
it.

A program in another language runs niwa's commands instead and reads their
`--json` output, which stays as [its guide](program-results.md) documents it.

### Adding niwa to your program

Run this in your program's own Go module:

```bash
go get github.com/tsukumogami/niwa@latest
```

This takes the newest niwa release. To take a particular one, name it, as in
`@v0.71.1`. v0.71.0 is the first release that holds the library.

Use `@main` only if you want changes that aren't released yet. It takes the
newest commit of the `main` branch, so read "a niwa release" in
[the advice on which one to build against](#which-niwa-release-to-build-against)
as the commit you took.

niwa's `go.mod` asks for Go 1.26.12, so your program needs that version or a
later one. An older go command, from 1.21 on, downloads it for you unless your
`GOTOOLCHAIN` setting forbids that.

This guide doesn't list every field and constant. For those, run
`go doc -all github.com/tsukumogami/niwa` in your module.

### The environment the calls read

The calls read the environment of the process that makes them, and that can be
another one than niwa has in your terminal. A desktop app that wasn't started
from a login shell may lack the `XDG_CONFIG_HOME` your shell sets, and then it
reads another registry than your `niwa` command does. It may also lack the
tokens your shell sets for git and for the forge, such as `GITHUB_TOKEN` or
`GH_TOKEN`, so a verdict's pull request lookups can end differently. Set what
niwa needs in your program's own environment before the first call.

### Which niwa release to build against

Build your program against a niwa release no older than the niwa that writes the
workspace it reads. If the workspace has records of a later version, the library
does what the commands of its own release do:

- `ListSessions` still lists a session niwa dispatched whose session-state file
  is of a later version, with `ModeUnreadable` true.
- `ReadLaunchRecords` puts a later launch record in `Unread`, with the reason
  `later-version` and `LaterNiwa` true.
- `SessionAuthority` takes an authority record of a later version as granting
  nothing, so `Grant` is empty.
- No call looks for a version in a session mapping, so a later one is read as
  version 1.
- `SessionAuthority` takes a lineage entry of a later version as missing, so its
  answer can differ from that niwa's.

Not every file states a version. If a later niwa changes one that doesn't, an
older library can read it wrongly and not notice.

## The compatibility promise

A program that builds against one release of niwa builds against the next. A
release keeps every name the root package exports, with the same signature, type
or value, on every platform niwa releases for. It may add names: a function, a
type, a field, a method, a constant or a variable. The promise starts with the
first release that holds the library, and it doesn't cover a move from one commit
of `main` to another.

An added name can break a program that does one of these, so the promise leaves
them out:

- writes one of niwa's structs as a literal without naming the fields
- compares results with `==`
- converts one of niwa's structs to a type of its own
- embeds one of niwa's types in a struct of its own
- imports niwa with a dot (`import . "github.com/tsukumogami/niwa"`)

When a name does have to change, the change declares it in
`compat/breaking.txt`. Once there is
[a release to compare with](#when-a-check-doesnt-run), the
[compatibility check](#running-the-checks) fails until it does.

The promise covers one package, `github.com/tsukumogami/niwa`. The packages
under `internal/` can't be imported. Anything else in the module that you can
import may change without notice, and nothing under `test/` is covered.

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

The other examples in this guide are parts of a function that returns an error.
`ctx`, `workspaceRoot`, `instanceRoot` and `sessionID` in them are values your
program has.

`ListSessions` lists what `niwa sessions` lists: every workspace in niwa's
registry with the names registered for it, and each one's sessions. It reads
the registry itself, from `$XDG_CONFIG_HOME/niwa/config.toml` or
`~/.config/niwa/config.toml`, so a program run with another `HOME` gets what a
`niwa` command run that way would print. It writes nothing.

Set `SessionsOptions.Workspace` to list one workspace, by the absolute path of
its root. A root that isn't registered is refused, and so is a relative path.

No field says that another program runs a session. For a Claude Code session,
`Exists` says whether its job entry is still there, whether or not a process
runs. Codex never removes a session's record, so for a Codex session `Exists` is
`no` once nothing has been written to the record for a day
(`NIWA_REAP_IDLE_GRACE` can lengthen that) and no process is writing to it. For
either agent it is `unknown` when niwa can't tell. So don't take the listing as
proof that nobody is using a session.

`list.WriteJSON(w)` writes the document `niwa sessions --json` prints:

- For a listing of every workspace, the document equals the command's, run by
  the same account in the same environment.
- For a listing of one workspace, it is the command's document without the
  other workspaces' entries and sessions. It equals the command's only when no
  other workspace is registered.

The exported fields are a reading of that document, and a few members that only
describe it have no field. Changing a field doesn't change what `WriteJSON`
writes.

## An instance's lock and removal verdict

A program that is about to remove an instance, or do anything a niwa command
mustn't interrupt, takes the instance's lock and then asks:

```go
lock, err := niwa.LockInstance(instanceRoot, "session-host")
if errors.Is(err, niwa.ErrLockHeld) {
	return err // another holder has it; try again later
}
if err != nil {
	return err
}
defer lock.Release()

v, err := niwa.RemovalVerdict(ctx, instanceRoot, niwa.VerdictOptions{Lock: lock})
if err != nil {
	return err
}
if v.RemovalAnswer != niwa.AnswerRemoved {
	return fmt.Errorf("%s is still needed: %v", v.Instance, v.Reasons)
}
```

### Which folder is an instance

`LockInstance`, `RemovalVerdict` and `SessionAuthority` take the absolute path of
the instance's root, and refuse any other path with the reason
`not-instance-root` before they read, lock or run anything. A folder is an
instance's root when all of these hold:

- It holds `.niwa/instance.json`.
- The folder directly above it, the workspace's root, holds the file
  `.niwa/workspace.toml`.
- It holds no `.niwa/workspace.toml` of its own, and it isn't inside another
  instance.
- Its name holds no control character and no invisible formatting character.

`LockInstance` needs the two files to be there and doesn't read them, so both can
be empty. `RemovalVerdict` reads both.
`instance.json` has to hold a JSON object, `{}` at the least, and
`workspace.toml` has to give the workspace a name. When niwa can't read one of
them, `RemovalAnswer` is never `AnswerRemoved`: it is `AnswerCouldNotCheck`, or
`AnswerHeld` when something else keeps the instance, and `Reasons` says why.
Removal settings in `workspace.toml` that niwa refuses give an error with the
reason `failed` instead.

To try the lock and the verdict away from your real workspaces, make an instance
in a new folder:

```bash
root=$(mktemp -d)
mkdir -p "$root/.niwa" "$root/one/.niwa"
printf '[workspace]\nname = "try"\n' > "$root/.niwa/workspace.toml"
echo '{}' > "$root/one/.niwa/instance.json"
```

The instance's root is `$root/one`. Take its lock and pass that to
`RemovalVerdict`, as above. The answer is `AnswerRemoved`, because the folder
holds only niwa's own file, and `AnswerHeld` once you put another file in
`$root/one`. Both calls keep files under `.niwa` in the home directory, so run
your program with `HOME` set to another new folder to leave yours as it is.

### The lock

While your program holds the lock, `niwa resume`, `niwa destroy` and the other
commands that change or remove the instance are refused, or leave it alone.
Their messages show the name you gave and your process id. The name is 1 to 64
printable ASCII characters and can't start with `niwa`.

`LockInstance` tries once and doesn't wait. When another holder has the lock,
the error matches `ErrLockHeld`, and it is a `*LockHeldError` whose `Holder` is
the line the holder wrote, such as `niwa resume (pid 4242)`. Show that line to
a person, but don't act on it: any program of the same account can write one.
Your own process is refused too when it already holds the lock. On a platform
niwa has no lock for, the error matches `ErrLockUnsupported`.

The lock is a file niwa keeps under the home directory, which each `LockInstance`
call finds through `HOME`. A program that runs with another `HOME` than niwa's
commands, or changes `HOME` while it runs, takes a lock they don't see.

The lock ends with `Release` or with your process. A second `Release` does
nothing, even when someone has taken the lock since. The lock keeps niwa's
commands off the instance. It doesn't stop a session that is running in it.
`Release` has no return value.

### The verdict

`RemovalVerdict` doesn't remove the instance. It can clear a mark the
workspace's `[session.over]` command wrote during the call, and a record niwa
kept for an earlier instance of the same name. It runs programs, as the command does:
`git`, the agent, and the commands the workspace configures, with your
program's environment. It keeps scratch files in niwa's own directory under the
home directory while it reads, so that has to be writable. It can take minutes.
End `ctx` to stop it, and the programs it started end first.

An instance is safe to remove only when `RemovalAnswer` is `AnswerRemoved`.
Otherwise it is `AnswerHeld` or `AnswerCouldNotCheck`, and `Reasons` names each
check that keeps the instance. Don't read empty `Reasons` as a yes. An instance
that was removed during the read, or whose time ran out, has none, and its
`Reached` is false.

A call sends GitHub at most 300 requests about the pull requests of the
instance's branches. It stops asking at that limit, at a rate limit, or when
GitHub refuses the login, and `LookupsStopped` then says which: `limit`,
`rate-limit` or `credentials`. A branch it didn't look up isn't taken as merged.
`LookupsStopped` isn't an answer: `RemovalAnswer` still is, and it can be
`AnswerRemoved` with the field set, when a recorded release or another branch
covers the commits. Nothing is remembered between calls, so the next call asks
GitHub again. After a `rate-limit`, wait before you ask about another instance.
`credentials` doesn't clear by waiting: the login has to be fixed first.

A verdict says what was true when it was read. Hold the lock from before you ask
until you have acted, or the answer can go stale. The lock doesn't stop a session
or a process that starts in the instance while the call runs, and the call looks
for those near its beginning, so it can miss one. To remove the instance, prefer
to release the lock and run `niwa destroy`, which judges it again first. Without
a lock the call still answers, and an instance another holder has locked gives
`AnswerCouldNotCheck`. In a workspace with a `[session.over]` command, a call
without a lock takes the lock itself while it judges, which can be minutes. A
`LockInstance` or a second verdict of your own program finds it held until then.
In any other workspace the call only looks at the lock, and a `LockInstance` made
at that instant can be refused, its `Holder` empty or left by a process that has
ended. Take the lock first and pass it to the verdict to avoid both.

You can share one `*InstanceLock` between goroutines. Verdicts asked under it
run one after another, and `Release` waits for the one that is running. A
verdict still waiting then gets the reason `lock-released`.

`v.WriteJSON(w)` writes the document `niwa reap --verdict-only --json` prints for
the instance. The order of the units in a `niwa reap --verdict-only --json`
document isn't promised and changes from one run to the next: find a unit by its
`instance`.

## A session's authority

```go
a, err := niwa.SessionAuthority(ctx, instanceRoot, sessionID, niwa.AuthorityOptions{
	Points: []string{"merge-pr"},
})
if err != nil {
	return err
}
if a.State == niwa.AuthorityBound {
	for _, g := range a.Grant {
		fmt.Println(g.Authority, g.Sources)
	}
}
for _, p := range a.Points {
	fmt.Println(p.Point, "is settled by the", p.Decider)
}
```

`SessionAuthority` gives the answer `niwa authority check` gives for the
session, and [that command's guide](authority-grants.md#niwa-authority-check)
says what each state, authority and point means. It takes the absolute path of
[the instance's root](#which-folder-is-an-instance), where the command's `-C`
takes any directory in the instance. A session niwa has no record of isn't an
error: its `State` is `AuthorityNotDispatched`. Only a session whose `State` is
`AuthorityBound` holds a grant.

`a.WriteJSON(w)` writes the document `niwa authority check --json` prints for the
same session, instance and points in the same environment. It holds more than
the fields do.

### The permission mode

`PermissionMode` is the agent permission mode the session was last launched
with, `none` when that launch passed no mode, and `PermissionModeSource` says
where niwa read it. Both describe the launch and grant nothing. A mode someone
switches to inside the session isn't seen. An empty `PermissionMode` means "not
known", never "no limit". Only a session whose `State` is `AuthorityBound` has
the two, and `PermissionModeSource` is `unrecorded` when no usable launch record
gives the mode.

### Changes the session hasn't been told about

`UntoldChanges` is how many changes made with `niwa authority change` the session
hasn't been told about. Nil means niwa doesn't know, so check for it before you
read the number:

```go
switch {
case a.UntoldChanges == nil:
	fmt.Println("niwa doesn't know what the session was told")
case *a.UntoldChanges > 0:
	fmt.Println(*a.UntoldChanges, "changes the session wasn't told about")
}
```

0 means niwa has marked every change as told, not that the session has read them.

The field is nil for every session whose `State` isn't `AuthorityBound`. One your
program tied to an instance with [`RegisterSession`](#holding-an-instance) is
among them until [`ComposeLaunch`](#starting-the-session) has written its
records, since registering writes no authority record. After that the field has a
number, 0 as long as nobody has changed the session's authority. [The command's
guide](authority-grants.md#niwa-authority-check) says what else makes it unknown,
when 0 can be wrong and which changes aren't counted.

### What the answer rests on

The session id is your program's word for which session it asks about. The
answer doesn't show who is asking. An id that came from niwa's caller key is
better evidence than one read from an agent's own session record, which any
program of the same account can write.
[`CallerStanding`](#who-is-running-your-program) works out which session is
calling, and its `Evidence` says which of the two named it.

The answer reads your program's environment as the command reads its own:

- `HOME` and `XDG_CONFIG_HOME` say where niwa's settings are.
- An agent's own variable, such as `CLAUDE_CONFIG_DIR`, says where its session
  files are.
- `CLAUDE_PROJECT_DIR` and niwa's dispatch-mode variable, `NIWA_DISPATCH_MODE`,
  decide what a session niwa didn't dispatch is told about the machine and its
  roles. When `CLAUDE_PROJECT_DIR` names the instance's root, that answer also
  looks at the processes above yours.

The records that tie a session resumed under a new id to its dispatch are looked
for in the home directory the user database names, whatever `HOME` and the
agent's variable say.

## Launch records

```go
launches, err := niwa.ReadLaunchRecords(ctx, workspaceRoot)
if err != nil {
	return err
}
for _, r := range launches.Records {
	fmt.Println(r.DispatchID, r.Instance, r.Agent, r.SessionID)
}
for _, u := range launches.Unread {
	fmt.Println(u.Name, "gave no record:", u.Reason)
}
```

`ReadLaunchRecords` takes the absolute path of a workspace's root, which needn't
be registered, and returns the launch records its store holds. `Records` has one
`LaunchRecord` for each dispatch and each session whose launch was composed, in the
order of the dispatch ids. Its four fields are strings: `DispatchID`, `Instance`
(the instance's name), `Agent` and `SessionID`. `Instance` or `SessionID` is empty
when the record holds no valid one. The instance may be gone, and niwa removes a
record once the agent's transcript of the session is gone. niwa keeps more about a
launch, the worker's environment among it, and the library leaves that out. A
workspace that has launched nothing gives no records and no error.

A file in the launch store that gives no record is in `Unread`, as an
`UnreadRecord` with the file's `Name` and one of these as its `Reason`:

| Reason | The file |
|--------|----------|
| `name` | isn't named as a launch record is |
| `file-checks` | is a symlink, or isn't a file only your account can read and write |
| `too-large` | is larger than a launch record can be |
| `malformed` | holds no launch record |
| `later-version` | was written by a later niwa; `LaterNiwa` is true too |
| `read-failed` | couldn't be read |

The library has a constant for each, such as `UnreadLater`. The reason never
quotes the file. A directory in the store, and the temporary file of a write that
didn't finish (its name ends in `.tmp`), aren't listed. A store that is itself a
symlink, or that another account can open, gives an error and no list.

Neither this call nor `SessionAuthority` writes anything or sets a time limit.
End `ctx` to stop either. Where a refresh was cut short and left the workspace's
configuration aside, a niwa command puts it back; these two leave it where it is.
`SessionAuthority` finds no instance in a workspace in that state and gives
`not-instance-root`. For one whose configuration is refreshed during the call it
gives `failed`. Ask again once the refresh is over, or once a niwa command has
put the configuration back.

## What the gate decided

```go
r, err := niwa.ReadGateRecord(ctx, sessionID)
if err != nil {
	return err
}
for _, e := range r.Entries {
	switch e.Kind {
	case niwa.GateAnswer:
		fmt.Println(e.Time, "answered:", e.State, e.Level, e.Held)
	case niwa.GateStep:
		for _, s := range e.Steps {
			fmt.Println(e.Time, s.Operation, s.Verdict, s.Reason, e.Disagrees)
		}
	}
}
```

`ReadGateRecord` reads the record niwa's gate and `niwa authority check` keep for
a session, as `niwa gate record` does: each call with a guarded step, passed or
refused, and each answer of the check. `Entries` has them oldest first, for every
id the session's dispatch ran under, and `Sessions` names those ids. The gate
policy guide says [what is recorded](gate-policy.md#what-is-recorded), [what
`Disagrees` means](gate-policy.md#what-a-mark-means) and [how long it's
kept](gate-policy.md#how-long-its-kept-and-how-large-it-gets).

The record can have gaps: an entry that couldn't be written in time is missing, so a step that isn't listed doesn't mean nothing happened.

- A `Verdict` of `none` says the call passed the gate, not that it ran.
- `State` is one of `SessionAuthority`'s, `GateAnswerUnknown` for an answer that
  couldn't be given, or empty for a step decided without the grant.
- An entry of a kind your program doesn't know comes from a later niwa. Pass
  over it.
- `Unread` counts the lines that hold no entry niwa can read.

A session with no record gives no entries and no error. An id that isn't a
lowercase UUID gives the reason `session-id-invalid`, and a record that is there
and can't be read gives `failed`. The record is under `HOME`. The call writes
nothing and sets no time limit, and `SessionAuthority` leaves no entry in the
record.

`r.WriteJSON(w)` writes the document `niwa gate record --json` prints. It writes
the entries as they are stored, so it also holds what a later niwa added.

## Preparing an instance

```go
inst, err := niwa.PrepareInstance(ctx, niwa.PrepareOptions{
	WorkspaceRoot: workspaceRoot,
	NiwaPath:      "/usr/local/bin/niwa",
	Env:           os.Environ(),
	Shell:         "/bin/zsh",
	Request:       niwa.LaunchRequest{Name: "fix login"},
})
if err != nil {
	return err
}
for _, w := range inst.Warnings {
	fmt.Println("warning:", w)
}
for _, f := range inst.StepFailures {
	fmt.Println("warning:", f)
}
fmt.Println(inst.Path, inst.PermissionMode)
```

`PrepareInstance` creates an instance for a Claude Code session your program
will start. It makes what `niwa dispatch` makes before it starts a session: the
folder, the clones, the settings, the hooks, and what each repository's setup
scripts add. It starts no session. It can take minutes, and it runs what a
create runs: `git`, `gh`, `claude`, the program of the workspace's secret store
and the setup scripts.

`NiwaPath` is the niwa the instance's hooks run. niwa refuses it when everyone can
write to the file, to a folder that holds it or a link on the way to it, or to a
folder above one of those, or when one of them belongs to neither root nor the
user your program runs as, but it doesn't refuse one a group can write to, or a
folder further up with the sticky bit, such as `/tmp`. It reads permission bits
only, not a macOS access control list.

`Shell` is the person's shell, by an absolute path. Leave it out only when you
won't call `ComposeLaunch`, which refuses without it.

`Request.Name` becomes part of the instance's name, and is the name Claude Code
shows for the session. `Request.Task` is the session's first message, and no call
writes it to a file. A program's session can't have a level or a grant, so leave
`Request.Authority` empty. `Request.Model` is checked here, and the `Launch` says
which model a category or the machine's setting stands for.

`PermissionMode` is the mode the session will start in, and is empty for Claude
Code's own default. `PermissionModeFrom` says what set it: `request`, `machine`,
`workspace` or `dispatcher`. A later release may add a value, so show one your
program doesn't know as it is. A request can name a stricter mode than the machine
and the workspace settle on, and never a looser one. In a dispatch's instance
[that dispatch's mode](#a-program-inside-a-dispatchs-instance) limits it too.

Next, [register the session](#holding-an-instance) and
[compose its launch](#starting-the-session). A later removal can take an instance
with no registered session as one that was never used (see
[below](#what-a-failed-or-killed-call-leaves)).

`niwa reset` makes the instance anew as a command does, and its hooks then look for
niwa on the `PATH`.

`Warnings` holds what a command would print to standard error and what only this
call has to say, one text for each. A long name in one can be cut or taken for a
secret and replaced; `Path` and `Name` have the instance's exactly. Some of them are
about the session:

- The folder is untrusted in Claude Code. A person has to trust it, or the
  workspace has to set `trust_instances = true` under `[claude]`. `niwa dispatch`
  refuses most such workspaces before it creates anything
  ([when](instance-trust.md#when-dispatch-refuses-an-untrusted-workspace)).
- The workspace's default dispatch profile isn't applied, because a program's
  session can't use one. Set `Request.NoProfile` to say that you know. It silences
  this warning and no other.
- The permission mode isn't the one the settings give, because of the dispatch your
  program runs under. Or niwa couldn't tell what that dispatch's mode is now, or
  whether there is such a dispatch. See
  [below](#a-program-inside-a-dispatchs-instance).

A step in `StepFailures`, such as a setup script that failed, didn't stop the
create. Show it to the person: the instance may lack what the script adds.

With `leave_user_config = true` under `[claude]`, niwa neither installs nor
enables the workspace's declared plugins in Claude Code, so a session started in
`Path` doesn't have them by itself. `ComposeLaunch` passes each one with
`--plugin-dir`, as `niwa dispatch` does. `PrepareInstance` lists them in
`.niwa/launch-plugins.json` in the instance, whose format is in
[launch-environment.md](launch-environment.md#leaving-the-claude-code-configuration-alone).

Several calls can run at once, in one workspace too. Each makes an instance of
its own.

### Which variables have to match

`Env` is the environment the session will have. `git`, the setup scripts and niwa
itself use your process's own, so the two can't differ:

- Every variable in `Env` has to have the value it has in your process.
- `HOME`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME` and `CLAUDE_CONFIG_DIR` can't be
  left out when your process has them. They say where niwa and Claude Code keep
  their records.
- Any other variable can be left out, and the create still sees it.

`claude` has to be in an absolute folder of the `PATH` in `Env`.

### Whose call it is

A call is the person's, with or without a terminal, unless an agent's session is
found behind your program. That's the rule `niwa dispatch` takes its caller by, with
one difference, below. `PrepareInstance`, `RegisterSession` and `EndHold` all follow
it. A program started by a login item, a timer or a desktop works, and so does one
below a process niwa can't read.

An agent's session is found when `NIWA_CALLER_KEY` or a variable an agent sets for
what it runs isn't empty in your program's environment. It's also found when a
process above yours is an agent, or was started with `NIWA_CALLER_KEY` or a variable
Claude Code sets, even an empty one. All three calls then give
`inside-agent-session`, also when niwa can't tell which session it is.

A `CLAUDE_CODE_SESSION_ID` left over from a session is enough for that. This is where
`niwa dispatch` differs: at a terminal outside every instance, when it can read every
process above it and none is a sign of an agent, it looks the id up. It holds the
caller to the dispatched session the id names, or takes it as the person when the id
names none. The library doesn't look the id up, so it refuses.

### A program inside a dispatch's instance

When your program's working folder is in a dispatch's instance, the session's
permission mode is held to that dispatch's. This goes for every instance with a
session niwa has a dispatch record for, a `niwa watch` review's among them. It also
goes for an instance your program prepared itself, once its session is registered.

niwa looks at the mode the dispatch was launched in and at the one its session was
last seen in, as `niwa dispatch` does ([the rule](dispatch-permission-mode.md)).
With no launch mode on record it takes `default`. A session a program registered has
one once `ComposeLaunch` has recorded its launch, and that mode then counts. Until
then it counts as `default`, whatever mode the program started it in. When niwa can't
tell what mode the session is in now, it goes by what it has on record and warns. The
folder decides, and not `WorkspaceRoot`, which can name another workspace.

- With no `Request.PermissionMode` the session gets the loosest mode that is
  allowed. When that isn't the one the machine and the workspace settle on,
  `PermissionModeFrom` is `dispatcher` and a warning says why.
- A looser mode in the request is refused, and `Allowed` holds what is left.
- A dispatch launched in `auto` or `dontAsk`, or launched in `bypassPermissions` and
  last seen in one of them, leaves only `plan`. A request has to name it, unless the
  settings already give it. One launched in `auto` or `dontAsk` and last seen in any
  other mode but `bypassPermissions` gives the session `plan` without a request.
- When the machine's own `dispatch_permission_mode` is `auto` or `dontAsk`, a call
  without a request is refused in any folder. With `auto` a request can still name
  what is left; with `dontAsk` none can be used.

A person can start your app from any terminal, one inside such an instance included,
and the app keeps that folder. Then every session it prepares is held so. Have the app
set its own working folder to one outside every instance when it starts, such as the
person's home folder. When `PermissionModeFrom` is `dispatcher` all the same, show the
person the warning: it names the instance and the mode. `ComposeLaunch` gives it
again among the `Launch`'s own.

When niwa can't find out the working folder, the call goes on without this limit and
warns; `niwa dispatch` refuses there. The create can still fail: `git` can't clone
from a folder that was removed. The call also goes on and warns when the instance has
lost its authority record and niwa can't read every session record of the workspace.
An authority record that is there and can't be used gives `failed`, before anything is
created. When the workspace of that instance was left partway through a configuration
refresh, the call gives `mid-refresh`, also when `WorkspaceRoot` names another one.

`niwa dispatch` refuses in two more places where the library goes on, held to the
dispatch's mode: in the instance of a session with no right to dispatch, as one made
with `--no-dispatch` or one a program composed the launch of, and in a folder reached
through a symbolic link into an instance.

### Why PrepareInstance refuses

| Reason | What to do |
|--------|------------|
| `request-invalid` | Correct the value the message names: a `WorkspaceRoot`, `HOME`, `XDG_CONFIG_HOME` or `CLAUDE_CONFIG_DIR` that isn't absolute, a `Shell` that isn't absolute or has a control character, a quote or a control character in `WorkspaceRoot`, a malformed entry of `Env`, a model or permission mode niwa doesn't know |
| `authority-unsupported` | Leave `Request.Authority` empty |
| `environment-mismatch` | Give the variable the same value in `Env` and in your process, or leave it out if it isn't one of the four above. The error is a `*VariableError` |
| `niwa-path-missing` | Set `NiwaPath` |
| `niwa-path-invalid` | Name a niwa that can be run, by an absolute path with no quote or control character in it. Neither the file nor a link or folder on the way to it may be another user's or one everyone can write to, but for a sticky folder further up |
| `github-api-url-invalid` | Correct or unset `NIWA_GITHUB_API_URL` in your process |
| `claude-not-found` | Install Claude Code, or put its folder in the `PATH` in `Env` |
| `inside-agent-session` | Run your program outside an agent's session |
| `folder-missing` | Correct `WorkspaceRoot`: nothing is there |
| `not-workspace-root` | Name the folder that holds `.niwa/workspace.toml` |
| `mid-refresh` | Run `niwa list` at the workspace root. It puts the configuration back, or names the two folders a person has to compare and settle first. Then call again |
| `config-unreadable` | Make the workspace's `.niwa/workspace.toml` readable |
| `config-syntax` | Correct the TOML at the place the message names |
| `config-invalid` | Correct the setting the message names |
| `global-config-unreadable` | Make niwa's own `config.toml` readable |
| `global-config-invalid` | Correct niwa's own `config.toml` where the message says |
| `disk-floor` | Free some room. The error is a `*LowDiskError` that says where, and how much is needed |
| `permission-mode-unsupported` | Name a mode from the `Allowed` of the `*PermissionModeError`. When that is empty, change the machine's `dispatch_permission_mode` first |
| `permission-mode-too-loose` | Name a mode from the `Allowed` of the `*PermissionModeError`. Naming none works too, unless `auto` or `dontAsk` is what the settings or the dispatch your program runs under would give |
| `failed` | Read the message: it is anything else, an ended context included. When a program niwa ran is what failed, the error is a `*StepError` |

`errors.As` takes one of those types out of the error. For every reason but
`failed`, nothing was created. There is one exception: the create can refresh
the workspace's configuration, or read a secret store, and find that the
permission mode is no longer allowed. The instance is removed again then.

### What a failed or killed call leaves

A call that fails, or whose `ctx` ends, removes the instance it made: its folder,
and the link its hooks run niwa by. When something stays, the message names it
and says why. Either niwa couldn't remove the folder or the link, or its removal
rule kept both because the folder can hold someone's work, such as a file or a
commit a setup script made.

A setup script that runs when `ctx` ends is let finish, and the call returns
after it. No further script starts.

A process that is killed during the call can't clean up, so the folder stays.

A later niwa command that removes leftover instances, such as `niwa reap`, takes
an instance in which no session is recorded. It waits 30 minutes, counted from
when the call returned, or from when it began if it never returned. That goes for
an instance you were given and never used, too. The removal rule decides here as
well, so a folder that can hold work stays. While a call runs its folder isn't
taken, however long that is.

### What not to log

`PrepareOptions` holds the person's variables and the task. Printing it with
`fmt`, logging it with `log/slog` and encoding it as JSON, XML or gob leave both
out. Decoded from JSON it comes back without them, and no error says so. What was
written as XML or gob can't be decoded back into one. When a struct of yours has
one in an unexported field, `fmt` prints them
with it, and so does a package that reads fields by reflection. Don't log `Env`
or `Task` by themselves.

`StepError.Output` returns the last 64 KiB of what a program printed. niwa
removes the secrets it knows, and others can be left. Treat it as text from a
stranger: show it to the person with control sequences removed, and don't log,
store or send it. Error messages and warnings don't show it or the task. Error
messages and warnings hold no value of an address or credential variable, and no
other value from `Env` except a folder in a path the message has to name. They
can name folders, repositories and URLs, and so can a `StepError` itself.

niwa does that by putting the variable's name where it recognises such a value,
and it doesn't recognise every one. A value under six characters, a number or a
common word can stay. The other way round, any text that equals a part of such a
value can be replaced, a repository's owner or name included. So where a
repository's URL has the host that such a variable holds, the message has the
variable's name in the host's place. Log these messages with that in mind.

## Holding an instance

```go
holder := niwa.Holder{Program: "example-host", CopyID: installationID}
reg, err := niwa.RegisterSession(ctx, inst, niwa.RegisterOptions{
	SessionID: sessionID, // a lowercase UUID your program makes
	Holder:    holder,
})
if err != nil {
	return err
}
// Keep reg.InstancePath, reg.SessionID and holder, then compose the launch and
// start the session.

// Once the session's process has ended:
err = niwa.EndHold(ctx, niwa.EndHoldOptions{
	InstancePath: reg.InstancePath, SessionID: reg.SessionID, Holder: holder,
})
```

`RegisterSession` takes the `*PreparedInstance` your process got from
`PrepareInstance`, not a copy built from its fields. It writes a record that your
program holds the session, and niwa's own record of the session. Until `EndHold`,
every removal pass leaves the instance whole, and `niwa cleanup`, `niwa retire`,
`niwa destroy`, `niwa reset`, `niwa resume` and `niwa retask` refuse with
`held-by-program`. `niwa stop` stops nothing either: it gives `state-unknown` while
niwa has no short id of the session, and `held-by-program` once it has one. Apart
from a `niwa watch` review, which retask takes too, resume and retask take only a
session with a launch record, so they give `unknown-target` for one you registered
and haven't composed a launch for yet. For one whose launch you composed, retask
gives `invalid-record`, since niwa has no short id of a session it didn't start.
After the hold, a `niwa resume` that finds the job record of the session it started
gives it one.
What the hold covers, and how a person ends the hold of a program that is gone, is in
[the instance guide](ephemeral-session-instances.md#an-instance-a-program-holds).

Call it before you start the session. It doesn't start one, and it writes no launch
record. [`ComposeLaunch`](#starting-the-session) writes that, and
`ReadLaunchRecords` lists the session from then on. While the hold lasts,
`niwa resume` refuses the session, starts nothing and writes nothing. Once the hold
has ended, it takes that record for a dispatch's: it starts the session again in the
background, without your program's variables.

`Holder` says who has the hold. Only the same `Program` with the same `CopyID` can
end it or register the session again. `CopyID` says which running copy or
installation of your program it is. Choose one your program still knows after a
restart. The names are shown to people, and they prove nothing: any program that
runs as the same user can read and write the record.

An error from `RegisterSession` means that the call left no lasting hold. The
record that makes the hold is the last thing it writes. A hold the session had from
an earlier call stays as it was. When niwa can't make sure of that, the reason is
`hold-unsettled`. A call whose process was killed can leave the start of a
registration, which keeps the instance for 30 minutes and no longer. When you
don't know whether a call got through, make it again: registering what is
registered already succeeds. After a call that failed or was killed, you can also
register the session in another instance. Once its launch was composed, a session
stays in its instance, and another instance needs a new session id. That holds when
its instance is gone too. To go on with a session that has run, end its hold, and a
person can then run `niwa resume` on it, which restores the instance. In a workspace
with `[claude] leave_user_config`, `niwa resume` refuses once the instance is gone, so
end the hold there only when the session needn't go on.

`EndHold` takes plain values, so it works after your program was restarted. It
removes nothing, and it refuses while a process of the session runs. Ending a hold
that has ended is a success, and the instance's folder needn't be there. If it was
only out of reach, as on a disk that wasn't mounted, the hold has ended when it
comes back. Once the folder and niwa's records of the session are gone, a pass
clears the ended record away, and a later `EndHold` gives `session-unknown`.

Both take the instance's lock and don't wait for it. When `errors.Is` matches
`niwa.ErrLockHeld`, call again a little later. Don't call either while your process
holds that lock from `LockInstance`.

### Why RegisterSession and EndHold refuse

| Reason | Call | What to do |
|--------|------|------------|
| `instance-not-prepared` | `RegisterSession` | Pass what `PrepareInstance` returned in this process. If your program was restarted, prepare another instance and use a new session id, and end the hold on the earlier session once you're done with it |
| `request-invalid` | both | Correct the name in `Holder`: 1 to 64 ASCII letters, digits or any of `.`, `_` and `-` |
| `session-id-invalid` | both | Give a lowercase UUID |
| `inside-agent-session` | both | Run your program outside an agent's session |
| `instance-gone` | `RegisterSession` | Prepare another instance: this one isn't there, or another is at its path |
| `instance-removing` | `RegisterSession` | Prepare another instance: the removal of this one has begun |
| `session-in-use` | `RegisterSession` | Make a new session id: niwa has a session with this one, or its launch was composed in another instance |
| `held-by-program` | both | Another program or copy has the session. From `RegisterSession` it can also be that the session is held in another instance, or that the instance holds another session, one whose launch wasn't composed: end that hold first |
| `instance-used` | `RegisterSession` | Prepare another instance: the launch of another session was composed in this one |
| `hold-unreadable` | both | Have a person repair what the message names. When that is a folder, they keep the holder records in it. When it is one record, they can end the hold with `niwa hold end` instead. When the message says the workspace's configuration is being replaced, call again |
| `hold-unsettled` | `RegisterSession` | niwa can't tell whether the hold is on. Call `RegisterSession` again, or `EndHold` |
| `session-running` | `EndHold` | End the process the message names, then call again |
| `state-unknown` | `EndHold` | niwa can't tell whether a process of the session runs. Call again later |
| `session-unknown` | `EndHold` | No program has registered the session in that instance, or the record of its ended hold has been cleared away |
| `not-instance-root` | `EndHold` | Correct `InstancePath`: it isn't directly in a workspace's root folder |
| `failed` | both | Read the message: it is anything else, an ended context included |

## Starting the session

```go
l, err := niwa.ComposeLaunch(ctx, reg)
if err != nil {
	return err
}
for _, w := range l.Warnings {
	fmt.Println("warning:", w)
}
cmd := exec.Command(l.Program, append(slices.Clone(l.Args), "--print", "--verbose",
	"--input-format", "stream-json", "--output-format", "stream-json")...)
cmd.Dir, cmd.Env = l.Dir, l.Env
cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
in, err := cmd.StdinPipe()
if err != nil {
	return err
}
if err := cmd.Start(); err != nil {
	return err
}
waiting, stop := context.WithCancel(ctx)
ended := make(chan error, 1)
go func() {
	ended <- cmd.Wait()
	stop() // a process that ended runs no more hooks
}()
if err := niwa.ConfirmHooks(waiting, l); err != nil {
	_ = cmd.Process.Kill()
	<-ended
	return err
}
var sent error
if l.FirstMessage != "" {
	id := make([]byte, 16) // a new random UUID for each message
	_, _ = rand.Read(id)   // of crypto/rand; it never returns an error
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	sent = json.NewEncoder(in).Encode(map[string]any{ // one line, with its newline
		"type":               "user",
		"uuid":               fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]),
		"message":            map[string]any{"role": "user", "content": l.FirstMessage},
		"parent_tool_use_id": nil,
	})
}
_ = in.Close() // the end of the process closes it too
return errors.Join(sent, <-ended)
```

`ComposeLaunch` takes the `*Registration` your process got from `RegisterSession`,
not a copy built from its fields. It starts nothing: it says how to, and writes the
records niwa keeps of a launch. They are the session's authority record, its
lineage entry, its launch record, and a settings file in the instance's `.niwa`
folder that `Args` names.

Start `Program` in `Dir` with exactly the variables in `Env`. A process started
without them gets your program's own, which aren't the session's. `Args` has no
prompt and no `--`, so you can add the flags that choose how your program talks to
Claude Code. Then [confirm that niwa's hooks ran](#confirming-that-niwas-hooks-ran),
and send `FirstMessage`, unless it is empty.

Talk to Claude Code in a way that keeps the session open until its first message
comes, such as streamed JSON input. With plain text input the session can end before
that. The line the example sends has the form that the documentation of Claude Code's
Agent SDK describes for a user message. Its `uuid` is yours to choose, a new one for
each message; that documentation says how a result names the messages it answers.
Claude Code 2.1.358 accepted a line of this form as a first message.

Read what the session prints all the while, or it can come to a stop with its output
full. If you read it through a pipe from `StdoutPipe` or `StderrPipe`, call `Wait`
only once you've read it to its end, or the last output can be lost.

Put no secret in a launch's arguments.

`ComposeLaunch` too takes the instance's lock without waiting for it. When it's
taken, call again a little later.

Compose once for each start, right before it. Each call has a `StartID` of its own,
which the session has as `NIWA_START_ID`, and otherwise gives the same launch, as
it was worked out when the instance was made. A later call leaves the records as
they are, also when a person has changed the authority record since. It writes the
settings file anew, so don't compose while the session runs.

An instance has one launched session. Once `ComposeLaunch` has written the records
of one, `RegisterSession` and `ComposeLaunch` refuse any other session there with
`instance-used`, whether or not the first was ever started and also after its hold
has ended. Prepare another instance for another session. Once its hold has
ended, a removal pass can take the first one's instance, even if its session could
still be resumed. Only work in it that is still to be saved, or another reason to
keep it, holds it back. So end the hold only when your program is done with the
session.

The first `ComposeLaunch` in an instance also removes the session mappings of sessions
that were registered there before and never composed.

When a start fails while your program runs, use the same session id again. Compose
again for the next start, and register the session first if you ended its hold. A
session that `niwa resume` gave a new id counts as that one once niwa has recorded it,
and its old id is refused. A program that was restarted can't start the earlier
session again through these calls yet.

Every launch of a session has the same `--session-id`. How to start a session again
once it has run isn't covered yet. To go on with one that ended, end its hold, and a
person can then run `niwa resume` on it.

A call that fails takes back what it wrote, and nothing an earlier call wrote. The
session stays held, so compose again or end the hold. A call whose process was
killed leaves what it wrote, and the instance stays held too. Your program can't
compose for that session after a restart, because the registration went with the
process: prepare another instance and use a new session id, and end the hold on the
earlier session once you're done with it.

A `Launch` holds the session's variables and the task. Printing, logging and
encoding it leave both out, as they do for `PrepareOptions` and
[with the same exceptions](#what-not-to-log). They show `Args`.

### Confirming that niwa's hooks ran

niwa puts two hooks into every session it prepares, and Claude Code runs them when
the session starts. One is in the settings of the folder the session starts in, and
the other in the settings file of the launch. Hooks can be turned off, and the niwa
you named can be gone or too old to report. The session then works, but without what
the hooks do. `ConfirmHooks` returns nil once both have run.

Call it right after every start and before you send the session anything. Keep the
session's standard input open meanwhile. The call waits up to 30 seconds, or until
its context ends.

On any error, end the process and show the person the message. It says what is
wrong and what to look at. When the process ends by itself before the call
returns, cancel the call's context, as the example in
[Starting the session](#starting-the-session) does, and show what the process
printed, since the hooks may not be at fault. That output can hold a value that
should stay private, such as one a start hook printed: show it to the person who
started the session, and don't put it in a log or a report.

Neither a failed start nor an error from `ConfirmHooks` ends the hold. If your program
won't start the session again, end the process and then call `EndHold`. Until the hold
ends, no removal pass takes the instance, even if the session never started.

A launch gets one answer. A second call for it, or for a copy of it, is refused, also
when your own context cut the first one short. End every process you started from
it. Then `ComposeLaunch` gives you a new launch for the same session.

A nil doesn't tell you:

- which process ran the hooks. When you start two processes from one launch, the
  hooks of either confirm it, and so does one hook from each. Start each launch once.
- that each hook did its work, only that it ran.
- that hooks stay on for the rest of the session.

The hook in the folder's settings hasn't been seen yet in a session that a program
started directly. Claude Code's documentation says that it runs there. If
`ConfirmHooks` keeps saying that only this one didn't report, and `niwa apply` in the
folder doesn't help, report it to niwa.

The hooks report by leaving files in the `.niwa-launch/starts/` folder of the
workspace's root. The files are empty, and your program neither reads nor writes
them. `ComposeLaunch` removes those that are more than an hour old.

### Why ConfirmHooks refuses

| Reason | What to do |
|--------|------------|
| `hooks-not-confirmed` | End the process, have the person fix what the message names, and compose again |
| `launch-not-composed` | End the process, compose again, and pass what `ComposeLaunch` returned |
| `launch-answered` | End every process started from the launch, and compose again |
| `hold-ended` | End the process, register the session again, and compose again |
| `hold-unreadable` | End the process, and have a person repair what the message names |
| `failed` | End the process, and read the message: it is anything else |

After any of these the instance stays held until you call `EndHold`, unless the hold
had already ended.

### How a launch differs from a dispatch

The session gets what `niwa dispatch` gives one for the same request, except that:

- It runs in the foreground, as your program's child, under the session id you
  registered. It has neither remote control nor the keep-alive instruction, and it
  doesn't accept other sessions' messages, whatever the machine's settings say.
- Its settings are in a file that only the user your program runs as can read. That
  file and the launch record hold no value from `PrepareOptions.Env`, those the
  workspace's `[session.dispatch_env]` passes through included. The session has them
  from `Env`, so a variable of the same name in the person's Claude Code settings wins
  over one passed through.
- The hook in its settings that records a resume runs at a first start too, for
  `ConfirmHooks`. It runs the niwa you named, through the instance's link, and the
  one on `PATH` only when the link is of no use. A dispatch's looks on `PATH` first.
- `SHELL` is the shell you named, and so is `CLAUDE_CODE_SHELL` when
  `PrepareOptions.Env` had one.
- `CLAUDE_CODE_SIMPLE` and `CLAUDE_CODE_SAFE_MODE` are left out, each with a warning,
  since either one turns off Claude Code's hooks and niwa's with them. So the session
  doesn't run in safe mode, even when the second is set. niwa can't confirm a session
  that runs in safe mode: if a program adds the variable to the session's environment
  itself, `ConfirmHooks` [refuses with `hooks-not-confirmed`](#why-confirmhooks-refuses),
  because niwa's hooks didn't run. An inherited `NIWA_BIN` is left out too.
- It has neither `KOTO_WAKE_WATCHER` nor `KOTO_WAKE_WATCHER_ON`, because niwa can't
  wake a session a program holds.
- Its authority is the strictest level, with no grant and no right to dispatch,
  whatever the workspace gives a dispatch. Its records name no person and no parent
  session.
- No dispatch profile applies.
- Its telemetry names your program, as `niwa.host.name`, and carries the person's
  own attributes by another rule. See
  [dispatch-lineage.md](dispatch-lineage.md#a-session-a-program-starts).

One thing is missing. A dispatched worker is told its authority with its first
message, and this session isn't. It learns it when it runs `niwa authority check`,
or from niwa's hook after a resume, a clear or a compaction.

A `LaunchRequest` has the task, the name, the model, the permission mode and
`NoProfile`, the counterpart of `--no-profile`. The other things `niwa dispatch` has
flags for can't be asked for.

### Why ComposeLaunch refuses

| Reason | What to do |
|--------|------------|
| `session-not-registered` | Pass what `RegisterSession` returned in this process |
| `shell-missing` | End the hold, and prepare another instance with `Shell` set |
| `hold-ended` | Register the session again: its hold in this instance has ended |
| `instance-used` | Prepare another instance: another session was launched in this one |
| `instance-gone` | Prepare another instance: this one isn't there, or another is at its path |
| `instance-removing` | Prepare another instance: the removal of this one has begun |
| `hold-unreadable` | Have a person repair what the message names, or end the hold with `niwa hold end` |
| `failed` | Read the message: it is anything else, an ended context included |

## Errors and warnings

Every error a call returns is a `*niwa.Error`, but for the two that match
`ErrLockHeld` and `ErrLockUnsupported`. `WriteJSON` returns its encoder's or its
writer's error as it is. The `Reason` of a `*niwa.Error` is a string, and the
library has no constants for it. The value is the one `niwa sessions --json`
gives for the same refusal, or one only the library has. `PrepareInstance` has
[a list of its own](#why-prepareinstance-refuses), and so do
[`RegisterSession` and `EndHold`](#why-registersession-and-endhold-refuse),
[`ComposeLaunch`](#why-composelaunch-refuses) and
[`ConfirmHooks`](#why-confirmhooks-refuses). The other calls give these:

| Reason | When |
|--------|------|
| `workspace-unknown` | `Workspace` isn't registered, or isn't an absolute path; for `ReadLaunchRecords`, no workspace is at the path |
| `global-config-unreadable` | the registry file can't be read |
| `global-config-invalid` | the registry file doesn't parse, or it is past niwa's limits on size and nesting |
| `not-instance-root` | the path isn't the absolute path of an instance's root |
| `session-id-invalid` | the session id isn't a lowercase UUID |
| `holder-name-invalid` | `LockInstance` doesn't take the holder's name |
| `lock-other-instance` | the lock given to `RemovalVerdict` is another instance's |
| `lock-released` | the lock given to `RemovalVerdict` has been released |
| `failed` | anything else, an ended context included |

Of these, only the library gives `not-instance-root`, `session-id-invalid`,
`holder-name-invalid`, `lock-other-instance` and `lock-released`.

A workspace that is registered but can't be read isn't an error. It is in
`Workspaces` with a `State` that says what is wrong. One whose path holds
a control character, invalid UTF-8 or a character that changes the direction of
text is left out, as the command leaves it out.

The library never writes to your program's standard output or standard error.
It never ends the process itself either, but reading a configuration file can
take a lot of memory, as the next paragraph says.

niwa, its commands and this library alike, reads a TOML file of at most 16 MiB,
nested at most 64 levels deep, where each open array and each part of a table or
key name is a level. Its table and key names can come to at most 64 MiB, written
out in full (`table.key`) once for each part of a name and each array and inline
table. niwa's parser never sees a file past one of these limits, and the error
for such a file names it and says which limit it is past. No setting changes
them. A file within the limits can still take up to about 2 GiB of memory to
read, the most measured. If your program can't spare that, make the calls in a
process of their own.

A warning `niwa sessions` or `niwa reap --verdict-only` prints to
standard error comes back in the `Warnings` of the `SessionList` or the `Verdict`,
and one a create prints in those of the `PreparedInstance`. A `Launch` has its own.
The other answers have no such field. Error messages, warnings and names other
than an instance's have credentials and terminal escapes removed and are cut to a
fixed length. Paths, ids and instance names come back as they are, except that
`Verdict.Instance` is cleaned the same way and cut to 80 characters, as it is in
the command's document. `WriteJSON` writes the text the command's document has
and cleans nothing further.

A later release may add a field to any exported struct, which is why
[the promise](#the-compatibility-promise) asks you to name the fields when you
write a struct literal and not to compare results with `==`.

## Who is running your program

```go
s := niwa.CallerStanding(workspaceRoot, niwa.ClaimNone)
if s.Kind != niwa.StandingPerson {
	return fmt.Errorf("a person has to run this at a terminal: %s", s.Evidence)
}
```

`CallerStanding` works out who is running the process that calls it, as
`niwa retire` and `niwa destroy` do for themselves. `niwa stop` and `niwa
cleanup` go one step further: they take a caller that is unknown here as the
person when there is no sign of an agent. `Kind` is one of these:

| Kind | Meaning |
|------|---------|
| `StandingPerson` | niwa checked every process above yours, as far as the system shows it, and found no agent, and yours has a controlling terminal |
| `StandingAgent` | your program runs in the session `Session` names, which niwa dispatched |
| `StandingUnidentifiedAgent` | your program runs under an agent, and niwa can't say in which session |
| `StandingUnknown` | nothing marks an agent, but there is no controlling terminal, or a process above yours couldn't be read |

The meanings are those of an answer no claim narrowed, as the next part
explains. A later release may add a kind, so take one your program doesn't know
for something less than a person.

It is niwa's reading of the process, not proof that a person is there.
`Evidence` is a short phrase that says what decided it, for a person to read.

For a `StandingAgent` it also says what named the session, and the two ways
aren't equally good. `caller key` means the process holds the key niwa gave that
session when it dispatched it. `Claude Code session record of process` and a
process id means that niwa read the session's id from the agent's own record.
That is weaker evidence, since any program of the same account can write the
record. niwa uses it only for a session that was dispatched without a key.

### Claiming less

The second argument is a `niwa.Claim`, a string type. With it your program can
say who it acts for: `ClaimPerson`, `ClaimAgent` or `ClaimUnknown`. `ClaimNone`
claims nothing. A claim only narrows the answer. The order is person, agent,
unknown, and the answer is the narrower of what niwa works out and what you
claim:

| niwa works out | `ClaimNone`, `ClaimPerson` | `ClaimAgent` | `ClaimUnknown` |
|----------------|----------------------------|--------------|----------------|
| a person | a person | an unidentified agent | unknown |
| an agent, identified or not | the same agent | the same agent | unknown |
| unknown | unknown | unknown | unknown |

`ClaimPerson` is the widest claim, so it never changes an answer. A claim the
library doesn't know counts as `ClaimUnknown`.

`Narrowed` is true when the claim changed the answer. The answer then names no
session, and its `Evidence` says only that a claim narrowed it. When `Narrowed`
is false the answer is what niwa worked out, whatever you claimed. A narrowed
`Kind` says only what your claim left: unknown under a claim of unknown doesn't
mean that nothing marks an agent.

### What it reads

The first argument is the absolute path of the workspace whose sessions your
program may be one of. With any other path, or an empty one, `Kind` is worked out
without a workspace, and no session is named. The call gives no error: what it
can't read makes the answer narrower. While a refresh has the workspace's
configuration aside, for one, a dispatched session reads as an agent niwa can't
identify. The call leaves the configuration where it is and writes nothing.

niwa's setting for scheduled jobs, `unattended_person_commands`, lets a command
it lists run with no terminal. It is for niwa's own commands and doesn't change
this answer.

## Published formats

A definition of a file niwa writes is under `formats/`, as a JSON Schema
document for each version. `formats/index.json` lists them with the string a
file of each version holds in its `schema` member, and says whether niwa writes
that version or only reads it. Four files are published formats, each path
relative to the workspace root:

- The session mapping, `.niwa/sessions/<session id>.json`, is
  [the instance niwa recorded for a session](ephemeral-session-instances.md#the-mapping-store).
- The lineage entry, `.niwa-lineage/<dispatch id>.json`, is
  [what niwa recorded about a dispatch](dispatch-lineage.md#the-lineage-record).
- The session-state file, `.niwa-launch/session-state/<session id>.json`, is
  [what niwa records about a session after its launch](program-results.md#the-session-state-file).
- The retask-turns file, `<session id>.retask-turns`, beside the session-state file, is
  [who sent a session each `niwa retask` message](program-results.md#the-retask-turns-file).

These are their definitions:

| Format | Version | Definition |
|--------|---------|------------|
| `session-mapping` | 1 | `formats/session-mapping/v1.schema.json` |
| `lineage-entry` | 1 | `formats/lineage-entry/v1.schema.json` |
| `session-state` | 1 | `formats/session-state/v1.schema.json` |
| `session-state` | 2 | `formats/session-state/v2.schema.json` |
| `retask-turns` | 1 | `formats/retask-turns/v1.schema.json` |

No other file niwa writes is a published format, whatever its `schema` member
says, and any other file may change at any release.

Read `schema` before anything else: a file may be of a version later than the
ones you know. A session mapping has no `schema` member, and that means
version 1. Look for the member all the same, because every later version carries
it. A retask-turns file an older niwa wrote has none either, and that means
version 1 too, except that `person` in it isn't to be taken for a person.

Take care with an older niwa beside a newer one: when it rewrites a mapping of a
later version, the members it doesn't know are lost.

## Running the checks

[Workflows run them](#when-each-check-runs), and you can run each by hand from the
root of a clone of niwa.

The compatibility check needs the full history and the release tags:

```bash
go run ./compat/check compatibility
```

It serves the files git tracks to `compat/consumer`, a program in a module of
its own, as a published version of niwa. There is no `replace` directive and no
Go workspace file. It then builds and vets that program with cgo off for
`linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64`, and exits with
an error when that fails. A new file counts once you `git add` it.

Then it compares the library with the last release, the newest one among the
commit's ancestors. It takes that release's files out of its tag and does two
things for each of the four platforms:

- It lists what the root package exported then and exports now. A name that is
  gone, or that has another signature, type or value, fails the check. A struct's
  fields and a type's methods count one by one. An interface counts as a whole,
  so adding a method to one is a break too.
- It builds and vets that release's own copy of `compat/consumer` against this
  checkout, with only its `go.mod` and `go.sum` changed. Editing the program in
  the checkout to match a rename doesn't help.

The error names each broken name with its import path, the platforms it broke on,
and what it was and is now. If the newest release has no `compat/consumer` and an
older one has, the check fails rather than compare with the older one.

A release tag on the commit itself is left out, because that is the release being
made. So on a tagged commit, commit your edits before you run the check. Until
you do, it compares them with the release before that one, and asks again for
breaks the tagged release has shipped.

### Declaring a break

Add a line to `compat/breaking.txt` for each broken name, as the check's error
writes it, with a sentence for the release notes:

```text
github.com/tsukumogami/niwa.OldName: renamed to NewName.
github.com/tsukumogami/niwa.SomeType.Field: removed; read Other instead.
```

One line covers the name on every platform. A line for a type covers its fields
and methods, and a line for a field or a method covers that one alone. A name has
one line, and a type may have a line beside one of its members'. The check prints
each declared break it passes over. When a declared name is one the last
release's program uses, that program may fail to build, and the check says that
too.

A line that covers no break fails the check, so take it out when you undo the
change. Once a release holds a line, the line has done its work: it covers no
later break and it can be deleted. Breaking the same name again needs a line with
a new sentence.

The notes of the release that ships a line carry the line's name, under a
`## Breaking changes` heading.

### Checking the release notes

Run this on the release commit before you tag it, with the draft notes in a
file:

```bash
go run ./compat/check release-notes --notes draft.md
```

It fails, and lists what is missing, unless the notes name every break declared
since the last release:

- Write each name as `compat/breaking.txt` has it, import path included. The
  sentence can be your own.
- A name counts anywhere under `## Breaking changes`, in backquotes or a list or
  under a deeper heading, up to the next heading that starts with `#` or `##`.
  Headings underlined with `=` or `-` aren't seen, and a name in an HTML comment
  counts. A name in underscores (`_name_`) reads as part of a longer one, so use
  backquotes or asterisks.
- A longer name doesn't stand in for a shorter one: `SomeType.Field` in the notes
  doesn't carry a line for `SomeType`.

With nothing declared, any notes pass, and so does a file that doesn't exist.
The command needs the full history and the release tags too, and fails without
them. It builds nothing.

To see the names it asks for, run `go run ./compat/check declared-breaks`, which
prints them one to a line.

### The format check

The format check is a Go test:

```bash
go test -count=1 -v ./internal/formatcheck/
```

It has niwa's own code write files of each format and version, and logs each one.
It fails, naming the format, the version and the member, when:

- a file doesn't match the definition of the version it states, or states a
  version that has none;
- no file holds a member or a value a definition lists;
- niwa's code has a member for the format that no version it writes defines;
- niwa's own reader refuses a file, or gives a member back with another value.

#### Retiring a version

A format always has a version niwa writes, so add the new version before you
retire the old one, both in one change. [Changing the library](#changing-the-library)
says how to add it. Then change or remove the scenarios in
`internal/formatcheck/scenarios_test.go` that still write the old one. A version
niwa has stopped writing is marked `read` in the index and needs a sample of it,
committed as `formats/<format>/samples/v<version>/<name>.json`. The check reads
the sample in place of a file niwa writes. It doesn't check that the samples hold
every member of the version, so commit one that does. A sample holds no real path,
and no UUID, of a session or a dispatch, that isn't on the `allowedIDs` list in
`library_page_test.go`.

When niwa's code keeps a member that only the retired version has,
`TestEveryMemberNiwaCanWriteIsDefined` fails: give the member a line in the
`unwritten` table in `internal/formatcheck/members_test.go`.

### The check of released definitions

The format check passes when niwa's code and the definition change together. This
command compares the definitions with the last release's:

```bash
go run ./compat/check formats-frozen
```

It fails, naming the format and the version, when a definition that release holds
was edited or deleted, or its entry in `formats/index.json` is gone or changed in
anything but `status`. A new version passes. It finds the last release as the
compatibility check does, so it needs the full history and the release tags. It
builds nothing.

### When each check runs

`.github/workflows/library-checks.yml` runs three of the checks on every pull
request into main and every push to main, whatever files changed:

- The job `Library compatibility` runs the compatibility check, then the tests of
  the script that reads a release's draft notes.
- The job `Library formats` runs `formats-frozen`, then the format check.

`go test ./...` runs the format check too, and the tests that compare the outside
program with the command.

`prepare-release.yml` makes the release, and tags nothing until these have passed:

- Both jobs above, on the release commit. A result that is missing there is run,
  unless `ref` has moved past that commit: then the release stops.
- The job `Library at the release commit`, which runs `compatibility` and
  `formats-frozen` on that commit again.
- The job `Release notes`, which looks in the draft release for the names
  `declared-breaks` prints. With none it passes without reading the draft.
  Otherwise it fails when the tag has no draft, or when a name is missing, and
  prints the missing names. It never prints the draft's text.

The `Release notes` job can write to the repository, because GitHub shows drafts
only to a token that can. So it runs none of niwa's code: the workflow holds a
script that finds names by the same rules as `release-notes`. When you change
those rules, change both. `compat/check/workflow_test.go` runs the script on the
command's own cases.

A commit from before `declared-breaks`, such as a patch release on an older line,
stops in the first of these two jobs. Release it from a branch on GitHub that
still has the older `prepare-release.yml`: start the workflow on that branch, and
give the branch as `ref` too. That file runs none of the library's checks. If the
commit has `compat/check`, run `compatibility`, `formats-frozen` and
[`release-notes`](#checking-the-release-notes) by hand first. A commit without it
is older than the library's checks and has nothing to compare.

A job also passes when its log has a declared
[did-not-run line](#when-a-check-doesnt-run), and then it compared nothing with a
release.

### When a check doesn't run

A check that can't do its work says so in one line,
`<check>: did not run: <reason>`, and the reason is `no-earlier-release`,
`release-unfetchable`, `tool-missing`, `no-pty` or `session-above`. With `CI`
set that is a failure, unless `compat/did-not-run.txt` declares the check with that reason.

A clone that lacks only the newest release tag isn't noticed: the check compares
with an older release, or gives `no-earlier-release` when no release the clone
has holds what it compares.

`compatibility` gives `tool-missing` when git or the go command isn't installed,
and `formats-frozen` when git isn't. `release-notes` and `declared-breaks` never
give a reason: they fail. The library's tests that run a program at a terminal
give `no-pty`, as `standing-terminal`, when `/usr/bin/script` can't get them a
pseudo-terminal. The cases that need a program with no agent session above it give
`session-above`, as `standing-alone`, when a process started from a session
adopts the program, as koto's action runner does on Linux, or when they can't
tell. A plain shell runs them. `go test` prints the line only with `-v` or when
it fails.

`compat/did-not-run.txt` is empty: releases hold both `compat/consumer` and
`formats/index.json`, so `compatibility` and `formats-frozen` each have an earlier
release to compare with.

A declared `no-earlier-release` that no longer happens fails the check, with `CI`
set or without it: once an earlier release is found, the check asks for the line
to be taken out of `compat/did-not-run.txt`. Otherwise the line would hide a later
run that found no release to compare with.

### What the checks don't cover yet

- The compatibility check compares what a caller compiles against. It can't tell
  when a call does something else than it did, or gives a value it didn't.
- It refuses a few changes that break no caller: a type renamed with an alias
  left under the old name, a method moved from a pointer receiver to a value one,
  and a vet check that a newer Go version turns on and the last release's program
  doesn't meet. The first two can be declared. The third can't, because no name
  broke.
- It doesn't list the members of a type another package declares or of an
  unexported one, so a removal there goes unseen. The root package exports
  neither today.
- The format check covers three of the files niwa keeps. A member added to what
  niwa writes always fails it, but a new value of a closed set can go unseen:
  the check's own table says what niwa's writers are asked for, and it follows
  only the lists the code has, of agents and of dispatch roles.
- The `Release notes` job reads the draft once, before the tag. An edit to the
  draft after that isn't checked.

## Changing the library

- A new member in the `niwa sessions --json` document fails
  `TestEveryDocumentMemberIsProjectedOrListed` until it has an exported field
  or is on the `documentOnly` list in `sessions_test.go`. Give it a field when a
  program needs it to act on the answer correctly. List it, with the reason,
  when it only describes the document. `TestEveryVerdictMemberIsProjectedOrListed`
  and `verdictOnlyInDocument` in `verdict_test.go` do the same for the verdict, and
  `TestEveryAuthorityMemberIsProjectedOrListed` and `authorityOnlyInDocument` in
  `authority_test.go` for a session's authority, and
  `TestEveryGateRecordMemberIsProjectedOrListed` and `gateRecordOnlyInDocument`
  in `gaterecord_test.go` for an entry of the gate's record.
- A new exported function fails `TestTheOutsideProgramCallsEverything` until
  `compat/consumer` calls it, and `TestCallsAtTheSameTime` and
  `TestCallerStandingBesideEveryCall` until each overlaps it with every other
  call, or names the test that does.
- A new field in an exported struct needs no line in `compat/breaking.txt`. Say
  in its comment what it holds and what its zero value means, and set it where
  the call builds its answer. Its type has to be Go's own or the root package's:
  `TestTheExportedSurfaceCanGrow` fails for one from `internal/`.
- A changed constant value is a break, even when every caller still compiles: a
  program has the old value built in and compares answers with it.
  [Declare it](#declaring-a-break) as you would a removed name.
- A new module in the library's build fails `TestOutsideProgramModules`, which
  names it. Add it to `compat/consumer/modules.txt` only when the library can't
  do without it: every caller compiles it.
- A program `PrepareInstance` runs is started through `internal/childproc`, with
  a context that comes from the call's, so that what it prints stays out of errors
  and warnings. `TestTheLibraryStartsItsChildrenInOnePlace` finds every other
  start in the library's packages, and `ownChildren` in `source_test.go` says why
  each is let be.
- The library's packages don't name the process's standard streams, exit or
  look for a niwa binary. An engine writes its warnings to a writer its caller
  passes. A place in one of those packages that does so for a command, in code
  the library doesn't run, is on the `notRunByTheLibrary` list in
  `source_test.go` with its reason.
- To change what niwa writes in a published format, add a version. Don't edit
  the definition of one a release has shipped. List the new version in
  `formats/index.json`, with the status `written`, and in the table under
  [Published formats](#published-formats), and add scenarios that write it to
  `internal/formatcheck/scenarios_test.go`. Together, the files those scenarios
  write have to hold every member the new definition lists, optional ones
  included, and every value of each `enum`. When a member is in none of them, the
  [format check](#the-format-check) fails with a line such as
  `session-mapping version 2: the definition lists the member handle, and no file niwa's writers produced holds it`.
  A new member of the session mapping makes a version 2, with a `schema` member.
  For the session-state file, raise `const later` in `later_version_test.go` too:
  it names the version after the newest. If niwa stops writing the old version,
  [retire it](#retiring-a-version) in the same change.
