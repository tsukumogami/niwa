---
schema: design/v1
status: Planned
problem: |
  niwa's session watcher (`niwa observe run`) already classes a dispatched
  session as waiting on a permission prompt or a question dialog, but it
  only writes that to a record on the host, reads only sessions that carry a
  dispatch marker, and exits when the last marker goes. Nothing leaves the
  host, so a person away from it learns of a stalled session only by coming
  back. The watcher needs an outbound alert path, a way to see undispatched
  sessions through its one classifier, per-wait alert state that survives a
  restart, and a reason to keep running when no dispatched session exists.
decision: |
  The watcher sends alerts itself over ntfy: one HTTPS POST to a topic URL
  the operator chooses, kept with an optional token in a 0600 route file at
  ~/.niwa/observer/watched/alert-route that `niwa observe alert set` writes
  and that also tells the restart check to keep the watcher running. While
  that file exists, each pass adds live sessions niwa didn't dispatch,
  classes them with the existing classifier and records them as
  `watched: false`, never acting on them. After the record is written, a
  planner compares each session's class with a per-session alert store and
  sends first alerts within one pass, repeats every 15 minutes and one
  cleared message, under a 10-second budget per pass.
rationale: |
  ntfy is the only route where nobody has to create a credential before the
  first alert, and its push reaches a phone without depending on per-person
  app settings. Putting the route file in the watched directory keeps the
  restart check at one directory read, and a separate per-session alert
  store keeps restart-safe timing without putting alert bookkeeping in the
  record or undispatched sessions on the acting path. Pushover, Telegram and
  Slack each need a credential someone must create first, and a command hook
  alone would leave the requirements to documentation.
upstream: docs/prds/PRD-session-person-alert.md
decision_provenance: inline-resolved
---

# DESIGN: Session person alert

## Status

Planned

## Context and Problem Statement

