---
schema: brief/v1
status: Draft
problem: |
  A program making a niwa workspace runs `niwa init` and `niwa create`, sees
  progress only as stderr text, and gets one unversioned object at the end.
  One failed clone cancels the others and removes the instance, so the program
  can't say which repository failed or why, and has to start over.
outcome: |
  A program asks for a workspace from a name, repositories and a folder, and
  shows per-step and per-repository progress read from versioned fields. A
  repository it can't reach is named with its reason while the others clone,
  and is retried alone later. People running init and create see no change.
---

# BRIEF: niwa workspace progress

## Status

Draft

## Problem Statement

More and more of the people who use niwa won't type its commands. A desktop
front end, an editor extension, a setup script for a team: each wants to make a
workspace on someone's behalf and show that person what's happening while it
does. niwa was built for a person at a terminal, and that shows the moment a
program tries to drive it.

Making a workspace today takes two commands. `niwa init` writes a workspace
configuration in a folder, and `niwa create` provisions an instance by cloning
the repositories that configuration names. `niwa init` takes no list of
repositories at all, so a program that already knows which repositories it
wants has to write workspace configuration by hand before it can call either.
While `niwa create` works, everything it reports goes to stderr as text meant
for a person, with a spinner that only appears on a terminal. With `--json` it
prints one object, `{name, number, path}`, at the very end, with no schema name
and no version. A program can't draw a progress page from that: it can only
wait, or scrape wording that was never meant to be stable.

Failure is worse. When one repository can't be cloned, because the caller has
no access to it or because it was mistyped, niwa cancels the clones still in
flight and removes the whole instance. The reason reaches the program only as a
line of stderr text. The program can't tell its user which repository failed
or what to do about it, and once access is sorted out, the only way forward is
to run everything again and clone every repository a second time. For a
workspace with many large repositories, one missing permission costs the whole
setup.

niwa already has a home for program-facing output: its parseable results carry
a `schema` name and version first, document their exit codes and refusal
reasons, and are checked against the guide that describes them
(`docs/guides/program-results.md`). That guide reserves a progress kind for
exactly this case, but no command prints it yet.

## User Outcome

A developer building a tool on top of niwa can hand niwa a workspace name, a
list of repositories and an empty folder, and get back a stream it can read as
it arrives. The tool shows its user a page that fills in step by step and
repository by repository, then ends on a result naming the workspace and the
folder it lives in. Every piece the tool reads is a named, versioned field, so
the tool doesn't break when niwa's wording for people changes.

When one of the repositories can't be reached, the tool's user sees which one
and a reason the tool can act on, such as "no access", while the rest of the
workspace finishes cloning. The run ends with a non-zero exit so the tool
knows it isn't complete, and the workspace it did make is a real one niwa can
list, destroy and clean up. Once the user gets access, the tool retries that
one repository and nothing else is cloned again.

A person who runs `niwa init` and `niwa create` at a terminal, a script that
already parses `niwa create --json`, and niwa's own dispatch path all see
exactly what they see today.

## User Journeys

### A tool makes a workspace and shows its progress

A developer has built a desktop front end for niwa. Its user picks a folder,
types a workspace name and picks three repositories. The front end hands those
to niwa and reads progress as it comes: the configuration is written, the
workspace is registered, each repository is queued, cloning, then cloned, and
the workspace's content is installed. Its page fills in as each event arrives.
The last thing it reads is the result naming the workspace and its folder,
which it uses to open the workspace. At no point does it match any text.

### One repository can't be reached

The same user picks three repositories, but has no access to one of them. The
front end shows the two reachable repositories cloning to completion and the
third marked failed, with a reason that says the caller has no access rather
than a raw git error. niwa exits non-zero. The front end tells its user which
repository needs access and keeps the workspace it made, which `niwa list`
shows like any other.

### Retrying the one that failed

After an administrator grants access, the user clicks retry on the failed
repository. The front end asks niwa to clone that one repository into the
existing workspace, names it the same way the progress events named it, and
reads progress for that clone alone. The other two repositories aren't fetched
or touched. When it finishes, the workspace is complete.

### Nothing changes for existing callers

A person runs `niwa init` and then `niwa create` at a terminal, a CI script runs
`niwa create --json` and reads `{name, number, path}`, and niwa's dispatch path
provisions a fresh instance for a background session. Each sees the same output,
the same exit codes and the same behaviour as before, including create's
current handling of a failed clone, because none of them asked for the new
progress.

## Scope Boundary

**In scope:**

- A program-facing way to make a workspace from a name, a list of repositories
  and a folder, covering what workspace setup and instance creation do today,
  that a person could also run by hand.
- A versioned, parseable progress stream for that run: per step and per
  repository, ending in a final result or a refusal, in the form niwa's other
  parseable results already use.
- Clone failures reported per repository with a reason a program can act on,
  while the other repositories keep cloning, on that program path only.
- Keeping a partly made workspace in a state that niwa's listing, removal and
  cleanup can see and act on.
- Retrying one named repository in an existing workspace without cloning the
  others again.
- Documenting the new output alongside niwa's other parseable results.

**Out of scope:**

- Changing what workspace setup or instance creation print, or how they exit,
  for callers who don't ask for the new progress, including today's
  cancel-and-remove behaviour when a clone fails. That default protects people
  and scripts that rely on it.
- Changing what niwa's background-session provisioning runs or in what order.
  It goes through the same code, and keeps today's behaviour.
- The general case of half-provisioned instances that niwa's listing and
  cleanup can't see after a failed or interrupted create (issues #303 and
  #516). This feature keeps its own partial workspaces visible; it doesn't fix
  the others.
- The race between concurrent unnamed creates over instance numbers (#548),
  and provisioning speed and mirrors (#567, #571). They touch the same code but
  are separate problems.
- Progress for niwa's other long-running operations, such as refreshing a
  workspace or launching a background session. They can adopt the same form
  later.
- Any particular front end. The output is for any program.

## Open Questions

- What the progress shape is, its closed sets of step and outcome words, and how
  it is versioned against the kind the program-results guide already reserves.
- Whether making a workspace stays two calls for a program or becomes one, and
  where the list of repositories lives: a generated workspace configuration or
  flags on a command.
- How a retry names its repository and workspace, and whether niwa checks access
  to a repository before it starts cloning.

None of these block the brief: the PRD and design settle them.

## References

- `docs/guides/program-results.md`: the form niwa's parseable results share, and
  the reserved `niwa.create.progress/v1` kind.
