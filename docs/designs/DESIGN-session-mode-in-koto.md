---
schema: design/v1
status: Planned
problem: |
  The observer decides a dispatched session from a mode and a wait record that
  only niwa keeps, while workflows keep their questions to people, and the
  record of each agent session, in koto. niwa has no koto read for a
  session's mode, no way to tie a dialog to an open koto question, and no
  signal that such a question was answered on this host, so it stops workers
  that are waiting on purpose and never tells them an answer arrived.
decision: |
  koto keeps each session's mode as a host-local record on its anchor, with
  who set it, how and when, carried to successors and seeded once at anchor
  open from the dispatch mode. koto gains `session mode set|get` and an exact
  `decisions raised` read that ties a pending dialog call to the session's own
  person questions and says whether each was answered here. niwa reaches all
  of it through the merged workspace-answer contract, using a hidden `niwa
  answers koto` adapter named in a `final` mode table. It reads the mode
  every pass before deciding, sends `niwa mode set` to koto as a `mode-set`
  question, and adds a `questions` facts block to the two dialog answers. A
  dialog tied to an answer given here is woken through the observer's
  existing dialog act as an `answered-wake` kind, under the arm state, the
  limits, a call-id check and the prompt-owner skip.
rationale: |
  The anchor is the record already named after the runner's session id, so
  the mode needs no new key or scan, and a bare file beside the authority
  record matches where the observer runs. Reusing the workspace-answer
  contract avoids a second channel to koto and keeps its runner, budget,
  limits and failure words. The adapter keeps every niwa name out of koto.
  Tying questions inside the dialog answers, and waking through the dialog
  act, reuses the only path that already stops and resumes a standing
  session, so nothing new can wake an idle one. Scanning reads, a koto-side
  niwa client and a separate wake channel were each rejected for breaking
  the speed, independence or single-wake-path requirements.
upstream: docs/prds/PRD-session-mode-in-koto.md
---

# DESIGN: Session mode in koto

## Status

Planned

## Context and Problem Statement

niwa's observer (`internal/observe`) runs a pass every 120 seconds over the
dispatched sessions it watches. For each one it builds a facts document
(`niwa.session.facts/v1`) and feeds it to `Decide`, which walks its rows in a
fixed order: unreadable facts give can't-tell, a mode other than `auto` gives
leave, a wait record on a question dialog gives leave, then the rate limits,
then act. The mode comes from niwa's session-state record
(`.niwa-launch/session-state/<sid>.json`, a `ModeFact` with value, set-by, via
and set-at), written at dispatch and changed with `niwa mode set`. The wait
record comes from `niwa wait set`. An act stops the dialog and resumes the
session through `retaskCore`, recorded in the wake ledger.

koto keeps a different set of records. The start hook opens an anchor session
per agent session, named `anchor-<harness session id>`, with successors
`-s2`, `-s3` when the runner resumes or clears under the same id. Workflows
raise questions with `koto decisions record --kind escalate`, addressed to a
`person:`, `session:` or `anchor:` recipient, and close them with `koto
decisions answer` as answered, settled or withdrawn. Reading one session by
exact name is a path join and a stat; every variant of `koto decisions open`
scans the whole store, which took about four seconds on a host with about
9,900 sessions.

Three niwa changes already ask a workspace command about a session. The
first, the workspace-answer contract (#783), is merged on main; the other
two are drafts. The contract sends a `niwa.session.question/v1` request on stdin
to a configured command and reads one `niwa.session.answer/v1` answer, with
per-question tables under `[session.answers.*]`, a 5-second default time
limit (20 seconds at most) and a 30-second budget per pass. Its `mode`
question is asked only when `Decide` reaches act, and its `auto` answer can
never override niwa's record. The orphan decision return (#786) adds a
`question-owner` question and a `told` map in the kept unstick state. The
due-question wake (#822) reads koto's open questions from a scheduled pass,
writes notices the observer picks up, and wakes through a `due-wake` request
on the same path.

The observer isn't the only reader of the mode. The removal rule
(`internal/removal`) keeps an instance whose session's mode is interactive and
was recorded by someone, or whose mode record can't be read.
`unitSessionFacts` in `internal/cli/removal_facts.go` reads that mode from
niwa's own record (`sessionModeFact`) for the reap pass, for the cleanups that
apply the rule, and for the pass's re-read just before it removes anything. A
guard test (`TestSessionFactReadersHaveOnlyKnownCallers`) lists every caller
of a fact reader, so that destroy, reset and cleanup never start reading the
facts that keep a unit.

### Work in flight

These open niwa changes touch the same code and land before the steps that
build on them:

- **#854, the over seam and retire mark.** It adds a `niwa.retire/v1` mark
  on an instance, a `[session.over]` command the reap pass asks about each
  stopped unit, a per-unit record ledger removed on every removal, and a
  `LivenessStopped` state under which a marked unit goes to the removal rule.
  A marked unit is still judged with its sessions' facts, so the mode keep
  applies to it. This design's removal change is written against #854's code.
- **#861, the prompt-owner skip.** Every armed dialog act skips a session
  whose prompt has another owner. Both the per-pass mode read, which can turn
  a session niwa left alone into one the observer acts on, and the answered
  wake need it.
- **#786 and #822.** Their `told` map, act kinds and decision lines are kept
  unchanged and shared.
- **koto's half**, filed as tsukumogami/koto#945 (anchor mode record and
  `koto session mode set|get`), tsukumogami/koto#946 (help names no other
  tool), tsukumogami/koto#947 (seed at anchor open) and tsukumogami/koto#948
  (`koto decisions raised` and the dialog tie). Each ships in a koto release
  before the niwa phase that needs it.

The technical problem is to make koto the final word on a session's mode
without niwa reading koto's store or koto knowing niwa exists, to read it on
every pass inside the existing budget, and to let the observer tie a dialog
to an open question, notice when that question is answered on this host, and
wake the session through the one wake path, all on top of those three drafts
without changing their shapes.

What the requirements ask, in the terms this design answers:

- koto stores each agent session's mode (`attended` or `unattended`) with who
  set it (`person` or `agent`), how (`outside` or `in-session`), when, and its
  origin (`launch` or `set`); a successor record carries it forward (PRD R1 to
  R3).
- One session's mode is read without scanning other sessions, in under two
  seconds on a host with 5,000 sessions (R4, R20).
- A workspace opts in by marking its mode question final; in that workspace
  koto's answer is the mode for every decision and view, removal included;
  an instance whose session koto holds attended, or whose mode can't be read
  from koto, is never removed; niwa's current recorded mode only seeds koto;
  a final setting that can't take effect is named; and a switch through niwa
  reaches koto or fails loudly (R5 to R8).
- The mode is re-read every pass, its source, who, how and when are shown,
  and a failed read leaves the session alone without falling back (R9 to
  R11).
- A question dialog tied to an open question to a person, raised by the
  session's own record, stands; an answer by a person on this host wakes and
  tells the session through the existing wake path under the existing limits;
  an answer elsewhere wakes nothing; a question closed without an answer
  stops shielding (R12 to R15).
- niwa reads koto only by running koto commands, over the one workspace-answer
  contract widened in four named places; koto stands alone and never names
  niwa; the orphan and due-wake shapes are kept (R16 to R19, R22).
- Mode reads fit the 30-second pass budget, and skipped sessions are asked
  first next pass (R21).

## Decision Drivers

- **koto has no knowledge of niwa.** No koto command, help text, output, file
  read or environment read may name niwa. Anything niwa needs from koto must
  be a koto feature that makes sense on its own.
- **One contract.** niwa already has a way to ask a workspace command about a
  session. A second channel to koto would split configuration, budgets, time
  limits and failure handling.
- **Exact reads only.** Anything asked per session per pass must touch that
  session's own records. A store scan costs seconds at the scale hosts
  already reach.
- **Pass budget.** Every watched session gets a mode read every pass, inside 30
  seconds shared with the other workspace questions.