The watcher lives in `internal/observe`. Each pass, every 2 minutes
(`DefaultInterval`), it reads the runner's listing (`claude agents --json
--all`), keeps only rows whose session has a dispatch marker under
`~/.niwa/observer/watched/`, and classes each from the listing, the job's
`state.json`, the transcript tail and the daemon log. It writes a session
line to its record when a row's class, reason or deciding values change.
Two of its classes mean a person has to act: "waiting on a permission
prompt" (confirmed across two passes from a pending tool call in the
transcript) and "waiting on a question dialog" (read from the listing's
state word alone). An armed host can act on dispatched sessions through
retask; that path is out of scope here and must stay as it is.

The PRD asks for four things the watcher can't do today.

First, it has to see sessions niwa didn't dispatch. The session-watcher
accuracy work removed them from the record on purpose, so this design
reverses that for hosts with an alert route: the listing row of an
undispatched session is classed by the same code path, with the transcript
path built from the row's own working directory, and its line is written
with `watched: false`. These lines never reach the acting path, never count
in `niwa observe summary`, and are written only while the listing shows a
live process for the session (PRD R1, R3, R4, R5).

Second, it has to send something off the host. niwa has no notification
code today; its only outbound HTTP is to GitHub, the vault provider and the
snapshot writer. The alert has to reach a person away from the host as a
phone push, depend on nothing inside the waiting session, and need no
credential niwa would have to create (R14, R15, R17). Delivery must never
hold a pass more than 10 seconds in total (R22), and a broken route must
change nothing but a log line per kind of fault (R18).

Third, it has to remember each open wait: its identity (session, class and,
for a readable permission prompt, the pending call's id), the time of its
first alert and whether any alert was accepted, so that a restart neither
repeats a first alert nor drops the repeat clock, and so a clear sends one
cleared message only when an alert went out (R8 to R13). None of the
session's text may be kept (R7, R13).

Fourth, it has to run when no dispatched session exists. Today the
watcher's start and exit both hinge on markers: `WatcherNeeded` and
`HasMarkers` in `lifecycle.go`, `leave()` in `watcher.go`, and the restart
check every niwa command makes. A configured route has to count as a reason
to run, while a host with no route keeps exactly today's behavior and the
restart check's cost of one directory read (R16, R20, R21, R23).

The alert's text also needs care. The label comes from the listing's launch
name or working directory; the detail is the pending call's tool and input,
or the question. That text is shaped by the session, so it is stripped of
control characters, has secret-shaped values replaced, is cut to fixed
lengths, and never reaches the record or the log (R6, R7).

## Decision Drivers

- **One classifier.** The manager's decision and PRD R3: undispatched rows go
  through the classifier dispatched rows use, with no new class.
- **The acting path stays as it is.** No change may let the watcher stop,
  wake or retask an undispatched session, and a dispatched session's
  decision lines must be identical with or without a route (R5).
- **No credential niwa creates.** A route needing a secret reads it from a
  place the operator put it, and the design names any such secret as a
  dependency (R17).
- **Reaches a phone away from the host** with nothing running in the waiting
  session (R14, R15).
- **Bounded pass time.** Sends happen under a total 10-second budget per pass,
  so a hung route can't stall classification (R22).
- **Off means today.** With no route configured, the watcher's start, exit,
  record, outbound traffic and restart-check cost are unchanged (R16, R23).
- **No session text at rest.** Neither the record, the log nor the kept wait
  state holds the command, question or label (R7, R13).
- **Package boundaries.** `internal/observe` may not import `internal/cli`,
  `workspace` or `guardrail` (its import test); anything those packages own
  reaches the watcher as a function on its `Config`, as `Unstick` and `Facts`
  do today.
- **Small surface.** One route type the guide documents, with room for a
  second without reshaping the code.

## Considered Options

### Decision 1: The default alert route, its configuration and its credential

Delegated to /decision.

The watcher has to push an alert to a phone over the internet (R14), send
it itself rather than through anything in the waiting session (R15), create
no account or credential and refuse by name when one is missing (R17), stay
off until configured (R16), fit sends in 10 seconds a pass (R22), map
failures onto four fault kinds logged once each (R18), and offer a test
send (R19). Whether a route is configured has to show in the one directory
read the restart check already makes (R23), and niwa keeps secrets in
checked 0600 files read at use time, never in environment variables or
`config.toml`.

Key assumptions:

- ntfy's iOS app delivers on mobile data well enough to pass the release
  check by hand. If it doesn't, the cheapest fix is a second route
  (Telegram or Pushover) behind the same send function.
- ntfy.sh's free 250 messages a day per IP covers a typical host (a wait
  left open all day costs about 97). Past it, sends come back refused and
  are logged once; the guide points to an ntfy.sh account or self-hosting.
- ntfy.sh isn't end-to-end encrypted and Android delivery passes through
  Firebase; this changes only the guide's wording on who can read alerts.

#### Chosen: ntfy over HTTPS, sent by the watcher, configured as one 0600 route file

The route is one HTTPS POST of plain text to `https://<server>/<topic>`,
ntfy.sh or a self-hosted ntfy server, with `Title` and `Priority` headers
and redirects refused. An optional access token goes as `Authorization:
Bearer`. The person installs the free ntfy app and subscribes to the topic.
`niwa observe alert set` reads the topic URL, and an optional token, from
standard input and writes them with the withhold setting, the priority and
the caller's certificate and proxy settings (Decision 5) to
`~/.niwa/observer/watched/alert-route`, mode 0600. The operator picks the
topic; niwa never generates it, so it creates no credential. That file is
both the route and the "route configured" signal the restart check sees.

ntfy is the only route where nobody has to create a credential before the
first alert, so the list of credentials nobody holds yet is empty. The push
comes from the service itself, which meets R14 without depending on each
person's settings. One POST maps cleanly onto the four fault kinds under a
context deadline and needs no process launch from `internal/observe`. A
leaked ntfy.sh topic URL lets its holder read alerts, so the URL is treated
as a password: it's never printed or logged, `set` warns once for any
topic with no token, and the withhold setting is the way to send nothing
the session wrote.

#### Alternatives Considered

- **Pushover**: one POST with an app token and a user key, mature apps.
  Rejected because an account, an app token, a user key and a paid app must
  all exist before the first alert, and its guidance not to resend refused
  requests conflicts with R18's retry on every pass. It's the leading
  candidate for a later second route.
- **Telegram bot**: free, no daily cap, reliable push on both phone systems.
  Rejected because a bot token and a chat id must be created first, the
  chat id is found by hand, and the token sits in the URL path.
