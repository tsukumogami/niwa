# niwa as a Go library

A Go program that hosts agent sessions can ask niwa what it knows without
running the `niwa` command and parsing what it prints. The module's root
package, `github.com/tsukumogami/niwa`, is that library. It runs the same code
as the matching command, so the two give the same answer.

Six calls answer a question or take a lock:

- `ListSessions` lists sessions, as `niwa sessions` does.
- `LockInstance` takes the lock niwa's commands take on an instance.
- `RemovalVerdict` says whether anything still needs an instance, as
  `niwa reap --verdict-only` does.
- `SessionAuthority` says what a session may settle, as `niwa authority check`
  does.
- `ReadLaunchRecords` reads which sessions niwa dispatched in a workspace.
- `CallerStanding` says who is running your program: a person, an agent, or
  neither that niwa can tell.

`*SessionList`, `*Verdict` and `*Authority`, the answers of `ListSessions`,
`RemovalVerdict` and `SessionAuthority`, each have the method
`WriteJSON(w io.Writer) error`, which writes the answer as the matching command's
JSON document. `*LaunchRecords` and `Standing`, the answers of the last two
calls, have none.

Six more are for a session whose process your program keeps:
`PrepareInstance`, `RegisterSession` and `ComposeLaunch` start it,
`ComposeResume` starts it again later, `ConfirmHooks` checks each start, and
`EndHold` gives the instance up. Those six are a trial: read
[its limits](#limits-of-the-trial) first.

Several goroutines may make any of the first six calls at once. They may also share an
answer: several can read one `SessionList`, `Verdict`, `Authority` or
`LaunchRecords`, and write it out as JSON where it has a `WriteJSON`, as long as
none of them changes it.

A program in another language runs niwa's commands instead and reads their
`--json` output, which stays as [its guide](program-results.md) documents it.

### Adding niwa to your program

Run this in your program's own Go module:

```bash
go get github.com/tsukumogami/niwa@main
```

No niwa release holds the library yet, so this takes the newest commit of the
`main` branch. `@latest` would take the newest release, which doesn't have it.
Until a release does, read "a niwa release" in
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

A verdict says what was true when it was read. Hold the lock from before you
ask until you have acted, or the answer can go stale. Without a lock the call
still answers, and an instance another holder has locked gives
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
the instance.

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
`LaunchRecord` for each dispatch, in the order of the dispatch ids. Its four
fields are strings: `DispatchID`, `Instance` (the instance's name), `Agent` and
`SessionID`. `Instance` or `SessionID` is empty when the record holds no valid
one. The instance may be gone, and niwa removes a record once the agent's
transcript of the session is gone. niwa keeps more about a launch, the worker's
environment among it, and the library leaves that out. A workspace that has
launched nothing gives no records and no error.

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

## Errors and warnings

Every error a call returns is a `*niwa.Error`, but for the two that match
`ErrLockHeld` and `ErrLockUnsupported`. `WriteJSON` returns its encoder's or its
writer's error as it is. The `Reason` of a `*niwa.Error` is a string, and the
library has no constants for it. The value is the one `niwa sessions --json`
gives for the same refusal, or one only the library has:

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

Only the library gives `not-instance-root`, `session-id-invalid`,
`holder-name-invalid`, `lock-other-instance` and `lock-released`. The six calls
of the trial have reasons of their own, in
[a table of theirs](#why-a-call-refused).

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
standard error comes back in the `Warnings` of the `SessionList` or the `Verdict`.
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
`niwa stop`, `niwa retire` and `niwa destroy` do for themselves. `Kind` is one
of these:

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

## Starting a session

A program that shows Claude Code sessions in its own windows keeps each one's
process, so it can't use `niwa dispatch`, which starts the session itself. Three
calls give it the same launch to start, and a fourth checks the start:

1. `PrepareInstance` creates an instance and works out the launch.
2. `RegisterSession` ties the session id your program chose to the instance, and
   holds the instance: no removal takes it until your program or a person ends
   the hold.
3. `ComposeLaunch` says what to run, where, and with which arguments and
   variables.
4. `ConfirmHooks` says whether niwa's start hooks ran in the process you started.

```go
func start(ctx context.Context, env []string, sessionID string) (*session, error) {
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
	// Yours: it keeps the path and the id where a restart of your program finds
	// them. ComposeResume and EndHold need both. Save them before registering, and
	// replace no earlier entry, so that no held instance is lost.
	if err := save(inst.Path, sessionID); err != nil {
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
	// Yours too: it starts l.Program with l.Args in l.Dir, with l.Env as its
	// variables, and keeps the process and the way to talk to it.
	s, err := startProcess(l)
	if err != nil {
		return nil, err
	}
	if err := niwa.ConfirmHooks(ctx, l); err != nil {
		s.end()
		return nil, err
	}
	if l.FirstMessage != "" {
		if err := s.send(l.FirstMessage); err != nil {
			// The task may have been taken, so a later start mustn't repeat it.
			s.end()
			return nil, err
		}
	}
	return s, nil
}
```

**Always pass `Env` on.** A program that hands a launch to other code has to hand
`Env` over too. With none, Go starts the process with your program's own
variables, credentials included, and without the ones niwa's hooks and records
need.

The task isn't in `Args`. `FirstMessage` holds it byte for byte, and your program
sends it the way it talks to Claude Code. `Args` has no `--`, so you can add the
flags that choose that way before or after them. Add no settings, launch attributes
or permission mode: niwa composed those, and its record would no longer match the
session. Put no secret in a launch's arguments, nor in `LaunchRequest.Name`, which
becomes one of them.

Show the person the `Warnings` of each call. `PreparedInstance.StepFailures`
lists the steps that failed and didn't stop the create, such as a repository's
setup script.

### Confirming a start

niwa's guards in a session are Claude Code hooks, and a setting, a variable or
another niwa can keep them from running. `ConfirmHooks` finds that out. Two of
niwa's hooks run at every start, one from the settings of the folder the session
starts in and one from the launch's own settings file, and each leaves a mark for
this one start. The call returns nil once both marks are there. It waits up to 30
seconds, or until its context ends.

**Start the process, confirm, and only then send.** Do so after every start, a
resume included, and send nothing before the call returned nil, neither
`FirstMessage` nor what the person types. This relies on Claude Code running its
start hooks before the first message arrives, which is unproven: no start of a real
Claude Code has shown it yet.

**A launch is for one start and gets one answer.** A second `ConfirmHooks` for the
same launch gives `failed`, whatever the first one gave. A call that your own context
cut off has used up the answer too, so don't call again to wait longer: give the first
call the time it needs. After that `failed`, end every process you started from the
launch, and only then compose again. Otherwise two processes run one session, and one
of them was never confirmed.

**To compose again, call `ComposeResume`,** after a first start too. Give it
`NotStarted` and the `Task` when you know that nothing was sent. When you aren't sure,
leave both out, and follow [the table](#starting-a-session-again) if the call refuses.
A second `ComposeLaunch` gives the task again, so the session could get it twice.

The marks aren't tied to a process, so this narrows the gap and doesn't close it. If
you start two processes from one launch and then ask once, the marks of either confirm
it, and niwa doesn't notice the other. That's a limit of the trial: start each launch
once.

**An error means ending the process.** The session would run without niwa's
guards. The two reasons are `hooks-not-confirmed`, whose message names the hook
that's missing, and `failed`. After a refused first start, fix what the message
names, then call `ComposeResume` with `NotStarted` and the same `Task`: nothing was
sent, so the task was never taken. Another instance doesn't cure hooks that are
turned off.

That call can still refuse with `session-started`. niwa takes the conversation's file
as the sign that a session started, and whether Claude Code writes that file before
the first message is unproven too. Then call again without `NotStarted` and `Task`,
start the process, confirm it, and send the task yourself, since you know you never
did. Don't do this when an earlier start was confirmed: the task may have been taken.

If that start isn't confirmed either, the session may be one that can't be started again
under its id. Whether Claude Code resumes a conversation with no message in it is unproven
as well. End the process, prepare another instance with the same request, register a new
session id there and start that session. Keep the task yourself for this, since niwa
stores it nowhere, and never start the first session again. A new id for the same
instance is refused with `instance-in-use`. The first instance stays until its hold is
ended.

If the process exits before the call returns, cancel the call's context and show the
exit code and what the process printed, since no hook may be at fault; then compose
again, because the cancelled call was that launch's one answer.

A program that stops between starting a session and confirming it can't confirm it
later, since the call takes only a launch composed in the same process. End that
session's process and compose again.

A nil doesn't show that each guard works, or that the hooks stay on for the rest of
the session.

### Starting a session again

`ComposeResume` returns the launch that continues a registered session. It needs
nothing the first three calls returned, so it works after your program was
restarted. Keep the instance's path and the session's id for it:

```go
l, err := niwa.ComposeResume(ctx, niwa.ResumeOptions{
	InstancePath: path,
	SessionID:    sessionID,
	Env:          env,
	Shell:        "/bin/zsh",
	NiwaPath:     "/usr/local/bin/niwa",
})
```

The model, the name, the settings and niwa's own variables are the ones the
session was started with, whatever the machine and the workspace say by now. The
rest of the variables are the ones in `Env` this time. `Dir` is the folder the
conversation is in, which can be a worktree of the instance. `FirstMessage` is
empty. [Confirm this start](#confirming-a-start) like the first one.

End the session's earlier process first. niwa doesn't check yet whether the
session is open somewhere else.

A program that an update can move passes `NiwaPath` every time. When there's no
niwa on the `PATH`, the hooks of the instance and its worktrees then run the one
named last. With no `NiwaPath` they keep the one they have, and when that one is
gone the call succeeds with a warning.

`NotStarted` is for a session that was registered and never got to a conversation.
With it the launch is a first start again, under the same id, and `Task` is its
first message, since niwa keeps no copy of the task. When you're wrong about it,
the call refuses:

| You say | In fact | The reason | What to do |
|---------|---------|------------|------------|
| `NotStarted` | there is a conversation | `session-started` | call again without `NotStarted` and `Task` |
| nothing | there is none | `transcript-gone` | call again with `NotStarted`. Give the `Task` only when you know it was never taken |
| either | niwa can't tell | `state-unknown` | show the message, which says what niwa couldn't read |

`NotStarted` with no `Task` is the way back when you don't know whether the task
was taken. The call succeeds, the first message is empty and nothing is sent, so
no work is done twice. The person can then say whether to ask again.

A refused call changes nothing.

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
`PrepareInstance` and `ComposeResume` refuse with `environment-mismatch` before they
write anything, and `*niwa.VariableError` names the variable, never its value.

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

### The mode a request may name

A request that names no mode gets the one the machine's settings and then the
workspace's settle on. It may name that mode or a stricter one, in the order
`plan`, `default`, `acceptEdits`, `bypassPermissions`. A looser one is refused
with `permission-mode-too-loose`.

`auto` and `dontAsk` can't be used. On a machine set to `auto`, name `plan` or
`default`. On one set to `dontAsk`, no request is accepted. In each of these
errors, `*niwa.PermissionModeError` has the modes the request may name in
`Allowed`.

`PreparedInstance` and `Launch` both have the mode in `PermissionMode`, and in
`PermissionModeFrom` what set it: `request`, `machine` or `workspace`. Both fields
are empty when nothing set a mode, which is no error: Claude Code then uses its own
default. `PermissionModeFrom` is a trial name and may change.

A resume uses the stricter of the mode the session had and the one the machine and
the workspace settle on now, and `PermissionModeFrom` says which it was:

- `recorded` when the session's own is stricter, or the two are equal.
- `machine` or `workspace` when the current one is stricter. niwa then records it,
  so the session keeps it.
- Empty when nothing sets a mode now and the session had a looser one than
  `default`. It gets `default`.
- Empty whenever `PermissionMode` is.

A machine set to `auto` or `dontAsk` by now changes nothing, and a warning says so.

### Why a call refused

Every error of these six calls is a `*niwa.Error`. Have a default case: a later release can add a
word.

| Reason | Call | When |
|--------|------|------|
| `niwa-path-missing` | prepare | no `NiwaPath` |
| `niwa-path-invalid` | prepare, resume | `NiwaPath` isn't an absolute path to a program that runs, has a character a hook can't carry, or can be replaced by any user |
| `not-workspace-root` | prepare | the folder holds no niwa configuration |
| `folder-missing` | prepare | the folder isn't there |
| `mid-refresh` | prepare | the workspace's configuration is being refreshed |
| `config-unreadable` | prepare | the workspace's configuration can't be read |
| `config-syntax` | prepare | it doesn't parse |
| `config-invalid` | prepare | it says something niwa refuses, or is past niwa's limits on size and nesting |
| `global-config-unreadable` | prepare | the machine's configuration can't be read |
| `global-config-invalid` | prepare | it doesn't parse, says something niwa refuses, or is past the same limits |
| `disk-floor` | prepare | too little room. `*niwa.LowDiskError` has both amounts |
| `claude-not-found` | prepare, resume | no Claude Code on the `PATH` in `Env` |
| `environment-mismatch` | prepare, resume | a variable isn't the same as the process's. `*niwa.VariableError` names it |
| `github-api-url-invalid` | prepare | `NIWA_GITHUB_API_URL` is set, but isn't an address niwa sends a GitHub token to ([Another GitHub server](workspace-config-sources.md#github-api-url)) |
| `inside-agent-session` | prepare, resume, end hold | the program runs in an agent's session |
| `caller-unplaced` | prepare, resume, end hold | niwa can't tell whether it does |
| `permission-mode-unsupported` | prepare | the launch would use `auto` or `dontAsk` |
| `permission-mode-too-loose` | prepare | the request names a looser mode than it may |
| `authority-unsupported` | prepare | the request asks for a level or grants. No program can have either yet |
| `request-invalid` | prepare, resume, end hold | something else in the options, which the message names |
| `session-id-invalid` | register, resume, end hold | the id isn't a lowercase UUID |
| `holder-name-invalid` | register | `Holder.Program` or `Holder.CopyID` has a character or a length niwa doesn't take |
| `session-id-in-use` | register | another instance, holder, session or conversation has the id |
| `instance-in-use` | register | another session is registered for the instance |
| `state-unknown` | register, resume, end hold | niwa can't tell whether a conversation has the id. From register also: it can't read the instance's own state, or one of its records of the session id. From end hold: it can't tell who holds the session, or whether a process of it runs, also because the context ended while niwa listed them |
| `session-running` | end hold | a process works in the instance, or Claude Code records one as the session's. End it first |
| `instance-locked` | register, resume, end hold | another niwa command holds the instance's lock, a registration or a removal among them |
| `instance-gone` | register, compose, resume, end hold | the folder isn't there, isn't the one that was prepared, or is only part of it: its state file is missing, or says the instance is half made or half removed. End hold gives it only when the folder isn't there |
| `session-not-registered` | compose, resume, end hold | no registration of the session for this folder was finished. On a compose or a resume also: its hold was ended. From end hold also: another holder has it |
| `session-started` | resume | `NotStarted` was set, and the session has a conversation |
| `transcript-gone` | resume | `NotStarted` wasn't set, and the session has no conversation |
| `transcript-dir-gone` | resume | the folder the conversation is in is gone. Put it back |
| `hooks-missing` | resume | the folder the session starts in lacks niwa's start hook or, for one other than the instance's, the hooks the workspace declares |
| `dir-not-trusted` | resume | Claude Code doesn't trust that folder |
| `invalid-record` | resume | one of niwa's records of the session can't be read, fails a check or doesn't agree with the others |
| `hooks-not-confirmed` | confirm | a start hook of niwa's didn't run in this start. The message names which |
| `failed` | prepare, register, compose, resume, confirm, end hold | anything else, such as an ended context where no other row names it, or on a resume a configuration or an instance's state niwa can't read, or a plugin folder of niwa's that's gone. On a confirmation: a launch no compose call returned in this process, one that had its answer, or one whose session's hold was ended |

`PrepareInstance` gives every reason but `failed` before it creates anything, with
one exception: making the instance can refresh the workspace's configuration, and
when the new one changes the permission mode, a mode reason comes after. Either way
a call that fails takes back the instance it made, unless a setup script left work
in it that is nowhere else, such as a commit, or niwa can't tell. Then the folder
stays, and the error's message names it and says why. The next removal pass after the
wait judges it like any instance that was never registered. The message also names a
folder or a link niwa couldn't remove.

`global-config-invalid` is about the machine's own configuration, which is the
person's file, so a program doesn't change it. Show the person the message, and call
`PrepareInstance` again once they have corrected the file. When the message names
`dispatch_model`, the machine's default model isn't written the way a model's name
is. A program that names a model in `Request.Model` gets past that one, since the
default isn't read then. The check is on the form only, letters, digits and a few
signs in at most 128 bytes: a model this niwa doesn't know goes to Claude Code as it
is, with a warning.

After a refused or failed registration the same instance can be registered again,
unless the reason is `instance-gone`. That one can't be put right: a program can't
repair the instance, so it prepares a new one with `PrepareInstance` and registers
that. An instance is gone in this sense when a removal of it has begun, even if the
removal stopped part of the way and left most of the folder. When the registration
was cut short before that removal, some of its records can outlive it: once the
folder no longer says which instance it was, niwa leaves them, and the session id
stays in use. Register the new instance under a new id then. Registering the same
session, instance and holder twice gives the same registration.

When a program niwa ran failed, such as `git`, the error is also a
`*niwa.StepError` with the step, the program and its exit status. What the
program printed is in no message. `Output()` returns the last 64 KiB of it. It
can hold the person's secrets and is untrusted text. Show it to the person with
control sequences removed, and don't log, store or send it.

### What not to log

`PrepareOptions`, `LaunchRequest`, `PreparedInstance`, `Registration`, `Launch`
and `ResumeOptions` hold the person's variables, the task or both. Printed with
`fmt`, encoded as JSON or logged with `log/slog`, they leave both out. Four things get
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

When the person is done with a session, end its process, then the hold:

```go
err := niwa.EndHold(ctx, niwa.EndHoldOptions{
	InstancePath: path,
	SessionID:    sessionID,
	Holder:       niwa.Holder{Program: "example-host", CopyID: "b3f1c2"},
})
```

The holder has to be the one the session was registered with. **This is for good:** the
library doesn't start the session again, and no launch of it is confirmed any more.
`niwa resume` doesn't look at the hold, before or after. The call deletes nothing
itself. The next removal judges the folder like any other, and a file niwa didn't write
or an unpushed commit still keeps it. After an error you can call again, and a second
call after a success changes nothing. The call also works on an instance whose removal
stopped part of the way.

niwa looks for the session's process itself and refuses with `session-running` or, when it
can't tell, `state-unknown`. It finds a process that works in the instance, and one
that works elsewhere when Claude Code records it under this session's id, in the folder
your process's `CLAUDE_CONFIG_DIR` or `HOME` leads to. **It can't find a process that
left the instance and has another session's id by now,** as after a cleared conversation.
So make sure yourself that the process has ended, and start nothing for the session while
the call runs.

Without that call a registered instance stays, also when the start failed and when the
program is uninstalled. A person can then end the hold by deleting
`.niwa/dispatch-retain` in it. A marker that was there before the registration is the
person's: `EndHold` leaves it, and it goes on keeping the folder. `EndHold` also leaves
one it can't read, because its mode was changed for example, and gives no error.

An instance that was never registered is taken by the first removal pass that
runs more than 30 minutes after `PrepareInstance` returned.

| The program is killed | What it leaves | What takes it |
|-----------------------|----------------|---------------|
| while cloning | a folder with the clones it got, a half-made one included | a pass after the wait |
| late in the create | a folder with niwa's files | a pass after the wait. A person, when it holds a file niwa has no record of writing, such as one a setup script left, or one changed since niwa wrote it |
| after `PrepareInstance` returned, or failed and kept the folder | the instance | a pass after the wait |
| while registering | the instance, perhaps held, and some records | registering the same id and holder with a new instance clears the records and the hold. Otherwise a person deletes the hold: `EndHold` takes a finished registration only |
| once `RegisterSession` returned | the registered session | nothing: `ComposeResume` with `NotStarted` gives its first start again |

A pass takes nothing when it can't tell which sessions are alive. On a machine
where Claude Code never ran a background session, its jobs folder doesn't exist,
so a pass says so and keeps every instance.

`PrepareInstance` never reuses a folder. When something is already at the path it
picked, it changes nothing there and fails with an error that names the path.

### Limits of the trial

The trial's calls are for throwaway sessions in a workspace of their own.

- **A person can still bring back a session your program released.** After
  `EndHold` the library refuses to start the session, but `niwa resume` doesn't
  look at the hold yet and starts it.
- **Some niwa commands could start a second copy of a session.** `niwa resume`,
  `niwa retask`, `niwa wake run`, an armed session watcher and a change to a
  session's authority don't check yet whether a program holds the session.
- **Give the trial a workspace root of its own, where an installed niwa never
  runs.** An installed niwa runs its removal pass, and its sweep of the worktrees
  niwa's worktree hook made, before every create, dispatch and staged review in a
  workspace, and the sweep doesn't look at the hold. Make the root first, with
  the build you try. Check that no folder above it has a `.niwa/workspace.toml`,
  and that nobody runs the installed niwa there or with that workspace's name.
- **A quiet session whose instance has no hold can lose its worktree to the build
  you try, too.** Its sweep passes over an instance with a hold, so a session you
  registered is safe from it until the hold is ended. In any other instance a
  worktree niwa's worktree hook made is removed while it is unchanged, even while
  its session runs, once its record is a day old and, for a session with no Claude
  Code job entry, the transcript has been quiet for a day. The session can't be
  resumed after that. No work is lost, since a changed worktree is kept. Don't
  leave such a session quiet for 24 hours if you mean to resume it, or run no
  `niwa create`, `niwa dispatch`, staged review or `niwa reap` in that root
  meanwhile.
- **A program that runs in an agent's session is refused**, and so is one niwa
  can't place. niwa looks at the names of the process's variables, then at the
  processes above it. A test an agent runs is refused too, unless it starts your
  program detached and without the agent's variables.
- **git and setup scripts see your program's own variables**, the ones `Env`
  leaves out included, so the process must hold no credentials.
- **Hooks run the first niwa on the `PATH`**, and `NiwaPath` only when there is
  none. The first one has to be the build you try. One that doesn't know these
  hooks leaves no mark, and `ConfirmHooks` refuses the start.
- **`niwa apply` stops when it can't tell whose a prepared instance's hooks are.**
  An apply, and a worktree made later, otherwise keep the niwa you named. niwa
  reads it from the folder `.niwa-launch/hook-niwa/<instance>` under the
  workspace's root. When that folder is there and niwa can't tell whether it's this
  instance's, the apply writes no hook, names the folder and says what to do.
  `niwa worktree create` fails then and leaves a worktree without hooks, in which
  no session is resumed. A worktree Claude Code asks for isn't made.
- **`niwa apply` through a symlink is safe in a prepared instance only.** When the
  shell reached the workspace's root through a symlink, an apply in any other
  instance deletes managed files it has just written, the instance's settings file
  among them. That's niwa#1936, which is still open. What the trial has is a narrow
  guard for prepared instances, and the fix of niwa#1936 should replace it, not
  stand beside it.
- **`niwa resume` and `niwa retask` take a held session only from the workspace's
  real path.** When the shell reached the workspace's root through a symlink, they
  refuse with an error about the launch record's `hooks` key.
- **A repository with Claude Code turned off gets no hooks.** That's one with
  `enabled = false` under its `[repos.<name>.claude]`, or under the workspace's
  `[claude]`. A session that moved into such a clone or a worktree of it is refused
  with `hooks-missing`, and `niwa apply` doesn't help.
- **Some requests are refused** with `request-invalid`: any that sets `Purpose`,
  `Skill`, `Brief`, `Profile`, `Interactive`, `AcceptMessages` or `PluginDirs`.
  The workspace's default profile and the machine's
  `accept_session_messages_on_dispatch` aren't applied, and a warning says so.
- **The person's own telemetry attributes aren't carried**, whether they are in a
  variable or in Claude Code's settings file. The session has niwa's only.
- **The session holds no authority, at the strict level**, so it can't dispatch.
  Nothing tells it so at its start.
- **Another niwa command can act between two calls.** `PrepareInstance`
  holds the instance's lock while it creates the instance, and `RegisterSession`
  while it checks and writes. `ComposeLaunch` takes no lock: the hold keeps the
  instance while it writes the settings file. `ComposeResume` takes it only when it
  has a narrower permission mode to record or another niwa to give the hooks.
- **Don't hold the instance's lock around these calls.** The ones that need it take
  it themselves, and a second take is refused with `instance-locked`, even in the
  same process.
- **`RegisterSession` will change.** A later one is expected to take the instance's
  path, to return whether the session is running and to keep no holder record. Keep
  your program's call to it in one place.
- **None of the calls runs a removal pass or a worktree sweep.** Finished
  instances wait for the next niwa command that runs one.
- **Some records of a removed instance stay** under the workspace's root: the
  holder record `.niwa-launch/holders/<session id>.json`, the folder
  `.niwa-launch/hook-niwa/<instance>/`, and the marks of the last starts in
  `.niwa-launch/starts/`. A later compose in the same workspace removes marks more
  than an hour old. The rest stays until a person deletes it.

## Published formats

A definition of a file niwa writes is under `formats/`, as a JSON Schema
document for each version. `formats/index.json` lists them with the string a
file of each version holds in its `schema` member, and says whether niwa writes
that version or only reads it. Three files are published formats, each path
relative to the workspace root:

- The session mapping, `.niwa/sessions/<session id>.json`, is
  [the instance niwa recorded for a session](ephemeral-session-instances.md#the-mapping-store).
- The lineage entry, `.niwa-lineage/<dispatch id>.json`, is
  [what niwa recorded about a dispatch](dispatch-lineage.md#the-lineage-record).
- The session-state file, `.niwa-launch/session-state/<session id>.json`, is
  [what niwa records about a session after its launch](program-results.md#the-session-state-file).

These are their definitions:

| Format | Version | Definition |
|--------|---------|------------|
| `session-mapping` | 1 | `formats/session-mapping/v1.schema.json` |
| `lineage-entry` | 1 | `formats/lineage-entry/v1.schema.json` |
| `session-state` | 1 | `formats/session-state/v1.schema.json` |
| `session-state` | 2 | `formats/session-state/v2.schema.json` |

No other file niwa writes is a published format, whatever its `schema` member
says, and any other file may change at any release.

Read `schema` before anything else: a file may be of a version later than the
ones you know. A session mapping has no `schema` member, and that means
version 1. Look for the member all the same, because every later version carries
it.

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
Until a release holds `compat/consumer`, every line of `compat/breaking.txt`
counts as declared since the last release. The command needs the full history and
the release tags too, and fails without them. It builds nothing.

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

Until a release holds `compat/consumer`, the compatibility check prints
`compat-last-release: did not run: no-earlier-release`, which is declared.
Until one holds `formats/index.json`, the check of released definitions prints
`formats-frozen: did not run: no-earlier-release`, which is declared too.

Neither line is a failure: when nothing else is wrong, the command exits 0. So
until that release a renamed function passes `compatibility`, declared or not,
once `compat/consumer` builds with the new name, and an edited definition passes
`formats-frozen`. To see a refusal before then, run `release-notes`, which asks
for every line of `compat/breaking.txt`, or the tests in `compat/check` that build
an earlier release of their own, such as `TestARenameFailsUntilItIsDeclared` and
`TestAReleasedDefinitionIsFrozen`.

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
  `authority_test.go` for a session's authority.
- A new exported function fails `TestTheOutsideProgramCallsEverything` until
  `compat/consumer` calls it, and `TestCallsAtTheSameTime` and
  `TestCallerStandingBesideEveryCall` until each overlaps it with every other
  call.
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
