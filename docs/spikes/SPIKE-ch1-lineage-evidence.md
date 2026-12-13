---
status: Complete
question: |
  Do niwa's durable records, on main after the root caller binding (#781),
  meet the four lineage evidence checks for delegated session authority: a
  two-level dispatch tree readable after reap back to the reviewer's session
  and the person it acts for; a forged parent refused or marked; the person a
  grandchild acts for readable; and every recorded parent marked observed or
  handed, with a tool that reads authority relations keeping that mark?
timebox: "1 session: a scratch-workspace walkthrough with a stub agent plus a source read"
---

# SPIKE: lineage evidence walkthrough after the root caller binding

## Status

Complete

## Question

Four checks describe what the lineage record has to let a reviewer read.
This report gives each one a verdict against niwa main at `c385bbd6`. That
commit includes #781, which binds a root caller to the key its dispatch
minted. The checks are:

1. **Tree after reap.** A reviewer starts session A from their own session,
   A dispatches B, both finish and their instances are reaped. A durable
   record still shows that B's parent is A, that A's parent is the
   reviewer's session, and that both act for the reviewer.
2. **Forged parent.** A dispatch that claims a parent session other than the
   one it came from is either refused or recorded with that parent marked
   unverified.
3. **Principal.** The same record shows the person B acts for.
4. **Source marking.** Each recorded parent says whether the dispatcher
   observed it or the caller handed it, and a tool that reads authority
   relations shows a handed parent as handed, not as observed.

Each claim below is tagged **measured** (run in the scratch workspace),
**read** (verified by reading code or docs) or **inferred**.

## Context