- **Slack incoming webhook**: a narrow posting-only credential. Rejected
  because whether a phone buzzes depends on each person's Slack
  notification settings, which falls short of R14; creating the webhook may
  need a workspace admin; and alert text lands in a company archive.
- **An operator-supplied command as the only route**: works with any
  service and niwa holds no secret. Rejected because R14 and R17 would hold
  only through documentation: niwa couldn't refuse a missing credential or
  tell unreachable from refused without a script that honors a contract,
  and launching it would need process control inside `internal/observe`.
  It stays possible as a second `kind` behind the same send function.
- **The route in `~/.config/niwa/config.toml`**: where machine settings
  usually go. Rejected because the restart check would have to parse that
  file on every niwa command to see a route (R23), a hand edit would
  configure a route the check can't see, and the file isn't kept 0600.

### Decision 2: Where each wait's alert state lives and when sends happen

Resolved inline.

R13 asks the watcher to keep, across restarts, each open wait's identity
and the time of its alerts, and nothing of the session's text. R22 caps the
time sends add to a pass at 10 seconds in total.

Key assumptions:

- A pass rarely has more than a handful of alerts due; one per waiting
  session at most.

#### Chosen: one private file per session in an alert store, and a send step at the end of each pass

The alert store copies the unstick store's shape: one 0600 file per session
at `~/.niwa/observer/alert/<session id>.json`, written only by the pass. It
holds the wait's class, the pending call's id (empty for a question dialog
or an unreadable prompt), when the first alert was accepted, how many
repeats were accepted, and whether a cleared message is owed. Times and
counts only; no label, command or question. A file goes once its wait has
cleared and any cleared message owed was accepted.

The send step runs after the pass has written its record lines. It walks
the alerts due in a fixed order (cleared messages, then first alerts, then
repeats) under one context whose deadline is 10 seconds from the step's
start, and gives each send at most 5 seconds of what's left. An accepted
send updates the store before the next one. Whatever isn't sent stays due
for the next pass, two minutes later, which keeps R8's 3-minute bound when
the route works.

#### Alternatives Considered

- **One shared file for every wait**: simpler to list. Rejected because a
  torn write would lose every wait's clock at once, while per-session files
  match the existing store and its tests.
- **Re-deriving waits from the record on restart**: no new files. Rejected
  because the record can reach 64 MiB, it's compacted, and it's what the
  accuracy work scores; alert bookkeeping doesn't belong in it.
- **Sending from a background goroutine**: keeps the pass short. Rejected
  because a hung route could pile up work across passes, and "sent before
  the next pass" would stop being something a test can check.

### Decision 3: Keeping the watcher running with no dispatched session

Resolved inline.

`WatcherNeeded`, the watcher's `leave()` and the restart check every niwa
command makes all hinge on one `Readdirnames` over
`~/.niwa/observer/watched/`. With a route configured the watcher has to
start and stay running with no marker (R20, R21); with none, nothing may
change, and the check stays one directory read that opens no file (R16,
R23).

Key assumptions:

- No marker can be named `alert-route`: markers are session ids with a
  `.json` suffix.

#### Chosen: the route file sits in the watched directory and counts as a reason to run

Decision 1 puts the route file at `~/.niwa/observer/watched/alert-route`.
`HasMarkers` returns true when the directory holds a marker or that name,
in the same loop over the same read, so the restart check's cost doesn't
change and every caller (the restart check, `WatcherNeeded`, `leave()`)
agrees on the answer. The name has no `.json` suffix, so `ReadMarkers`
already passes over it and the pass never treats it as a session.
`niwa observe alert set` starts the watcher the way dispatch does after
writing a marker (`ensureWatcher`: start one if none holds the lock); a
watcher already running reads the new route at its next send, so nothing
restarts it (Decision 5). `alert remove` deletes the file, and the watcher
then exits after the first pass that finds neither a marker nor the route.