- **Fail safe.** A mode read that fails or times out leaves the session alone
  for that pass, and never falls back to niwa's own record. A mode read that
  fails during removal keeps the instance. A question read that fails or
  can't be tied leaves the dialog standing. The observer acts where it would
  not have acted before in two cases only: the answered wake, and a session
  whose mode koto records as unattended while niwa's own record says
  interactive. Both go through the existing arming and limits and the
  prompt-owner skip.
- **Keep the drafts' shapes.** The orphan return and due-question wake keep
  their requests, answers, notices, `told` entries and decision lines; this
  feature adds values and optional fields only.
- **No wake without an armed observer, and none for an idle session.** The
  only new wake is for a session standing on the dialog of a question just
  answered on this host.
- **Small koto surface.** koto changes should be few, in koto's own words,
  and useful to a koto user who never installs niwa.

## Considered Options

### Decision 1: Where koto keeps the mode, and how the starting value arrives

Delegated to /decision.

The observer needs one session's mode on every pass, from koto, without koto
naming niwa. The mode has to carry its value, who set it, how, when and its
origin; a successor record has to carry it with its original provenance; a
read may touch only the session's own records and must come back in under two
seconds at 5,000 sessions; and niwa's dispatch mode has to arrive as the
starting value, stamped with the time the record opened, unless a mode is
already there.

koto already has most of the pieces. The start hook runs `koto session anchor
open --harness-session <id>`, which creates `anchor-<id>`, continues it, or
opens a successor (`-sN` for a closed or migrated anchor, a new
`anchor-<new id>` after a clear or a resume under a new id), always under the
family lock and always knowing the predecessor. `KOTO_AUTHORITY` is read by
that open and kept as `koto/anchor/authority`, a bare host-local file written
by rename and read with an lstat and a bounded read that tells a missing
record from an unreadable one. A store-backed context key, by contrast, is
pushed under the cloud backend, primes the remote manifest on a plain read,
and is copied by `koto session import`. Claude Code re-applies the settings
environment on every start, a clear included, and nothing orders niwa's
SessionStart hook against koto's.

Key assumptions:

- Nothing needs to read the mode from another machine. If a reader off the
  host appears, the record moves to a store key, and the import guard below
  already covers that side.
- koto's start hook sees variables niwa puts in the settings environment, as
  it does `KOTO_DISPATCHER_ANCHOR` today. niwa sets the new variable in both
  the settings and the process environment either way.
- Copying a mode across a resume matched only by the transcript-stem fallback
  is acceptable: a wrong mode does less harm than a wrong close marker, which
  is the case koto refuses to copy.

#### Chosen: Host-local anchor record, copied at successor open, seeded inside anchor open

Each anchor keeps its mode at the reserved path `koto/anchor/mode` as a bare
host-local file, written and read exactly as the authority record is:
`{v: 1, value, by, via, at, origin}`, with `value` `attended` or
`unattended`, `by` `person` or `agent`, `via` `outside` or `in-session`, and
`origin` `launch` or `set`. Any other word, another version, or an oversized
body reads as unreadable. The path joins `dropped_on_import`.