The lineage store (#412) is supposed to outlive every instance. The launch
record (#435) and the dispatch attributes (#348) feed it. Two changes from
the last day affect the first link of every tree. #772 holds an agent-session
caller at the workspace root to no named authority when niwa can't verify
it, and records its parent session as `stripped`. #781 then makes the caller
key the only way an agent session at the root is identified. Nobody had
walked the checks since those two landed.

## Approach

The scratch workspace was built under a private temporary directory owned by
this run. HOME, `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, `XDG_DATA_HOME`,
`XDG_CACHE_HOME` and `XDG_RUNTIME_DIR` all pointed inside it. The calling
shell's agent, niwa and koto variables were unset, and a stub `claude`
modelled on the functional suite's fake (`test/functional/dispatch_steps_test.go`)
led `PATH`. No model session ran, and nothing was written to the operator's
own Claude or niwa state. `niwa init` refuses to create a workspace inside an
existing niwa instance, so the scratch couldn't sit inside the instance this
run worked from.

The config repo and the one source repo were local bare repos. The personal
config declared `[global] principal = "reviewer@example.com"`.

Two builds were used. The release build ran the "reviewer's own agent
session" case: run from inside an agent's process tree, its ancestry walk
sees the agent, as it would for a real reviewer chatting at the root. The
`niwa_functional` build, with its ancestry stop set to the calling shell,
ran the "plain terminal" case. That stop exists only in the test build: a
release build has no variable, flag or file that ends the walk early, so this
is a way to simulate a terminal, not a way past the detection. Reaping used the same test build with
file-scheme remotes allowed for the removal check. The release build refuses
`file://` remotes there.

Dispatches, shown by session-id prefix:

| Name | Started from | Session |
|------|--------------|---------|
| A | reviewer's own agent session at the root (release build, no caller key) | `a1251d4e` |
| A2 | plain terminal at the root | `80d5e659` |
| B2 | A2, from inside A2's instance | `f9f8c0db` |
| forge1 | A2's instance, session variable naming B2 | `d3e98106` |
| forge2 | plain terminal, `--parent-from` B2's instance | `66923d26` |
| forge3 | agent shell at the root, session variable naming A2, no key | `01ed4482` |
| C2 | root, with A2's own caller key and session id | `299cd207` |
| forge4 | root, with A2's caller key but a session variable naming B2 | `8266a80e` |

All eight stub sessions were then deleted and `niwa reap` ran: "Reaped 8
orphaned ephemeral instance(s)". Afterwards A3 (plain terminal), B3 (A3 in
its instance) and C3 (A3 at the root with its key) were dispatched and left
running, so `niwa authority check` and `niwa authority show` could be read
against live instances.

## Findings

### 1. Tree after reap: holds in part

From a plain terminal, the B → A link and the principal hold. From the
reviewer's own agent session, B is never created. The link from A to the
reviewer's session fails on both routes.

**Measured: an A started from the reviewer's own agent session can't
dispatch B.** This is the clearest gap. niwa was built from main at
`c385bbd6` (`go build ./cmd/niwa`; `niwa version` prints `niwa dev`, since a
local build carries no version stamp). The reviewer's own Claude session at
the workspace root dispatched A. The shell had `CLAUDECODE` and a session
id set, carried no caller key, and ran inside an agent's process tree:

```sh
CLAUDECODE=1 CLAUDE_CODE_ENTRYPOINT=cli \
CLAUDE_CODE_SESSION_ID=11111111-1111-4111-8111-111111111111 \
  niwa dispatch "session A" --name a --detach
```

```text
niwa dispatch: warning: the calling session isn't verified, so the parent session is recorded as stripped and the dispatch holds no named authority: this runs in an agent session (CLAUDECODE is set) but no session record under the agent's record root names the calling session, so niwa can't verify which session is calling; a session niwa dispatch didn't start, such as an interactive chat at the workspace root, holds no named authority to pass on; to dispatch a worker that holds one, run niwa dispatch with --role or --grant from a terminal outside any agent session
niwa dispatch: authority level strict from dispatcher; grant none
Dispatched session a1251d4e-180e-4dc9-8f61-df5600b44363
```

A then dispatched B from inside its own instance, as A, with exit code 1:

```sh
cd <root>/ws+a-7f847b17
CLAUDECODE=1 CLAUDE_CODE_ENTRYPOINT=sdk-cli \
CLAUDE_CODE_SESSION_ID=a1251d4e-180e-4dc9-8f61-df5600b44363 \
  niwa dispatch "session B" --name b --detach
```

```text
niwa: error: the dispatching session's share leaves out dispatching (dispatch b7e4a966-74d1-4236-bd7d-33ae243a13d6, dispatch withheld: its own dispatcher's share left dispatching out), so it can't dispatch; niwa authority show reads the share back
```

A's lineage entry records its parent session as `stripped` with no id, so
the reviewer's session isn't on record and the tree never reaches a second
level.

**Measured: from a plain terminal the tree forms, but its top is empty.**
After the reap, `niwa lineage show --session f9f8c0db --json`
returns the chain B2 → A2 and stops at `root`. B2's parent session is A2,
`observed`. Its parent dispatch is A2's dispatch, `observed`. A2's own
parent session and parent dispatch are both `none`. Both entries carry
`reviewer@example.com`: A2 as `declared`/`observed`, B2 as
`inherited`/`observed`. So the record outlives the instances and the B → A
link is as strong as niwa can make it. A plain terminal has no session to
record, though, so A's parent session is `none`. Neither way of starting
puts the reviewer's session on record.

**Read.** `callerCap` in `internal/cli/dispatch_authority.go` returns a cap
with `Stripped` set for a root agent caller with no matching key. The
dispatch path then sets `CallerStripped`, and `lineage.resolveParentSession`
turns that into a `stripped` link with no id. #772 introduced this
behaviour and #781 kept it, by design: such a caller's own claim is exactly
what can't be trusted.

**Read.** `docs/guides/dispatch-lineage.md` is out of date on this point. It
still says "A person's own interactive session has no mapping, so a
first-level dispatch's parent session is `handed`", and its source table
doesn't list `stripped`. Its root-coordinator line says niwa finds the
coordinator "through the mapping for the session id the variable carries",
but since #781 the caller key picks that session and the variable is ignored
(forge4 below). `docs/guides/authority-grants.md` describes `stripped` in
its prose, but its field table still lists `parent_session_source` as
"`observed`, `handed`, `mapped`, `unverified` or `none`".

### 2. Forged parent: holds

**Measured.** None of the four forgeries was refused. Each was recorded as
not observed, or the forged claim never reached the record:

| Case | Recorded parent session | Recorded parent dispatch | Principal trust |
|------|-------------------------|--------------------------|-----------------|
| forge1: in A2's instance, variable names B2 | B2, `unverified`, `mapped_session_id` A2 | A2, `observed` | `handed` |
| forge2: `--parent-from` B2's instance, plain terminal | none | B2's dispatch, `handed` | `handed` |
| forge3: root agent shell names A2, no key | `stripped`, no id | none | `handed` |
| forge4: A2's key, variable names B2 | A2 (from the key), `handed` | A2, `mapped` | `handed` |

`niwa lineage list` prints "(not observed)" after every one of these
sources. The check's word is "unverified". niwa uses `unverified` only for
a claim that contradicts the instance's mapping and uses `handed` or
`stripped` for the others, but all of them read as not observed, which is
the point of the check. forge4 shows that #781 closed the root-variable
route: once a key is present, the session variable is ignored.

### 3. Principal: holds in part

The record names the person B acts for, with trust `observed`, once a
principal is declared. It falls short in two cases: where none is declared,
and on the root-coordinator path, where trust is never better than
`handed`.

**Measured.** Once declared, the principal appears on every entry and reads
back after the reap. B2 is `inherited`/`observed`. C2 and C3, workers a
coordinator dispatched from the root with its key, are
`inherited`/`handed`.

**Read.** The principal is opt-in, machine-wide and never derived from a
login (`dispatch-lineage.md`, "The person a dispatch acts for"). With none
declared, every entry records an empty name with trust `none`.

**Inferred.** On the workspace shape this check is aimed at, a coordinator
at the root dispatching workers by key, the person a worker acts for is
never better than `handed`. Where no principal is declared, the check reads
an empty principal.

### 4. Source marking: holds in part

**Measured.** The lineage readers keep the mark. `niwa lineage list` and
`niwa lineage show` print each link's source, followed by "(not observed)"
for anything but `observed`. `niwa authority show --json` carries
`parent_session_source` in the lineage vocabulary: B3 `observed`, C3
`handed`. Its `parent_dispatch_source` uses a different vocabulary that says
how the parent was found (`cwd`, `anchor` or `none`), so B3's `cwd` and C3's
`none` aren't trust marks.

**Measured.** `niwa authority check --json` doesn't keep the mark.
`docs/designs/DESIGN-authority-read-settlers.md` calls it "the one lookup a
gate, a coordinator and a session use", and its `parent` block has no
source member at all:

```text
B3 (observed parent): {"dispatch_id":"8214c099-...","instance":"ws+a3-1cab18b5","session_id":"a2d9ef0f-...","session_name":"a3-1cab18b5","accepts_session_messages":false}
C3 (handed parent):   {"session_id":"a2d9ef0f-..."}
```

A reader of C3's answer can't tell that its parent was handed. The shape
only differs because C3's authority record has no parent dispatch id, and
the guide gives that shape to a root dispatcher too ("The dispatcher seat"
in `authority-grants.md`). The code comment on `CheckParent`
(`internal/authority/check.go`) says the dispatch id is empty "when the
dispatcher was itself undispatched (a root session)". A3 *was* dispatched,
so a reader following that comment would wrongly take C3's dispatcher for an
undispatched root session.

**Measured and read.** These next two are related gaps the walkthrough
turned up. Neither fails the check as written, since both still show a
handed parent as handed.

For C3, the authority record and the lineage entry disagree about the same
link. The authority record says `parent_dispatch_source: none` with an empty
id, while the lineage entry says A3's dispatch, `mapped`.
`authority-grants.md` documents the authority-record side (a root dispatch
records its parent only with `--parent-from`). It doesn't say that lineage
then falls back to the caller's mapping, so the two records give different
answers with nothing to connect them.

A root dispatch whose caller niwa *did* bind by its minted key (C2, C3) is
still recorded `handed` for the session and `mapped` for the dispatch, the
same as before #781. For a caller that isn't stripped and has a valid
session id, `resolveParentSession` returns `handed` whenever the working
directory is in no instance. `gatherLineageInputs` gets the key-bound
session id with no sign that a key bound it, so the record understates
what niwa checked.

### Durability

**Measured.** All eight entries survived the reap, which removed the
instances and their session mappings. The store at `<root>/.niwa-lineage/`
and the launch store at `<root>/.niwa-launch/` were both still in place.

## Recommendation

The milestone isn't met as written. Three of its four checks hold only in
part, and none of those gaps is a regression in the store itself. Lineage
records outlive the instances, forged parents never pass as observed, and
the observed B → A link is solid. The gaps sit at the two ends of a tree:
the reviewer's session at the top, and `authority check` at the reading end.

The first gap needs a decision about what "the reviewer's session" should
mean, not only code. The proposals below separate that decision from the
mechanical fixes.

### Proposed issues

These are proposals only. None has been filed.

1. **docs(lineage): document the `stripped` parent source and correct the
   first-level case.** Failing check: tree after reap (the record's meaning).
   A fix needs `stripped` added to the source table in
   `docs/guides/dispatch-lineage.md`. The "person's own interactive session
   ... is `handed`" line has to change to say that a root agent session with
   no caller key is recorded `stripped` and holds none, so its child can't
   dispatch. The root-coordinator line has to say that the caller key, not
   the session variable, picks the coordinator. The `--parent-from` line
   should say that the parent session is `none` when the dispatching shell
   names no session. `stripped` also belongs in the `parent_session_source`
   row of the field table in `docs/guides/authority-grants.md`.

2. **feat(dispatch): give a reviewer's own root session a recordable,
   verifiable identity.** Failing check: tree after reap ("A's parent is the
   reviewer's session"). A fix needs a decision on the identity first.
   Candidates include an operator-run step that mints a caller key for a
   session niwa didn't start, or recording the declared principal as the
   root of the tree in place of a session. It then needs that identity to
   produce a non-`stripped` parent link, and enough of a share for A to
   dispatch B. The constraint that keeps #772 and #781 intact: the root
   agent session must not be able to mint or claim the identity itself. A
   mint needs confirmation from outside that session, and a declared
   principal used as the tree's root carries no share of its own. This
   touches who may hold authority at the root, so it belongs with whoever
   owns the root share and the caller binding.

3. **feat(authority): carry the parent link's source in `authority check`'s
   `parent` block.** Failing check: source marking (a tool shows a handed
   parent as handed). A fix needs one source per id in the bound answer's
   `parent`, in the lineage vocabulary (`observed`, `handed`, `mapped`,
   `unverified`, `stripped`, `none`). It must not reuse the authority
   record's `cwd`/`anchor`/`none`, which says how a parent was found, not
   whether it was observed. It also needs an updated "dispatcher seat"
   table and reference checks, a corrected `CheckParent` comment (an empty
   dispatch id doesn't mean an undispatched root session), and a rule that a
   consumer treats an absent or unknown source as not observed. Until
   proposal 5 lands, the parent dispatch id and its source both come from
   the lineage entry, never a source without its id.

4. **feat(lineage): record a key-bound root caller as its own source.**
   A related gap, not a failure of the check: the record understates what
   the dispatcher checked. A fix needs dispatch to tell `lineage.Resolve`
   that an actual caller-key match bound the caller, never the session
   variable. The links for that case then get a new value such as `keyed`,
   documented as advisory like the rest. Reusing `observed` would blur two
   different checks. `observed` means a claimed session id and directory
   matched niwa's records. A key match means someone held a bearer secret
   whose hash the dispatch recorded. As `dispatch-lineage.md` says of
   `observed`, a process running as the same user can arrange either one.
   Whether a `keyed` hop can carry principal trust `observed` is a decision
   for the same issue.

5. **fix(dispatch): make the authority record's parent dispatch agree with
   lineage for a key-bound root dispatch.** A related gap, not a failure of
   the check: two durable records give different parents for one link. A
   fix needs the root-key path to set the authority record's
   `parent_dispatch_id` from the caller's mapping, with its source. The
   other option is narrower: `authority-grants.md` already explains the
   authority-record side, so the guide would only have to add that lineage
   falls back to the mapping, and say which record a reader should trust.

6. **Declare a principal where this milestone's verdict is read.** Failing
   check: principal (an empty principal on live records). This is a
   configuration step for the owner, not a niwa change: set
   `[global] principal` on the host that runs the coordinators. Its trust
   stays `handed` on the root-coordinator path unless proposal 4 decides
   that a key-bound hop can carry `observed`.