The name `alert-route` is also what the due-question-wake design
(niwa#822) relies on: its notice reader reads due notices only for
sessions `ReadMarkers` returns, so it never reads this file as a marker and
never looks up an unwatched entry. Neither the name nor the "no `.json`
suffix" rule may change without changing that reader too.

#### Alternatives Considered

- **A key in `config.toml`**: rejected for the cost reason in Decision 1.
- **A separate file beside the armed marker**: rejected because checking it
  costs a second filesystem call on every niwa command.
- **Running the watcher always**: rejected because R16 keeps a host with no
  route exactly as today.

### Decision 4: Classifying sessions niwa didn't dispatch

Resolved inline.

The manager's decision and R3 rule out a second classifier. The accuracy
work removed undispatched sessions from the record; R4 brings them back as
`watched: false` lines on hosts with a route, for live sessions only, and
R5 keeps them off the acting path.

Key assumptions:

- The runner's listing gives a background session's working directory and
  launch name (checked on one host: each row carries `cwd`, `id`, `kind`,
  `name`, `sessionId`, `startedAt` and `state`).

#### Chosen: listing rows with no marker join the pass as unwatched entries through the same classifier

When the route file is present, the pass adds one entry per listing row
that has a live process and no marker, and fills its snapshot the way it
fills a marker's: the job's `state.json` for needs and questions, the
transcript tail for a pending call. The transcript path comes from the
row's own working directory, so `runner.Row` keeps the `cwd` and `name`
fields it drops today. The classifier and its class table are unchanged.
Unwatched entries skip the removal tree read (a row with no live process
isn't added at all), never reach the decide step or the unstick store, and
their lines carry `watched: false`, which `niwa observe summary` already
leaves out. A session with any marker, including one niwa#822 keeps for a
session holding a due question, is a marker entry and is never also added
as an unwatched entry.

Every line this adds to the record is an ordinary session line that
`parseRecordLine` in `record.go` already accepts: `kind: "session"`, a
non-zero `t`, a `session` that passes `runner.BareName` (the entry is only
built from such an id), a non-empty `class` from the class table, and
`watched: false` written explicitly (the parser defaults a missing field to
true). `workspace` and `instance` are empty, as on the older unwatched lines
the parser's comment describes. The design adds no new line kind and writes
no decision line for an unwatched entry, so the decision-line rule (a
non-empty `decision`, and a bare session id unless the line is the host's
`disarmed` line) is never exercised by this feature. On the pass line,
`unchanged` lists unwatched sessions' short ids like watched ones, so a pass
can still be rebuilt, while `counts` stays a count of watched entries only,
so a host with a route reports the same figures for its dispatched sessions
as one without. The `SessionLine` comment that says every line is watched
is updated to say when a line isn't.

#### Alternatives Considered

- **A light check of the listing's state word only**: rejected because it
  is a second classifier, and it would miss permission prompts, which are
  read from the transcript.
- **Planting markers for undispatched sessions**: rejected because markers
  drive acting, retention and the start-up fill-in, which would put these
  sessions on the acting path.

### Decision 5: How a set or removed route reaches a running watcher

Delegated to /decision.

The sender needs the caller's certificate settings to trust a self-hosted
server and the caller's proxy settings to get out of a proxied network. The
watcher runs with a fixed allowlist of environment variables
(`observerEnvKeys` in `internal/cli/spawn_detached.go`), and a host with no
route must keep exactly that list (R16, R23). Go reads `SSL_CERT_FILE`,
`SSL_CERT_DIR` and the proxy variables once per process. On main nothing
stops a running watcher: the start check only starts one when none holds
the lifetime lock, `leave()` exits only when no marker is left, and no pid
is kept for a command to signal. The runner hands `claude` the watcher's
whole environment (`cmd.Env = os.Environ()` in
`internal/observe/runner/runner.go`).

Key assumptions:

- An operator whose proxy or private certificate changes runs `alert set`
  again. If not, sends fail as `unreachable`, logged once, until they do.

#### Chosen: the route file carries the transport settings, and the watcher's environment never changes

`alert set` copies the caller's `SSL_CERT_FILE` and `SSL_CERT_DIR` (as
extra trusted roots, added to the system pool rather than replacing it) and
`HTTPS_PROXY` and `NO_PROXY` (either case) into the route file beside the
URL and token. The ntfy sender builds its own `http.Transport` from those
fields at each send: `RootCAs` from the system pool plus the named roots,
`Proxy` from the stored values, never from the process environment. The
watcher's environment is today's on every host, so the runner's `claude`
processes see no new variable, and a set, changed or removed route takes
effect at the watcher's next send with no restart. `alert set` runs the
usual start check; `alert remove` deletes the file, and a watcher with no
marker leaves after its next pass.

#### Alternatives Considered

- **Widen the watcher's allowlist when a route exists and restart the
  watcher from `alert set` and `alert remove`**: rejected because it needs
  a stop path main doesn't have (a pid file, a signal, a bounded wait for the
  lock, a watcher stopped mid-pass), it can send a first alert twice when
  the restart lands before the alert store exists, and the runner would
  still have to strip the proxy variables from every `claude` it starts.