`koto session mode set --harness-session <id> attended|unattended [--by
person|agent] [--via outside|in-session]` resolves the family's current member
and writes origin `set` and the time. Who and how default from observation (a
`KOTO_ANCHOR` naming this family gives `agent`/`in-session`, anything else
`person`/`outside`). There's no `--origin` flag, so only anchor open can write
`launch`. Any other value is refused without touching the record, and each
set appends a `mode_set` event to the anchor's log. `koto session mode get
--harness-session <id> --json` resolves the current member the same way and
reads one file. Every outcome it can name is a state word in its JSON, with
exit 0: `recorded`, `absent`, `unknown` (no family for that id), `unreadable`
and `moved`. A non-zero exit means only that koto itself failed, under
koto's existing codes, among them 4 for a read deadline. A reader never has
to tell an unknown family from a deadline by exit code.

Every successor open copies the predecessor's record unchanged, under the
family lock. This copy is new in every successor branch. Today only the
clear branch carries anything across (the observed marker), so the mode copy
sits beside that copy on a clear and is added fresh to the `-sN` and new-id
resume branches. A carried record beats the starting value. An unreadable predecessor record or a
failed copy leaves the successor absent: the open still succeeds and no seed
is applied, so a failed carry never quietly becomes the launch value.

`anchor open --record-mode` reads `KOTO_SESSION_MODE`. Only when the open ends
with no record (nothing recorded, nothing carried) does it write the value
with origin `launch`, `by` `person`, `via` `outside` and the open's own time.
An invalid value records nothing. koto's start hook passes the flag, retrying
without it for an older koto, and unsets the variable in the session's
shells, as it does `KOTO_AUTHORITY`.

This reuses a record shape koto already ships and trusts. Its reader already
separates missing from unreadable, which is the line a failed read has to
draw, and the bare file never reaches a bucket or an import, so a read is a
few exact-name probes and one file on every backend, with no scan. Copying at
open adds little, because every successor branch already holds the lock and
knows the predecessor; it's one bounded read and one renamed write per
branch. Seeding inside the same locked
open makes origin `launch` a fact about which code path wrote it, not a public
flag koto has to police. It leaves no window where a fresh auto session reads
as having no mode. Because it applies only when nothing was recorded or
carried, the re-applied settings environment can't reset a mode changed
mid-run.

#### Alternatives Considered

- **Read back through the predecessor chain, with no copy.** Each hop is a log
  scan on every pass, a predecessor removed by hand turns into a failed read,
  and every reader has to repeat the walk, all to save one copy per successor
  branch in an open that already holds the lock.
- **A store-backed context key.** As an ordinary key it's pushed under the
  cloud backend, reads prime the bucket, and import copies it. Registering it
  host-local makes a session key into a new kind of record, and a store read
  can't tell missing from unreadable in one call. Its change event and import
  guard were kept.
- **A record keyed by harness id outside the anchor.** It has no precedent and
  sits outside retention, so it needs its own sweep and a delete-on-reopen
  rule. It still needs a copy for clears and new-id resumes, and the probe it
  saves is a handful of stats.
- **niwa runs `koto session mode set --origin launch` after dispatch or from
  its own hook.** Nothing orders niwa's hook against koto's, so the set can run
  before the anchor exists, and a fresh auto session would read as absent in
  between. It also puts `--origin launch` on a public command with a
  back-dated time.

### Decision 2: How niwa reads and writes the mode through koto

Delegated to /decision.

The workspace-answer contract is on main (`internal/cli/answers.go`,
`internal/cli/workspace_command.go`, `internal/observe/answers.go`,
`internal/config/session.go`). It asks `mode`, `leave-standing` and
`reason-gone` through one gate per pass, with a 30-second budget, a run
started only while its whole limit fits, and skipped sessions decided first
next pass. Each act hook gets its own gate with 20 seconds. It runs `sh -c`
from the workspace root with only `PATH`, `HOME`, `NIWA_ANSWER_CONTRACT`,
`NIWA_QUESTION`, `NIWA_SESSION_ID`, `NIWA_DISPATCH_ID` and the names a table
lists. The answer has to echo the schema, question, session id and call id.
`undecided` reads as `answer-undecided` and its reason is ignored. `mode` is
asked only after `Decide` returns act or would-act with `nobody-there`, where
`interactive` holds and `auto` carries on without overriding niwa's record.
The loader refuses an unknown key under `[session.answers]`.

The requirements this decision answers: koto never names niwa; niwa reaches
koto only by running a koto command, through this one contract, widened in
four named places; a connected workspace is one whose mode table is marked
final; there the mode is read every pass for every watched session and is
the mode for every decision and view; a failed read leaves the session alone
under its own word and never falls back; and `niwa mode set` after dispatch
reaches koto or exits non-zero.

Key assumptions:

- koto ships `mode get` and `mode set` as Decision 1 describes, with every
  outcome a state word and a non-zero exit only for koto's own failures.
- koto resolves the family from `--harness-session` alone, so the directory
  it runs in doesn't matter to the read. The gate starts the adapter in the
  workspace root, as it starts every answer command, and the adapter starts
  koto with the user's home directory as its working directory. No koto
  project file in an instance can then change the backend or store a read
  goes to.
- A session not on a dialog is sent the existing request with an empty
  `dialog`, and the answer echoes the empty call id. The guide documents this
  as the mode question's form for a session with no dialog.

#### Chosen: A niwa adapter subcommand behind the contract, with `final` on the mode table and a `mode-set` question

A hidden subcommand, `niwa answers koto`, reads a contract request on stdin,
runs koto, and prints a contract answer. A connected workspace names it as
the command of its mode table and marks the table final. The adapter treats
the request's `question` as authoritative and refuses when `NIWA_QUESTION`
disagrees. It validates `session_id`, builds koto's argv as a slice with `--`
before positionals, and refuses ids that start with `-`. It requires an
absolute koto path whose owner and mode it checks, probes `koto version
--json` and fails closed per question: a mode question below the release that
ships the mode commands, and a dialog question below the release that ships
`decisions raised`, each answer `undecided` and read as `answer-undecided`.
It passes koto only `PATH`, `HOME` and the koto store and backend variables
the workspace's `env` names, and runs koto from the user's home directory
rather than the instance. Like `niwa observe run`, it skips the
root pre-run hook, so it never starts a watcher or prints a notice that
`answer-failed` would then quote.

The contract widens in the four places the PRD allows:

1. The mode answer gains optional `source`, `set_by`, `via`, `set_at` and
   `origin`, plus one reserved reason value: under a final table, `undecided`
   with reason exactly `no-record` reads as the new word `mode-no-record`
   (decision leave). Every other `undecided` stays `answer-undecided`.
2. `[session.answers.mode]` gains `final`, accepted only on the mode table and
   refused without a `command`.
3. A new `mode-set` question goes to the mode table's command when `final` is
   set. Its request carries an empty dialog and a `mode_set` object (`mode`,
   `set_by`, `via`). It's answered `recorded` (with the stored record in the
   optional fields), `refused` or `undecided`. `refused` with reason
   `no-record` means koto has no agent session record for that id at all
   (`mode set` reported the state word `unknown`). Setting a mode needs no
   earlier mode.
4. The answer about a dialog's questions belongs to Decision 3.

In a final workspace the pass reads the mode for every watched, live session
after `PassBegin` and before the decide loop, in the order that puts skipped
sessions first. An OK snapshot replaces `Facts.Mode` before `Decide`, so
koto's `auto` overrides niwa's `interactive`. When the snapshot's value
differs from niwa's own record, the pass copies it there with source koto, so
niwa's record always holds the last value koto gave. A failed snapshot writes
a decision line under its own word, counts no attempt, and moves on. A
session the budget runs out before is not decided at all that pass, and is
first in the next pass's order; niwa's own record is never used in place of
a read that didn't run. The gate's
own late `mode` ask is skipped, since the snapshot already answered it. The act
hooks keep asking `mode` through their own act gates and read it with final
semantics. A session koto answers `unattended` while niwa's record said
interactive is one the observer may now act on, so the pass applies #861's
prompt-owner skip before any act it starts on koto's mode. Where #861 hasn't
landed, the step that adds the mode read carries the skip itself.

**Seeding from niwa's current record.** `KOTO_SESSION_MODE` is set from niwa's
current recorded mode for the session, not from the dispatch flag alone. On a
fresh dispatch the two are the same. On resume and retask it is whatever a
person or agent last switched the session to through niwa. A session
dispatched before its workspace was connected has no koto mode. The first
pass that reads `absent` for it, and finds a readable record in niwa's store,
sends one `mode-set` with that record's value, who and how. A record set by
dispatch goes as who `person`, how `outside`, as the launch seed would. It then
uses koto's recorded answer, which carries origin `set` and the time of the
copy. A failed copy is a failed read for that pass. This is the only place
niwa's record flows into koto, and only into an empty slot, so koto still has
the final say. Only the observer's pass copies. Removal and `niwa sessions` write
nothing to koto.

**Removal.** In a final workspace the removal rule takes each session's mode
from koto too. `unitSessionFacts` asks `mode` through a gate of its own, built
per removal pass with the act budget (20 seconds), and maps the answer onto
`removal.SessionMode`:

- `attended` (answer `interactive`) becomes value `interactive`, set by koto's
  `by`, with koto's time. It keeps the unit and is shown due for review after
  14 days, as today.
- `unattended` (answer `auto`) adds no mode keep.
- `absent` (`mode-no-record`) means koto holds nothing yet: a session from
  before the workspace was connected, which the observer hasn't copied. Here,
  and only here, removal reads niwa's own record, and only to keep. An
  interactive mode recorded by someone keeps the unit, and an unreadable one
  keeps it as unreadable. Anything else adds no mode keep. This never lets a
  unit go that niwa's record alone would keep, and it can't override a value
  koto holds. Liveness, the wait record, activity and the dispatch-retain
  marker still keep as before.
- Any failure (a non-zero exit, a timeout, an unreadable or `undecided`
  answer, a moved family, or a budget the read didn't fit) becomes
  `Unreadable`, which keeps the unit with "its mode record can't be read".

The pass's re-read just before removing (`rereadFacts`) goes through the same
path, so a mode set to `attended` between the rule's read and the removal
stops it. Under #854, a stopped unit carrying a valid retire mark reaches the
rule with `LivenessStopped` and its sessions' facts. A unit the over seam
marks gets no exemption: an instance whose session koto holds `attended`, or
whose mode read fails, is never removed, through the over seam, a retire mark
or a deleted session alike. The new reader joins `factReaders`, and each use
gets its `factReaderUses` entry, so destroy, reset and cleanup still can't
reach it.

**A final setting that can't take effect.** The gate reads answers only for
roots in the workspace registry, so an unregistered root's `final` would be
dropped without a word. Dispatch reads the workspace's configuration anyway,
so it records `answers_final: true` in the session's marker when the mode
table is final. It also warns with `answers-unregistered` when the root isn't
registered. A pass that finds a marker saying final, whose root the gate won't
read, leaves the session alone with the reason word `answers-unregistered`
and never decides it on niwa's own record. A forged marker can only make the
observer leave a session alone. A registered root's configuration always
wins over the marker.

**`niwa sessions`.** The session view reads each session's mode through one
gate per invocation, with the pass budget (30 seconds) for the list and the
act budget (20 seconds) for `niwa sessions <target>`. A session the budget
can't fit shows its mode as unavailable with the word `answer-timeout` and
detail `pass budget spent`, never niwa's own value.

`niwa mode set` in a final workspace runs the person-turn check under the
state lock as today, releases the lock, and sends `mode-set` through a one-off
gate. It bypasses the no-change shortcut, so koto decides. On `recorded` it
copies koto's record into niwa's own and prints it with source koto. If that
copy fails it still exits 0, warning and reporting `mirrored: false`, because
koto has the switch. On any refusal or failure it exits non-zero with a
`niwa.refusal/v1` word, leaves niwa's record unchanged, and names the koto
command a person can run directly.

This is the only option that keeps all the binding requirements. The
translation lives in niwa's binary, so koto never sees niwa's names, and the
merged runner, limits, budgets, skip-first list, failure words and
decision-line fields are reused unchanged. The adapter shares Go types with
the contract's own reader, so it can't drift from it.

#### Alternatives Considered

- **A built-in koto reader in niwa, with niwa calling koto for the write.** It
  isn't a configured command exchanging the contract's documents, which the
  requirements ask for, and both the orphan-return and due-wake drafts
  rejected the observer calling koto directly. Its strengths (a pinned koto, a
  version probe, a stripped environment) are folded into the adapter.
- **A koto subcommand that speaks the contract.** koto would print
  `niwa.session.*` kinds and read `NIWA_*` variables. Neutral-name variants
  break the one-contract rule or the small-koto-surface driver, and none can
  carry `niwa mode set`.
- **A shipped shell-script adapter.** It has to parse koto's JSON without
  `jq`, which would be a system dependency. Otherwise koto needs a line format
  added only for niwa. A copy versioned with the workspace config breaks on
  any change to koto's output until someone edits it.
- **Refusing `niwa mode set` in a connected workspace.** It fails the "owner
  changes the mode through niwa" story outright. Its hint survives in the
  refusal text.
- **Not copying koto's record into niwa's.** Dropping `final` later would then
  revert a person's interactive switch to the dispatch `auto`, and the
  observer could stop that session.

### Decision 3: Tying a dialog to a person question, and waking on an answer given here

Delegated to /decision.

The observer has to recognise a question dialog as belonging to an open koto
question addressed to a person and raised by the session's own anchor family.
The tie is that the dialog names the question's identity or its text equals
the question's text exactly. The observer has to leave a tied dialog standing
and, on a later pass, learn how the question ended: answered by a person on
this host, answered elsewhere, or closed without a person's answer. Only an
answer given here may wake the session, through the observer's existing wake
path.

On the koto side, a question's identity is `<raiser session UUID>/<12-digit
id>`. A dialog koto prepares for a question carries a header of `#` plus 11
hex characters of the identity's SHA-256, and its text equals the question
byte for byte. Every person answer needs `--prompt`, and writes the
host-sealed note `koto-verified-here`, which is never synced. A store-wide
history read is a scan. The bounded index read is exact on the local backend,
and under the cloud backend it falls back to a scan when the aimed index is
incomplete. On the niwa side, the merged contract's request carries the
dialog's kind, call id and first-seen time but not its text. A `go` or `gone`
drops the hold and lets the ordinary "nobody answered" act run on that same
pass.

