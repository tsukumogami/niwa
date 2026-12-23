# niwa as a Go library

A Go program that hosts agent sessions can ask niwa what it knows without
running the `niwa` command and parsing what it prints. The module's root
package, `github.com/tsukumogami/niwa`, is that library. It runs the same code
as the matching command, so the two give the same answer.

One call exists so far: `ListSessions`, the sessions listing.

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