- **The watcher re-executes itself when the route file appears or goes**:
  rejected because its own environment lacks the caller's certificate and
  proxy values, so it has nothing to widen with.

## Decision Outcome

The five choices fit together around one new file and one new step. The
operator runs `niwa observe alert set` once, handing it an ntfy topic URL
on standard input. That writes `~/.niwa/observer/watched/alert-route`,
which is at once the route, its credential, its certificate and proxy
settings and the reason the watcher keeps running; the restart check sees
it in the directory read it already makes, and a running watcher reads it
at its next send. While the file is there, each pass also picks up live sessions niwa
didn't dispatch and classes them with the same code, recording them as
`watched: false`. After the record lines are written, a send step compares
each session's class with its kept alert state, works out what's due (a
first alert, a repeat, a cleared message) and posts it to ntfy under a
10-second budget. A send that fails leaves the record and the acting path
untouched; it stays due, and the log gets one line per kind of fault.

What the person gets: within 3 minutes of the record first showing a
session on a prompt or question, a push naming the session, its short id,
the host and what it waits on; another every 15 minutes while it stands;
one "cleared" push when it ends. What the person never gets: anything that
answers, approves or dismisses for them. With no route file, the watcher
starts, runs, records and exits exactly as it does today.

## Solution Architecture

### Overview

The change sits in `internal/observe`, a new leaf package
`internal/observe/ntfy` for the sender, and `internal/cli` for the commands
and wiring. The watcher's launch environment doesn't change. The pass gains
two things: unwatched entries before classification, and a send step after
the record is written. Nothing in the decide step, the acting path or the
summary changes.

### Components