Key assumptions:

- Agents often raise person questions from a workflow session they run, not
  from their anchor. koto records that relation as a held-by link written in
  the workflow session and naming the anchor. There's no link in the other
  direction, so listing every workflow an anchor runs would be a store scan,
  and the read doesn't walk them. When the dialog's text names a question's
  identity, `--prompt` reads that one raiser session by its exact name and
  accepts the question if the raiser holds a held-by link to a member of the
  session's anchor family. A question tied only by its header or by exact
  text must have been raised in the family itself. A workflow question whose
  dialog doesn't name its identity therefore gets no shield and no answered
  wake, and nothing wakes wrongly.
- Under the cloud backend the raiser's aimed index is complete. When it isn't,
  the koto read refuses rather than scanning, niwa records `answer-failed` (a
  leave), and the session stands with no answered wake.
- `koto-verified-here` fully answers "answered by a person on this host",
  because a person answer can't be recorded without `--prompt`.
- A question reopened between a pass's decision and the wake's stop is an
  accepted small race, bounded by the stop's call-id check and the act-time
  mode check.

#### Chosen: koto ties the pending call, the answers carry per-question facts under the holding word, and the answered wake is a new kind of the existing dialog act

koto gains one exact read, `koto decisions raised --harness-session <id>
[--prompt <harness session>/<call id>]`. It walks the whole anchor family by
exact-name probes, collecting every member, and reads through the bounded
index, refusing rather than falling back to a scan. Without `--prompt` it
lists the family's open person questions with identity, text and addressee.
With `--prompt` it reads the pending question call with the same transcript
reader koto's prompt check uses, and returns only the questions that call
ties to, in any state. The tie is a new rule, not the existing check. koto's
check before it records a person answer requires the header, the text, the
labels and the calling session to match together, and that stays exactly as
it is. The tie is looser and is used only to decide what stands: any one of
the header naming the identity, the identity in the dialog text, or text
exactly equal to the question. The call also has to come after the raise. A
question named by identity and raised outside the family is accepted only
through the exact held-by read in the assumptions above. Each returned question
carries its identity, recipient, state (open, answered, settled, withdrawn,
moot, carried, settled-on-intent), the decider's kind (person or session),
and `here` from the sealed note. koto needs no new write.

The contract's request doesn't change, since it already carries the session
and call id. The kept hold gains optional `identities`. The `leave-standing`
and `reason-gone` answers gain an optional `questions` facts block, one entry
per tied question with identity, state, decider kind and `here`. The adapter
answers with the holding word (`leave` or `standing`) whenever the session
should stand or be woken: a tied question still open, a person answer given
elsewhere, or a person answer given here. It answers `go` or `gone` only to
lift the hold, when every tied question closed without a person's answer. An
answer whose word contradicts its facts, or whose identities fail the shape
check, the 10-entry limit, or (for `reason-gone`) being a subset of the hold's,
reads as `answer-unreadable`. When facts are present niwa derives the reason
word from them and ignores the command's reason.

From the facts, the pass decides:

- **A tied question is open.** The session stands, with reason `question-open`.
- **None open, and a person answered here.** If the session hasn't been told
  about that answer, it gets the answered wake.
- **None open, none answered here, and a person answered elsewhere.** The
  session stands, with reason `answered-elsewhere`.
- **Anything else.** The hold lifts through the merged drop-and-release path,
  and the dialog is decided like any other.

The answered wake replaces the act the pass was already about to start. It is
`UnstickRequest{Kind: "answered-wake", Identities}` through `observerUnstick`,
under the `observe-unstick` authority point and every existing limit (the
10-minute dwell, attempts, the daily and hourly caps) and the arm state. On a
host that isn't armed it's a would-act line. The prompt is fixed text plus one
line per identity, carrying nothing the agent wrote. The stop checks that the
session still stands on the same call id. The kind's hooks ask `mode` only,
as the merged finish act does. Any sent result records
`told[identity]["answered-wake"]`, and identities already told are filtered
out before a wake is chosen. The in-flight record keeps the kind and
identities, so recovering a lost act never rebuilds it as a "nobody answered"
wake.

This is the only option inside the four widenings: the facts ride the two
questions the contract already asks. Sending the holding word for every
outcome that should stand or wake makes it safe against an older niwa. An
older niwa ignores the facts block, holds on `leave` or `standing`, and never
sends "nobody answered" to a session a person just answered; it only loses
the wake. Putting the tie in koto keeps the rule in one place, next to the code
that writes the dialog's header and text, and spares niwa the dialog text the
contract doesn't carry. Because the tie returns questions in any state, a
question answered during the 10-minute dwell is still tied. Taking `here` from
the sealed note uses a fact koto already records for every person answer,
which a sync can't fake.

#### Alternatives Considered

- **koto lists open person questions, niwa matches them, and the answer gets a
  synced host field.** An open-only list loses the dwell race: a question
  answered during the dwell vanishes and the dialog is acted on as "nobody
  answered". Learning how a question closed needs a history scan across the
  store, a synced host field means nothing after a pull, and the matching
  rule would be duplicated in niwa.
- **niwa matches against the pending call's input itself.** This has the same
  dwell race, unless the list includes closed questions, which grow with the
  session and press on the 64 KiB answer cap. It also puts a second and third
  copy of koto's rule in niwa, and a drifted copy stops a session a person was
  about to answer.
- **A new contract question with its own table.** It would exceed the four
  widenings. Older niwa binaries refuse an unknown `[session.answers.*]` table
  while parsing the config, so a workspace declaring one couldn't load.
- **A scheduled scan writing notices, or polling koto's wake file.** The
  due-question path defers sessions on a dialog, asks outside the contract,
  costs a scan each run and leaves gaps between runs. The wake file carries no
  content, doesn't follow successors, and can't say how a question closed.

### Decision 4: Keeping the moved pointer

Resolved inline.

Decision 1 left one choice open. When a clear or a new-id resume opens a
successor in another family, koto can leave a small pointer in the
predecessor naming the live anchor, so a set or get aimed at the old id
reports the state word `moved`. Without the pointer, a set on a stale id
lands in a family nobody reads, and a get reports a mode nobody acts on.

#### Chosen: Keep the pointer

The pointer is the fail-safe choice. A stale id becomes a failed read, which
leaves the session alone, rather than a silent write to a dead family. It
costs one small file written under the lock the open already holds.

#### Alternatives Considered

- **Drop the pointer and rely on niwa always addressing the live id.** It
  saves one write into a predecessor anchor, which no successor path does
  today, but a mismatch then fails silently.

### Decision 5: The cloud backend's incomplete index

Resolved inline.