- **Route file** (`~/.niwa/observer/watched/alert-route`, 0600, owned by the
  user, in the watched directory niwa creates 0700). JSON with `schema`,
  `kind` (`ntfy`), `url` (must be `https`), optional `token`,
  `withhold_text`, `priority`, and the optional transport fields
  `ca_file`, `ca_dir`, `https_proxy` and `no_proxy` copied from the
  caller's environment (Decision 5). Written by `alert set`, removed by `alert
  remove`, read at each send with the same strict checks as other private
  files (regular file, not a symlink, owned by the user, no group or other
  access, size bound).
- **`HasMarkers`** (`lifecycle.go`). Counts the route file's name as well as
  markers, in the same directory read. The name only decides whether the
  watcher runs; the file's content is trusted only after the strict read.
- **Unwatched entries** (`watcher.go`, `Pass`). When the route file is
  present, the listing is read even with no marker, and every row with a
  live process and no marker becomes an entry with `Watched: false`.
- **Listing rows** (`runner/listing.go`). `Row` keeps `Cwd` and `Name`.
- **Transcript path for unwatched entries.** Named through the existing
  `Config.Transcript` function, which cli fills with
  `sessionattach.TranscriptPath(home, cwd, session id)`: the pass hands it
  a marker value built only for this call, carrying the row's session id
  and its `cwd` as the instance path, so `observe` neither imports nor
  copies the rule. `transcriptPath`'s absolute-and-clean check still
  applies; its inside-the-instance refusal doesn't, since an unwatched
  session has no instance and one started in the home directory would
  otherwise never have its transcript read. A row
  whose `cwd` isn't an absolute, clean path, or whose session id fails
  `runner.BareName`, gets no transcript read and is classed on what
  remains; the transcript is opened without following a symlink and read
  only when owned by the user.
- **Alert store** (`alert_store.go`). One 0600 file per session under
  `~/.niwa/observer/alert/`, named by a session id that passed
  `runner.BareName`, written only by the pass; a schema string and a
  size bound on read, as the unstick store has.
- **Alert planner** (`alert.go`). A pure function from the pass's entries
  (each with its class, pending call id, and whether the listing showed a
  live process for it), whether the pass's listing was readable (the pass
  line's `Unreadable`), the kept alert state and the time, to the list of
  sends due and the state to keep. It holds R8 to R12: first alert on the first line in a
  dialog class, repeats at 15-minute steps from the first accepted alert,
  clearing on any other class but can't tell or on a readable listing
  without the session, a new identity ending the old wait with no cleared
  message, and unreadable listings changing nothing.
- **Alert text** (`alert_text.go`). Builds the title and body from the
  label, short id, host name, kind of wait and detail. The label and the
  detail alike have control characters removed and secret-shaped values
  replaced, then are cut to 64 and 200 characters with `[cut]`; the title
  keeps only printable ASCII. With `withhold_text`, title and body carry
  only the short id, host and kind, and no label. The pending call's input is read from the transcript at send
  time by the call id the classifier recorded, so the text always
  describes the call that was classed, and dropped once the text is
  built.
- **Send function** (`observe.Config.Send func(ctx, Alert) Fault`). Built by
  cli's `observe run` (`observerConfig` in `internal/cli/observe.go`, beside
  `Unstick` and `Facts`) and shared with `alert test`. It reads the route
  file, picks the sender by `kind` and returns success or one of the four
  fault kinds: `unreachable`, `refused`, `timed-out`, `credential-missing`.
- **ntfy sender** (`internal/observe/ntfy`). `net/http`
  POST with the deadline from its context, redirects refused, errors
  reduced to a fault kind before anything is logged, response body
  discarded. Its `http.Transport` is built per send from the route file's
  transport fields, never from the process environment (Decision 5).
- **Watcher environment.** Unchanged. `observerEnvKeys` in
  `internal/cli/spawn_detached.go` stays today's list on every host, and
  the runner's `cmd.Env` stays the watcher's environment, so neither the
  watcher nor the `claude` processes it starts gain a variable. Nothing
  restarts a running watcher when a route is set or removed.
- **Fault log**. The watcher's existing once-per-kind reporting
  (`reportFault` in `watcher.go`, keyed by a source and a kind), with
  `alert` as the source and the fault kind as the kind, so each kind is
  logged once per watcher lifetime.
- **Commands** (`internal/cli/observe_alert.go`). `niwa observe alert set
  --include-text|--withhold-text [--priority 1-5]` (reads the URL and an
  optional token from standard input; refuses a missing, malformed or
  non-`https` URL, and a call naming neither text flag, naming the file;
  warns once for a topic with no token, on any server; writes the file with
  the caller's certificate and proxy settings; starts a watcher if none
  runs), `alert test` (one send
  through the same function, prints `delivered` or the fault kind), `alert
  remove`.

### Key Interfaces

```go
// In internal/observe.
type Alert struct {
    Title string // label, short id, host
    Body  string // kind of wait and detail, already cleaned and cut
    Kind  string // "first", "repeat", "cleared", "test"
}

type Fault string // "" (sent), "unreachable", "refused", "timed-out", "credential-missing"

type Config struct {
    // ...existing fields...
    Send func(ctx context.Context, a Alert) Fault // nil: no route support
}
```

### Data Flow

1. The pass reads the watched directory. If it holds the route file, the
   listing is read even when no marker exists.
2. Marker entries and, with a route, unwatched entries are filled and
   classed by the existing code.
3. Session lines are written to the record as today; unwatched ones carry
   `watched: false`.
4. The planner compares each entry's class and pending call id with the
   alert store and returns the sends due.
5. The send step builds each alert's text, calls `Send` under the remaining
   budget, and on `sent` updates the store. A fault is logged once per
   kind; the send stays due.
6. The decide step and the acting path run for marker entries only, as
   today.

## Implementation Approach

The work lands as one pull request, built in this order so each step has
its tests before the next one leans on it.

### Phase 1: Route file and lifecycle

The strict route-file read, `alert set` with its flags and refusals, `alert
remove`, and `HasMarkers` counting the route file. Tests: the restart
check's existing cost test still passes with no route; with a route and no
marker the watcher starts, survives the last dispatched session and exits
after `remove`; `alert set` refuses each bad input without printing it.

### Phase 2: Listing fields and unwatched entries

Keep `cwd` and `name` on `runner.Row`. Add unwatched entries to `Pass`
behind the route file from Phase 1, with the transcript path from the
row's working directory and `watched: false` on their lines. Tests: the
same row, job state and transcript classed once as a marker entry and once
as an unwatched one give the same class; a row with no live process gets no
line; summary results are unchanged with unwatched lines present; the
decide step never sees an unwatched entry; a bad `cwd` or session id gets
no transcript read.

### Phase 3: Alert store and planner

The store and the pure planner, driven by an injected clock. Tests cover
every PRD timing case: first alert within one pass, repeats at 15, 30 and
45 minutes, clearing by class change and by a session gone from a readable
listing, no cleared message without an accepted alert, can't tell and
unreadable passes, a new pending call id, and a restart in the middle of a
wait and after a clear.

### Phase 4: Alert text, sender, send step and transport

The `Send` wiring in `observerConfig`, `alert test` through it, the
sender's transport built from the route file's certificate and proxy fields
(with a test that the watcher's launch environment is today's list with or
without a route, and one that a sender trusts a test server only through
the route file's `ca_file`), the text builder with its redaction and cut tests, the ntfy sender against
a local test server (accepting, refusing, never answering, closing the
connection), the send step's 10-second budget with 20 alerts due and a
server that never answers, the fault-log-once tests, and a test that a
forced network failure never puts the topic URL in the log or in the
output of `alert set` and `alert test`. `alert test`
reports each outcome.

### Phase 5: Guide and functional test

Extend `docs/guides/session-watcher.md`: setting up a route, choosing a long
random topic, the read leak and `--withhold-text`, the daily limit on
ntfy.sh, the fault lines and what to do about each, and that alerting
covers sessions the runner's listing shows. Add a `@critical` scenario for
`alert set`, `alert test` against a local server, and `alert remove`.

## Security Considerations

### External input

The watcher reads text a session wrote (its launch name, working directory,
the pending call's input, the question) and puts it in an alert. That text
is shaped by whatever the session was told, so it's treated as hostile:
control characters are removed so it can't forge extra header or body
lines, secret-shaped values are replaced on the whole text before it's cut,
and it's cut to 64 and 200 characters. It's sent as the request body and an
ASCII-safe `Title` header built only from the label, short id and host,
with any byte outside printable ASCII in the label replaced. It's never
written to the record, the log or the alert store, and it's never passed to
a shell: the sender makes one HTTP request with fixed headers. A session can
still choose what the person reads in an alert (a misleading command or
question); the alert names the host and short id so the person checks the
session itself before acting, and the alert itself grants nothing.

The working directory and session id from the listing are used only to
build a transcript path and a store file name. A directory that isn't an
absolute, clean path, or an id that fails `runner.BareName`, is refused;
the transcript is opened without following a symlink, read only when owned
by the user, and goes through the bounded reader the watcher already uses.
The label is cleaned and redacted like the detail before it reaches the
title, and the title keeps only printable ASCII.

### Permissions

The watcher gains outbound HTTPS to one URL the operator chose, and only
while the route file exists; with no route it makes no request (R16).
`alert set` refuses a URL that isn't `https`, so the topic and token never
cross the network in the clear. A private or loopback host is allowed,
since a self-hosted server is often on the local network and the operator,
not a session, chose it. The sender uses the proxy `alert set` copied into
the route file; through a proxy the request is a TLS tunnel, so the proxy
sees the ntfy host name but not the topic path, the token or the text. The
watcher's own environment doesn't change, so the sessions the runner starts
see no new variable. A proxy URL holding a password is kept like the token:
in the 0600 route file, never printed. The watcher keeps running with no dispatched session on a host with a route, with the
permissions it has today. It never stops, wakes or retasks a session niwa
didn't dispatch: unwatched entries never reach the decide step, and that is
covered by a test. Two new private stores live under `~/.niwa/observer/`,
the route file and the alert store, both 0600 and written only by niwa.
Their content is read with the strict checks niwa already applies to
private files (regular file, no symlink, owned by the user, no group or
other access, size bound), so another local user can't plant a route.

### The route credential

The ntfy topic URL is a bearer secret: on ntfy.sh anyone holding it can
read the alerts as well as send to it. It and the optional token are read
from standard input, never from a flag (which would show in the process
list) or an environment variable, and stored only in the 0600 route file.
No command prints them, and every send error is reduced to its fault kind
before logging, so a URL inside a Go error can't reach the log; a test
forces a network failure and checks the log. Redirects are refused, so a
server can't bounce the token elsewhere. `alert set` warns once when the
topic has no token, on any server, and the guide asks for a long random
topic. Someone holding a leaked topic can also post forged alerts to it.
An alert only ever asks the person to look at a session; it carries no
link and no action, and the person acts in the session itself, where a
forged alert finds nothing waiting. niwa creates no account and no credential; the default route needs
none that nobody holds.

### Data leaving the host

Each alert carries the session's label, the first 8 characters of its id,
the host's name and, unless withheld, the command or question cut to 200
characters after redaction. That reaches the ntfy server's operator, on
Android it passes through Google's push service, and ntfy.sh doesn't
encrypt it end to end. Redaction catches common shapes (`TOKEN=`,
`--password`, `Authorization:`, long unbroken runs) but not every secret,
so a command can still carry something sensitive in another shape.
`--withhold-text` sends only the short id, the host and the kind of wait,
and a self-hosted server keeps alerts off a third party. `alert set`
won't pick for the operator: it refuses unless `--include-text` or
`--withhold-text` is named, so sending session text to a third party is
always a choice someone made, and the guide sets out what each sends.

Volume is bounded by the waits themselves: one first alert, then one
repeat each 15 minutes per waiting session, and one cleared message. On
ntfy.sh's free plan a host with many sessions waiting all day can reach
the daily limit; further sends come back refused and are logged once, and
the guide names the account or self-hosted way past it.

### Dependencies

No new module: the sender uses Go's standard `net/http` and TLS with the
system's certificate store. The ntfy service and its phone apps are an
external dependency the operator chooses; niwa trusts it only to carry the
alert, and a broken or hostile server can at worst drop, delay or read
alerts. It can't reach anything on the host: the response body is
discarded unread.

### Residual risk

A leaked ntfy.sh topic URL exposes alert text, and lets its holder post
forged alerts, until the operator moves to a new topic; redaction misses
secrets in unusual shapes; ntfy.sh's free limit can silence alerts on a
busy host; and the iOS app's delivery is weaker than Android's. Each is
accepted for the default because the operator chooses text or no text
explicitly, a token-protected topic or self-hosting removes the first and
third, and the release check by hand runs on both phone systems.

## Consequences

### Positive

- A person away from the host hears about a stalled session without
  depending on that session's remote connection, and nothing answers in
  their place.
- One command and a free app turn alerting on; nobody creates an account
  for the default route.
- Hosts with no route are untouched: same start, exit, record and restart
  check.
- A second route later is a new `kind` and a sender; the pass doesn't
  change.

### Negative

- The watched directory now holds one file that isn't a marker, and the
  route lives outside `config.toml`, a departure from where machine
  settings normally go.
- Undispatched sessions come back into the record on hosts with a route,
  which grows it.
- Alert text, when not withheld, passes through the ntfy service, and a
  leaked ntfy.sh topic URL lets its holder read alerts.
- ntfy.sh's free daily limit and its weaker iOS delivery can drop alerts on
  busy hosts or on iPhones.
- The route file holds a copy of the caller's certificate and proxy
  settings, so a later change to either on the host needs `alert set` run
  again before alerts follow it.

### Mitigations

- The guide explains the route file's place and why, and `alert remove` is
  the only way to undo it.
- Unwatched lines are written only on change, like watched ones, and the
  record's existing 64 MiB bound and compaction apply.
- `--withhold-text` sends nothing the session wrote; `set` warns for any
  topic with no token; the guide covers tokens and self-hosting.
- The release check is run on an iPhone as well as Android; a second route
  behind the same send function is the fallback.
- The guide says to rerun `alert set` after a proxy or certificate change,
  and `alert test` shows the fault kind if the copied settings no longer
  work. A proxy sees only the ntfy host name, not the topic path, since the
  request is HTTPS.