Decision 3's exact read refuses when the bucket's aimed index for the raiser
is incomplete. One validator proposed reporting answered-here from local
holders and leaving elsewhere unknown.

#### Chosen: Refuse, and stand

A refused read is `answer-failed`, a leave: the session stands and gets no
answered wake until the read can be made. That fails toward standing, which is
the outcome a missed wake already has.

#### Alternatives Considered

- **Report answered-here from local holders.** It isn't verified against the
  cloud layout, and a wrong `here` would wake a session for an answer the host
  didn't see. It's left as a later refinement.

### Decision 6: Removal and koto's mode

Resolved inline, after review.

The removal rule keeps an instance whose session a person set to
interactive, and that rule runs in the reap pass, the cleanups that apply it,
and the re-read just before a removal. #854 adds two more ways a unit reaches
the rule: a stopped unit with a retire mark, and a unit the over command
names. If removal kept reading niwa's record while the observer reads koto's,
a session switched to attended in koto could be removed before the next
observer pass copied the switch.

#### Chosen: Removal asks koto, and every miss keeps

In a final workspace `unitSessionFacts` asks koto through a removal gate. An
attended mode keeps; any failed read keeps as unreadable; an absent mode
falls back to niwa's record for keeps only. The rule stated for #854's paths:
a unit whose session's koto mode is attended, or whose mode read is
unreadable, is never removed, whether through the over seam or a retire mark.
The new reader goes through the guarded-reader list, so destroy, reset and
cleanup stay unable to read it.

#### Alternatives Considered

- **Keep removal on niwa's record and rely on the per-pass copy.** The copy
  lags koto by up to one observer pass, and removal runs on its own schedule.
  A missed attended switch removes work, which can't be undone.
- **Treat an absent koto mode as no keep at all.** Sessions dispatched before
  the workspace was connected would lose a person's earlier `niwa mode set
  interactive` until the observer's backfill ran.

### Decision 7: Smaller review follow-ups

Resolved inline, after review.

- **The seed comes from niwa's current record**, not the dispatch flag, so a
  switch made through niwa survives resume and retask; an older session is
  backfilled once by the observer. Seeding from the flag alone was rejected
  because it silently drops a person's switch.
- **An unregistered root that declares `final` is named**, through the
  marker's `answers_final` and the `answers-unregistered` word. Silently
  deciding on niwa's record was rejected: it's the split this feature exists
  to remove.
- **koto reports outcomes as state words with exit 0**, and keeps non-zero
  exits for its own failures. A dedicated exit code for an unknown family was
  rejected because koto already uses 4 for a read deadline, and a reader
  mapping exit numbers would confuse the two.

## Decision Outcome

koto keeps each session's mode as a host-local record on its anchor, carried
to every successor and seeded once from `KOTO_SESSION_MODE` when the anchor
opens. Two new commands set and read it, and one new exact read lists a
session's own person questions and ties a pending dialog call to them. None
of it names niwa: a koto user can export the variable, set and read modes, and
list questions with no niwa installed.

niwa reaches all of that through one hidden adapter, `niwa answers koto`,
which a workspace names as the command behind its answer tables. Marking the
mode table `final` is what connects the workspace. From then on every pass
reads every watched session's mode from koto before deciding it, and koto's
answer is the mode for the decision, the act-time checks, the session view
and the removal rule. An instance whose session koto holds attended, or whose
mode koto can't answer, is never removed. `niwa mode set` sends a `mode-set` question through the same adapter, and
copies what koto recorded only after koto has it.

The same adapter answers `leave-standing` and `reason-gone` with a facts block
built from koto's tie read. A dialog tied to an open person question stands. A
question answered by a person here turns the act the pass was already
starting into an answered wake: same path, same arm state, same limits, with a
fixed message naming the question. An answer given elsewhere keeps the dialog
standing. A question closed without a person's answer lifts the shield.

The pieces fit because they share one channel and one failure rule. Every
koto read is an exact read that refuses instead of scanning, and every refusal
or timeout becomes a contract failure word that leaves the session alone. The
only new wake is the one the PRD asks for, and it is reached only through a
path that would have acted anyway.

## Solution Architecture

### Overview

The feature has a koto half and a niwa half that meet only at koto's command
line. koto gains a mode record on each anchor, two commands that set and read
it, a seed read at anchor open, and one exact read of a session's own person
questions that can tie a pending dialog call to them. niwa gains a hidden
adapter that turns contract requests into those koto commands, a `final`
setting that makes the mode answer authoritative, a mode read at the top of
every pass, a `mode-set` question behind `niwa mode set`, a facts block on the
two dialog answers, and an `answered-wake` kind of the existing dialog act.

### Components

koto (filed as koto issues; nothing here builds them):

- **`src/session/anchor.rs`**: the `koto/anchor/mode` bare file beside
  `koto/anchor/authority`, using the same writer and bounded reader; the copy
  of the record in every successor branch of anchor open; the moved pointer
  left in a predecessor when a clear or new-id resume opens a successor in
  another family; `--record-mode` reading `KOTO_SESSION_MODE`; the path added
  to `dropped_on_import`.
- **`koto session mode set` / `koto session mode get`**: new subcommands
  beside `koto session anchor`, resolving the family's current member, with
  the state words in Key Interfaces and a `mode_set` log event on each set.
- **`koto decisions raised`**: the exact family read, with the `--prompt` tie
  as a new rule beside the existing prompt check (which is unchanged), sharing
  only its transcript reader, and the one-hop held-by check for a raiser the
  dialog names.
- **The start hook script**: passes `--record-mode`, retries without it for an
  older koto, and unsets `KOTO_SESSION_MODE` in session shells.
- **Help text**: `koto session anchor correct` drops its mention of niwa, so
  that no koto help names niwa.

niwa:

- **`internal/cli/answers_koto.go`** (new): the hidden `niwa answers koto`
  subcommand. It parses a `niwa.session.question/v1` request with the
  contract's own types, checks the koto binary and version, and prints one
  `niwa.session.answer/v1`. It has three handlers. `mode` runs `koto session
  mode get` and maps the record. `mode-set` runs `koto session mode set` then
  `get`. `leave-standing` and `reason-gone` run `koto decisions raised
  --prompt=<sid>/<call id>` (for `reason-gone`, limited to the hold's
  identities) and apply the word table in Key Interfaces. It starts koto in
  the user's home directory, maps by koto's state words and never by exit
  number, and is registered without the root pre-run hook.
- **`internal/config/session.go`**: `SessionAnswerCommand.Final bool`, accepted
  on the mode table only and refused without `command`; deep copy in
  `internal/vault/resolve/deepcopy.go`.
- **`internal/cli/answers.go`**: reads the optional mode fields, the reserved
  `no-record` reason under a final table, and the `questions` facts block on
  `leave-standing` and `reason-gone`, with their validation. Under a final
  table the late `mode` ask is skipped and the act gates read `mode` with
  final semantics. A `ModeSnapshot` method runs one mode ask for the pass's
  read.
- **`internal/observe/watcher.go`**: `Config.Mode func(Marker, time.Time)
  ModeSnapshot`, called after `PassBegin` and before the decide loop for every
  watched, live session in `decideOrder`. An OK snapshot replaces
  `Facts.Mode` and, when it differs, is copied into niwa's mode record with
  source koto. A failed one writes the decision line and skips the session.
  An `absent` answer with a readable niwa record sends one `mode-set` to
  backfill koto. A marker saying final under an unregistered root leaves the
  session. The facts outcome from the answer gate picks between stand, lift
  and `answered-wake`. The prompt-owner skip runs before any act on koto's
  mode.
- **`internal/observe/decide.go`**: the reason words `mode-no-record`,
  `answers-unregistered`, `question-open` and `answered-elsewhere`, each a
  `leave` row in `decisionReasons`. `prompt-owned` comes from #861, or from
  the first step here if #861 hasn't landed.
- **`internal/observe/marker.go`**: the marker's optional `answers_final`,
  written at dispatch.
- **`internal/cli/removal_facts.go` and `removal_facts_test.go`**: in a final
  workspace, `unitSessionFacts` takes the mode from `kotoModeFact`, a new fact
  reader that asks through a removal gate and maps the answer onto
  `removal.SessionMode` (attended keeps, any failure is `Unreadable`, absent
  falls back to niwa's record for keeps only). `kotoModeFact` joins
  `factReaders`, with a `factReaderUses` entry for `unitSessionFacts`; the
  pass's take and re-read reach it through `unitSessionFactsFunc` as today.
  Written against #854's over seam and retire mark.
- **`internal/observe/unstick_store.go`**: `AnswerHold.Identities`, the
  `Told` map and `UnstickRequest.Kind`/`Identities` (shared with the
  orphan-return and due-wake changes, added by whichever lands first, with the
  same shape), and the act's kind and identities in the in-flight record.
- **`internal/observe/record.go`**: `DecisionLine` gains optional
  `mode_source`, `mode_set_by`, `mode_via`, `mode_set_at` and `questions`
  (identity and last-read outcome).
- **`internal/cli/observe_unstick.go` and `retask.go`**: the `answered-wake`
  kind, `observeAnsweredPrompt`, the stop's call-id check, and mode-only hooks
  for the kind.
- **`internal/cli/mode.go`**: in a final workspace, the `mode-set` path, the
  copy into niwa's record, `mirrored` in `--json`, and the refusal words
  `mode-refused` and `mode-no-record`.
- **`internal/cli/dispatch_env.go`, `resume.go` and `retask.go`**: in a final
  workspace, `KOTO_SESSION_MODE` (`attended` for interactive, `unattended`
  for auto) from niwa's current recorded mode, in the settings and process
  environment at dispatch, resume and retask; the `answers-unregistered`
  warning.
- **`internal/cli/session_facts.go`**: `niwa sessions` and `niwa sessions
  <target>` ask the mode through one gate per invocation in a final
  workspace (30 seconds for the list, 20 for one target) and show source,
  who, how and when, with `not-recorded` for a field koto left out and
  `answer-timeout` for a session past the budget.
  `clidoc.ModeFact` gains optional `source` and `origin`.
- **`docs/guides/session-watcher.md`, `dispatch-interactive-mode.md`,
  `program-results.md`**: the connected-workspace setup, the new words and
  fields, and what dropping `final` does.

### Key Interfaces

A connected workspace's configuration:

```toml
[session.answers.mode]
command = "/abs/path/niwa answers koto --koto /abs/path/koto"
final   = true

[session.answers.leave_standing]
command = "/abs/path/niwa answers koto --koto /abs/path/koto"

[session.answers.reason_gone]
command = "/abs/path/niwa answers koto --koto /abs/path/koto"
```

koto's commands:

```
koto session mode set --harness-session <id> attended|unattended [--by person|agent] [--via outside|in-session]
koto session mode get --harness-session <id> --json
koto decisions raised --harness-session <id> [--prompt <harness session>/<call id>] --json
koto session anchor open --harness-session <id> --record-mode   # reads KOTO_SESSION_MODE
```

`mode get` exits 0 with one of `{"state": "recorded", "value", "by", "via",
"at", "origin"}`, `{"state": "absent"}`, `{"state": "unknown"}` (no family for
the id), `{"state": "unreadable"}`, or `{"state": "moved", "anchor"}` naming
the live anchor. `mode set` answers `recorded` with the record it wrote, or
exits 2 with `{"error": "unknown-session"}` or `{"error": "moved",
"anchor"}`. A non-zero exit means only that koto itself failed, under its
existing codes, 4 for a read deadline among them. The adapter maps by word:
`unknown` and `unknown-session` give `refused` or `undecided` with reason
`no-record`, `unreadable` gives `undecided`, and `moved` gives `undecided`
with reason `moved` (`answer-undecided`, leave), so a stale id is never
followed silently. Any non-zero exit without a word is `answer-failed`.
`decisions raised`
returns `{"questions": [{"identity", "text", "recipient", "state",
"decider", "here"}]}` and refuses with a non-zero exit when its index read
would have to scan.

The mode answer in a final workspace:

```json
{"schema": "niwa.session.answer/v1", "question": "mode",
 "session_id": "4b1c...", "call_id": "",
 "answer": "interactive", "source": "koto", "set_by": "person",
 "via": "outside", "set_at": "2026-12-13T10:02:00Z", "origin": "set"}
```

The `mode-set` request and answer:

```json
{"schema": "niwa.session.question/v1", "question": "mode-set",
 "session_id": "4b1c...", "dispatch_id": "d-...", "workspace_root": "...",
 "instance": "...", "dialog": {"kind": "", "call_id": "", "first_seen": null},
 "mode_set": {"mode": "interactive", "set_by": "person", "via": "outside"}}

{"schema": "niwa.session.answer/v1", "question": "mode-set",
 "session_id": "4b1c...", "call_id": "", "answer": "recorded",
 "source": "koto", "set_by": "person", "via": "outside",
 "set_at": "2026-12-13T10:05:00Z", "origin": "set"}
```

The facts block on `leave-standing` and `reason-gone`:

```json
{"schema": "niwa.session.answer/v1", "question": "reason-gone",
 "session_id": "4b1c...", "call_id": "toolu_01...", "answer": "standing",
 "reason": "question answered here",
 "questions": [{"identity": "<raiser UUID>/000000000042",
                "state": "answered", "decider": "person", "here": true}]}
```

The word rule the adapter follows, and the check niwa applies to it:

| Tied questions | Word | niwa's outcome |
|---|---|---|
| any open | `leave` / `standing` | stand, `question-open` |
| none open, a person answered here, not yet told | `leave` / `standing` | `answered-wake` |
| none open, none here, a person answered elsewhere | `leave` / `standing` | stand, `answered-elsewhere` |
| all closed with no person answer | `go` / `gone` | lift, decided as any dialog |
| none tied | `go` | carry on as today |

A word that disagrees with the table for its facts reads `answer-unreadable`.

### Data Flow

1. **Dispatch, resume, retask.** In a final workspace niwa sets
   `KOTO_SESSION_MODE` from its current recorded mode and writes
   `answers_final` into the marker. koto's start hook opens the anchor with
   `--record-mode`, which records it with origin `launch` unless a mode was
   already recorded or carried. An unregistered root gets the
   `answers-unregistered` warning.
2. **A pass begins.** `PassBegin` resets the budget and returns the skip-first
   list. A session whose marker says final under a root the gate won't read
   is left with `answers-unregistered`. For each other watched, live session,
   in that order, the pass asks `mode`. The adapter runs `koto session mode
   get` and answers with the mapped value and its provenance. The snapshot
   replaces `Facts.Mode` for this pass only.
3. **Mode absent.** If koto holds no mode and niwa's record is readable, the
   pass sends `mode-set` with niwa's value, who and how, and uses what koto
   recorded.
4. **Mode read fails.** A non-zero exit, a timeout, a bad answer, `undecided`
   or `no-record` writes a decision line with that word. No attempt is
   counted, and the session is asked again next pass.
5. **Decide.** `Decide` runs on facts carrying koto's mode. Interactive gives
   leave. Auto on a question dialog past its dwell reaches act or would-act,
   unless the prompt has another owner, and the answer gate runs.
6. **The dialog's questions.** With no hold, the gate asks `leave-standing`.
   The adapter runs `koto decisions raised --prompt <sid>/<call id>` and
   answers with the word and facts. A tie records a hold with the identities,
   and the session stands. With a hold, later passes ask `reason-gone` with
   the hold's identities, and the facts decide the outcome per the table
   above.
7. **Answered here.** The pass queues `UnstickRequest{Kind: "answered-wake",
   Identities}` in place of the plain act, under the arm state and limits. A
   session whose prompt has another owner is skipped first, as for every
   armed dialog act (see "Prompts with another owner" below). The
   stop checks the call id, the hooks re-ask `mode`, the session is resumed
   with the fixed message naming each identity, and `told` records each
   identity. A host that isn't armed writes would-act.
8. **Answered elsewhere.** The session stands, with `answered-elsewhere`, on
   every pass until the dialog ends.
9. **Closed without an answer.** The hold drops and the release is recorded.
   The dialog is decided as any other, and no wake names the question.
10. **`niwa mode set`.** It sends `mode-set`. The adapter runs `koto session
    mode set` and reads the record back. niwa copies the record and prints it,
    or exits non-zero and leaves its record alone.
11. **Removal.** A reap pass, a cleanup that applies the rule, and the
    pass's re-read before removing each ask `mode` through the removal gate.
    Attended keeps, any failure keeps as unreadable, unattended adds no keep,
    and absent falls back to niwa's record for keeps only. Under #854 this
    holds for a stopped unit with a retire mark and for a unit the over seam
    marks.

### Prompts with another owner

A session can be dispatched with its own PermissionRequest hook, installed
through `niwa dispatch --environment`'s `plugin_dirs`. A desktop app that
holds each request on a card until a person answers it is the case in mind.
The prompt then has another owner, and an armed observer must not dismiss it
or retask into it. That rule is tracked as tsukumogami/niwa#861 for every
armed dialog act: the observer still records the session as waiting, never
acts, and writes `leave` with reason `prompt-owned`. The answered wake is an
armed dialog act, so it honours the same skip. The check runs before the wake
is chosen, and again in the stop hook with the other act-time re-checks. A
session whose prompt has another owner is never woken by this feature, even
when its question was answered here. Its line names `prompt-owned`, and the
`told` map is left untouched, so the answer is still owed if the owner is
later removed. The per-pass mode read is a new path to an act too: a session
niwa's record called interactive can read unattended from koto, and the
observer may then act on it. So the skip applies from the first step that
reads koto's mode, not only to the answered wake. If #861 hasn't landed when
that step is built, the step carries the check itself, in the shape #861
describes, and #861 later replaces it.

### Kept unchanged

This feature adds an act kind and reads, and changes no surface another tool
depends on. These stay exactly as they are:

- `niwa dispatch --environment` and its `plugin_dirs`, carried on resume and
  retask.
- `--permission-mode default`.
- `niwa retask --json --interrupt` and its refusal reasons `unknown-target`,
  `job-entry-gone`, `instance-gone`, `transcript-gone` and
  `environment-unusable`. The answered wake goes through `retaskCore` as the
  existing dialog act does, so it adds no refusal reason of its own.
- `niwa sessions --json`'s `exists`, `short_id` and `id`. The mode's source,
  who, how and when are added as new optional fields beside them.

## Implementation Approach

koto's work comes first, because niwa's adapter can't be tested end to end
without it. Each koto step is its own koto issue; the niwa steps land in niwa.

### Phase 1: koto mode record and commands

The record, its reader and writer, the successor copy, the moved pointer,
`koto session mode set|get`, the `mode_set` event, the import guard, and the
removal of niwa from `anchor correct`'s help.

Deliverables:
- koto: anchor mode record, `session mode set|get`, tests for carry, absent,
  unreadable, moved and the 5,000-session read

### Phase 2: koto seed at anchor open

`--record-mode` and `KOTO_SESSION_MODE`, and the start hook's flag, retry and
unset. This depends on Phase 1.

Deliverables:
- koto: anchor open seed, start hook change, tests for seed versus carried
  versus already set

### Phase 3: koto question read and tie

`koto decisions raised`, the shared pre-result half of the prompt check, the
`here` fact from the sealed note, and the refusal in place of a scan.

Deliverables:
- koto: `decisions raised` with and without `--prompt`, tests for each tie
  form, each closed state, here versus elsewhere, and the refusal

### Phase 4: niwa adapter, `final`, the per-pass read and the view

One change, so that no build shows a view that disagrees with what the
observer acts on. The hidden subcommand with its binary check, per-question
version probe and environment, and its `mode` handler; the `final` key; the
mode fields and the `no-record` reason in the contract reader;
`Config.Mode`, the snapshot replacing `Facts.Mode` and its copy into niwa's
record; the failure lines and `mode-no-record`; the decision-line mode
fields; the act gates' final semantics; `niwa sessions` with its budget; and
the prompt-owner skip, carried here if #861 hasn't landed. Until Phase 5,
removal still reads niwa's record, which the per-pass copy keeps within one
pass of koto's. This depends on Phase 1.

Deliverables:
- `internal/cli/answers_koto.go`, `internal/cli/answers.go`,
  `internal/config/session.go`, `internal/observe/watcher.go`,
  `internal/observe/decide.go`, `internal/observe/record.go`,
  `internal/cli/session_facts.go`, tests against a fake koto

### Phase 5: niwa removal takes the mode from koto

`kotoModeFact`, its removal gate and its mapping onto `removal.SessionMode`;
`unitSessionFacts` using it in a final workspace; the `factReaders` and
`factReaderUses` entries. Written against #854's code, after rebasing onto
it, so the over seam and the retire mark are covered by the same rule and
re-read. This depends on Phase 4.

Deliverables:
- `internal/cli/removal_facts.go`, `internal/cli/removal_facts_test.go`,
  tests against a fake koto for attended, unattended, absent, failed and
  changed-between-reads, with and without a retire mark

### Phase 6: niwa seed, backfill and the unregistered root

`KOTO_SESSION_MODE` from niwa's current record at dispatch, resume and
retask; the pass's one-time `mode-set` for a session koto holds no mode for;
the marker's `answers_final`, the `answers-unregistered` leave and the
warnings. This depends on Phases 2 and 4.

Deliverables:
- `internal/cli/dispatch_env.go`, `internal/cli/resume.go`,
  `internal/cli/retask.go`, `internal/observe/marker.go`,
  `internal/observe/watcher.go`, tests against a fake koto

### Phase 7: niwa mode switch

The `mode-set` question, the copy into niwa's record, the refusal words.
This depends on Phase 4.

Deliverables:
- `internal/cli/mode.go`, `internal/clidoc`, the program-results guide, tests
  against a fake koto

### Phase 8: niwa dialog tie and the answered wake

The adapter's `leave-standing` and `reason-gone` handlers, the facts block and
its validation, the hold's identities, the reason words `question-open` and
`answered-elsewhere`, the `questions` decision-line field, and the
`answered-wake` kind with its prompt, call-id check, prompt-owner skip,
mode-only hooks, `told` entry and in-flight fields. This depends on Phases 3
and 4. It reuses `Told` and `Kind` if the orphan-return or due-wake change
has landed, and adds them in the same shape if not.

Deliverables:
- `internal/cli/answers_koto.go`, `internal/cli/answers.go`,
  `internal/observe/*`, `internal/cli/observe_unstick.go`,
  `internal/cli/retask.go`, tests against a fake koto

### Phase 9: guides and end-to-end checks

The guide sections, and functional scenarios with a fake koto that cover the
milestone's evidence: a mode switched in koto shown after one pass; a tied
dialog left standing and woken when answered here; nothing woken when
answered elsewhere; a mode change between two passes acted on at the second;
an attended session's instance kept by a reap pass.

Deliverables:
- `docs/guides/*`, `test/functional/features/session-watcher-koto.feature`

## Security Considerations

**Who writes what.** The agent in a session runs as the same user as koto,
the observer and the adapter. Anything that user can write, the agent can
write too: koto's store, the mode file on an anchor, the host-sealed note
that marks an answer as given here, and niwa's own state. Provenance in the
mode record (`by`, `via`) is what koto was told, not something it can prove:
`--by` and `--via` can be passed by hand, and unsetting `KOTO_ANCHOR` makes a
call from inside a session look like one from outside. The design therefore
doesn't rely on who wrote a record. It limits what any record can make the
observer do, so that a forged one can at worst trigger an act the observer
already performs on auto sessions, under the same arming and limits.

**What a forged or hostile record can cause.**

- *A mode set to `unattended`*, for the agent's own session or, since
  `--harness-session` takes any id, for another one. The observer may then run
  its dialog act on that session: dismiss a standing dialog and resume the
  session with fixed text. That denies a prompt and never approves one. It
  runs only on an armed host, under the authority point and every limit, and
  never on a session whose prompt has another owner. The decision line shows
  the provenance the record claims, so a person can see an agent-set mode.
  `by` and `via` are shown only; `Decide` never reads them.
- *A mode set to `attended`* only makes the observer leave that session's
  dialogs alone, which is the state before the observer acts at all, and
  keeps its instance from removal, which errs toward keeping work.
- *A mode set to `unattended` to get an instance removed.* `unattended` adds
  no keep, but it removes none either: liveness, the wait record, activity
  and the dispatch-retain marker still keep the unit, and the pass re-reads
  every fact just before removing. A removal can't be caused by koto at all;
  a failed or slow koto read keeps the unit.
- *A forged `answers_final` in a marker.* It can only make the observer leave
  that session alone with `answers-unregistered`; a registered root's
  configuration always wins over the marker.
- *A person question raised and then withdrawn by the agent itself.* The tie
  then reads as closed without a person's answer, so the shield lifts and the
  dialog is decided as any other. That is the same act as above, on the
  agent's own session.
- *A dialog kept standing by an open question.* An agent can keep its own
  dialog standing as long as its question stays open, or by tying more than
  ten questions, which reads as `answer-unreadable` (can't-tell, no act).
  Standing is the state the session was already in. The decision line names
  `question-open` on every pass, so a person can see what's holding it.
  No maximum age is added: a time limit would turn a question waiting on a
  person into the stop this feature exists to prevent.
- *A forged `here` note.* It can trigger the answered wake into the agent's
  own session, with fixed text, under the same controls. No other session is
  affected, since the wake only names identities tied to that session's own
  dialog.

**The answered wake is a new reason to stop and resume a session.** It gets
every control the existing dialog act has, plus two of its own:

- the arm state and the `observe-unstick` authority point;
- the 10-minute dwell, the 3 attempts per dialog, 6 wakes per session per day
  and 12 acts per host per hour;
- the act-time mode re-check;
- a check in the stop hook that the session still stands on the same call id
  (its own);
- the prompt-owner skip, tracked in #861 (its own here, until #861 lands for
  every armed act). A session whose prompt has another owner (a
  PermissionRequest hook installed through its dispatch `plugin_dirs`) is
  recorded as `prompt-owned` and never woken.

The wake can't reach an idle session. It only replaces an act the pass was
already starting on a standing dialog.

**Inputs are checked twice.** The adapter validates the request's session id
and call id against their shapes, refuses ids starting with `-`, passes
option values joined to their flag (`--prompt=<value>`), puts `--` before
koto's positionals, and builds argv as a slice. It names the session to koto
only by `--harness-session`, and never runs koto in an instance directory.
koto's family walk stops at a fixed number of members and refuses past it.
niwa then checks the answer:

- the merged echo checks and the 64 KiB cap;
- each word against its facts, per the table in Key Interfaces;
- each identity against the `<UUID>/<12 digits>` shape, at most 10 per answer;
- for `reason-gone`, that every identity is one the hold already named.

Anything that fails reads `answer-unreadable`, which is can't-tell, with no
act.

**No agent-written text reaches the woken session through niwa.** An agent
writes its own question, so the wake message carries fixed text and validated
identities only, never question text, answer text or a command's reason. When
a facts block is present, niwa writes its own reason word rather than the
command's. Otherwise the merged sanitize-and-cut-to-200-bytes rule applies.

**The koto binary is pinned.** The adapter requires an absolute koto path,
refuses a binary that, or any directory above it, others can write, opens the
binary once and runs what it checked, and fails closed per question below the
koto release that ships the command. It passes koto only `PATH`, `HOME` and the
koto variables the workspace's `env` names, and runs it from the user's home
directory rather than an instance an agent can write to. Without the absolute
path, the default command `PATH` doesn't hold koto, so no lookup can pick up a
planted binary.

**Seeding.** Switching to interactive through niwa from inside a session
still needs a person's turn. `KOTO_SESSION_MODE` only supplies the starting value:
it's ignored once a mode is recorded or carried, an invalid value records
nothing, and koto unsets it in session shells, so a tool call can't use it to
reseed a successor.

**What's exposed.** Decision lines and `niwa sessions` now show who set a
mode, how and when, plus question identities and their last-read outcome.
Identities are opaque, and no question or answer text is copied into niwa's
records. The mode record stays on its host and is never pushed or imported.

**Residual risk.** Any process running as the user, the agent included, can
forge mode records, provenance and the here note, and can set another
session's mode. This feature can't close that on a host where the agent is
the user. What it does is cap the result at the observer's existing act on
an armed host, which denies a prompt and never grants one, and show the
claimed provenance on every decision line. A person who wants the observer
never to act on a session leaves the host unarmed, which is the default.
Anyone who can edit
the workspace configuration can already name any command for any question,
and the merged contract's advice still applies: keep the program outside
every instance. A race between an answer and the stop is bounded by the
call-id check; at worst the session is told about an answer it already has.

## Consequences

### Positive

- An auto worker that asks its owner through koto is no longer stopped with a
  false "nobody answered" message, and when the owner answers on the same host
  it's woken and told.
- One mode, kept where workflows already run, with who set it and when.
  Switching it through koto or through niwa gives the same answer to every
  reader.
- koto's new commands are useful on their own. A koto user can set, seed and
  read modes and list a session's questions with no niwa installed.
- No second channel to koto. Unconnected workspaces run exactly as today and
  start no koto process. Any other engine can be final by answering the same
  contract.
- Every new read is exact and refuses rather than scanning, so cost stays flat
  as the store grows.

### Negative

- Every watched session costs a koto process and a niwa adapter process every
  pass in a connected workspace, and mode reads spend the pass budget before
  the dialog questions. On a slow host, some dialog asks slip a pass.
- The mode is invisible from other hosts, and a migrated anchor arrives with no
  mode, since import drops the record.
- A question raised from a workflow session whose dialog doesn't name the
  question's identity, a question raised anywhere else outside the session's
  anchor family, or a tie that misses (a dialog naming neither identity nor
  exact text), leaves the dialog unshielded, decided as today.
- In a connected workspace every removal pass costs a koto read per session
  of each unit it considers, and a slow koto keeps instances longer. A refused read under an incomplete cloud index
  leaves it standing and unwoken.
- An agent running as the user can forge its mode's provenance or set another
  session's mode (see Security Considerations).
- An answer given on another host leaves the dialog standing until a person
  resumes the session.
- A workspace must give absolute paths to niwa and koto, or a `path`, in its
  answer tables.
- The answered wake depends on three changes that aren't all on main: the
  `told` map and act kinds (shared with the orphan-return and due-wake drafts),
  and the prompt-owner skip (#861). The removal step depends on #854.
- Dropping `final` later hands the mode back to niwa's record, which misses
  any switch made in koto after the last pass that read it.

### Mitigations

- The read cost is bounded by the 30-second budget and the skip-first list,
  and the 5-second default limit fits at least six reads even when every read
  runs to its limit. Exact reads keep each one well under that.
- The host-local mode matches where the observer runs. A reader off the host
  would move it to a store key, and the import guard is already in place.
- A failed read leaves the session or dialog standing, and a missed tie
  decides the dialog as niwa does today; neither leads to a wrong wake. Each
  case writes its own reason word, so a person reading the record can see why.
- A forged record can at worst trigger the observer's existing dismiss-and-tell
  act, only on an armed host and under its limits, and the decision line shows
  the provenance it claims.
- The `answered-elsewhere` line names the question on every pass, so the owner
  can see which session to resume.
- The guide gives a copyable configuration with both paths.
- Phase 8 reuses the shared fields if they've landed and adds them in the same
  shape if not. Phase 4 carries the prompt-owner check itself until #861
  lands. Phase 5 is written after rebasing onto #854.
- Removal reads are bounded by the reap pass and the 20-second act budget,
  and every miss keeps the unit for a later pass rather than removing it.
- Each pass copies koto's value into niwa's record whenever they differ, so
  dropping `final` leaves niwa with the last value koto gave, at most one pass
  old. The guide says so and names `niwa mode set` for a later correction.
