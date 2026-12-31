# The session watcher

`niwa dispatch` starts one session watcher per host, the observer,
`niwa observe run`. Every two minutes it reads the runner's session listing,
classifies each session niwa dispatched, and appends what it found to the
day's file under `~/.niwa/observer/record/`. The observer records dispatched
sessions only: a session without a dispatch marker, such as a person's own
interactive session or a review session `niwa watch` starts, is out of its
scope, and no line is written for it. The one exception is a host with an
alert route set, where the watcher also reads every other live session so it
can tell a person when one waits on them (see [Alerting a
person](#alerting-a-person)). A watch pass, scheduled or by hand,
writes no dispatch marker, so it never gives the watcher anything to record
(see [watch-scheduling.md](watch-scheduling.md)).
It changes nothing, with one exception:
on a host a person armed, it gets an auto session that stands on a dialog
with nobody there moving again (see [Acting on an armed
host](#acting-on-an-armed-host)). Everywhere else each line says what acting
work would have done, and nothing reads that as an instruction. `niwa observe log` prints the record
as JSON Lines, and `niwa observe summary` scores it against the accuracy
bar.

This guide lists the classes the watcher records, the sources each one is
read from, the reason words that say why a session landed where it did, and
the decision lines it writes for a session standing on a dialog.
The design behind it is `docs/designs/DESIGN-session-watcher.md`; its
Decision 2 holds the evidence for each class.

## When the watcher runs

A dispatch of a Claude session writes the session's marker to
`~/.niwa/observer/watched/` and starts the watcher if none is running. So does
a `niwa resume` of one [recorded gone](#when-a-sessions-id-changes). Most
other niwa commands make the same check before their own work: when a
marker is there and no watcher holds the lifetime lock
(`~/.niwa/locks/o-observer.lock`), the command starts one and prints one line on
standard error, `niwa: started the session watcher again`. A watcher that was
killed comes back with the next of those commands anyone runs. After killing one
with SIGKILL, run `niwa observe ensure`: while a session is watched, it starts a
watcher if none is running, and exits 1 if it can't. If it exits 0 and prints
nothing, run it again a few seconds later. A killed process can hold the lock a
moment longer, and a command that looks in that moment takes the watcher for
running and starts none. `niwa observe run`,
the watcher itself, never makes the check, and neither do `niwa sessions` in any
form, `niwa gate` and the guards a review or document session runs on its tool calls. On a host with no marker the check
is one directory read; it opens no lock, and the command prints nothing about
the watcher. Neither does a command that finds a watcher holding the lock,
unless that watcher is from an older niwa or can't read the session listing
(below). When a start fails, the command prints one line, `niwa: the session watcher
isn't running and couldn't be restarted:` and the reason, and goes on with
its own work. The start of a watcher for the session `niwa dispatch` or
`niwa resume` just launched prints nothing.

`niwa sessions` is a plain read, so it leaves the watcher as it finds it: a
missing one stays missing, and one from an older niwa keeps running. An older
niwa makes the check there too. A program that polls `niwa sessions` and wants
the watcher kept up runs `niwa observe ensure` as well. Where such a
program is all that runs niwa, a watcher that died otherwise stays down until
someone runs another niwa command, a scheduled `niwa watch` pass runs or the
[login item](#starting-at-login) does. With an [alert
route](#alerting-a-person) set, a watcher that is down sends no alerts, armed or
not, so where nothing but `niwa sessions` runs regularly, turn on the login item
or run `niwa observe ensure` regularly.

When the observer starts, once it holds the lock and before its first pass,
it fills in the sessions dispatched before it was running. It reads the
runner's listing once and every registered workspace's
`.niwa/sessions/` mappings, and writes a marker for each mapping whose
origin is dispatch, whose instance directory still exists inside its
workspace, and whose session the listing still shows (a done job with no
process left doesn't count). A session Claude Code went on with under
[another id](#when-a-sessions-id-changes) is looked for under that one too, and
gets its marker there. A session that already has a marker keeps it, under
whichever of its ids. A filled-in marker carries the dispatch id its mapping
holds, else the one in the workspace's lineage entry for the session, or
`fill-in` when neither names one. At the same time a marker an earlier niwa
wrote with `fill-in` gets the dispatch id its session's mapping holds, when
dispatch wrote that mapping and it names the marker's instance; nothing else in
the marker changes. When the listing can't be read the observer writes no new
marker and says so once on its log; a mapping that doesn't parse is skipped and
logged once by its file name; a registered workspace whose root is gone is passed over. Only the observer
fills in: the check other commands make reads the watched directory alone.

A command that starts a watcher writes the time to `~/.niwa/observer/spawned`.
For 60 seconds after that, no other command starts one while the lock is
free, so a watcher that dies before it takes the lock isn't started again by
each command that looks in the meantime. After 60 seconds the file is ignored, and the
next command that finds a marker and a free lock starts a watcher and writes
the time again. Nothing waits on the file or removes it except a watcher
that has taken the lock.

An alert route, `~/.niwa/observer/watched/alert-route`, counts as a marker
here: while one is set, the check starts a watcher with no dispatched
session, and a running watcher doesn't end.

A pass removes the marker of every session it recorded finished or gone,
unless `niwa resume` wrote it again since the pass read it, or the session
still has [a dropped wake's mark](#a-dropped-wake), or something else open,
and an instance. A session an act is still under way on keeps its marker until
the act's outcome is settled.

The session's unstick state goes right after its marker. A watcher killed
between the two leaves a state with no marker, and the next watcher removes it
when it starts, once every marker can be read and none still names the session as
its `previous_id`. A state that says its session was cut off (a `pending_wake`, a
`dropped_wake` or an `in_flight`), or that can't be read, stays. No pass reads
it any more, so look at the session yourself, if its instance is still there:
`~/.niwa/observer/watcher.log` names the session and the file, and what is owed.

After a pass that leaves no marker and no route, the watcher ends:

1. It writes `~/.niwa/observer/exiting`.
2. It reads the watched directory once more. A marker written since the pass
   keeps it running: it removes the flag, and the next pass reads that
   session.
3. Otherwise it records a final pass line, one with `"final": true` and no
   sessions, and exits, releasing the lock.

A command that finds the lock held while `exiting` is there starts a new
watcher anyway, and that watcher waits up to five seconds for the lock the
old one is releasing. That covers a dispatch whose marker lands after the
old watcher's second read. A new watcher removes `exiting` and `spawned` as
soon as it holds the lock.

### After an upgrade

A watcher keeps running the niwa it started from until it ends, which on a
host that keeps dispatching can take days. So the check also asks which niwa
the running watcher is. Each watcher writes its version, with its pid, to
`~/.niwa/observer/watcher-version` once it holds the lock, and removes it
before it lets go. For a watcher from before that file existed, the command
runs the watcher's own binary with `--version`, once, and writes the file for
it. On Linux that binary is `/proc/<pid>/exe`, which still runs after an
upgrade replaced or removed the file. On macOS it is the path the process
started from, so a watcher whose old version's directory is gone can't
answer.

A watcher whose version can't be learned that way is left running, and each
command that makes the check prints one line saying so, with the reason and the
pid to stop.

A watcher older than the installed niwa is stopped with SIGTERM and a new
one started from the installed binary, which waits for the lock the old one
lets go of. The command prints one line, `niwa: replaced the session watcher
from niwa <old> with niwa <new>`. It doesn't do that, and prints one line
naming both versions and why, when:

- the watcher is from before 0.49.0 and the host is armed
  (`~/.niwa/observer/armed`), or from before 0.53.1 and an alert route is set:
  that watcher can't act, or can't alert, and a new one would start doing so
  at once, so stopping it is left to you;
- the host is armed and the watcher wrote no version file of its own, which
  means it predates waiting for its acts (below): stopping it could cut an act
  off, so that is left to you too;
- the watcher is acting on a session (the unstick state of a session with a
  marker holds an `in_flight`, or can't be read): a later command replaces it
  once the act is done;
- the folders a new one would get aren't settled ([Which folders it works
  in](#which-folders-it-works-in));
- the old watcher couldn't be stopped or the new one started.

A watcher acts only on an armed host, and its wakes are among those acts:
the stop and the wake a dialog or a stopped session gets go through the same
unstick state and its `in_flight`. The wake pass is a separate program,
`niwa wake run`, which no watcher runs, so the wake switch
(`~/.niwa/wake/on`) has no bearing on replacing a watcher.

A watcher told to stop, whether by a replacement, SIGTERM or the end of its
last marker, starts no act it had queued and waits up to five minutes for
the one it is in the middle of. It then settles that act into the session's
state and the record as a pass would. If the act is still running after five
minutes, the watcher stops it and says so on its log and in the record, as
a line of kind `unfinished-act` naming the session, the class and how long
it waited. `niwa observe log` doesn't print that line; read it from the day's
file under `~/.niwa/observer/record/`.

An older niwa never replaces a newer watcher, nor does a development build,
and a watcher started in the last 60 seconds is left to come up. None of this
is a reason for a command to fail.

### When the runner upgrades

Each pass finds `claude` on the watcher's PATH again, with the same checks as
at start, so a watcher reads the runner the host runs now. A pass that finds
a different binary reads its version again, and says so once on its log;
`runner` and `runner_path` on each pass line name the binary that pass used.
A pass that finds none records the pass as unreadable with no binary named.

When the session listing has failed three passes in a row, the watcher
writes `~/.niwa/observer/listing-unreadable`, and each niwa command that makes
the check prints one line while it is there: `niwa: the session watcher hasn't
been able to read the session listing since <time> (<n> passes):` and the last error. The
first pass that reads a listing removes it, and so does the watcher when it
starts or ends. The log names each kind of listing failure only once, so this
line is where a long run of failed passes shows.

### Where it runs

The watcher runs with `~/.niwa/observer` as its working directory and its
standard input on `/dev/null`, whichever command started it, so it never
holds a workspace or an instance open, and `niwa reap` removes the same
units with it running as without it.

### Which folders it works in

The watcher serves your whole account and most niwa commands may start it, so it
never takes `CLAUDE_CONFIG_DIR`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME` or `TMPDIR`
from the command that does. A program that runs niwa under temporary folders
with your own `HOME` can't leave your watcher working in them. The exception is
`niwa observe run`, the watcher itself, which niwa starts for you: typed by
hand, it keeps the folders of the shell it runs in.

A watcher that starts gets, in this order:

1. the folders recorded in `~/.niwa/observer/watcher-folders`, which only a
   person's `niwa observe folders set`, `niwa observe at-login on` or `off`
   writes;
2. with no record, the folders the login item was installed with, read from
   the item niwa wrote; a folder set in a systemd drop-in for it isn't seen;
3. with neither, the defaults: `~/.claude`, `~/.config` and `~/.local/state`.

It has no `TMPDIR`, except on macOS, where it gets the system's own temporary
folder for the user. The rest of its environment, `PATH` among it, still comes
from the command that starts it.

```
niwa observe folders        # the folders the next watcher gets
niwa observe folders set    # record this shell's folders
niwa observe folders clear  # remove the record
```

If all three of your folders are the defaults, you have nothing to do. After
an upgrade the first command that replaces the watcher says once that no
folders are recorded and the defaults are used. It says so to everybody
without a record or a login item, since niwa can't tell which folders the old
watcher had.

**If you keep any of the three somewhere else, run `niwa observe folders set`
once, in a shell that has them.** Until you do, and with no login item, a niwa
command run with those folders starts no watcher, so dispatched sessions
aren't watched, and it leaves an older watcher running. Only the commands that
settle the folders start or replace one there: `niwa observe folders set` and
`niwa observe at-login on` record that shell's folders first, and `niwa observe
folders clear` goes by the defaults. A command run with none of the three set,
from cron for example, still starts or replaces the watcher, on the defaults.
`niwa dispatch`, `niwa resume` and the `niwa observe` commands say each time
that a watcher wasn't started or replaced. A dispatch or a resume of another
agent than Claude Code doesn't, since the watcher doesn't watch its session. Any
other command that makes the check says so once for the account, and once that a
new watcher is on
the defaults; the marks that it did are the
`~/.niwa/observer/watcher-folders-told-*` files. A command that runs unattended
can be the one that says it, and then you won't see it: `niwa observe folders`
shows at any time which folders the next watcher gets.

A variable that spells out a default counts as unset. `set` checks each other
folder as `at-login on` does: it has to be there and be writable by nobody
else. `set` and `clear` replace a running watcher, whose folders can't change
while it runs. They leave it running, exit 1 and say why when it is from
another niwa that isn't older, when its process or its version can't be told,
when it can't be stopped, when it is acting on a session, or when an upgrade
would leave it too. The record is
changed all the same, and the next watcher goes by it. Running the same command
again replaces the watcher once nothing stands in the way; `clear` does so with
nothing recorded too. Both refuse a caller in an agent session.

A recorded folder that is gone, or a record or login item that can't be read,
is never answered with the defaults. No watcher is started, an older one isn't
replaced, and the niwa commands that would have done either print one line that
names the fault and `niwa observe folders set`. Only commands about the watcher
itself fail for it: `niwa observe folders` and `folders clear` when the folders
that are left can't be used, `niwa observe ensure` when that leaves no watcher
running, and `niwa observe at-login on` over a record it can't read.

### Starting at login

A restart of the host ends the watcher, and it comes back with the next niwa
command that makes the check, which `niwa sessions` doesn't. On a host with a
`niwa watch schedule` that is the first scheduled pass after the restart, so
such a host already gets its watcher back. On any other host, `niwa observe at-login on` installs a login item
that does it. It is off until a person turns it on.

```
niwa observe at-login on      # install it, or replace the one there
niwa observe at-login status  # what is installed, and where its output goes
niwa observe at-login off     # remove it
```

The item runs `niwa observe ensure`, which is the check most other niwa
commands make and nothing else: with no marker, or with a current watcher
running, it does nothing. It exits 1 when the watcher couldn't be checked or
started, when it stopped an older watcher and couldn't start the new one, and
when none is running and it starts none on account of the folders ([Which
folders it works in](#which-folders-it-works-in)). An older watcher it leaves
running gets a line and exit 0. A start in the 60 seconds before it is left
alone, as for any command.

**It arms nothing.** A watcher started at login acts only on a host a person
armed, like any other (see [Turning acting on and
off](#turning-acting-on-and-off)). `on` and `off` refuse a caller in an agent
session, since what starts at login is a person's decision. They ask for no
code, and `status` is open to every caller.

There is one item per user on a host. `on` uses the first scheduler the host
has, by the same test as `niwa watch schedule install`, and refuses a host
that test refuses with the same message:

| Scheduler | What `on` installs | When it runs |
|-----------|--------------------|--------------|
| launchd | `~/Library/LaunchAgents/dev.niwa.observe.at-login.plist` | at each login to the desktop |
| systemd | `~/.config/systemd/user/niwa-observe-at-login.service`, enabled for the user's default target | at the first login, or at boot for a user with lingering on |
| cron | an `@reboot` line in a block of its own in the crontab | when the host starts, whether or not anyone logs in |

On a systemd host without lingering, a watcher the item started ends when you
log out for the last time, and the next login starts it again.

`on` finds niwa on your `PATH` and keeps `PATH`, `CLAUDE_CONFIG_DIR`,
`XDG_CONFIG_HOME`, `XDG_STATE_HOME` and `LANG` for the item, less any `PATH`
entry others can write, which it names. The folders among them are recorded as
every watcher's, not only the item's. When they aren't the ones that applied
before, a running watcher is replaced; one that can't be gets a line, and `on`
still exits 0. When a vault's client, such as
`infisical`, is only in an entry left out, a watcher the item starts can't find
it, and the secrets an answers command lists from that vault have no value:
stored values don't stand in for a missing client. Run it again after one of them
changes or niwa moves. It then runs the item once, which starts the watcher
when a session is watched and none is running. When that run fails, it
removes everything it wrote, puts back the folders that applied before, or
says that it couldn't read them, and exits 1. An item installed earlier is removed
before the new one goes in, so when the new one fails there is none. When `on`
refuses before that, as when niwa isn't on your `PATH`, the earlier one stays.

That run shows that the item's command works and, when it starts a watcher,
that the process started; `niwa observe log` shows whether the watcher is
recording. On launchd, a run that gives no exit code within 30 seconds
doesn't count as failed: the item stays, and `on` says so.

The install record is `~/.niwa/observer/at-login.json`, readable by its owner
only. A host where `on` never ran has no record and no item. Under systemd
the item's output goes to the journal; under launchd and cron it goes to
`~/.niwa/observer/at-login.log`. Each time `on` or `off` changes the crontab,
it first saves the one it read to `~/.niwa/observer/at-login-crontab.bak`,
replacing the last copy.

`off` removes the item from every scheduler it finds one on, with the record
and the log. A watcher that is running keeps running, and the recorded folders
stay (`niwa observe folders clear` removes them). Folders that only an item from
before there was a record had are recorded first, or `off` says that it can't
read them. The item and a watch
schedule don't touch each other: removing one, or destroying the workspace a
schedule belongs to, leaves the other, and `niwa watch schedule status` lists
watch schedules only.

## What a session line holds

A session line is written when a session's class, reason or deciding source
values change, and once for every watched session on the watcher's first
pass. It holds:

- `session`, `workspace` and `instance`: which dispatched session it is.
- `class`: one of the classes below.
- `state`: the koto-derived state that class lines up with. A can't tell
  line reads `unknown`.
- `reason`: the reading that decided the class, from the reason table below.
- `would`: the action acting work would have taken. The watcher never takes
  it.
- `sources`: the source values the classifier read for this session, and
  only those. A source left out wasn't needed to decide. `job_block` is the
  job state's hold on the session: `block` (a `block` object), `needs` (a
  non-empty `needs`), `state-blocked` (only a `state` or `tempo` of blocked),
  `none`, `no-entry` or `unreadable`. `ask` is whether the job state holds a
  question open (`needsAsk`), recorded for every live row. `turnEnd` is how
  the transcript's last turn ended; a live row carries it only when that was
  an error line. Beside an error, `errorKind` is the runner's own word for it
  (`server_error`, `authentication_failed`, `invalid_request`, or one the
  watcher doesn't know) and `errorAt` is the error line's own time, which is
  when the turn failed and not when a pass read it. For a usage limit,
  `limitType` says which limit it was (`five_hour`, `seven_day`) and
  `limitResets` when it resets. Both times are in UTC, and each field is left
  out when the transcript doesn't give it. `rebooted` is set when a reboot is
  what stopped the session.
- `watched`: true for a session niwa dispatched. A line written before this
  field existed reads as true. On a host with an alert route set, a session
  niwa didn't dispatch gets lines with `watched: false` and an empty
  `workspace` and `instance`; so may a record written by an older observer.
  `niwa observe log` and `niwa observe summary` read them, the summary
  counts no stop from them, and the pass line's `counts` leave them out.
- `waiting_on_person`: whether the session waits on a person at this pass.
- `previous_session`: the id the session was recorded under before, on the
  first line written under [a new one](#when-a-sessions-id-changes). While the
  move to the new id can't be finished, each pass writes such a line again. It
  says no more than the first, and no stop is counted twice for it.

## Sessions waiting on a person

Every pass that reads the listing also asks, of every dispatched session
with a live process, whether it waits on a person. It does when its job
state carries a `block` object, says it `needs` a person, or holds a
question open (`needsAsk`), whatever its row's status; when its row names a
question dialog ("input needed", "dialog open" or "goal proposal"); or when
its row's `waitingFor` is "permission prompt" and the transcript or Claude
Code's status record confirms the prompt (below). That's read from the state alone, on the
first pass that sees it; no time has to pass first. A `state` or `tempo` of
blocked with nothing else held is what the runner leaves after a refused
question, so it never says yes, and neither does an unreadable job state.

A permission prompt is checked against the session's transcript first. The observer records every live session's transcript size each pass;
a prompt whose transcript hasn't grown since the last recorded pass is
"waiting on a permission prompt" and flagged, one that grew while a tool
call is still pending is working and not flagged. The transcript can't
settle the rest: it grew with nothing pending, it couldn't be read, or the
observer has no earlier size because this is its first pass over the
session. For those, the observer reads Claude Code's per-process status
record for the row's process, `sessions/<pid>.json` under `$CLAUDE_CONFIG_DIR`
or `~/.claude`. A record that names the session and reads `status`
`waiting` with `waitingFor` "permission prompt" is "waiting on a permission
prompt" (`status-record-permission`) and flagged. The harness keeps that
reading for as long as the prompt stands, so the first pass over an open
prompt records it as waiting on a person, with no wait before it's
recorded. A record that's missing, can't be trusted, names another session
or reads anything else leaves the session can't tell, not flagged. The
observer only reads the record; it adds no permission hook of its own and
never answers the prompt.

The record changes what's recorded, not what's decided past the first pass.
The line keeps the transcript's own reason in `sources.transcript`. Where
that reason is `no-earlier-transcript-size`, the prompt is decided like any
other, so the first pass is `leave`, `too-soon`. Where it's
`listing-transcript-disagree` or `transcript-unreadable`, the decision line
is `cant-tell` with `transcript-undecided`: the table isn't run and the
session's kept state is left alone, just as when the transcript alone left
the session can't tell.

A dispatched session otherwise keeps its own class and gets the flag: a
working or idle row whose job state carries a `block` object keeps its
class with `waiting_on_person: true`.
A session the listing holds more than one row for is still can't tell
(`duplicate-rows`), and it gets the flag when any of its live rows waits on
a person. A change in the flag writes a line.

With no alert route set, the listing's rows for any session without a
marker are passed over: the observer reads no job state or transcript for
them and writes no line, and a restarted observer takes nothing about them
from the record. With a route set, they're read and classified the same
way, as the next section describes.

When the listing can't be read, every dispatched session is recorded as
can't tell with reason `listing-unreadable`.

The observer approves, answers and dismisses nothing; on an armed host it
can stop a session standing on a dialog and wake it with a fixed message,
which declines the open call. Something that
wants to tell a person reads the record for lines where `kind` is
`"session"` and `waiting_on_person` is true:

```
niwa observe log | jq -c 'select(.kind == "session" and .waiting_on_person)'
```

## Alerting a person

The watcher can send a push alert to a person's phone or desktop when a
session waits on a permission prompt or a question dialog, through an
[ntfy](https://ntfy.sh) topic. It's off until someone sets a route.

### Setting a route

```
niwa observe alert set --withhold-text < route
niwa observe alert set --include-text --priority 4 < route
```

`alert set` reads the route from standard input: the topic URL on the first
line and, optionally, an access token on the second. Neither is ever taken
from a flag or an environment variable, where it would show in the process
list, and no niwa command prints either one back. The URL must be `https`,
with a host and a topic path and no user, query or fragment.

You must name one of two flags, and `alert set` refuses without one:

- `--include-text` sends the session's label (its name, or else its working
  directory) and what it waits on: the question, or the tool and its
  command. That text is cleaned of control characters and the other
  characters that show as nothing, with no character keeping more than 30
  combining marks, redacted of common
  secret shapes (`TOKEN=` and the like, `--password` and similar flags, an
  `Authorization:` header, and any unbroken run of 32 or more key-like
  characters), and cut to 200 characters.
- `--withhold-text` sends only the first 8 characters of the session's id,
  the host's name and the kind of wait, and, for a permission prompt or a
  question niwa leaves because a subagent's call is open beside another one,
  the sentence that says so (below).

Redaction catches common shapes, not every secret. What an alert carries
reaches the ntfy server's operator, and on Android it also passes through
Google's push service; ntfy.sh doesn't encrypt it end to end. Choose
`--withhold-text`, or run your own ntfy server, when a session's commands
may carry something that shouldn't leave the host.

`--priority` sets ntfy's priority, 1 (min) to 5 (max); without it the
server's default applies. Any other value is refused and no route is
written.

The topic is the only secret on a public server: anyone who knows it can
read every alert and post forged ones. Use a long random topic name, and
use an access token where the server supports one. `alert set` warns once,
on standard error, when you give no token. An alert carries no link and no
action; you act in the session itself, so a forged alert finds nothing to
do.

The route lands in `~/.niwa/observer/watched/alert-route`, readable by its
owner only. `alert set` also keeps the certificate and proxy settings it
finds in its own environment, `SSL_CERT_FILE`, `SSL_CERT_DIR`,
`HTTPS_PROXY` and `NO_PROXY` (either case), because the watcher runs with a
fixed environment that carries none of them. Run `alert set` again after
any of those change. Setting a route starts a watcher if none is running,
unless its folders aren't settled, which `alert set` says ([Which folders it
works in](#which-folders-it-works-in)); a running one picks the new route up at
its next send and is never restarted.

### What gets sent

The first alert for a wait goes out on the first pass that classifies the
session as waiting on a permission prompt (which takes two passes, as
described above) or a question dialog. While the same wait goes on, a
repeat goes out 15, 30 and 45 minutes after the first, and then nothing
more. When a wait that was alerted ends, one cleared message says so. A
new pending call, or a change between prompt and dialog, starts a new wait
without a cleared message for the old one. Can't tell, or a listing that
can't be read, holds a wait as it is: nothing is sent and nothing is
cleared.

At a permission prompt with a subagent's call open beside another call, or a
question dialog with a subagent's question open beside another question, the
first alert and each repeat add that niwa won't act on this one while that is so,
however long it waits, and that a person has to answer. They say it with the text
withheld too. In the record, that session's decision line reads `leave` with
`subagent-beside-call`.

Which alerts went out is kept per session in `~/.niwa/observer/alert/`, so
a restarted watcher sends no second first alert and still owes the cleared
message for a wait that ended while it was down.

With a route set the watcher reads every live session the runner's listing
shows, dispatched or not, and records a session it didn't dispatch with
`watched: false`. It never acts on such a session, even on an armed host.
Alerting covers only sessions the runner's listing shows: a Claude Code
session that isn't in the listing gets no alert.

The wake pass sends its own alerts over the same route, for a session
still running past three passes with a met wait, a lost wake and the wake
limit (see [waking a session whose wait came
true](#waking-a-session-whose-wait-came-true)). Those always withhold text,
whatever the route says, and each goes out once: no repeats and no cleared
message. Their marks live under `~/.niwa/wake/alerts/`, not here.

### Testing and removing the route

```
niwa observe alert test
niwa observe alert remove
```

`alert test` sends one test alert through the same sender the watcher
uses, with the route's certificate and proxy settings, and prints
`delivered`. On anything else it prints the fault below and exits
non-zero.

`alert remove` deletes the route file. The watcher stops reading sessions
it didn't dispatch and sends nothing more; it ends after its next pass
when no dispatched session is left. Removing a route that isn't set isn't
an error.

### Faults

A send that fails is logged once per kind for the watcher's lifetime, on
`~/.niwa/observer/watcher.log`, as `niwa observe: an alert couldn't be
sent:` and the kind. The URL and token never reach the log. A failed alert
stays due and goes out on a later pass once the route works.

| Kind | What happened | What to do |
|------|---------------|------------|
| `unreachable` | No answer could be had: the name didn't resolve, the connection was refused or dropped, or the certificate wasn't trusted. | Check the URL with `alert test`. For a private certificate authority or a proxy, set `SSL_CERT_FILE` or `HTTPS_PROXY` and run `alert set` again. |
| `refused` | The server answered with an error status or a redirect. Redirects are never followed, so a server can't send the token elsewhere. | Check the token and topic. On ntfy.sh's free plan, a host with many sessions waiting all day can reach the daily message limit; an ntfy.sh account or your own server goes past it. |
| `timed-out` | The server took longer than 5 seconds. | Check the server, or the proxy in between. |
| `credential-missing` | The route file is missing, a symlink, not yours, readable by anyone else, or too large. | Run `alert set` again. |
| `route-changed` | The route was set to `--withhold-text` after the watcher built an alert with session text, so that alert was refused before it went out. | Nothing: the next pass builds it again with the text withheld. |

Certificate files named by `SSL_CERT_FILE` or found in `SSL_CERT_DIR` are
read only when they're regular files; a pipe or device standing in for one
is skipped, and a certificate read that stalls ends with its send's 5
seconds.

A pass spends at most 10 seconds sending, and 5 on any one send. A route
that is unreachable or timing out ends the sends for that pass, so a
broken route never holds a pass up for long.

## Telling niwa's prompts from a person's

Claude Code labels a prompt a program delivers into a session exactly like a
person's typing. niwa records each prompt it delivers itself, a retask, a
`niwa watch` continuation or a resume with a prompt, in the session's state
file before sending it. The file is
`<workspace root>/.niwa-launch/session-state/<session id>.json`; a session
`niwa dispatch` launched or `niwa resume` relaunched finds it as
`$NIWA_SESSION_STATE_DIR/<its session id>.json`. Its schema is
`niwa.session-state/v1` or `niwa.session-state/v2`, and its `ledger` member
holds `{"at", "kind"}` entries, oldest first. `kind` is `retask`,
`watch-continue`, `resume` or `observe`, or, in a v2 file only,
`outside-resume`, from the resumed-turn hook. An `observe` entry niwa's
observer writes also has a `by` member: `watcher` (the watcher's process id,
host and start), `armed_by_user` and, when one was configured,
`armed_by_principal`.

The file is created the first time something is written to it, not at
dispatch. A missing file reads as the mode the session was dispatched with
and an empty ledger, and a missing directory, `.niwa-launch` included, isn't a
sign the path is stale: the variable is stale only when the directory two
levels above it no longer holds `.niwa/workspace.toml`.

niwa's own observer records its wakes as `observe` entries, through the same
retask path. A watcher outside niwa that puts prompts of its own into a
session records them as `observe` entries the same way: it takes the `flock`
lock on `<session id>.lock` beside the file, appends its entry; when more than
32 entries aren't `outside-resume`, drops the oldest of those; leaves
everything else in the file as it was; and writes the file back by temp file
and rename as a 0600 file. niwa reads and claims `observe` like its other
kinds. Reading takes no lock.

The claiming rule: taking the entries oldest first, each claims the first
human-labelled turn dated at or after its `at` and at most 120 seconds after
it that no earlier entry claimed, one turn per entry, and a claimed turn
isn't a person's. When one entry's window holds two or more human-labelled
turns, which one was the program's can't be told, and `niwa sessions` reads
the activity as `unknown` with `ambiguous-claim` whenever the latest
unclaimed turn is among them. A person's answer to a permission prompt
isn't a turn and is never claimed: it counts as activity as it stands. In an
entry whose `entrypoint` starts with `sdk-`, an answer counts as a person's
only when `permissionDecision.source` is `user_temporary`, `reasonType` is
absent and `grantScope` is `once`. In any other entry, it counts as a
person's when `permissionDecision.source` begins with `user_`, so a watcher
that answers prompts there in a way Claude Code records with a `user_` source
would read as a person. The full contract, writing included, is in
`docs/guides/program-results.md` under "The session-state file".

A resume starts a human-labelled turn too. Every Claude Code session
`niwa dispatch` launches carries a SessionStart hook that records a resume of
it, niwa's own or anyone else's, as an `outside-resume` entry. The turn the
resume carried then reads as unattributed, not as a person's, since niwa can't
tell who sent it. The hook doesn't record every resume, and a resumed turn that
no entry claims can read as a person's. When the hook records niwa's own relaunch
(a retask, the observer's wake, a resume) within 120 seconds of niwa's entry,
the two entries pair and that relaunch's turn reads as unattributed too, so one
relaunch still claims one turn. The session-facts document
`niwa sessions` prints carries the latest such turn as `last_unattributed_at`, or `unattributed_reason`
when niwa can't tell. [The resumed-turn
hook](program-results.md#the-resumed-turn-hook) has when it records nothing and
how it prunes its entries, and [What placement leaves
open](authority-grants.md#what-placement-leaves-open) lists what it doesn't
cover. The watcher leaves a session alone after an unattributed turn as it
does after a person's, and after [an entry it can't
count](#uncountable-entries) too: see `unattributed-active` below.

## The classes

<!-- class-table:begin -->
| Class | State | Would have |
|-------|-------|------------|
| working | working | `leave-alone` |
| waiting on a permission prompt | stopped at a prompt for a person | `unstick-dialog` |
| waiting on a question dialog | stopped at a prompt for a person | `unstick-dialog` |
| turn ended waiting on someone, asked | idle | `leave-alone` |
| turn ended waiting on someone, idle | idle | `leave-alone` |
| finished | stopped | `forget` |
| stopped by a usage limit | stopped | `bring-back` |
| stopped by a failed request | stopped | `bring-back` |
| stopped on purpose | stopped | `leave-alone` |
| retired by the runner | stopped | `leave-alone` |
| process died | stopped | `bring-back` |
| gone | stopped | `forget` |
| can't tell | unknown | `leave-alone` |
<!-- class-table:end -->

The state is the class's row, not a reading of the process: a session can be
stopped by a usage limit or by a failed request with its process still there.
The `reason` tells the two apart. `idle-rate-limit-line` and
`idle-request-error-line` are a live session stalled on the error, with its
`pid` and `status` in the sources; `rate-limit-line` and `request-error-line`
are one whose process is gone.

`niwa observe --help` prints the same table. Both copies are rendered from
the one table in `internal/observe/classes.go`, and a test fails when either
drifts from it.

## Where each class is read from

The watcher reads, for each watched session:

- **The session listing** (`claude agents --json --all`), once per pass. A
  row with a pid and a status is live, and its status and `waitingFor`
  decide between working, a prompt or dialog, and a turn that ended. The
  listing's `state` is the one the job's `state.json` holds.
- **The job's `state.json`**, for every row with a live process. Its
  `block`, `needs` and `needsAsk` say whether a person holds the session
  up, while a `state` or `tempo` of blocked alone doesn't (see Sessions
  waiting on a person). `needsAsk` is read for every live row, and for an
  idle row it also splits a turn that ended waiting on someone into asked
  and idle. Read
  through the same checks the reap uses: no symlink, a regular file the
  user owns, a size cap, and the session id inside it must match. A
  continued session's is filed under its
  [first id](#when-a-sessions-id-changes) and has to name both.
- **Claude Code's status record** (`sessions/<pid>.json` beside the jobs
  directory), for a live row at a permission prompt or a question dialog. It
  is read under the same checks as `state.json` (no symlink, a regular file
  the user owns, a 64 KiB cap, a matching session id). At a permission prompt
  its `status` and `waitingFor` say whether the session stands there, and
  `waitingFor` counts only beside `status` `waiting` from the same read. For
  the session's class they decide only where the transcript can't (see
  Sessions waiting on a person), and what they said is kept in the line's
  sources as `record`: `waiting-permission`, `other`, `none` or `unreadable`.
  For a decision the pass also needs `statusUpdatedAt`, and at a question a
  `waitingFor` that names one: both tell one dialog from the next. At a
  permission prompt it needs `unwatched` too ([The same prompt, and no
  other](#the-same-prompt-and-no-other)).
- **Removal's liveness reading** (`removal.ReadLiveness`), for a session
  with no live row. It gives the instance's tree (quiet or busy, from one
  process listing per pass) and, for a session with no row at all, the same
  gone or live verdict the reap acts on. A row's pid is looked up in that
  same listing. The watcher never asks removal twice for one session.
  Beside it, the watcher looks at whether the session's instance directory
  still exists, without following a symlink or opening anything inside it.
- **No process listing.** When the process listing can't be read (on a
  Mac with no `lsof` on niwa's `PATH` or in `/usr/sbin`, say), the tree is
  unreadable. A session
  whose instance directory is gone and which has no live row still reads
  its tree as quiet, since no process can work in a directory that doesn't
  exist, and every other check still runs: with no row and removal's gone
  verdict it is recorded gone (`instance-gone`), and a done row with a clean
  turn end is recorded finished. Its marker goes, and when it was the last
  one the observer exits. A session whose instance still exists keeps its
  tree unreadable (`tree-unreadable`) and its marker, and so does one
  removal still finds live.
- **The transcript tail**, for a stopped row with a quiet tree and for every
  live row. The last 64 KiB is read for how the last turn ended: cleanly, or
  on the runner's `rate_limit`, `server_error`, `invalid_request` or
  `authentication_failed` error line. From an error line the watcher also
  keeps the error's kind and, for a usage limit, its type and reset time,
  which the runner writes in `apiErrorParams.rate_limit_info`, in
  `quotaLimits`, or in both. Where the two differ, the later reset time is
  kept with its own type. A live idle row whose last turn is a usage-limit
  line is stopped by a usage limit, and one whose last turn is a
  failed-request line is stopped by a failed request, whatever its job state
  holds. The reading stands until the transcript gets a new turn, so it can
  outlast the reset time: `limitResets` says when the limit lifts, and nothing
  is recorded at that moment. A live row that is busy or at a dialog keeps its
  class, since something is still going on there, and carries the error in its
  sources. So does an idle one on an error of a kind the watcher doesn't know,
  and one whose transcript can't be read is classed from its job state.
  Message text is never read, with one exception below.
- **The pending tool calls**, for a live row waiting on a permission prompt or
  a question dialog: the calls the transcript's last turn made that no result
  answers. The last 64 KiB is read first. When that doesn't reach the start of
  the last reply, twice as much is read, and so on up to 4 MiB; the startup
  context ahead of a session's first reply is often a few hundred kilobytes.
  All the reads are of the file as it stood when it was opened. Calls still
  out of reach at 4 MiB are unreadable, never none. The watcher keeps the
  answer while the file's size and modification time are unchanged, so a
  session that waits for hours is read once. The answer belongs to the file's
  path: a session whose transcript moves to a worktree's folder is read again
  there.
- **The relaunch note**, for a live row whose transcript grew since the last
  recorded pass. The runner writes no settle for a session whose process
  dies mid-run. When it relaunches the session under the same id, it writes
  one harness line as the session's first: a main-chain `user` line with
  `isMeta` set and `rowSource` `harness`, whose text begins "Continue from
  where you left off. Note: this session was automatically restarted after
  its process exited unexpectedly;" (the wording of Claude Code 2.1.346).
  Only the bytes the transcript gained since the last recorded pass are read
  (at most 4 MiB), so a note is counted once, and the observer's first pass
  over a session reads none. A line of any other shape or wording is no
  note, and a note that can't be read gives no reading: the row decides the
  class. The pass that finds it records process died (`runner-relaunched`),
  unless the pass before already recorded that death from the dead row; the
  pass after reads the relaunched session afresh.
- **The daemon log** (`~/.claude/daemon.log`), for the rows the transcript
  tail is read for. The watcher reads its last 4 MiB in a pass that needs it
  and keeps each watched job's last claim, retire or settle, and the time of
  its last claim. It saves no offset.
- **When the machine started** (`/proc/stat` on Linux, `kern.boottime` on
  macOS) and **the watcher's own record**, for a row with no live process
  whose job the daemon log still counts as running. They tell a reboot from
  a process that died alone (below). The record is read for this once in a
  watcher's lifetime.

A row with no live process is checked in a fixed order, because the
runner's own words overlap: it settles a job `killed` whenever it kills the
job's process, which happens to jobs that finished and to jobs a usage limit
stopped as well as to jobs stopped mid-task. In order: a tree that isn't
quiet, a pid still live, or a daemon log still counting the job as running
or retiring is can't tell, except that a row still working with no pid and
no status, a quiet tree, and a claim with no settle after is process died
when the observer saw the session live since the job's last settle, since
that is what a process that died mid-run leaves; a crash settle or a missing
pid is process died;
the transcript's error line is a usage limit or a failed request, and a
transcript that couldn't be read is can't tell, since it could hide one; a
retire then done is retired; and then the row's `state` decides, done with a
clean turn end being finished and stopped with a kill being stopped on
purpose.

The live sighting is what tells a death from a launch: a session the runner
has claimed but not yet given a process, or is relaunching after a stop
someone made, shows the same row. The observer keeps it in memory: a recorded
pass that sees the session with a live row sets it, and one that reads a
settle of the job in the daemon log, or a stop other than process died,
clears it. So an observer that starts after the death records can't tell
(`daemon-running`) for that session, unless a reboot explains it. One case is left open: a stop and a
resume that both fall between two passes leave the sighting set, and a pass
that then lands in the resume's launch, before the runner lists the new
process, reads process died.

A reboot takes the runner, the daemon and the observer down with the
sessions, so nothing settles the jobs and no sighting is left. A session is
recorded process died, `stopped-by-reboot`, when the daemon log last claimed
its job before the machine last started, nothing settled it since, and the
record's last line on it from before that start shows it with a live process.
The row's `state` isn't asked, since the runner may have changed it by then. A
session whose process died alone while the observer watched has a later line
that says so, and isn't relabelled. Without all of that evidence the session
stays can't tell. One case is left open: a session that died alone, unsettled,
after the observer's last pass before the reboot reads as stopped by it.

These readings say what stopped a session and change nothing the observer
does about the session. The decisions, the idle workers' check and the alerts
take a live idle session on an error as a turn that ended, asked or idle by its
job state, and a session a reboot stopped as can't tell. The `would` of each is
`bring-back`, like any session of its class, and nothing reads it: it is
recorded only. The score does read the class (see
[Correcting the record and scoring it](#correcting-the-record-and-scoring-it)).

## When a session's id changes

A dispatched session can go on under another session id. The watcher keeps
three apart:

- the id it was dispatched under;
- the recorded id, which niwa's own records name it by now;
- the running id, which the listing has it under now.

`niwa resume` can bring a session back under a new id. It moves niwa's records
to that id, so the recorded and the running id are the same again. When Claude
Code goes on with a session under a new id by itself, niwa's records keep the
first one. The job entry is the only place that holds both: it stays filed
under the first id, in `sessionId`, and names the other in `resumeSessionId`. An
entry with two different ids there has been seen. That Claude Code writes one
when it goes on with a session, and that a second time keeps the first id and
names the newest, is assumed.

The watcher ties two ids together only when it's certain: exactly one job entry
names the running id, that entry holds the recorded id and passes the checks of
its file, its working directory is in the instance, and the recorded id's
session mapping was written by dispatch and names the instance. It looks in the
jobs directory it reads the job states from.

**The move.** On the next pass the session's marker, its attempt count and
wakes, its first-seen times, its last decision and the alerts already sent for
it all move to the running id. No line calls the old id gone, no alert is sent a
second time and none is cleared because of the move. The first line under the
new id names the old one in `previous_session`. `niwa observe log`,
`niwa observe summary` and `niwa observe correct` read the lines before and
after it as one session, so a stop is counted once.

When the job entry names another id and the watcher can't tie the two for
certain, the session stays under its old id. It isn't called gone either: with
no row under that id it reads can't tell, for as long as the entry stays that
way, and its marker keeps the watcher running.

After a `niwa resume` the job entry under the new id may be missing or
unreadable, or niwa may have rewritten only one of its two records. When the
listing has a row under the new id niwa's records name, the session stays under
its old id and reads can't tell in the same way. When it has none, the watcher
asks removal about the new id, not the old one, so the session is recorded gone
only when nothing is left of it under the new id. It moves on the first pass
that can read the entry and both records. When neither the entry nor niwa's
records name another id, the session is judged like any other with no row, and
can be recorded gone.

Nothing moves while an act on the session is queued, running or not settled;
the first pass after it moves the session. When a marker of another dispatch is
in the way under the new id, nothing moves, and the watcher's log says so once
for that pair of ids. A move that was cut short is finished by the next pass,
after a restart too.

**What is read under which id.**

| Read under | What |
|------------|------|
| the recorded id | the mode, the wait record, the stop note, the wake pass's record, who owns the session's prompts, removal's liveness, the job entry's `sessionId` |
| the running id | the listing row, Claude Code's status record, the transcript, the delivery ledger, the id a workspace's command is given |
| neither | the dispatcher (by the dispatch id), the over mark (by the instance), the daemon log (by the listing row's short id) |

A person's last activity is read from the transcripts of both ids, and the
later time counts. When the first id's transcript is there and can't be read,
the activity can't be told; when there is none, it says nothing.

<a id="an-id-left"></a>
**An id a session left.** A session can go on under a third id, or `niwa resume`
can give it a new one. The marker then names one of the earlier ids no longer,
the transcript under that id isn't read any more, and a person may have typed
there right before. So the marker keeps when the watcher noticed that, or when
the resume ran (`id_left_at`), and that time counts as an [entry niwa can't
count](#uncountable-entries): for 30 minutes from then the watcher neither stops
nor wakes the session, and the line reads `unattributed-active`. A wake the
session is owed waits that long too. It is then sent once if the transcript
under the new id ends on the turn the stop recorded. Otherwise niwa takes it
that the session ran in between: the wake is dropped as `wake-stale`, and the
session stays stopped for a person. A session's first move under the runner
starts no such wait, since both its transcripts are read.

Three cases aren't covered. The wake pass (`niwa wake run`) doesn't read this
time. When a session changes its id twice before a pass sees the first change,
the watcher never learns of the id in between. And when the marker was already
gone, a new one may name none of the earlier ids: `niwa resume` can bring the
session back under the id niwa's records name, or a watcher's start fills the
marker in, and nothing says that the session last ran under another id.

The wait has two limits of its own. Each return to the id niwa's records name
starts the 30 minutes again, so a session whose id keeps switching, and that
returns to it at least every half hour, isn't acted on. And when the clock is
set back after the time was written, the wait ends later by as much as the clock
was set back.

An owed wake has a limit too. When niwa reads the wrong running id, and the
transcript under that id doesn't end on the turn the stop recorded, the wake is
dropped although nothing happened in the session. Where the 30 minutes run, the
wrong read has to last longer than they do. A session's first move under the
runner starts no such wait, so there the next try to send the wake is enough.

**Acting on a continued session.** An armed host stops and wakes a continued
session as any other. It finds the session's launch record, hold and mode under
the recorded id, stops it by its short id, and sends the wake to the running id.
Before the stop, and again before the wake, niwa reads Claude Code's own
records, which have to tie the two ids to each other. When they name another
running id or niwa can't tell, nothing is stopped, and the line is `cant-tell`
with `state-unknown`, `invalid-record` or `no-authority`, for the check that
noticed first. A session with one id is checked the same way: when its job entry
can't be read, or names a new id niwa can't tie to it, nothing is stopped. When
the tie breaks after the stop, the session stays stopped and its wake is owed. A
later pass sends it if the ids tie again within a day and the transcript still
ends on the turn the stop recorded; otherwise the wake is dropped as
`wake-stale`. On a host that sets
`CLAUDE_CONFIG_DIR` to another folder, a continued session is never acted on,
since the tie also has to be found under the account's home.

**A wake refused because of the stop.** An entry with no time of its own, and no
dated line after it, counts as written when the transcript last was, and a stop
can write to the transcript. The wake right after such a stop is refused with
`unattributed-active`, as somebody may be there. It stays owed, and a pass sends
it once 30 minutes have gone by.

**A session resumed after it was gone.** A session recorded gone has lost its
marker. `niwa resume` writes a new one under the id the session runs as, with
its own dispatch id, and starts a watcher if none is running, as a dispatch
does. The watcher reads it at its next pass, with no counts from before. A
session that still has its marker keeps that one: a resume gives it the
session's dispatch id where the watcher's start had found none, so the watcher
can follow it to the new id. When the marker can't be written or the watcher
can't be started, the resume says so on one line and is otherwise as good as
any other. A session brought back without `niwa resume`, or by one that was
killed before it wrote the marker, is watched again once a watcher next starts
and fills in its marker.

## Can't tell

Anything the sources don't settle is recorded as can't tell, never guessed.
That covers sources that disagree, a value the watcher doesn't know (a new
`waitingFor`, status, error kind or settle reason), a source it couldn't
read, and a session whose process may still be running. The reason names
what fell short. An unreadable listing makes every session can't tell for
that pass, and the pass line says `unreadable: true`.

A can't tell session keeps its marker and is read again next pass. Finished
and gone sessions lose their marker once their line is on the record, except
one whose work an act cut off ([below](#a-dropped-wake)).

A listing that fails is logged once per kind of fault for the observer's
lifetime, not once per pass. The kinds are `missing` (the program that
lists, or a file it reads, can't be found), `denied` (a permission error)
and `failed` (anything else), counted apart for the session listing and the process
listing. A session listing that fails every pass for the same reason logs
one line, and so does a process listing.

## The reasons

In the order the classifier checks them:

<!-- reason-table:begin -->
| Reason | Class | Meaning |
|--------|-------|---------|
| `listing-unreadable` | can't tell | the listing couldn't be read or decoded this pass, so no session is classified from it |
| `duplicate-rows` | can't tell | the listing holds more than one row for the session |
| `unusable-field` | can't tell | the row carried a value too long or odd to be one the watcher knows |
| `removal-gone` | gone | no row, removal's verdict is gone (no job entry and nothing rooted in the instance), and the tree is quiet |
| `instance-gone` | gone | no row, removal's verdict is gone, and the process listing couldn't be read but the instance directory no longer exists, so no process can be working in it |
| `no-row-live` | can't tell | no row, but removal finds the session live: the sources disagree |
| `liveness-unreadable` | can't tell | no row, and removal reached no verdict on the session |
| `runner-relaunched` | process died | a live row whose transcript gained, since the last recorded pass, the runner's note that it restarted the session after its process exited unexpectedly: the stop in between was a process that died |
| `busy-live-pid` | working | a live process the runner reports busy |
| `waiting-permission` | waiting on a permission prompt | a live process waiting on a sandbox request, or on a permission prompt whose transcript hasn't grown since the last recorded pass |
| `prompt-call-running` | working | a live process the listing shows at a permission prompt whose transcript grew since the last recorded pass and holds a tool call with no result yet: it is running that call |
| `status-record-permission` | waiting on a permission prompt | a live process at a permission prompt the transcript can't decide (no earlier transcript size, a transcript that disagrees with the listing, or one that can't be read), whose Claude Code status record (sessions/<pid>.json) names the session and reads waiting on a permission prompt |
| `no-earlier-transcript-size` | can't tell | a live process at a permission prompt on the observer's first pass over it, with no earlier transcript size to compare with, and a status record that doesn't read waiting on a permission prompt |
| `listing-transcript-disagree` | can't tell | a live process at a permission prompt whose transcript grew since the last recorded pass but holds no tool call waiting on a result, so the listing and the transcript disagree, and a status record that doesn't read waiting on a permission prompt |
| `waiting-question` | waiting on a question dialog | a live process waiting on input, an open dialog or a goal proposal |
| `unknown-waiting-for` | can't tell | a waiting row whose waitingFor is missing or a value the watcher doesn't know |
| `idle-rate-limit-line` | stopped by a usage limit | a live idle process whose transcript's last turn is the runner's usage-limit error line: the session is still there, stalled on the limit |
| `idle-request-error-line` | stopped by a failed request | a live idle process whose transcript's last turn is the runner's error line for a failed request: the session is still there, stalled on the error |
| `idle-asked` | turn ended waiting on someone, asked | a live idle process whose job state holds a question open (needsAsk) |
| `idle-not-asked` | turn ended waiting on someone, idle | a live idle process whose job state holds no question |
| `idle-waiting-for` | can't tell | an idle row that also says what it waits for: the sources disagree |
| `no-job-entry` | can't tell | a live idle row with no job entry: the sources disagree |
| `job-state-unreadable` | can't tell | a live idle row whose job state couldn't be read |
| `unknown-status` | can't tell | a live row whose status is a value the watcher doesn't know |
| `tree-busy` | can't tell | no live process for the session, but a live process still works in its instance |
| `tree-unreadable` | can't tell | no live process for the session, and the process listing couldn't be read |
| `status-no-pid` | can't tell | a row with a status but no pid: the sources disagree |
| `pid-live` | can't tell | a row with a pid but no status whose pid is still a live process: the sources disagree |
| `process-unreadable` | can't tell | a row with a pid but no status, and whether the pid lives couldn't be read |
| `daemon-log-unreadable` | can't tell | the daemon log exists but couldn't be read |
| `working-no-process` | process died | the row is working with no pid and no status, the tree is quiet, the daemon log last claimed the job with no settle after, and the watcher saw the session live since its last settle: its process died mid-run, which the runner never settles |
| `stopped-by-reboot` | process died | no live process and a quiet tree, the daemon log last claimed the job before the machine last started with no settle after, and the record's last line on the session from before that start shows it live: the reboot stopped it |
| `daemon-running` | can't tell | the daemon log last claimed the job with no settle after, so it still counts it running: the sources disagree |
| `daemon-retiring` | can't tell | the daemon log retired the job and hasn't settled it since |
| `unknown-settle` | can't tell | the daemon log settled the job with a reason the watcher doesn't know |
| `settled-crashed` | process died | the daemon log settled the job crashed |
| `pid-gone` | process died | the row's pid is in no process of the pass's listing |
| `rate-limit-line` | stopped by a usage limit | no live process, and the transcript's last turn is the runner's usage-limit error line |
| `request-error-line` | stopped by a failed request | no live process, and the transcript's last turn is the runner's error line for a failed request |
| `unknown-error-line` | can't tell | the transcript's last turn is a runner error of a kind the watcher doesn't know |
| `transcript-unreadable` | can't tell | the transcript couldn't be read: for a session with no live process, whether it ends on an error line is unknown; for one at a permission prompt whose status record doesn't read waiting on a permission prompt, whether it grew or holds a pending tool call is |
| `retired-then-done` | retired by the runner | the daemon log retired the job, then settled it done |
| `done-quiet-tree` | finished | the row is done and the transcript's last turn ended cleanly |
| `no-clean-turn-end` | can't tell | the row is done, but the transcript's last turn didn't end cleanly |
| `stopped-killed` | stopped on purpose | the row is stopped and the daemon log settled the job killed |
| `no-live-process` | can't tell | no live process, and nothing above settles which stop it was |
<!-- reason-table:end -->

## Decision lines

For every session a pass classes as waiting on a permission prompt or a
question dialog, the pass decides whether the dialog should be got moving
and writes a `decision` line after the session lines. Where the table ends
in acting, a host that isn't armed writes `would-act`, or `leave` with
`mode-not-asked` where the workspace configures a command to ask first (see
[Workspace answers](#workspace-answers)); an armed host acts, and writes the
line once the act has an outcome (see [Acting on an armed
host](#acting-on-an-armed-host)). For a dispatched worker a pass classes as
`turn ended waiting on someone, idle`, the pass also checks whether the
session it sent a question up to is gone, and writes a line only when that
result changes (see [Idle workers whose parent is
gone](#idle-workers-whose-parent-is-gone)). For a session that stopped, or
that stands idle on an error, the pass works out what stopped it and whether
it would be brought back, and writes a line only when that changes (see
[Stopped and stalled sessions](#stopped-and-stalled-sessions)). A decision
line holds:

- `session`: the session's id. A `disarmed` line about the host has none;
  one about an act that acting being turned off refused has the session's.
- `class`: the dialog it stands on, `turn ended waiting on someone, idle`
  for an idle worker's line, or the class the pass recorded for a stopped or
  stalled session; absent on a `disarmed` line about the host.
- `decision` and `reason`: what the pass decided and why, from the tables
  below.
- `would`: on a `prompt-owned` or `prompt-owner-unreadable` line only,
  `leave-alone`: the would-have action the decision settles on for a
  session whose dialog has another owner (see [Prompts with
  another owner](#prompts-with-another-owner)). Every other line carries
  none, and a reader that doesn't know the field reads the line as before.
- `attempts`: the session's attempt count after the decision. On a stopped or
  stalled session's line it's the count for the line's cause.
- `case`: where the workspace configures a needs read and the pass read it,
  the dialog's case by that read: `untagged`, `non-blocking`, `blocking` or
  `unreadable` (see [The needs read](#the-needs-read)). On the line an act
  ends with, the case the pass decided the act on. Every other line carries
  none.
- `outcome`: on the line an act ends with, retask's outcome: `delivered`,
  the reason word of a refusal, `held-for-person`, `hold-unreadable` or
  retask's state word.
- `condition`: on a `disarmed` line about the host only, the condition that turned acting
  off (see [Turning acting on and off](#turning-acting-on-and-off)).
- `actor`: on the line an act ends with, who took it: the watcher's `host`,
  `pid` and `started` time, and `armed_by`, who armed the host as the marker
  the act was taken under names them.
- `parent`, `message`, `identities`, `owners` and `ancestor`: on an idle
  worker's line only. `parent` is the parent session niwa's lineage names,
  `message` the name of the message a would-send would carry
  (`orphan-return`, never its text), `identities` the questions the
  workspace's `question-owner` command named, `owners` the sessions it said
  own them, and `ancestor` the session above the parent that kept the worker
  waiting. Every other line carries none of them.
- `cause`, `settle`, `resets` and `limit_type`: on a stopped or stalled
  session's line only. `cause` is what stopped it, from the table under
  [Stopped and stalled sessions](#stopped-and-stalled-sessions). `settle` is
  on a `stop-not-ruled-out` line: the runner's word for how the job ended, as
  its daemon log gives it (`killed`, `done`, `crashed`, `retired`, `retiring`,
  `running`, `unknown-settle`), `none` when the log says nothing of the job,
  or `unreadable`. It can name an earlier end that niwa couldn't rule out
  rather than the last one: `killed` for a job that was killed and then
  crashed. `resets` is a usage limit's reset time, and `limit_type`
  which limit it was: `five_hour`, `seven_day`, or `other` for a type niwa
  doesn't know or an error that names none.
- `detail`: more about the reason, in words. Where a workspace's command took
  part, it's what that command said or how it failed, and `question` and
  `command` name it. On a `cant-tell` line about a [turn that may be niwa's or
  a person's](#doubtful-turns) it is `a turn in doubt`, or `a turn in doubt from
  before the session changed its id`. If a command said something too, that
  follows after a semicolon.

`niwa observe log` prints decision lines after their pass's readings.
`niwa observe summary` and the record's compaction read session lines only,
so decision lines move none of the summary's counts.

The decision words:

<!-- decision-table:begin -->
| Decision | Meaning |
|----------|---------|
| `leave` | the session is left as it is for the reason the line names |
| `cant-tell` | the session is left as it is because something couldn't be read, or an act didn't deliver a wake; the observer decides again on the next pass, and as a rule waits at least 10 minutes before it retries an act that was refused before it stopped or woke anything |
| `act` | the observer got the session moving through retask's stop, wake-in-place and decline path; the line carries retask's outcome, `delivered` |
| `would-act` | the observer would have got the session moving, on a host where acting is off; with `orphaned`, it would have told an idle worker its question is its own again, and with a cause word it would have brought a stopped or stalled session back, neither of which it does yet on any host |
<!-- decision-table:end -->

For a session standing on a dialog, the table is checked in order and the
first row that applies decides. Its first two rows are read before any fact:
whether a PermissionRequest hook among the session's plugin directories owns
the dialog. The facts it reads come from the session-facts document `niwa
sessions` prints, read as of the pass's time: the session's mode, whether it
holds a wait record, the last time niwa found a person active in it, and the
time of the last unattributed turn it found. For a permission prompt and a
question dialog it also reads what Claude Code's own records say about the
dialog ([The same prompt, and no other](#the-same-prompt-and-no-other)). An
unreadable fact names the
first one that couldn't be read, in the order mode, wait record, attempt
count, person activity, unattributed turn, dialog age. The unattributed turn
reads as unreadable when the document carries `unattributed_reason`, or a
`last_unattributed_at` that doesn't parse; a document carrying neither has no
unattributed turn. Three things the document doesn't settle by itself are
settled here. An unattributed turn [niwa can't tell from
another](#doubtful-turns) counts at the latest time it may have been, unless a
wake is owed (`turn-in-doubt`) or the session's id has changed. An [entry niwa can't
count](#uncountable-entries) counts as an unattributed turn at the latest time it
may have been written, until that is 30 minutes ago. In a transcript longer than the 8 MiB niwa reads, with no person's
turn or permission answer in that part, person activity is unreadable only
until no turn niwa couldn't reach can be newer than 30 minutes ([the
rule](#long-transcripts)); after that it counts as read, with nobody there.
While it is unreadable, a session on a dialog is `cant-tell` with
`activity-unreadable` and is left alone, unless an earlier row applies. The rows
after `nobody-there`, the last
one it checks, are written outside it: by the acting path, for an idle
worker, or for a stopped or stalled session, which has an order of its own
([Stopped and stalled sessions](#stopped-and-stalled-sessions)). A
`cant-tell` line after an act that didn't deliver its wake carries retask's
own state word instead of a word listed here, or `held-by-program` for a
session or instance that a program hosting Claude Code holds.

<!-- decision-reason-table:begin -->
| Reason | Decision | Meaning |
|--------|----------|---------|
| `prompt-owned` | `leave` | the session stands on a permission prompt or question dialog, and a plugin directory it was dispatched with (`niwa dispatch --environment` `plugin_dirs`) installs a PermissionRequest hook, which owns the dialog and may be holding it open for a person elsewhere; the line carries `would: leave-alone`, and the observer never stops the session for it |
| `prompt-owner-unreadable` | `cant-tell` | the session stands on a permission prompt or question dialog, and its launch record or a plugin directory it was dispatched with couldn't be read, so whether a PermissionRequest hook owns the dialog is unknown; the line carries `would: leave-alone`, and the session is left as it is |
| `mode-unreadable` | `cant-tell` | the session's mode couldn't be read, and no workspace `mode` command with `final_say` answered for it |
| `hold-unreadable` | `cant-tell` | whether the session holds a wait record couldn't be read; on an act's line, retask's hold check found the hold record unreadable, or, with a `needs` read configured, couldn't read the needs or the open calls it checks a held session's dialog against (retask's state word `hold-unreadable`) |
| `attempts-unreadable` | `cant-tell` | the session's kept state (its dialog, first-seen time, attempt count and wakes, and what a stop's line needs) or the host's act history couldn't be read; the file is left as it is |
| `activity-unreadable` | `cant-tell` | when a person was last active in the session couldn't be read |
| `unattributed-unreadable` | `cant-tell` | the time of the session's last unattributed turn, a human-labelled turn niwa can give to neither a person nor a program, couldn't be read |
| `turn-in-doubt` | `cant-tell` | the watcher owes the session a wake, and niwa can't tell whether a person was there, because the session's last unattributed turn came within two minutes of a prompt of niwa's, so the wake isn't sent |
| `age-unknown` | `cant-tell` | the kept state holds no first-seen time for the dialog |
| `interactive` | `leave` | the session runs in interactive mode, or its launch record names no mode; with a workspace `mode` command that has `final_say`, the command answered `interactive` (the line names it, with the answer's basis and holder when it gave them and `mode_source: workspace`) |
| `held` | `leave` | the session holds a wait record and stands on a question dialog, or on a permission prompt with a question among its pending calls; only where the workspace configures no `needs` read, whose rows below take this one's place, or on a finishing wake, which reads no case. On a stopped or stalled session's line it is any wait record the session holds |
| `needs-unreadable` | `cant-tell` | the workspace configures a `needs` read and it couldn't be used: the command failed, ran past its time limit, or printed a document niwa can't read (an unknown `v`, an error object, a document for another session, a tag that isn't `[need <identity>]` for its own entry), or the dialog's pending calls couldn't be read; the line carries `case: unreadable`, and a failed read never reads as no needs |
| `blocking-need` | `leave` | the workspace configures a `needs` read, and the dialog asks a need the read marks blocking: a blocking need's `[need <identity>]` tag is in the input of a pending question-tool call, or the session stands on a permission prompt while a blocking need of the permission-prompt kind is open; the line carries `case: blocking` |
| `question-open` | `leave` | the session is listed at a permission prompt or a sandbox request, and it or one of its subagents has a question or a plan open (`AskUserQuestion`, `ExitPlanMode`), alone or beside other calls |
| `question-recorded` | `leave` | the session is listed at a permission prompt or a sandbox request, and its job state holds a `needsAsk` or a `block` record, which Claude Code writes for a question; `needs` alone doesn't count, since a plain prompt has it too |
| `sandbox-request` | `leave` | the session waits on a sandbox request, whose records don't say what it is about |
| `job-state-unreadable` | `cant-tell` | the session is listed at a permission prompt, and its job state is missing or couldn't be read, so whether it holds a question is unknown |
| `open-calls-unreadable` | `cant-tell` | the session is listed at a permission prompt, and which calls are open couldn't be told: its transcript or a subagent's is missing, too large or in a form niwa doesn't know, its job state doesn't say which subagents are at work (`inFlight`, `fan`), or it waits for a subagent niwa finds no open call of. A question dialog is left the same way, and also when no question is open but a subagent is at work or has a call open: the dialog may be about any of their calls |
| `subagent-beside-call` | `leave` | the session is listed at a permission prompt, and a subagent's call is open beside another subagent's or beside one of the session's own: Claude Code's records don't change when one of two such prompts is answered, so niwa couldn't tell. The session's own call to the tool that starts a subagent isn't counted. At a question dialog only questions and plans count (`AskUserQuestion`, `ExitPlanMode`) |
| `no-open-call` | `leave` | the session is listed at a permission prompt, and neither it nor a subagent has a call open |
| `status-record-undecided` | `cant-tell` | the session is listed at a permission prompt, and Claude Code's status record for its process is missing, couldn't be read, says something else or has no `statusUpdatedAt`. At a question dialog: the record is missing, couldn't be read, has no `statusUpdatedAt`, or doesn't say that the session waits on a question |
| `terminal-attached` | `leave` | a terminal is attached to the session, or niwa can't tell that none is: the status record doesn't say `unwatched: true`, or an act's last look before the stop found a `claude attach` process or couldn't search for one |
| `attempts-used` | `leave` | the session's attempt count has reached 3; on a stopped or stalled session's line that is the count of bring-backs for the same cause whose wake was sent, or may have been, since a turn last ended normally |
| `daily-limit` | `leave` | the observer sent the session 6 wakes in the last 24 hours, one sent and not confirmed and an act still in flight each counting as one, whatever its attempt count reset to |
| `host-limit` | `leave` | the host began 12 acts in the last hour, across every session; an act refused before it stopped or woke anything isn't counted, unless a dialog's act was refused for `mode-changed` or `case-changed` |
| `person-active` | `leave` | a person was active in the session within the last 30 minutes |
| `unattributed-active` | `leave` | the session had an unattributed turn within the last 30 minutes: a human-labelled turn niwa can give to neither a person nor a program, or an entry that may be a person's and that niwa can't count, at the latest time it may have been written, so it is left alone as a person's would be |
| `too-soon` | `leave` | the dialog has stood less than 10 minutes since the pass that first saw it (a permission prompt that follows another is a dialog of its own, and one niwa can't tell from the last starts the time again), or, where a workspace `mode` command has `final_say`, since the session last turned auto (the answer's `since`, or niwa's own record's time when niwa's record decides), whichever is later. On a stopped session's line, its process died and this is the first pass in a row that finds it dead: the runner may be about to start it again itself |
| `nobody-there` | `would-act` | nothing above applies: `act` where acting is on, `would-act` where it's off and the workspace configures no command the watcher would ask first; where it configures one, the line is `leave` with `mode-not-asked` instead |
| `outcome-lost` | `cant-tell` | the observer restarted during an act, so the act's outcome is lost, and no wake is owed for it: the session was running again, or stopped after a turn that began since and ended by itself, or nothing shows that the act stopped it, which leaves a mark; no attempt is counted |
| `wake-stale` | `cant-tell` | a pending wake was cleared without a wake: the session is no longer stopped on the turn the stop recorded, its instance is gone, or the wake is 24 hours old |
| `stopped-on-purpose` | `leave` | somebody stopped the session with `niwa stop`, and nobody has taken it up again since with a turn typed in it, an answer to a permission prompt, `niwa retask` or `niwa resume`; it is neither stopped nor woken, and a wake it was owed is dropped |
| `release-unknown` | `cant-tell` | somebody stopped the session with `niwa stop`, and niwa can't tell whether anybody has taken it up again since: something after the stop doesn't say who sent it, or the session's transcript or ledger couldn't be read or doesn't reach back to the stop; it is neither stopped nor woken, and a wake it was owed is dropped |
| `stop-note-unreadable` | `cant-tell` | the session's stop note is there and couldn't be read, so whether `niwa stop` stopped it is unknown; it is neither stopped nor woken, and a wake it was owed is dropped |
| `disarmed` | `leave` | the observer turned acting off on this host itself; the line names the condition that failed: one of the summary's four accuracy conditions, or `ledger-missing` when a delivered wake found no observe entry in the delivery ledger or the ledger couldn't be read; acting stays off until the marker is removed. On a session's line it is an act that acting being turned off (by the observer or by `niwa observe disarm`) refused before it stopped or woke the session |
| `no-authority` | `cant-tell` | niwa's authority check (`niwa authority check`, asked about the point `observe-unstick`) refused the act, before its stop or before its wake: the session isn't its instance's dispatched session with a usable authority record, or its level gives that point to its dispatcher or a person rather than to the session itself. The watcher is neither, so it leaves the session to whoever decides for it, counts no attempt, and tries again no sooner than 10 minutes later, since authority can change in place. An act refused after its own stop leaves the session owed a wake, which the next pass decides about |
| `authority-unreadable` | `cant-tell` | niwa's authority check couldn't answer for the session (its mapping or the authority policy couldn't be read), so the act was refused, before its stop or before its wake; an act refused after its own stop leaves the session owed a wake |
| `transcript-undecided` | `cant-tell` | the session is recorded at a permission prompt from Claude Code's status record alone (`status-record-permission`), while its transcript grew with no call pending or couldn't be read; the table isn't run, the session's kept state is left as it is, and the observer decides again once the transcript settles the prompt |
| `workspace-held` | `leave` | a command the workspace configures under `[session.answers]` held the session: `mode` (without `final_say`) answered `interactive`, `leave-standing` answered `leave`, or a reason it gave hasn't gone; the line names the question, the command and the reason. Under `final_say` a `mode` command's `interactive` reads `interactive`, since its answer is the session's mode |
| `mode-not-asked` | `leave` | nothing niwa reads keeps the session where it is, and the workspace configures a command under `[session.answers]` that the watcher asks before it moves one: any of `mode`, `leave_standing`, `reason_gone` and `needs` for a dialog, `mode` alone for an owed wake. Acting is off, so no command was started and none of its secrets looked up. What it would have answered isn't known, so the line doesn't say `would-act`. A stopped or stalled session's line would carry it for `mode`, whether or not acting is on, since nothing brings one back yet; no such line carries it yet |
| `answer-failed` | `cant-tell` | a workspace answering command exited non-zero or couldn't be started; the session is left as it is, and the line names the question and the command, and quotes the last line it wrote to stderr |
| `answer-timeout` | `cant-tell` | a workspace answering command ran past its time limit and was killed with its process group, or the time left in the pass or act couldn't fit it (detail `pass budget spent`); the session is left as it is, and a skipped ask goes first on the next pass |
| `answer-undecided` | `cant-tell` | a workspace answering command answered `undecided`; the session is left as it is |
| `answer-unreadable` | `cant-tell` | a workspace answering command's answer couldn't be read: not one JSON object, over 64 KiB, an answer word the question doesn't take, a `session_id`, `call_id` or `question` that doesn't echo the request, a `leave` with no reason, or, from a `mode` command with `final_say`, an `auto` with no valid `since` |
| `mode-changed` | `cant-tell` | an act's re-check asked the workspace's `mode` command (with `final_say`) again and its answer says the session turned auto later than the pass that decided the act read: the mode changed between the decision and the act, so the act is refused before the stop or the wake, and the next pass decides again. An act that only finishes a wake the session was already owed is tried again no sooner than 10 minutes later instead |
| `case-changed` | `cant-tell` | an act's re-check read the workspace's `needs` read and the dialog's pending calls again, and the dialog's case is no longer the one the pass that decided the act saw: the act is refused before the stop or the wake and the next pass decides again |
| `dialog-changed` | `leave` | an act's last look before the stop found the session on another dialog than the one the pass decided on, or on none: another prompt, another question, or one become the other |
| `wait-word-unknown` | `cant-tell` | an act's last look before the stop found the session waiting on something the listing names with a word niwa doesn't know |
| `answers-config-unreadable` | `cant-tell` | the workspace's `.niwa/workspace.toml` exists but couldn't be read or parsed, so its `[session.answers]` couldn't be; no command starts |
| `lineage-unreadable` | `cant-tell` | an idle worker's dispatch lineage couldn't be read, so its parent couldn't be named |
| `parent-unknown` | `leave` | an idle worker's lineage names no parent niwa can check: no parent link, a link whose source isn't `observed` or `keyed`, a `keyed` link with a `mapped_session_id`, or a parent that isn't a Claude session; written only when it ends a line before it |
| `parent-live` | `leave` | an idle worker's parent still has its job entry; written only when it ends a line before it |
| `parent-cant-tell` | `cant-tell` | an idle worker's parent's job entry, or the jobs directory, couldn't be read |
| `parent-gone-waiting` | `leave` | an idle worker's parent has had no job entry for less than 10 minutes; the line names the parent |
| `question-owner-unconfigured` | `leave` | an idle worker's parent is gone, but its workspace configures no `[session.answers.question_owner]` command, so niwa holds no record of a question and leaves the worker alone |
| `no-open-question` | `leave` | an idle worker's parent is gone, and the workspace's `question-owner` command answered `none`: the worker has no open question waiting on a session |
| `owner-live` | `leave` | an idle worker's parent is gone, and the workspace's `question-owner` command answered `owned`: a session after the parent, such as a successor, owns its questions now; the line names the owners |
| `ancestor-live` | `leave` | the workspace's `question-owner` command answered `orphaned`, but a session above the parent in niwa's lineage still has its job entry; the line names it |
| `ancestor-cant-tell` | `cant-tell` | the workspace's `question-owner` command answered `orphaned`, but a session above the parent couldn't be read or isn't a Claude session, or the walk up niwa's lineage couldn't finish (`walk`); the line names it |
| `orphaned` | `would-act` | an idle worker's parent has had no job entry for 10 minutes, the workspace's `question-owner` command answered `orphaned`, and no session above the parent is left; the line names the parent, the message (`orphan-return`) and the questions. Nothing is sent: the observer records what it would tell the worker |
| `state-unreadable` | `cant-tell` | an idle worker's kept state couldn't be read; written once per observer run, and the file is left as it is |
| `over-unreadable` | `cant-tell` | whether a stopped or stalled session's unit is marked over couldn't be read: its mark, the ledger beside it, its `.niwa` directory or the instance's creation time couldn't be |
| `over` | `leave` | a stopped or stalled session's unit is marked over, so its work is done and the removal pass takes it from there |
| `retask-stopped` | `leave` | a `niwa retask` stopped the session to wake it, and no turn is known to have come since; the command has already said the wake didn't go through, and whoever ran it decides what's next |
| `stop-not-ruled-out` | `cant-tell` | the session has no live process, and the runner's record of the stop doesn't rule out that somebody made it; the line's `settle` is the runner's word for how the job ended, or for an earlier end niwa couldn't rule out |
| `handover` | `leave` | the stop handed the session's work to a successor; no line carries it yet |
| `context-full` | `leave` | the session ran out of context, which a wake can't fix; no line carries it yet |
| `stalled-on-person` | `leave` | the session ended a turn on an error while a person's answer was owed to it: it has an open question or a block record, or it was last seen on a dialog or waiting on an answer |
| `waiting-on-person` | `leave` | the session was retired, died or was stopped by a host restart while a person's answer was owed to it in the same way, and its last turn didn't end on an error |
| `needs-person` | `leave` | the session's last request failed in a way only a person can fix: a failed sign-in (`authentication_failed`), or a request that was refused (`invalid_request`) |
| `reset-unknown` | `cant-tell` | the session hit a usage limit, and its error line gives no reset time niwa can use: none, one no later than the error, or one more than 8 days after the error or after the pass |
| `cause-unknown` | `cant-tell` | niwa can't tell what stopped the session, how its last turn ended, or whether a person's answer is owed to it; also a session the listing holds more than one row for, such as a stopped one that is open in another program too, since niwa can't tell whether it runs |
| `wake-owned` | `leave` | the wake pass has a wake of its own waiting for the session: one it has claimed, one held for the quiet time after a person's turn, or after an entry that may be a person's and that niwa can't count, or one held for a process or a terminal that is gone now. Each stops counting once the wake's record has said the same for 60 minutes; a record niwa can't read, or one with a word it doesn't know, counts for as long as it's there |
| `gave-up` | `leave` | 3 tries in a row to bring the session back ended without a delivered wake |
| `retry-wait` | `leave` | a try to bring the session back ended without a delivered wake less than 30 minutes ago |
| `before-reset` | `leave` | the session hit a usage limit, and the pass is earlier than 2 minutes after its reset time (the line's `resets`) |
| `backing-off` | `leave` | the session's request failed on a server error, and its wait since it was first seen isn't over: 5 minutes with no attempt counted, 15 with one, 45 with two |
| `no-work` | `leave` | the session stopped while idle, and nothing is queued for it |
| `queue-unreadable` | `cant-tell` | the session stopped while idle, and whether anything is queued for it couldn't be read, or its job record doesn't say |
| `holder-unreadable` | `cant-tell` | nothing above applies, and whether another program has the session open or is driving it couldn't be read; niwa has no way to read that yet, so every session that gets this far ends here |
| `held-elsewhere` | `leave` | nothing above applies, and another program has the session open or is driving it; no line carries it yet |
| `usage-limit` | `would-act` | a session stopped or stalled on a usage limit whose reset time has passed would be brought back; no line carries it as a reason yet |
| `request-failed` | `would-act` | a session stopped or stalled on a server error would be brought back; no line carries it yet |
| `host-restarted` | `would-act` | a session that was working when its host restarted would be brought back; no line carries it yet |
| `idle-retired` | `would-act` | a session that stopped while idle and has work queued for it would be brought back; no line carries it yet |
| `process-died` | `would-act` | a session whose process died would be brought back; no line carries it yet |
| `work-in-flight` | `leave` | a live stalled session still has work of its own running, which a stop would end; no line carries it yet |
| `in-flight-unreadable` | `cant-tell` | whether a live stalled session still has work of its own running couldn't be read; no line carries it yet |
| `cause-changed` | `leave` | right before a session was to be brought back, its cause was no longer the one decided on; no line carries it yet |
<!-- decision-reason-table:end -->

The observer keeps what it has to remember across its own restarts under
`~/.niwa/observer/unstick/`, a directory only its owner can reach. Each
session it decides for has a file named for its id (schema
`niwa.observe.unstick/v1`): the dialog it stands on and `first_seen`, the
time of the first pass that saw it there, `prompt_id`, which permission
prompt that was, `last_dialog`, the time of the
latest pass that saw it on any dialog, with the attempt count, the latest
attempt's time, the times of its delivered wakes in the last 24 hours,
the start of an act still in flight and `refused_at`, the time an act on the
dialog was refused before it stopped or woke anything (a pending wake has its
own). The dialog's wait is measured from
`first_seen` against the pass's clock, so an observer stopped and started
again measures from the time written before the restart. A pass that finds
the session on no dialog drops the dialog and its time, and the next dialog
counts from its own first pass. A permission prompt that follows another with
no such pass in between counts from its own first pass too. `prompt_id` is a
digest of the time Claude Code last changed the session's status, of the status
record's `waitingFor` and of the ids of its open calls and its subagents', and
holds nothing a call says. When niwa can't read one of them, it can't tell
whether the prompt is the same, and the time starts again. A question that
follows another shares its time. The wakes stay, so the daily limit holds
whatever the attempt count resets to. `host.json` beside them (schema
`niwa.observe.unstick-host/v1`) holds the times of the acts the host began
in the last hour. A file that can't be read gives `cant-tell` with
`attempts-unreadable` and is left exactly as it is. A session's file goes
with its marker, when the session is recorded finished or gone and no
[dropped wake](#a-dropped-wake) keeps both. Members of the file, of its
`pending_wake` and of its `dropped_wake` that this niwa doesn't know are
written back as they were read. A niwa from before the mark doesn't do that:
when it writes the file, the mark is gone.

The same file keeps, under `bring_back`, what a stopped or stalled session's
line needs: the stop's cause and the time of the first pass that saw it, the
last decision written about it, and `last_live`, what the session was doing
when a pass last saw its process. It also has room for the bring-backs tried
per cause and the ones that ended without a delivered wake, and holds how long
the wake pass's record has said the same about a wake of its own. A pass that
finds no dialog leaves these alone, and a restart of the observer does too.

## Stopped and stalled sessions

A dispatched session that stopped without finishing, or that stands idle on an
error, gets a decision line too: what stopped it, and whether it would be
brought back. The observer only records this. It brings no stopped session
back on any host, armed or not, so the line never says `act`.

The line is written when the decision, its reason or the reset time changes, or
when a [turn in doubt](#doubtful-turns) comes to be behind the reason, no longer
is, or is another kind of one. Passes that find the same as before write
nothing, across a restart of the observer too, with one exception: after a
restart, a line whose reason is `activity-unreadable` or
`unattributed-unreadable` is written once more. A new cause or settle word alone
writes no line either, so the last line can name an older one. A session that
finished, or that the runner no longer lists, gets none.

The cause is the first of these that applies. Everything that could be
somebody's own stop comes before anything that is brought back, so a usage
limit at the end of a transcript never hides a stop:

1. A `niwa stop` stands, or niwa can't tell whether it was released
   (`stopped-on-purpose`).
2. The stop note can't be read (`cause-unknown`).
3. The session is listed more than once (`cause-unknown`).
4. A niwa retask stopped it (`retask-stopped`).
5. It has no process, and a stop by somebody can't be ruled out
   (`cause-unknown`).
6. The observer couldn't tell the session's class (`cause-unknown`).
7. A person's answer is owed to it: `stalled-on-person` when its last turn
   ended on an error, `waiting-on-person` when it has no process and its last
   turn didn't.
8. niwa can't tell whether an answer is owed, or can't read how the last turn
   ended (`cause-unknown`).
9. Its last turn is the usage-limit error (`usage-limit`, or `reset-unknown`
   with no reset time niwa can use).
10. Its last turn is a failed request: `request-failed` for a server error,
    `needs-person` for a failed sign-in or a refused request, and
    `cause-unknown` for an error niwa doesn't know.
11. The host restarted under it: `host-restarted` when it was last seen
    working, `idle-retired` when it was last seen idle, and `cause-unknown`
    when niwa doesn't know what it was doing.
12. The runner retired it while it was idle (`idle-retired`).
13. Its process died (`process-died`).
14. Anything else (`cause-unknown`).

This table says what each cause word means. Its rows aren't in the order
they're checked: `cause-unknown` is last here and covers several of the checks
above.

<!-- cause-table:begin -->
| Cause | Would be brought back | Meaning |
|-------|-----------------------|---------|
| `stopped-on-purpose` | no | somebody stopped the session with `niwa stop`, and nobody is known to have taken it up again since |
| `retask-stopped` | no | a niwa retask stopped the session in order to wake it, and no turn is known to have come since; the command that did it has already said the wake didn't go through |
| `handover` | no | a handoff record says the stop handed the work to a successor; nothing writes such a record yet, so no line carries this word |
| `context-full` | no | the session ran out of context; niwa has no way to read that yet, so no line carries this word |
| `stalled-on-person` | no | the session ended a turn on an error while a person's answer was owed to it, whether its process is still there or not |
| `waiting-on-person` | no | the session was retired, died or was stopped by a host restart while a person's answer was owed to it, and its last turn didn't end on an error |
| `usage-limit` | yes | the session's last turn is the runner's usage-limit error, with a reset time niwa can read; it is due 2 minutes after that time |
| `reset-unknown` | no | the session's last turn is the runner's usage-limit error, and it gives no reset time niwa can use: none at all, one no later than the error itself, or one more than 8 days after the error or after the pass |
| `request-failed` | yes | the session's last turn is a server error a retry can fix; it is due 5 minutes after it was first seen, 15 after one bring-back that didn't hold and 45 after two |
| `needs-person` | no | the session's last turn is a failed request only a person can fix: a failed sign-in, or a request that was refused |
| `host-restarted` | yes | the host restarted while the session was working; it is due at the first pass after that |
| `idle-retired` | yes, once work is queued for it | the runner retired the session while it was idle, or the host restarted while it was |
| `process-died` | yes | the session's process died with no host restart; it is due at the second pass in a row that finds it dead |
| `cause-unknown` | no | niwa can't tell what stopped the session, whether it stopped at all when it is listed more than once, or whether a person's answer is owed to it, or can't rule out that somebody stopped it; the reason says which where it can |
<!-- cause-table:end -->

**A stop somebody may have made.** A `niwa stop` nobody has released is
`stopped-on-purpose`, by the check [What a niwa stop
holds](#what-a-niwa-stop-holds) describes. The runner's own stop leaves no such
note, so the observer reads the runner's record instead. It rules out a stop
by somebody only when the listing doesn't show the session as `stopped`, the
part of the daemon log it reads, the last 4 MiB, holds the job's last start,
and the log's last word is that the process crashed, that the daemon retired it
and then settled it done, or that it started and never settled. A retirement or
a crash counts only if the log shows no other end since that start: a kill, a
settle niwa doesn't know, or done with no retirement before it. An earlier
retirement or crash isn't such an end, so a job that crashed twice still rules
out a stop. A line that retires a job already settled changes nothing. Anything else is `cant-tell`
with `stop-not-ruled-out` until the session runs again, whatever the transcript
ends on, and the line's settle word names the end niwa couldn't rule out.

The observer reads the stop note twice, once for a retask's note and once for a
`niwa stop` that stands. A note the first read can't read, or one that is
written, changed or removed between the two, is `cant-tell` with
`stop-note-unreadable` for that pass, unless the second finds a stop that
stands.

**A usage limit.** The session is due 2 minutes after the reset time its error
line gives. The error can carry the time in two places; when they differ, the
later one counts. A reset time counts only when it's later than the error and
no more than 8 days after both the error and the pass's clock. Without one
the session is `cant-tell` with `reset-unknown`. A stalled session can run into
its limit again while it waits; the newest error's reset time is the one that
counts, and a line is written when it moves.

**A person's answer.** An answer is owed when the session's job record holds an
open question or a block record, or when the session was last seen on a dialog
or with a turn that ended on a question. For a session that stalled, what it
was doing before the stall counts. A stated need alone doesn't make an answer
owed, since the runner writes one for a session its usage limit stopped, but it
leaves the question open when niwa never saw what the session was doing.

**A failed request.** A server error is retried on its own clock, counted from
the first pass that saw the stop: due after 5 minutes, after 15 when one
bring-back didn't hold, after 45 when two didn't. A session that stalled on an
error and then crashed, was retired or went down with its host keeps the
stall's cause and its wait.

**A restart, a retirement, a crash.** A session its host's restart stopped at
work is due at the first pass after it. One that was idle has nothing to come
back for until work is queued for it, which the pass reads from the count of
queued messages in its job record. A crash is `too-soon` on the first pass that
finds it and due on the next, since the runner often starts such a session
again by itself.

**Listed twice.** A stopped session that is also open in another program shows
as two rows with one id. niwa can't tell whether it runs, so it is `cant-tell`
with `cause-unknown` and never due, unless a `niwa stop` stands, which still
reads `stopped-on-purpose`.

The decision is the first of these that applies:

1. A fact couldn't be read: the over mark, the mode, the wait record, the kept
   state, a person's last activity, the last unattributed turn, in that order.
   In a transcript too long to read whole, the last two count as read, with
   nobody there, once no turn niwa couldn't reach can be newer than 30 minutes
   ([the rule](#long-transcripts)).
2. The session's unit is marked over (`over`).
3. The session isn't in auto mode (`interactive`).
4. The cause is one that is never brought back. The line gives its reason.
5. The session holds a wait record (`held`).
6. The [wake pass](#waking-a-session-whose-wait-came-true) has a wake of its
   own waiting for it (`wake-owned`).
7. It was brought back 3 times for this cause (`attempts-used`), 3 tries in a
   row ended without a delivered wake (`gave-up`), or the last such try is less
   than 30 minutes old (`retry-wait`).
8. The observer sent it 6 wakes in the last 24 hours (`daily-limit`), or the
   host began 12 acts in the last hour (`host-limit`). Both count the acts on
   dialogs, and leave out one refused before it stopped or woke anything
   (with two exceptions, below).
9. A person was active in it within the last 30 minutes (`person-active`), or
   a turn that may be a person's, or [an entry niwa can't
   count](#uncountable-entries), came within them (`unattributed-active`).
10. It isn't due yet (`before-reset`, `backing-off`, `too-soon`, `no-work`), or
    whether work is queued for it can't be read (`queue-unreadable`).
11. Another program has it open or is driving it (`held-elsewhere`), or that
    can't be read (`holder-unreadable`). niwa has no way to read it yet, so a
    session that gets this far is always `holder-unreadable`.
12. Nothing keeps it down: `would-act`, with the cause as the reason.

The observer brings nothing back yet, so there are no tries to count, and
`attempts-used`, `gave-up` and `retry-wait` come up once it does.

No command of the workspace's is asked about a stop, on an armed host either:
nothing brings a session back yet, so the answer would change nothing. The
mode at the third check is niwa's own record. Where nothing keeps a session
down and the workspace has a [`mode` command](#the-mode-command), its line
would be `leave` with `mode-not-asked` instead of `would-act`.

[program-results.md](program-results.md#stop-causes) lists the cause and
reason words for programs that read the record.

## Turning acting on and off

Acting is off on every host until a person turns it on there:

```
niwa observe arm --guard-reads-wake-record
```

**Arming is a person's decision.** Before anything else, `arm` places its
caller the way [Placing the
caller](authority-grants.md#placing-the-caller) describes, and goes on only
for a person at a terminal, outside every agent session. A dispatched
session, which carries a caller key, is refused, and so is a caller with an
agent among its ancestors after it removed every identity variable. A
caller niwa can't place is refused too: one with no controlling terminal,
one whose ancestors can't be read, and a person on a host whose `/proc` is
mounted with `hidepid`. Each refusal names what niwa saw, writes nothing, and
tells an agent to ask a person to arm the host. What a placement can't catch
is listed once, in [What placement leaves
open](authority-grants.md#what-placement-leaves-open).

`arm` then scores the record once, as `niwa observe summary` does, and
refuses unless all four accuracy conditions hold (see [Correcting the record
and scoring it](#correcting-the-record-and-scoring-it)). It exits non-zero,
names each condition that fails, and writes nothing. It also refuses
without `--guard-reads-wake-record`. When both pass, it shows a code on the
controlling terminal, the same prompt `niwa retire --override-not-over`
uses, and goes on only once you type it; a code that doesn't match, or no
terminal to ask on, refuses and writes nothing. Above the code it says how to
switch acting off again. A person isn't asked for a code for an arm the
record or the flag would refuse anyway. On success it writes
`~/.niwa/observer/armed`, 0600 in the 0700 observer directory and
renamed into place, with schema `niwa.observe.armed/v1`: `armed_at`, the
summary that passed, `guard_ack` and `armed_by`, who armed the host: the
operating-system `user` who ran `arm`, niwa's configured `principal`, when
one is set, and `attribution`, niwa's placement of the caller, whose `kind`
is `person` (see [Attribution](program-results.md#attribution)). `arm` refuses when it can't name the user, when niwa's global
config can't be read, and when the config declares a principal that isn't
valid; it never arms under a principal it couldn't read. It also removes a
ledger latch left from an earlier disarm (see [Acting on an armed
host](#acting-on-an-armed-host)), and refuses when it can't.

**Switching acting off.** Killing the watcher doesn't switch acting off: a
later niwa command starts it again, and it reads the same marker. To switch
it off, run:

```
niwa observe disarm
```

`disarm` removes the marker, and succeeds on a host that isn't armed. The
watcher starts nothing new from then on. A stop or a wake it is already
carrying out still finishes. When that is a stop, the wake after it is refused
`disarmed` and the session stays stopped. To get a session the watcher left
stopped going again, run `niwa retask <name> "<what to do next>"`. Unlike
`arm`, `disarm` is open to every caller, an agent session included, since
turning acting off only leaves sessions where they are.

A marker written before `armed_by` existed, or by a niwa older than 0.55.0,
which recorded no `attribution` in it, reads as unarmed. So a host armed
before the upgrade to 0.55.0 or later stops acting until a person runs `niwa
observe arm` again; the pass says so once in the observer's log, and until
then every decision that would act reads `would-act`, or `leave` with
`mode-not-asked` where the workspace configures a command the watcher would
ask first (see [Workspace answers](#workspace-answers)). Nothing is carried
over from the old marker: the new `arm` checks the record and asks for the
code as any arm does.

**The guard flag isn't checked.** `--guard-reads-wake-record` is your
statement that shirabe's question guard on this host reads niwa's wake
record, the ledger in [the session-state
file](program-results.md#the-session-state-file). Don't arm before it does:
a worker the observer wakes could open a question, and a guard that doesn't
read the ledger lets it through as a turn a person typed. niwa doesn't
verify the statement, and the daily re-check below doesn't cover it. If the
guard stops reading the wake record, because it regressed or the host's
shirabe changed, run `niwa observe disarm`.

**Workers without sandbox write restrictions are a risk you take on.** The
limits and the marker rest on workers being unable to write `~/.niwa/` and
the workspace root's `.niwa-launch/session-state/` (see the
[deny list](ephemeral-session-instances.md#what-to-deny-the-agent-writes-to)).
On a host whose dispatched workers can write there, a worker can rewrite or
delete the wake ledger and clear its own limit history. The `ledger-missing`
check looks only after a wake the observer delivered, and turns acting off when
that wake's entry isn't in the ledger. A ledger deleted at another time, or
rewritten, goes unseen. niwa doesn't refuse to arm such a host; decide for each host
whether that risk is acceptable before you arm it.

**Every pass reads the marker strictly.** A marker that doesn't parse, has
another schema, lacks `guard_ack`, names no `armed_by` user, doesn't record
a person in `armed_by.attribution` or isn't a private file of yours reads as
unarmed, and the pass says so once in the observer's log.

**The daily re-check.** Once a day the pass scores the record again. If a
condition no longer holds, it removes the marker and writes one decision
line with reason `disarmed` that names the first failing condition, in the
summary's order, in `condition`. When the record still passes, the check's
time goes into `~/.niwa/observer/armed-check.json`, so an observer that
restarts doesn't check again before the day is up. A clock set back past the
last check brings the check forward. A record that can't be scored leaves
acting off for that pass, and the next pass tries again.

## Acting on an armed host

On an armed host, where the decision table ends in acting, the observer gets
the session moving through `niwa retask`'s path, as its own caller: it stops
the session, which declines every open call, and wakes it in place under the
same session id with one fixed message. The message says the observer
stopped the session because a dialog stood with nobody there, that nothing
was approved and no question was answered, that the worker shouldn't
retry the declined call, and that background commands, monitors, timers and loops
it had started may be gone, so it should check what is still there and start again
only what is missing, still needed and safe to repeat. Nothing in this path
approves a call, answers a question or writes a permission decision.

The act runs beside the pass loop, so a pass is never held up by it, and a
session has at most one act at a time. Before it starts, the act is recorded
in the session's unstick state as `in_flight` and counted in the host's act
history, so the limits count it even while it runs. Retask's own checks
apply as they do to `niwa retask`: the saved options, the host's dispatch
permission mode, the stop and settle, and the wake check. A session on a
permission prompt that holds a wait record is still acted on when every
open call is a permission prompt; a held session with an open question is
refused `held-for-person`, which the decision line records as `leave` with
`held`. A session that a program hosting Claude Code holds, itself or through
its instance, is refused too, as every command refuses it: the line is
`cant-tell` with `held-by-program`.

Just before the stop and again just before the wake, the act reads the
session's facts once more and refuses with the table's own word when one no
longer allows it: an unreadable mode, wait record or person activity, an
unreadable time for the last unattributed turn (`unattributed-unreadable`, or
`turn-in-doubt` where a wake is owed), a session no longer in auto mode, a held
session on a question dialog, a
person active within the last 30 minutes, or an unattributed turn or an entry
niwa can't count within the last 30 minutes (`unattributed-active`). These are
the facts the pass decides on, read by the same rules. The decision line records the
refusal with that word. The act also checks that acting is still on: when
the host was disarmed after the act was queued, by the observer or by
`niwa observe disarm`, the act is refused `disarmed` before it starts,
before the stop or before the wake, whichever it reaches first.

**The authority check.** Before retask's path reads anything, and again just before the stop
and just before the wake, the act asks niwa's authority check about the
session, the same lookup `niwa authority check` makes, for the decision point
`observe-unstick`. The act goes ahead only when the session is its instance's
dispatched session with a usable authority record (state `bound`) and its
level gives that point to the session itself (decider `session`, the
`autonomous` level). Anything else refuses the act with `no-authority`: a
session started by hand, one whose record is missing or unusable, and a
`supervised` or `strict` session, whose decisions belong to its dispatcher or
to a person. The watcher is neither, and arming a host doesn't widen what a
session's own authority allows, so it leaves those sessions to whoever decides
for them. A check that can't answer (a mapping or policy that can't be read)
refuses with `authority-unreadable`. The line doesn't say which of these a
`no-authority` was; `niwa authority check --session <id> --point
observe-unstick` run in the session's instance gives the answer the act
read. After a person changes a session's authority, it can take up to 10
minutes until the observer tries the session again (below). An act refused
just before the wake has already stopped the session, which is owed a wake
like any other stop without one (below): each later try asks the check
again, and the pending wake is dropped as `wake-stale` once it is a day old.

When the act has an outcome, the next pass, which comes early once it does,
writes the act's decision line:

- **Delivered.** `act` with `nobody-there` and outcome `delivered`. The
  attempt count goes up by one, and the wake counts against the session's
  daily limit. The observer then looks for the wake's `observe` entry in the
  session's ledger, dated within the act. When it isn't there, or the ledger
  can't be read, the observer turns acting off on the host, as the daily
  re-check does, with a `disarmed` line whose `condition` is
  `ledger-missing`. Before it removes the marker it writes
  `~/.niwa/observer/ledger-latch.json` (schema
  `niwa.observe.ledger-latch/v1`), and it removes that file only once the
  marker is gone. Every pass reads the file, so when the marker can't be
  removed, acting stays off, in that observer and in any observer that
  restarts after it, and each pass tries again until the marker is gone. A
  latch file that is there but can't be read keeps acting off too. A latch
  left after its marker went (the observer stopped between the two removals)
  gets one more `disarmed` line with `ledger-missing` from the next pass,
  which then removes it; `niwa observe arm` removes one too. While an act
  holds the instance lock, the lock's holder names the observer and the user
  who armed the host.
- **Refused or failed.** `leave` or `cant-tell` with the hook's word, or
  `cant-tell` with retask's state word or `held-by-program`. No attempt is
  counted. A wake that was sent but couldn't be confirmed (`copy-started`,
  `copy-left`, `copy-kept`, `wake-unconfirmed`, `woke-with-drift`) counts
  against the daily limit and is never sent again. `open-elsewhere`, a session another program has open,
  is not one of those: no wake was sent. An act that was refused before it
  stopped or woke anything doesn't count toward the host's 12 acts an hour,
  and the observer tries the same dialog again no sooner than 10 minutes
  later, once the table still says `act`. Until then, as long as the table
  says so, it writes no further line for it and doesn't ask the workspace's
  `leave_standing` command about it. The wait belongs to that dialog: another
  dialog in the same session doesn't wait for it, though a new permission
  prompt waits its own 10 minutes from the pass that first saw it, and a
  question niwa finds no other call for shares the wait of the question before
  it. Three words differ. After
  `mode-changed` or `case-changed` the next pass reads the mode and the case
  again and decides from them, with no wait, and the act does count, so the
  hourly limit bounds a session whose case keeps changing. `disarmed` starts
  no wait either, since it is about the host. An act whose stop failed or
  couldn't be confirmed counts, and so does one whose outcome was lost in a
  restart.
- **The stop command failed** (`stop-failed`). The session may be running, or
  stopped by the act or by a person. It is owed no wake: the state keeps
  [a mark](#a-dropped-wake) with `turn-unproven`, which goes when a pass sees
  the session running. When the state already holds a mark whose stop took
  effect, that one stays instead and names the earlier stop. The watcher
  doesn't wake a session that did stop; `niwa retask` does. An act that was finishing an owed wake stops nothing, so
  none of this applies to it.
- **Stopped without a wake.** The session is owed one, a pending wake that
  notes when the stop settled and the transcript's last turn. A later pass
  finishes it with no second stop, once the decision table allows it again
  (with the answer of a mode command that has `final_say` as the mode),
  and only while the session is still stopped on that same turn with its
  job entry. A try refused with no wake sent waits the same 10 minutes before
  the next one and doesn't count toward the host's 12 acts an hour. Meanwhile
  a pass writes no line while the table says `act`, and its usual line once
  the table says anything else. `mode-changed` and `case-changed` are no
  exception here, as they are for a dialog. After `mode-changed` the next pass
  still asks the mode command again and decides from the new `since`; the wake
  is tried again once both waits are over, 10 minutes from the refusal and 10
  from that `since`. `disarmed` starts no wait here either. A session that
  went on, finished, is gone, or whose wake is a day old has its pending wake
  dropped with a `cant-tell` line, reason `wake-stale`, and is left for a
  person. That is also what becomes of a wake owed to a session that a program
  hosting Claude Code holds for a day or more: it is refused while the hold
  lasts, and dropped with a `too-old` mark once it is a day old. A session somebody stopped with `niwa stop` in the
  meantime has it dropped too, with a `leave` line, reason
  `stopped-on-purpose`, or a `cant-tell` line, reason `release-unknown` or
  `stop-note-unreadable`, and stays down ([niwa stop](#what-a-niwa-stop-holds)).
  Either way the state keeps [a mark](#a-dropped-wake) that the session's work
  was cut off.

After a stop, the dialog the act was for is forgotten: a dialog the session
stands on later waits its own ten minutes.

**When the attempt count goes back to zero.** A session's count returns to
zero when a person was active in it after its latest attempt, when a pass
after that attempt records it as a turn that ended with nothing waiting on a
person, or when 30 minutes have passed since that attempt with no pass
recording it on a dialog. A pass that records it as working right after a
wake changes nothing, so a worker that comes back to the same prompt after
every wake still reaches 3 attempts and is left alone. Only the count goes
back: the delivered wakes and the host's acts stay, so the daily and host
limits hold whatever the count is. An unattributed turn never sends the
count back: it leaves the session alone for 30 minutes as a person's turn
does, but a resume the observer itself made reads as unattributed too, and
a reset would only let the observer act more.

**A state that can't be read when the outcome comes.** The outcome waits:
no decision line is written, the session keeps its act's place, and the
first pass that can read the state settles it. The act's `in_flight` is
never left behind to be read as an outcome a restart lost.

**An observer that restarts mid-act.** An `in_flight` with no act behind it
is an act a restart lost, and nothing recorded whether it stopped the session.
What the session is left with depends on what the next pass finds:

- The session is running, or its transcript shows a turn since `in_flight` that a
  person or a program began (`human` or `sdk`) and the model ended itself, with
  nothing cut off or unanswered after it: no new wake is owed.
- It is stopped, it holds a `pending_wake`, and no turn shows since `in_flight`:
  that wake stays, since its stop was recorded.
- It is stopped, no turn shows or the last one was cut off, and its stop note
  says that the act stopped it: it is owed a wake built from `in_flight` and its
  transcript's last turn. That wake takes the place of a `pending_wake`, which
  the lost act most likely delivered. A keep-alive's turn that ended well after
  the cut doesn't change that. When the last turn can't be read, the wake carries
  the time of this pass, and the same pass drops it, with a `turn-unknown` mark.
- Anything else, and always when a person interrupted a turn and none of theirs
  followed: the stop may be a person's, and a wake would disturb them. None is
  owed, a `pending_wake` is dropped, and the state keeps a mark, as the next
  section says, with `turn-unproven` and the time the act began.

The stop note is the one niwa writes right before it stops a session for a
retask. It says that the act stopped the session when the watcher wrote it, at or
after `in_flight`, and the transcript shows no turn after it. niwa removes the
note once a wake is delivered. The daemon log and the session listing say that a
session was stopped, but not who did it.

In the first and last case the line is `cant-tell` with `outcome-lost`, and no
attempt is counted. A stopped session that still holds a `pending_wake` gets no
such line: the pass decides about that wake next.

The unstick state lives in `~/.niwa/observer/unstick/<session id>.json` and
the host's act history in `host.json` beside it, both 0600 in a 0700
directory.

<a id="a-dropped-wake"></a>
### A dropped wake

An act stops a session in the middle of its work. When the wake it owes the
session is given up on, the session looks like one that ended by itself. So the
state file keeps a mark, `dropped_wake`:

| Field | What it holds |
|-------|---------------|
| `stopped_at` | when the act's stop settled; if that wasn't noted, when the act began or ended, and for an act a restart lost, when it began or when the watcher found it |
| `turn_id` | the transcript's last turn at the stop, empty when it couldn't be read |
| `dropped_at` | when the wake was dropped |
| `why` | the reason, one of the words below |
| `unconfirmed_stop` | `true` when the stop failed, wasn't seen to settle, or settled in an act that ended without noting it, and no pass has seen the session stopped since; left out otherwise |

A `pending_wake` can carry `unconfirmed_stop` too. The words for `why`:

| Word | The wake was dropped because |
|------|------------------------------|
| `too-old` | it was 24 hours old |
| `turn-unknown` | the transcript's last turn at the stop couldn't be read |
| `transcript-unreadable` | the transcript couldn't be read right before the wake |
| `turn-unproven` | the transcript no longer ended on the turn the stop recorded, which alone doesn't show that a turn ran; or a restart lost an act or its stop command failed, and niwa can't tell its stop from a person's |
| `not-stopped` | the session was running again |
| `finished` | the session read finished |
| `entry-gone` | the session has no job entry left to wake |
| `wake-unconfirmed` | the wake was sent, and nothing showed that the session took it |
| `woke-with-drift` | the wake arrived, and retask stopped the session again because its saved options had changed; the mark is about that second stop, also when its command reported an error |
| `stopped-on-purpose`, `release-unknown`, `stop-note-unreadable` | somebody stopped the session with `niwa stop`, or niwa couldn't rule it out |

A program that reads the mark should count one with a word it doesn't know.

The mark only records. The watcher never stops or wakes a session because of
it, and writes no line about it.

**What ends a mark.** A turn that ran after the stop: a prompt labelled as
typed by a person or sent by a program (`human` or `sdk`), and the model's
answer to it, with no other prompt between the two. When the mark has no
`turn_id`, only the time tells what came after the stop, and more is asked: the
model has to have ended that turn itself (`stop_reason` `end_turn` on its last
answer), no turn after it may have been cut off or interrupted, no prompt after it
may be unanswered (a command Claude Code handles itself and its standard
output aside), and every line after it has to be readable.

Each pass looks, and reads the transcript again only when it has changed.
Another last line isn't enough, and neither is a session that is running. There
is one exception. A mark with `unconfirmed_stop` goes when a pass sees the session
running, since the stop then most likely never took effect. A pass that sees the
session stopped removes `unconfirmed_stop`, and the mark stays like any other.

A later act's stop takes the mark's place, with a wake owed or a mark of its own,
once that stop is known to have taken effect. Until then a mark without
`unconfirmed_stop` stays:

- When the later act owes a wake, the state holds both, the `pending_wake` about
  the later stop and the mark about the earlier one. A pass that sees the session
  stopped, finished or gone takes the later stop as having taken effect and
  removes the mark. It then goes on with the wake or, when the wake is given up,
  leaves a mark about the later stop. One that sees it running drops the wake,
  and the mark stays.
- When the later act owes none, as after `stop-failed`, only the mark about the
  earlier stop is kept, also when the later stop did take effect. After
  `woke-with-drift` with a second stop it is the other way round: a wake arrived
  since the earlier stop, so only the mark about the second stop is kept.

A mark that has `unconfirmed_stop` itself is replaced either way. When a session
goes on under a new id and both ids' states hold a wake or a mark, the state with
the later stop known to have taken effect wins, with both its entries. When
neither holds such a stop, the later stop wins. What the other state held is
dropped, a wake it owed included.

**A marked session that finished.** Its marker and state file stay while the
folder of one of its instances is there, or while niwa can't look at that
folder, so the watcher keeps running too. The same holds for a finished or gone
session that is still owed a wake, whose act isn't settled, or whose state file
can't be read. While an act is under way, both stay whatever became of the
instances.

A session's instances are the one its marker names, the one its session mapping
names, and the one of each launch record that holds its id. Until its launch is
composed, a program can register a session in a second instance, and the marker
goes on naming the first. Registering a session in an instance writes no launch
record. The watcher finds an instance without one only while its marker or the
session mapping names it, and the mapping names the last instance the session was
registered in.

Another instance made at the same path doesn't count: when its
`.niwa/authority.json` names another dispatch than the record that led there,
the session's own instance is gone. When that file is missing or can't be read,
niwa can't tell, and the instance there counts as the session's, so the marker
and the state file can stay longer than they need to. A session that goes on
under a new id keeps its dispatch, so it isn't taken for another one. When all
of a session's instances are gone, or the whole workspace root is, the marker
and the state file go.

Both also stay while niwa can't tell, because the session mapping or a launch
record that may be the session's can't be read. So one broken record can keep
the watcher running until somebody repairs or removes it. The line in
`~/.niwa/observer/watcher.log` names the session and the file. A broken launch
record doesn't count when its dispatch's lineage entry names another session,
or an instance that is gone. The marker and the state file stay as well when the
workspace root is there without its `.niwa` folder, since niwa can't read the
session mapping then.

**What this doesn't cover.**

- The watcher looks for the turn that ends a mark in the instance the marker
  names. It doesn't see a turn in the session's second instance, so the mark
  stays while that instance is there. `niwa destroy`, `niwa retire` and a
  removal pass look in the session's other transcripts too, so once that turn
  has ended, the mark no longer keeps the instance. Where they can't tell, the
  instance stays.

- When a stop took effect late, and somebody resumed the session without a
  prompt before the next pass, that pass sees it running. The mark goes, or is
  never made, although the work was cut off. The same goes for a session that a
  restart of the watcher found running after an act it lost.
- When a stop failed and the session finished by itself before the next pass, or
  a restart lost an act that never stopped the session, the session gets a mark
  although nothing was cut off. A stop can't be ruled out then.
- After an act a restart lost, a session whose last turn didn't end the usual
  way, as on an API error or the length limit, or with much written after it,
  counts as cut off, though it may not have been: it gets a mark, or a wake when
  the stop note says that the act stopped it. A session whose transcript can't be
  read in the pass that finds the lost act gets a mark too.
- After an act a restart lost, a session that niwa did stop gets only a mark, and
  no wake, when its stop note can't be read or is gone, when somebody retasked or
  stopped it with niwa since, when niwa can't rule out a turn after the note, or
  when a line's missing date or a clock set back hides when a turn ran. The same
  goes for a session that was woken and then cut off again, since a delivered wake
  removes the note. The mark keeps the instance, and `niwa retask` wakes the
  session.
- niwa tells a person's interruption from a stop by Claude Code's marker,
  `[Request interrupted by user`. In a trial with Claude Code 2.1.353, once each
  at a permission prompt, during a running tool and in the middle of an answer, a
  stop by niwa left no such marker and a person's Escape did. Other versions
  weren't looked at. If a version's stop leaves the marker too, every session a
  lost act stopped gets a mark and no wake there.
- When only the time tells what came after a stop, a turn that Claude Code began
  with a note of its own, with no label, counts as part of the turn before it. If
  that one was cut off and the later one ended well, the cut doesn't show. The
  other way round, a command or a notification with no label in the middle of a
  turn splits it, and the part before it counts as cut off. And where a build
  writes no `stop_reason`, every turn counts as cut off.
- When the clock is set back after a stop, and the mark about it has no `turn_id`,
  the turn cut off can end the mark. When a restart lost an act that was finishing
  a `pending_wake`, and only that wake's `turn_id` shows a turn since, the session
  gets a mark even if the turn ended well.
- When the pass that finds a lost act reads a transcript that is missing its last
  lines, as one still being restored, the turn cut off can end the old mark or owed
  wake once the lines are there.
- When somebody else wakes the session and that turn is cut off too, the turn
  still ends an old mark or owed wake that has a `turn_id`, and nothing records the
  new cut.
- When the watcher ended after writing its stop note and before recording the
  act's outcome, its stop never took effect, and the session stopped another way
  before the next pass, it is owed a wake:
  somebody used `claude stop`, or its process died, even after somebody answered
  the question it stood on. A `niwa stop` prevents that, and so does an
  interruption that left its marker. The wake still waits until the last activity
  of a person that niwa sees is 30 minutes old.
- A wake also stays owed when somebody resumes a stopped session without a
  prompt, or when Claude Code accepted the act's stop and the session kept
  running (`settle-timeout`), and somebody then uses `claude stop` before a pass
  has seen the session running. The watcher can wake a session that person
  stopped. The same wait applies, and a `niwa stop` prevents this too.
- A session whose stop command reported an error but worked gets only a mark and
  no wake. `niwa retask` wakes it.
- When no watcher runs any more, nobody clears a mark. It stays until the
  session gets a prompt, answers it, and a watcher looks again, or until a
  person removes the instance with `niwa destroy --force`.
- A `niwa retask` whose prompt starts with a skill's command may not end the
  mark. If Claude Code writes the skill's text as a line of its own between the
  command and the answer, niwa can't tell whether a turn ran. That hasn't been
  measured.
- When an instance is removed and another made at the same path between two
  passes, the old session's mark stays while the new instance is there, if that
  one has no `.niwa/authority.json` naming a dispatch, as when `niwa create`
  made it, or if the marker names no dispatch.
- A state file that can't be read counts as an act under way, so a newer niwa
  doesn't replace the running watcher while the file is there. The refusal names
  the file. Look at the session it is named after first: whether niwa cut it
  off is what the file would have said. Once that session's work is safe, delete
  the file and run `niwa observe ensure`, which can then replace the watcher. If
  an act's outcome was still waiting, the next pass writes a new file from it.

### The same prompt, and no other

Claude Code lists a session as standing at a permission prompt while a question
waits behind that prompt, and a subagent's open call is only in the subagent's
own transcript. So the listing's word alone never moves a session. For a
permission prompt the pass also reads:

- the session's transcript, for the calls it holds open;
- the transcripts in the session's `subagents` folder, for theirs. A call
  written before the session's process started doesn't count, since an earlier
  stop cut it off. A `subagents` entry that is a link isn't followed. One look
  opens at most 128 of these files. Every transcript changed since the process
  started counts, a finished subagent's too. With more than 128,
  `open-calls-unreadable` leaves every permission prompt and question of the
  session until its process starts again;
- the session's job state (`state.json`): `needsAsk` and `block`, which mean a
  question, and `inFlight` and `fan`, which name the subagents at work;
- the status record of the session's process (`sessions/<pid>.json`), which has
  to show this session at this prompt, with `"unwatched": true` and a
  `statusUpdatedAt`.

From these niwa takes which calls are open, by id and tool name, and when they
were written. It prints, logs and stores nothing of what a call contains or
returned, and it reads the records of no other session. A question open
anywhere, a sandbox request, a subagent's call open beside another call, or no
open call at all leaves the session alone. So does a record that is missing, too
large, or in a form niwa doesn't know, and so does work beside the turn of a kind
niwa doesn't know, or an open agent call whose subagent niwa finds no call of.
So does a missing `inFlight`, `status`, `waitingFor`, `statusUpdatedAt` or
`unwatched`: if a later Claude Code version renames one of them, the observer
leaves every permission prompt alone until niwa knows the new name, and for all
of them but `unwatched` every question too. Each case has its own word in the
table under [Decision lines](#decision-lines).

Not every rename shows. `needsAsk` and `block` are missing whenever nobody was
asked, so a new name for one of them reads as no question there, and a question
tool under a new name reads as an ordinary call. niwa could then stop a session
at a permission prompt with a question waiting behind it.

**Which prompt it is** follows from three things: the open calls' ids, the status
record's `waitingFor`, and `statusUpdatedAt`, which Claude Code moves when a
dialog changes. The ten minutes start again whenever one of them differs from the
last pass, or when niwa can't tell.
A session whose prompts keep changing never reaches ten minutes, and that's
right: somebody is answering it. The unstick state keeps only a digest of the
three, as `prompt_id`.

**The last look.** Right before the stop, after every other check, the act looks
once more. For a permission prompt it reads all of the above again, checks that
no `claude attach` process runs for the session, and refuses unless the session
stands on the very prompt the pass decided on. A question that a workspace lets
niwa act on is looked at again too, by the rule below. A dialog that is another
one now refuses with `dialog-changed`, and nothing is stopped. An owed wake skips
this look: its session is already stopped, and its dialog is gone.

**At a question** the pass and the last look read the same transcripts, job state
and status record. They leave the session:

- when they can't tell which calls are open, since the one they miss may be
  another question. That includes a subagent at work with no transcript, and one
  the session waits for that has no call open just then, between two calls say; a
  later pass decides again;
- when a subagent has a question or a plan open beside another one, the
  session's own or another subagent's. `statusUpdatedAt` may stay as it is when
  one of the two is answered;
- when neither the session nor a subagent has a question or a plan open, but a
  subagent is at work or has a call open. Such a dialog may come from any of
  their calls, and the next one looks the same;
- when the status record gives no `statusUpdatedAt`, or doesn't say that the
  session waits on a question too.

It's still the same question while the session's own open call, the subagent's
open question, `statusUpdatedAt` and the record's `waitingFor` are the same. What
subagents do beside it doesn't count: their other calls come and go behind the
dialog.

Four cases stay open. In each the stop closes another dialog than the one the
pass saw only if `statusUpdatedAt` doesn't move with the dialog:

- one subagent's ordinary call may have brought up the dialog while another
  subagent's question waits behind it; niwa takes that question for the one on
  screen;
- while the last look reads, a subagent may ask after its transcript was read,
  and the first question may be answered after that. Two subagents' permission
  prompts can follow each other the same way, and the stop then closes the
  second one;
- beside an open question, a subagent with two calls open can hide another one
  that has no transcript and that the job state doesn't show, since niwa compares
  how many subagents the session waits for with how many calls subagents have
  open;
- a subagent's question from before the session's process last started counts as
  cut off, so niwa doesn't count it even if it's still on screen. The same goes
  for a subagent's call at a permission prompt.

**The time that remains.** Claude Code has no way to stop a session only if it
still stands on a given prompt. So a short time is left between niwa's last read
and the stop: niwa writes its stop note, and `claude stop` starts and reaches the
session. niwa sets no limit on it. Measured with `niwa retask` on Claude Code
2.1.353, `claude stop` started 4 to 22 milliseconds after the last listing ended,
and the session's process was gone 0.08 to 0.56 seconds later. The observer's own
time hasn't been measured, and its last look comes on top. If a person answers
the prompt in that time:

- the call they approved may already be running, and the stop cuts it off. What
  it did until then stays done, and the rest never happens;
- the session may have reached a question, and the stop closes it unanswered.

At a permission prompt the check for an attached terminal makes this rarer; a
question gets no such check. The check misses a terminal
attached after the look, and an answer given anywhere but in an attached
terminal. The list that `claude agents` shows goes unseen too, since it leaves
`unwatched` true. What the status record says while somebody has the session
open through Remote Control isn't known. A turn typed there counts as a
person's turn.

**A self-wake, a background command or a monitor of the session** doesn't keep it
from being acted on, and the stop ends the process that would have fired the
self-wake. Whether that comes back depends on its kind. Claude Code's documentation of
[scheduled tasks](https://code.claude.com/docs/en/scheduled-tasks) says that a
resumed session gets back the tasks made with `CronCreate`, apart from expired
ones and one-shot tasks whose time has passed, and that a recurring task doesn't
make up for runs it missed. So a one-shot task that comes due before the session
is woken can be lost. For a self-paced loop the documentation says to start it
again after a resume, and that in a background session it stops if its next wakeup
comes due while the session's process isn't running. So count on losing that too.

The same page says that a session resumed with `claude --resume` or
`claude --continue` doesn't get back the background Bash commands and monitors that
were running when it ended. Its section on this doesn't name `claude stop`, and
niwa hasn't measured what its own stop and wake do to a self-wake.

Claude Code's page on [agent view](https://code.claude.com/docs/en/agent-view) says
that background shell commands and subagents carry over to a session's next process
when its process stops or restarts, while a running monitor and a subagent's own
shell commands stop with it. That passage doesn't name `claude stop`, and niwa
hasn't measured its own stop. The two pages differ on background commands, so niwa
counts neither on one still running nor on it being gone.

niwa starts nothing of this again. The message the session is woken with asks it to
check what is still there first, and to start again only what is missing, still
needed and safe to repeat.

### Prompts with another owner

A session dispatched with `niwa dispatch --environment` `plugin_dirs` loads
each of those plugins, and a plugin that installs a PermissionRequest hook
sees every permission request the session raises. With matcher `*` that
includes the question and plan dialogs (`AskUserQuestion`, `ExitPlanMode`)
as well as permission prompts. A tool that dispatches sessions this way may
hold each request open until a person answers it somewhere else, so
stopping the session would end a request a person is about to answer. The
observer never acts on such a dialog.

For a session on a permission prompt or a question dialog, the pass reads
the plugin directories
the session's launch record holds. In each one it reads
`.claude-plugin/plugin.json`, `hooks/hooks.json` when it exists, and every
hooks document the manifest's `hooks` field names (a path, a list of paths
or an inline object). Any `PermissionRequest` entry, in any of them, makes
the dialog owned. No plugin is recognised by its name. An owned dialog gets
`leave` with `prompt-owned`; when the launch record is missing or fails its
read, or a plugin directory, its manifest or a hooks document can't be
read, parsed or found inside the plugin, or the manifest names more than 16
hooks paths, the line is `cant-tell` with `prompt-owner-unreadable`. Both lines carry `would: leave-alone`, and the
session is left exactly as it is. These rows come first in the table, so
nothing else about the session is read, the workspace's answering commands
aren't asked, and no attempt or act is counted.

Detection reads only the plugin directories the launch record holds. It
doesn't read PermissionRequest hooks from Claude Code settings files (user,
project or local `settings.json`) or from plugins installed through a
marketplace rather than passed with `--plugin-dir`; a hook installed in
either of those places isn't seen, and the session is treated as having no
other owner.

The session line is unchanged: the session still reads `waiting on a
permission prompt` or `waiting on a question dialog`, with the class table's
would-have action, and a person waiting on it is flagged as before. An act
queued before the hook could be read checks again before
the stop, after the workspace answers are asked again, and is refused with
the same word; a pending wake after a stop that already happened is still
sent.

## Workspace answers

A workspace can tell the observer to leave a stuck session alone for reasons
niwa can't see, such as a workflow engine that knows the worker is waiting on
a review. It does that with commands in `[session.answers]` in the
workspace's own `.niwa/workspace.toml`. The observer asks them only after its
own table has said `act`, so a command can hold a session niwa would have
moved and never moves one niwa would have left (a `mode` command with
[`final_say`](#the-mode-command) and the [needs read](#the-needs-read) are
asked earlier). Nothing a command answers approves a call or answers a
question.

**Only while acting is on.** While [acting is
off](#turning-acting-on-and-off), a pass starts none of these commands about a
dialog or a wake it owes, and looks up none of their secrets: the answer would
change nothing. niwa's own mode record decides. A line that would have said
`would-act` says `leave` with `mode-not-asked` instead when the workspace
configures a command the observer would have asked, since what it would have
said isn't known; every other line keeps its reason. A session dispatched with
`--interactive` therefore reads `interactive` there, whatever a `mode` command
with `final_say` would answer. What earlier answers left in the session's kept
state stays as it was, and the first pass after a person turns acting on asks.
A marker that can't be read counts as off. `question_owner` is the exception:
it's asked with acting off too, because its answer goes into the line the
observer writes about an idle worker, on any host.

Three questions about a dialog can each have a command:

| Table | Asks | Words |
|-------|------|-------|
| `mode` | should niwa treat this session as attended? | `interactive`, `auto`, `own-record`, `undecided` |
| `leave_standing` | should this dialog be left standing? | `leave`, `go`, `undecided` |
| `reason_gone` | has the reason for an earlier leave gone? | `gone`, `standing`, `undecided` |

None of them is asked about a [stopped or stalled
session](#stopped-and-stalled-sessions).

A fourth table, `question_owner`, isn't about a dialog: it's asked about an
idle worker whose parent is gone, and is described in [Idle workers whose
parent is gone](#idle-workers-whose-parent-is-gone). A fifth, `needs`, reads
a session's open needs and decides which dialogs stand in place of niwa's
own wait record; it's described in [The needs read](#the-needs-read). Both
take the same keys and run the same way.

Each table takes `command` (run with `sh -c` from the workspace root),
`timeout` (5s when left out, above 0 and at most 20s), `path` (the command's
`PATH`, `/usr/local/bin:/usr/bin:/bin` when left out), `env` (names of
variables to pass through from niwa's environment, each listed once) and
`secrets` (names of workspace secrets the command receives). `secrets` works
exactly as on `[session.on_reap]` (see
"Secrets for the removal commands" in the ephemeral session instances guide):
each name must be declared in this file's `[env.secrets]` or
`[claude.env.secrets]` and can't also be in the table's `env`; the names
resolve from the same layers, once per pass or act for each table, inside the
pass's or act's budget, with one warning line naming any that didn't resolve
and one for each vault project whose stored values were used in its place. The
command runs without a name that didn't resolve. When your personal config sets
a name and can't give its value, the workspace's value isn't used in its place;
when your personal config can't be read, no listed name gets a value. The
values reach only the command's process environment, never its command line or
request; and every value is replaced by `***` in what niwa keeps of the
command's stderr, in any detail or reason a line or the kept state carries, and
in a question-owner's lists.
A table with no `command` is the same as no table. A key the observer doesn't
know, a timeout over 20s, an `env` name that's malformed, repeated or also
declared in `[session.env]`, or a `secrets` name that isn't declared,
refuses the whole configuration.
The tables are read from `workspace.toml` once per pass; the overlay and the
global config don't take part, and nothing else changes when they're edited.
They're read only for a workspace in the registry `niwa list` reads, at the
root recorded there: a session whose marker names any other root, a symlink
to a registered root among them, has no answer commands.

**The order.** `mode` is asked first; `interactive` holds the session with
`workspace-held` and nothing else is asked. Then, when the session's kept
state holds an earlier leave for this same dialog call, `reason_gone` is
asked about it (or, with no `reason_gone`, `leave_standing` again, whose `go`
counts as gone). `gone` drops the leave; `standing` keeps it, and the line
reads `workspace-held` with the reason the leave was given. With no earlier
leave, `leave_standing` is asked: `leave` records the leave with its reason,
cut to 200 bytes, and the line reads `workspace-held`; `go` lets the act go
on. Once a leave's reason has gone, that dialog call isn't asked about
again, so a command can't hold the same call twice. A new dialog, or a new
call on the same dialog, starts again from nothing. Removing both
`leave_standing` and `reason_gone` drops a kept leave on the next pass.

An act asks again just before its stop and just before its wake, after the
authority check and the facts, with its kept state read and never written; a
finishing wake asks `mode` only. A leave there refuses the act, and the act's
decision line names the answer as a pass's would. Each of the two checks
has 20s of its own for its asks, so the check before the wake is never left
without time by the one before the stop.

**The request.** The command gets one JSON object on stdin:

```json
{"schema":"niwa.session.question/v1","question":"leave-standing",
 "session_id":"…","dispatch_id":"…","workspace_root":"…","instance":"…",
 "dialog":{"kind":"question","call_id":"toolu_…","first_seen":"2026-12-12T03:19:00Z"},
 "hold":null}
```

`question` is `mode`, `leave-standing` or `reason-gone`; the `mode` request
carries more, described under [The mode command](#the-mode-command). `dialog.kind` is
`permission` or `question`, and `call_id` is the open call's id, or `""` when
the transcript couldn't show it. `hold` is the earlier leave
(`question`, `command`, `reason`) when `reason-gone` asks about one, and
`null` otherwise. The command's whole environment is `PATH`, `HOME` from the
user database, the names its `env` lists that niwa has, the secrets its
`secrets` lists that resolved, and `NIWA_ANSWER_CONTRACT=1`, `NIWA_QUESTION`, `NIWA_SESSION_ID` and
`NIWA_DISPATCH_ID`; nothing else from niwa's environment reaches it.

**The answer.** The command prints one JSON object, at most 64 KiB, on
stdout and exits 0:

```json
{"schema":"niwa.session.answer/v1","question":"leave-standing",
 "session_id":"…","call_id":"toolu_…","answer":"leave","reason":"review pending"}
```

It must echo `question`, `session_id` and `call_id` from the request
(`call_id` as the empty string when the request's was empty), give a word
its question takes, and give a `reason` with `leave`.

**When a command doesn't answer.** Every way a command can fail says niwa
can't tell: the session is left as it is, no attempt is counted, its kept
state doesn't move, and the next pass decides again. An act asks again
twice, before it stops the session and before it wakes it. When a command
fails there before the act stopped or woke anything, the act is tried again no
sooner than 10 minutes later instead, and so is one that only finishes an owed
wake. When one fails after the act's own stop, the session is owed its wake,
and the next pass decides about that. None lets the act go on:

- `answer-failed` (`cant-tell`): a non-zero exit or a command that couldn't
  start. The detail is the last line of its stderr, or its exit status.
- `answer-timeout` (`cant-tell`): a run past its timeout, killed with its
  whole process group, or a run the time left couldn't fit. A pass has 30s
  for every ask it makes; an ask that can't fit reads detail `pass budget
  spent`, starts nothing, and the next pass asks that session first.
- `answer-undecided` (`cant-tell`): the command answered `undecided`.
- `answer-unreadable` (`cant-tell`): output that isn't one answer object,
  over 64 KiB, of another schema, a missing or wrong echo, a word the question
  doesn't take, or `leave` with no reason.
- `answers-config-unreadable` (`cant-tell`): a `workspace.toml` that doesn't
  load, or a workspace registry that can't be read. No command is started.
  This holds even for a workspace with no `[session.answers]` table: when
  the file doesn't parse, the observer can't tell whether it has one, so a
  session it would have moved reads `cant-tell` until the file is fixed.
  That's on purpose, since it fails safe; fix the file to have the session
  moved again.

A failure keeps any earlier leave. The decision line carries `question`,
`command` and `detail` for every leave a command gave and every failure, and
`answers` (`question=word` pairs) for every answer the pass or act read.

These three words read `leave` before this release. They read `cant-tell`
now in every workspace, whether or not it configures a needs read: a
command that couldn't answer is doubt, not a hold someone asked for, and a
record that reads `leave` for it overstates what niwa knows. The session is
left standing either way; only the decision word changes. The same holds for
`no-authority`, an act the authority check refused, which reads
`cant-tell` too. `disarmed` stays `leave`.

**An example.** This command holds a session while a file named
`.niwa/answers/hold` exists in the workspace, with the file's first line as
the reason, and lets it go once the file is removed. The `call_id` is read
from the request with `sed`, since no variable carries it.

<!-- example: workspace-answers-config -->
```toml
[session.answers.leave_standing]
command = ".niwa/answers/hold.sh"

[session.answers.reason_gone]
command = ".niwa/answers/hold.sh"
```

<!-- example: workspace-answers-command -->
```sh
#!/bin/sh
# .niwa/answers/hold.sh: hold a session while .niwa/answers/hold exists.
req=$(cat)
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
if [ -f .niwa/answers/hold ]; then
  case $NIWA_QUESTION in
    leave-standing) word=leave ;;
    *) word=standing ;;
  esac
  reason=$(head -n 1 .niwa/answers/hold | tr -d '"\\')
  reason=${reason:-held by .niwa/answers/hold}
else
  case $NIWA_QUESTION in
    leave-standing) word=go ;;
    *) word=gone ;;
  esac
  reason=
fi
printf '{"schema":"niwa.session.answer/v1","question":"%s","session_id":"%s","call_id":"%s","answer":"%s","reason":"%s"}\n' \
  "$NIWA_QUESTION" "$NIWA_SESSION_ID" "$call" "$word" "$reason"
```

Make the script executable. A test in `internal/cli` runs this example
against the observer's gate, so it stays in step with the contract.

Commit the tables and the command to the workspace's config repo: niwa
refreshes `.niwa/` from that source, so a local edit to `workspace.toml`
lasts only until the next refresh.

A command runs with the person's own account and the environment above, so
treat it as code that person runs: review changes to it, and don't point it
at a file a dispatched session can write.

### The mode command

With `[session.answers.mode]` configured, its answer is the session's mode
for the removal rule's keep check (see the ephemeral session instances
guide), in both directions. For a dialog it does what it always has: it's
asked in the order above, only about a session niwa's own table would get
moving, and it can only hold that session back (`interactive` holds it with
`workspace-held`); it never gets moving a session niwa would leave. Without
the table nothing here runs, and niwa's own record decides exactly as
before. A `workspace.toml` that can't be read may configure a mode command,
so a removal can't tell the mode: it keeps the unit as below, with
`answers-config-unreadable`.

**Final say.** With `final_say = true` on the table, the answer is the
session's mode for a dialog too, in both directions:

```toml
[session.answers.mode]
command = ".niwa/answers/mode.sh"
final_say = true
```

A pass asks the command before niwa's own mode row, once for each session
it decides about on a dialog (not one a PermissionRequest hook owns), and
not again in the answer gate. `interactive` leaves the session with
`interactive`, naming the command, and nothing else is asked; `auto` lets
the table go on even where niwa's own record says interactive. An act's two
re-checks ask it again before niwa's own mode row. The decision line carries
`mode_source`: `workspace` when the answer decided the mode, `niwa` when
niwa's own record did (an `own-record` answer, or a record set by hand, as
below). A command that can't answer is a can't tell: the session is left as
it is, its dialog standing, no attempt counted, with the same words as any
command's failure, `answer-failed`, `answer-timeout`, `answer-undecided` or
`answer-unreadable`; an act whose re-check can't get an answer is refused
with the same word. A
`workspace.toml` that can't be read is left to the answer gate after the
table, as without `final_say`. `final_say` is refused on any other table.

Under `final_say` an `auto` answer must give `since`, the RFC 3339 time the
session last turned auto (a time in the future reads as now); an `auto`
without it is unreadable. `since` is read on `auto` only; another answer's is
ignored. The 10-minute dialog wait counts from the later of
the pass that first saw the dialog and that time, so a dialog that stood
through a lease isn't moved the moment the lease lapses. Where niwa's own
record decides an auto mode, the record's `set_at` is the time. A launch
record written without one (an older dispatch's) gives no time, and the wait
counts from the dialog alone; a `set_at` that doesn't parse is a can't tell,
`mode-unreadable`. The session's
kept state holds it as `auto_since`, and an act's re-check that reads a later
one refuses with `mode-changed`.

A pass asks the command about a wake it owes a session too ([Stopped without
a wake](#acting-on-an-armed-host)), unless the pass drops that wake, and the
answer is the session's mode there as on a dialog. `auto` lets the wake go
out once 10 minutes have passed since `since`. With `interactive`, or a
command that can't answer, the wake stays owed and the pass writes its line,
on every pass as for a dialog. The stop ended the dialog, so this request,
from the pass and from the act that finishes the wake, names the dialog's
`kind` with `call_id` `""`, and `first_seen` is normally
`0001-01-01T00:00:00Z`. When an act's outcome was lost, to a restart or to a
kept state that couldn't be written, it can be the time the dialog was first
seen instead. The wake is still dropped a day after the stop, so a
command that gives a later `since` at every ask never has the session woken,
and neither is one that turns auto in that day's last 10 minutes.

**A mode set by hand.** When niwa's own record says a person set the mode
by hand (`niwa mode set`, origin `hand` and `set_by` `person` in the
request), the removal rule, and a dialog under `final_say`, keep to that
record whatever the command answers, in either direction, unless the
answer's `basis` is `hand`: a later set by hand in the command's backend,
which then wins. A hand-set `interactive` keeps the unit with its usual
keep, and leaves the dialog standing, even when the command answers `auto`.
A person's set niwa recorded before it placed callers (shown as unverified)
is treated the same. A set an agent made gets no such protection, whether
its setter or its attribution says agent: an agent that switches itself to
auto still reads interactive when the command says someone's there, so the
answer stands.

A pass that asks about a dialog or an owed wake keeps the last answer in the
session's kept state. On a host where acting is off nothing is asked, so the
kept answer gets no newer; its `at` says how old it is.
`niwa sessions <target>` shows the kept answer, under `--json` as
`mode.answered` (`answer`, `basis`, `holder`, `source` (the command), `at`,
and `cant_tell` with `detail` when it couldn't answer), and in text as an
`answered:` line under `mode:`. A removal asks afresh for each session of the
unit it judges, sharing one 20s budget.

**The request.** Beside the common fields, the `mode` request carries
niwa's own mode record and the latest person activity:

```json
{"schema":"niwa.session.question/v1","question":"mode",
 "session_id":"…","dispatch_id":"…","workspace_root":"…","instance":"…",
 "dialog":{"kind":"permission","call_id":"toolu_…","first_seen":"…"},"hold":null,
 "record":{"mode":"interactive","origin":"launch","set_by":"person",
           "set_at":"2026-12-17T20:00:00Z","label":"dispatch"},
 "activity":{"at":"2026-12-17T20:04:10Z","label":"transcript"}}
```

- `dialog` is `null` when the removal rule asks.
- `record` is the mode niwa recorded. A session's dispatch mode (`niwa
  dispatch --interactive` or `auto`) is `origin` `launch`, `set_by` the
  dispatcher as niwa placed them (`person`, `agent`, or `unknown`), `set_at`
  the dispatch time and `label` `dispatch`. A later `niwa mode set` is
  `origin` `hand`, `set_by` `person` or `agent`, `label` `mode-set`. It's
  `null` when niwa recorded no mode, and `null` with `record_unreadable:
  true` when niwa's record is there but can't be read.
- `activity` is the last time niwa found a person typing in the session or
  answering one of its prompts, `label` `transcript`, or `null` when niwa read
  none. It is read under the same claiming rule `niwa sessions` uses, so the
  session's opening turn and a turn a ledger entry claims aren't reported, and
  neither is one niwa reads as unattributed or [an entry it can't
  count](#uncountable-entries). So `null` doesn't say that nobody was there. The
  observer looks at both itself, whatever the command answers.

**The answer.** As for the other questions, with two optional fields, and
`since` (see [Final say](#the-mode-command)), which only `final_say` reads:

```json
{"schema":"niwa.session.answer/v1","question":"mode","session_id":"…",
 "call_id":"toolu_…","answer":"interactive","basis":"lease","holder":"dispatch"}
```

`basis` says why the command answered as it did, and `holder` who holds the
session; each, when it's given, is 1 to 64 characters from `A-Z a-z 0-9 . _ : -`
(an empty value is unreadable), and an answer without them stays valid. Two bases mean something to
niwa. `lease` is a live lease someone holds: it keeps the unit, looked at
again an hour after the ask. `no-record` says the command's backend holds no
record of the session: it reads `interactive` for a dialog, but on its own
keeps no unit. The lease lives in the command's backend, so one that has lapsed
reaches niwa only as an answer with another basis (`auto` from the
record, say), and is no reason to keep anything on its own. A mode record
niwa can't read still keeps the unit (`its mode record can't be read`)
unless the answer has a basis of its own: `hand`, `lease` or `activity`. A
read fault never lets a unit go. Any other basis goes through the rule
for the mode answered: `interactive` keeps the unit for 14 days, as niwa's
own interactive mode does, and `auto` keeps nothing for the mode. The
decision line carries `basis` and `holder`.

**Deferring to niwa.** The `mode` question takes a fourth word,
`own-record`: the command's backend isn't there, so niwa should use its own
record. For that session in that pass niwa does exactly what it does with no
mode command configured: for a dialog the answer holds nothing back, as
`auto` doesn't, and the removal rule's mode keep reads niwa's own record. No
can't tell is written and nothing is logged as an error. The decision line
names the question and the command, with `mode=own-record` in its answers,
and the
facts view shows `own-record` with the command as its source, so it's
visible that the command deferred. Only `mode` takes the word; on another
question it's an unreadable answer. A backend that's there but can't answer
should exit non-zero or answer `undecided`, which stay can't tell. An adapter
must never map its own errors to `own-record`: a store it can't reach, a
credential that's refused or a reply it can't parse is a failure, not an
absent backend. Only "the backend isn't installed" maps to `own-record`.

**When the mode command can't answer.** For a dialog, its failures read as
any question's do (see above): `answer-failed`, `answer-timeout`,
`answer-undecided`, and `answer-unreadable` for output niwa can't read,
among it an answer about another session and a `basis` or `holder` that's
given but isn't 1 to 64 label characters (an empty one included). The
removal rule can't tell the mode, so it keeps the unit with a
could-not-check keep that says `can't tell its mode` and names the session
and the reason word, looked at again an hour after the ask, as its listing
shows.

**An example adapter.** This command answers from a session-mode store
when one is installed, and answers `own-record` otherwise, so niwa's own record
decides with no error. It uses koto's
`koto session mode get` as the store: it passes niwa's record and activity
as the caller's values, maps `interactive` to the answer, `because` to the
basis and the deciding lease's holder to the holder, and exits non-zero when
koto does. A dispatch made `--interactive` reaches koto as a launch record,
which starts koto's launch lease. It needs `jq`; koto requires a setter of
`person` or `agent`, so an `unknown` dispatcher is passed as `agent`. For
`auto` it gives `since` as the latest time koto recorded (its record's set
time, the end of the last lease, or an agent's switch), or the read's time
when it holds none, so it also serves a table with `final_say`.

```toml
[session.answers.mode]
command = ".niwa/answers/mode.sh"
env = ["KOTO_STORE"]                           # names passed through from niwa's environment
secrets = ["KOTO_ACCESS_KEY", "KOTO_SECRET_KEY"]  # declared workspace secrets, resolved by niwa
```

The `env` and `secrets` names are placeholders: list what the store's
client reads, such as a cloud store's access key pair, and declare each
secret in `[env.secrets]` (or `[claude.env.secrets]`) so it resolves.

```sh
#!/bin/sh
# .niwa/answers/mode.sh: answer niwa's mode question from koto, or from
# niwa's own record (own-record) when koto isn't installed.
set -eu
req=$(cat)
field() { printf '%s' "$req" | jq -r "$1"; }
session=$(field .session_id)
call=$(field '.dialog.call_id // ""')
answer() {
  jq -cn --arg s "$session" --arg c "$call" --arg a "$1" --arg b "$2" --arg h "$3" --arg t "${4:-}" \
    '{schema:"niwa.session.answer/v1",question:"mode",session_id:$s,call_id:$c,answer:$a}
     + (if $b == "" then {} else {basis:$b} end) + (if $h == "" then {} else {holder:$h} end)
     + (if $t == "" then {} else {since:$t} end)'
}
if ! command -v koto >/dev/null 2>&1; then
  answer own-record "" "" ""
  exit 0
fi
set -- koto session mode get "$session"
if [ "$(field '.record != null')" = true ]; then
  by=$(field .record.set_by); [ "$by" = unknown ] && by=agent
  set -- "$@" --caller-mode "$(field .record.mode)" --caller-origin "$(field .record.origin)" \
    --caller-by "$by" --caller-at "$(field .record.set_at)" --caller-label "$(field .record.label)"
fi
if [ "$(field '.activity != null')" = true ]; then
  set -- "$@" --caller-active-at "$(field .activity.at)" --caller-active-label "$(field .activity.label)"
fi
out=$("$@") || exit 1
word=$(printf '%s' "$out" | jq -r 'if .interactive then "interactive" else "auto" end')
basis=$(printf '%s' "$out" | jq -r '.because // ""')
holder=$(printf '%s' "$out" | jq -r 'if .because == "lease" then .leases[0].holder // "" else "" end')
since=$(printf '%s' "$out" | jq -r '. as $o | ([$o.record.set_at, $o.ended.ended_at, $o.agent_switch.set_at]
  | map(select(. != null)) | max) // $o.read_at')
[ "$word" = auto ] || since=""
answer "$word" "$basis" "$holder" "$since"
```

The adapter is the workspace's own code; niwa ships none, and niwa itself
never calls koto. A command that can write a session's activity can make a
session read as attended; the adapter runs as the person, so the same trust
rule as every answer command applies.

### The needs read

Without a needs read, niwa's own wait record (`niwa wait set`) is what holds
a dialog: a held session on a question dialog reads `held`, whatever the
question is. A workflow engine that tracks what a session is waiting on can
say more precisely which questions block. With `[session.answers.needs]`
configured, its list decides instead:

```toml
[session.answers.needs]
command = ".niwa/answers/needs.sh"
```

The table takes the same keys as the others (`command`, `timeout`, `path`,
`env`, `secrets`), and `final_say` is refused on it. Without the table
nothing here runs, and niwa's wait record decides exactly as before. A
`workspace.toml` that can't be read configures no needs read; the answer
gate reports it after the table, as it does for every workspace.

**When it's asked.** While acting is on, a pass asks the command once for each session it
decides about on a dialog whose mode reads `auto`, after the mode row and
before the table's `held` row would be reached (and not about a dialog a
PermissionRequest hook owns). A session that reads `interactive` is left as
`interactive` and the command isn't run. An act's two re-checks ask it again
(a finishing wake doesn't), and so does retask's hold check for the act.
Each ask counts against the pass's or the act's budget, as any command's
does.

**The request.** The common fields only, with `question` set to `needs`:

```json
{"schema":"niwa.session.question/v1","question":"needs",
 "session_id":"…","dispatch_id":"…","workspace_root":"…","instance":"…"}
```

**The needs document.** The command prints one JSON object, at most 64 KiB,
and exits 0:

```json
{"v":1,"session":"…","wait":{"harness_session":"<session_id>",
  "activity_hook":"seen","ended_at":null},
 "needs":[{"identity":"n-12","need_kind":"ask","blocking":true,
           "dialog_tag":"[need n-12]"}]}
```

niwa reads `v`, `error`, `session`, `wait.harness_session`,
`wait.activity_hook`, `wait.ended_at` and each entry's `identity`,
`need_kind`, `blocking` and `dialog_tag`; every other key is ignored. The
document must be about the session asked:

- with a `wait`, its `harness_session` must be the request's `session_id`;
- with no `wait` (`null`), a top-level `session` equal to the `session_id`
  vouches for the list; a `null` `session` gives a list in which no need may
  be blocking, since nothing then names the session.

A wait still in effect (`ended_at` `null`) whose `activity_hook` isn't
`seen` can't say which needs block. Each entry needs a non-empty `identity`,
a `need_kind`, a boolean `blocking`, and a `dialog_tag` that is exactly
`[need <identity>]` for its own identity. A document with `"error"`, a `v`
other than `1`, or anything that breaks a rule above is unreadable. An
unreadable document, a failed run and a run past its time are never read as
an empty list.

**The three cases.** niwa matches the tags itself, each as an exact
substring, against the strings in the input of the pending question-tool
calls (`AskUserQuestion`, `ExitPlanMode`) and nothing else. On a permission
prompt that leaves out the prompt's own call, whose input (a shell command,
a file's contents) the agent writes freely, so a tag in it never counts.

| Case | When | Decision |
|------|------|----------|
| `untagged` | no listed need's tag appears, or the read lists no needs | the table goes on; a wait record doesn't hold the dialog |
| `non-blocking` | only non-blocking needs' tags appear | the table goes on; a wait record doesn't hold the dialog |
| `blocking` | a blocking need's tag appears | `leave`, `blocking-need` |
| `unreadable` | the read couldn't be used, the dialog's pending calls (or a question call's input) couldn't be read, or a question dialog leaves no question text to match | `cant-tell`, `needs-unreadable` |

A permission prompt also stands as `blocking`, with no tag, while a blocking
need of the permission-prompt kind is open. No needs read lists that kind
yet, so today a permission prompt stands only for a tagged question call
pending beside it.

A question dialog whose pending calls leave no question text to match (no
question call, or one whose input holds no strings) is `unreadable`, not
`untagged`: niwa can't see what is being asked, so it can't say that no
blocking need is.

A finishing wake, the wake a pass owes a session it already stopped, reads
no case. It keeps the `held` row even where a needs read is configured, and
the act's re-check before the wake and retask's hold check apply the same
rule, so a held session on a question dialog is left `held` there.

The decision line carries `case`. A `needs-unreadable` line also names the
question `needs`, the command and the detail. Like every can't tell, it
counts no attempt and leaves the kept state as it is.

**On an armed host.** Each of the act's re-checks reads the needs and the
pending calls again, at the same place in the table, and refuses with
`needs-unreadable` when they can't be used, `case-changed` when the case
isn't the one the pass decided on, and `blocking-need` when it's blocking.
retask's hold check, for a session that holds a wait record, reads them
once more: it lets an `untagged` or `non-blocking` dialog through, refuses a
`blocking` one with `blocking-need`, and refuses with `hold-unreadable` when
the read or the open calls can't be used. A hold record that can't be read
refuses with `hold-unreadable` before any of that. `niwa retask` run from a
terminal doesn't read the needs: it still refuses a held session with
`held-for-person`.

**An example wrapper.** koto's `koto wait show` prints a document of this
shape for a harness session. This wrapper reads the session id from the
request and passes it on; it needs `jq`:

```sh
#!/bin/sh
# .niwa/answers/needs.sh: answer niwa's needs read from koto.
set -eu
session=$(jq -r .session_id)
exec koto wait show --harness-session "$session" --format v1
```

A session koto holds no anchor for gets koto's `no_anchor` error object
(exit 1), which niwa reads as unreadable, so that session's dialogs record
`cant-tell` `needs-unreadable` and stand. The wrapper passes the error on
rather than printing an empty list in its place: koto documents every error
from this read as "can't tell", and an empty list would let a dialog move
on a read that said nothing.

As with the mode adapter, the wrapper is the workspace's own code, and niwa
never calls koto itself.

## What a niwa stop holds

To stop a session so that the watcher doesn't wake it, use `niwa stop`.

A session stopped with `niwa stop` stays down as far as niwa is concerned. The
watcher (a dialog it would act on, or a wake it owes), the wake pass and a
`niwa watch` continuation all make the same check of the stop, under the
session's instance lock, before they stop anything and again right before they
send a wake. `niwa authority change` makes it too: it leaves the session down,
and its notice waits for the next wake. A restart of the watcher, a reboot or
a new session id changes nothing.

These release the stop, when they come after it:

- a turn a person types in the session, or their answer to a permission
  prompt;
- `niwa retask`. One that is refused before it acts releases nothing. One that
  acts and then fails still counts as a deliberate wake, so niwa may wake the
  session later: run `niwa stop` again to keep it down;
- `niwa resume`, with a prompt or without, once the session is running. One
  that is refused or fails to launch releases nothing.

A task notification, a scheduled self-wake, a message from another session and
the harness's own turns don't, and neither does a turn from the watcher or
from `niwa watch`. A wake niwa sent before the stop doesn't either, whenever
its turn lands, and neither does the summary a compaction leaves. Anything
niwa can't name leaves the session down as `release-unknown`: a turn with no
label, one that could be either niwa's or a person's, a resume made outside
niwa, and a transcript or ledger that can't be read or doesn't reach back to
the stop. A stop note that is there and can't be read refuses with
`stop-note-unreadable`, holds nothing, and stops and wakes nothing.

niwa controls only itself. Claude Code or a person can still start the
session, by attaching to it, resuming it or sending it a message, and niwa
doesn't stop it again. The stop stands until one of the releases above, so
niwa neither stops nor wakes a session that was opened again and has had no
turn yet, and leaves it down once it ends.

**When niwa stop fails.** The stop holds only when the command succeeds. While
another command or program is acting on the session, `niwa stop` fails at once with
`concurrency` and has stopped nothing: run it again once that is over. It
fails with `state-unknown` when it can't write the stop note. If the message
says to run `niwa stop` again, the session is down or still ending, but niwa
may still wake it; otherwise the write failed before the stop, and nothing was
stopped. It fails with `settle-timeout` when the session's process is still
running once the wait ends. The note it wrote before the wait stands, though a
person's turn the session takes while it is ending can still release it: run
`niwa stop` again. Running it on a session that is already down is how to have
that session left down.

**The stop note.** `niwa stop` writes the session's stop note with
`by: "niwa stop"`: before the stop, again once the process has gone, so a turn
the session took while it was ending is older than the note, and for a session
that is already down. For a session Claude Code records as stopped whose
process still runs, it writes the note before it waits for the process and
again once that has gone. That's what marks a stop as somebody's. A stop note
retask writes for its own stop names its caller instead
(`cli`, `watch`, `observe`, `authority-change`, `wake` or `review-followup`),
and one with no `by`, as an older niwa wrote, isn't somebody's stop either.

## Waking a session whose wait came true

A dispatched worker that declared a koto wait (a time to wake at, a need to
be settled, another session to finish) and then stopped can be given its
next turn once an item of that wait is met, by `niwa wake run`. The pass
reads the wait through the workspace's `[session.answers.waits]` command,
never koto itself, and hands the session a fixed turn through `niwa
retask`'s path.

**Turning it on.** The pass is off on every host until a person runs `niwa
wake on`. Like `niwa observe arm`, it refuses unless niwa places its caller
as a person at a terminal, outside every agent session, and it goes on only
once you type the code it shows. It writes `~/.niwa/wake/on`, readable by you
only, naming your user, the principal niwa's global config declares and that
niwa placed you as a person. A marker that doesn't record a person reads as
off. `niwa wake off`, open to every caller, removes it.

**With the switch off.** A wake that's due for a stopped session isn't sent;
it's held. A session still running never reaches the switch: a live idle
one is held `running` (see "A session still running" below), one
mid-turn is refused, with nothing held, and one waiting on a person goes
on only as "A session waiting on a settled need's dialog" below says. Under the
instance's lock, the wake still reads the stopped session's wait, and when
an item is met it writes the session's record as `held`, with the reason `switch-off`,
the wait id, the met items and `held_since`, the time it was first held. The
wake log gets one `held` line, and a later pass that holds the same wait for
the same reason adds none. A wait that isn't met, or can't be told, is refused
as it would be with the switch on, and nothing is held. Once `niwa wake on`
is run, the next pass sends the held wake and the record becomes `delivered`.
A hold never replaces a record that's `delivered`, `sent-unconfirmed` or
`spent` for the same wait, and never replaces a `claimed` record for any
wait: the pass is refused with `switch-off`, nothing is written, and no
`held` line is logged.

`niwa wake status` prints the switch and the records:

```text
switch: off; nobody has turned the wake pass on for this host
4b1c0000-1111-4111-8111-111111111111: held (switch-off) for wait w-3f9a1c2b7d4e since 2026-12-18T10:06:12Z; sent once niwa wake on is run
```

With the switch on, its first line names who turned it on, the principal and
when. A marker that doesn't record a person reads `switch: off; the marker
can't be read as a person's` with the reason. There's one line for each
session that has a record: its state, the reason when there is
one, the wait id and the time of its last change. A held line ends with what
releases the hold, as below.

**The waits command.**

```toml
[session.answers.waits]
command = ".niwa/answers/waits.sh"
timeout = "5s"
```

The table takes the same keys as the other answer tables, and `final_say` is
refused on it. Without it, the pass has nothing to read in that workspace and
leaves its sessions alone. The request is the common fields with `question`
set to `waits`, and `session_id` is the id the session runs under now. The
command prints koto's `wait show` v1 document, at most 64 KiB:

```json
{"v":1,"wait":{"id":"w-3f9a1c2b7d4e","harness_session":"<session_id>",
  "activity_hook":"seen","ended_at":null,
  "items":[{"kind":"time","at":"2026-12-18T10:05:00Z","met":true}]}}
```

A `null` `wait`, or one with `ended_at` set, is no wait. A wait in effect
must name the session asked in `harness_session`, carry a usable `id`, and
have an `activity_hook` of `seen` (or `host` with `ended_by` `niwa`). The
wait niwa records on a `niwa watch` review's own anchor names no harness
session: it's read when `harness_session` is `null`, the document's
`session` is exactly `anchor-<session_id>`, `activity_hook` is `host` and
`ended_by` is `niwa`, and any other wait on that anchor can't be told. A
`time`, `need` or `session` item counts as met when koto's `met` is `true`;
niwa takes koto's word for those. koto can't see CI, so it reads every
`checks` item as `unknown`, and the pass decides those itself from GitHub
(see [a checks item](#a-checks-item) below). niwa counts no other kind as
met yet. A `task` item never makes a wait met, but its label and koto's
`met` are read: one whose `met` isn't `true` keeps a live session waiting on
a settled need's dialog from being stopped, as `own-task` below. A
failed run, a run past its time, an error object, a `v` other than 1, or a
document that breaks any rule above can't be told, and is never read as no
wait: the session is left alone and the wake log gets a `cant-tell` line.

**An example waits command.** koto's `koto wait show --harness-session`
reads the wait a session declared for itself, and doesn't show the one niwa
records on a review's anchor, so this wrapper asks by harness session first
and reads `anchor-<session_id>` only when that read succeeds and shows no
wait. A failed first read stays a failure: the script exits with koto's
status and prints nothing, which niwa reads as can't tell, never as no
wait. It needs `jq`:

<!-- example: waits-command -->
```sh
#!/bin/sh
# .niwa/answers/waits.sh: answer niwa's waits read from koto.
set -eu
session=$(jq -r .session_id)
doc=$(koto wait show --harness-session "$session" --format v1)
if printf '%s\n' "$doc" | jq -e '.wait == null and .error == null' >/dev/null; then
  exec koto wait show "anchor-$session" --format v1
fi
printf '%s\n' "$doc"
```

**What a pass does.** For every dispatched session and `niwa watch` review
of every registered workspace, the pass reads its wait. A wait in effect with a met item, whose
record doesn't show it woken already, is handed to retask's core as caller
`wake`. Under the instance's lock, the wake reads the session's record, its
state, its wait, the limits (see [when a session is
held](#when-a-session-is-held) below) and the switch before it stops or sends
anything, and reads the record, the wait, two of the limits and the switch
once more just before the send, and only then claims the wait in the
session's record. It wakes a stopped session; one still running is left
alone and never stopped (a live idle one is held `running`, as below), with
one exception, a session waiting on a settled need's question dialog on an
armed host, which it stops and wakes as below. A
session whose instance lock another command or program holds is refused, with no
record written, and a later pass tries again. So is a stopped session that
another program has open (`open-elsewhere`): the wait isn't spent, and a
pass after the session is closed there wakes it. A session a program that
hosts Claude Code holds (`held-by-program`) is refused the same way, and a
pass after the hold is over wakes it. The turn reads:

```text
niwa wake: wait w-3f9a1c2b7d4e has a met item.
Met: time 2026-12-18T10:05:00Z
```

Only values that pass a shape check reach the turn: the wait id, an RFC 3339
time, need identities and session names; an item that fails is counted
("1 item met") instead. A met need adds `Need <id> is settled.` and a line
asking the session to read the answer before it goes on.

Only one pass runs on a host at a time. A pass takes `~/.niwa/wake/pass.lock`
without waiting before it reads anything, and a `niwa wake run` started while
another pass holds it prints `niwa wake: a pass is already running; nothing
was read` and exits 0. On a host whose files can't be locked, a pass runs
without the lock: it reads waits and wakes sessions, but makes no GitHub
request, so its `checks` items are unknown `spacing-unavailable`.

**The wake record.** `~/.niwa/wake/sessions/<session id>.json`, keyed by the
session's launch id, says which wait was woken and how: `held` while the
switch is off, `claimed` while the wake is under way, `delivered` once the
session took the turn, `sent-unconfirmed` when a wake ran and niwa couldn't
confirm it was taken, and `spent` for a claim whose outcome was lost. A wait
whose record shows `claimed`, `delivered`, `sent-unconfirmed` or `spent` is
never woken again; a `held` one is woken once the switch is on. A wake
refused after its claim, with nothing sent, puts the record back as it was,
so a later pass can try. Only the wake's own steps inside retask's core write
the record, under the instance's lock; the pass writes none. `niwa sessions
--json` shows it as the row's `wake` object ([program-results.md](program-results.md)).
The record leaves with its instance: every removal route removes the
records of the sessions mapped to an instance once its directory is gone,
under the same lock, and never before.

**A koto wait keeps the instance.** A reap asks the same waits command, on
its own, about each session mapped to a unit it judges, and keeps the unit
while a wait is in effect, with a look-again date from the wait's earliest
time item or its recorded time plus `[session.removal] wait_keep`. So a
stopped worker's instance stays for the wake that would come back to it.
[ephemeral-session-instances.md](ephemeral-session-instances.md) has the
keep's lines and how to let the unit go.

**A claim whose outcome was lost.** A wake claims the wait just before it
sends, and settles the record once the send is done. A record that still
reads `claimed` when the next pass takes the lock means a wake stopped
between the two (niwa was killed, say), and niwa can't tell whether the turn
reached the session. Rather than risk a second turn, the pass hands that
session to the wake's steps as usual, and they mark the record `spent` with
the reason `outcome-lost`, whatever its wait id, log one `outcome-lost` line
with the session and the record's own wait id, and send nothing that pass.
No later pass sends that wait; the session's current wait, if it's another,
goes ahead on the next pass.

**Once per wait.** A wait gets one turn. A second item of the same wait
coming true sends nothing, and neither does a later pass. Two runs that
reach one session at once both need its instance lock: the one that gets it
first claims, and the other finds the claim or the settled record and is
refused `already-woken`. A newer wait id is a new wait, and it's woken once
in its turn.

<a id="when-a-session-is-held"></a>
**When a session is held.** After the record, the session's state and the
wait, and before the switch, the wake reads four limits, in this order. The
first that applies holds the wake: the record reads `held` with that reason,
the wake log gets one `held` line, and nothing is sent. Since the limits come
before the switch, turning the switch on releases none of them. A hold whose
reason changes is written again with a new `held_since`; the same reason
keeps it. The limits are fixed, with no configuration key.

| Reason | Holds a session when | Released by |
|---|---|---|
| `unit-over` | its instance carries a valid over mark ([over-command.md](over-command.md)) | nothing: the removal takes the unit |
| `stopped-on-purpose` | somebody stopped it with `niwa stop`, and nobody has taken it up again since | a turn a person types in the session, their answer to a permission prompt, `niwa retask` or `niwa resume` |
| `release-unknown` | somebody stopped it with `niwa stop`, and niwa can't tell whether anybody has taken it up again since | the same |
| `wake-limit` | it has been woken 10 times since a person last typed in it | the person's next turn in the session |
| `quiet-period` | a person typed in it within the last 15 minutes, or may have, in a [turn niwa can't tell from its own prompt](#doubtful-turns) or an [entry it can't count](#uncountable-entries) | the end of the 15 minutes |

The wake count is kept in the session's record and carried across wait ids.
A `delivered`, `sent-unconfirmed` or `spent` wake adds one, and a person's
turn newer than the count's start begins it again at zero. The person's last
turn is read the way the removal keep's 72-hour activity window reads it
([ephemeral-session-instances.md](ephemeral-session-instances.md)), so the
two never disagree on what counts as a person typing: a turn a ledger entry
claims doesn't, and neither does the summary Claude Code writes when it compacts a
conversation.

When niwa can't tell when a person last typed, the count is left as it stands,
and what happens to the wake depends on why. A turn that may be a person's or
niwa's own holds it for 15 minutes, as the next paragraph says. When niwa can't
read the transcript, or a person's turn may sit further back in it than niwa
reads (a [long transcript](#long-transcripts)), the wake is refused `cant-tell`
and nothing is held.

<a id="doubtful-turns"></a>
**A turn that may be niwa's or a person's.** Claude Code labels the prompts niwa
sends like a person's typing. When a person types within two minutes of one,
niwa can't tell which of the two turns was its own
([the claiming rule](program-results.md#the-session-state-file)), and `niwa
sessions` reads the activity `ambiguous-claim`. The wake then takes the later of
those turns as the person's: it is held `quiet-period` until 15 minutes after
that turn, and then goes on. The session's wake count isn't started again, since
the turn may be niwa's. So such a turn doesn't release `wake-limit` either: a
person who answers within two minutes of the tenth wake has to type again once
the two minutes are over. The removal keep doesn't use this rule.

The session watcher can't tell from such a turn when a person was last active
(`activity-unreadable`, or `unattributed-unreadable` where niwa's own entries
claimed every one of those turns), and leaves the session alone however much time
passes.
That ends when a person answers a permission prompt there, or types again more
than two minutes after any resume or prompt of niwa's. It starts again with any
later turn, niwa's own prompt included, that came within two minutes of a wake no
resume was recorded with, or that shares those two minutes with another turn,
since a person may have typed it. Once it has ended, the watcher takes the
latest of the turns niwa can't tell apart as the last unattributed one. It leaves
the session alone for 30 minutes after that turn (`unattributed-active`) and 30
minutes after the person was last active (`person-active`), and then decides as
usual.

A session whose id has changed can stay left alone after such a turn, whatever is
typed or answered there later (`activity-unreadable` or
`unattributed-unreadable`). Its turns are spread over two transcripts, or over
one that [isn't read any more](#an-id-left), and niwa can't be sure enough there
that no person was cut off. `niwa retask` still wakes such a session. But if that
turn was typed under its old id, the watcher goes on leaving it alone afterwards.
If it stands on a prompt later, answer it or run `niwa retask` again.

An owed wake isn't sent while niwa can't tell whether a person was there. So
when the watcher stopped the session and still owes it the wake
(`pending_wake`), and the last unattributed turn in either transcript is one
niwa can't tell from another, a person's later turn or answer doesn't get the
wake sent. The line is `cant-tell` with `turn-in-doubt`, or with
`activity-unreadable` while niwa can't tell when a person was last active
either. The session stays stopped, also once the watcher has dropped the wake
after 24 hours. To get it going again, run `niwa retask`. That wakes the
session, and the owed wake and any mark it left are gone. In a session that kept
its id, the watcher then decides as usual once a person has typed or answered a
prompt there outside the two minutes. That can be before the retask too, as long
as a resume was recorded with the retask's prompt. Until one does, it's left
alone.

When niwa can't read the session's state file, no later turn or answer ends the
doubt, and the watcher leaves the session alone.

The decision line's `detail` says when such a turn is why the session is left
alone, whether it stands on a dialog, is stopped, or is owed a wake. There are
two texts:

- `a turn in doubt`: the turn is in the transcript of the id the session runs
  under. In a session that kept its id, type there or answer a permission prompt,
  more than two minutes after any resume or prompt of niwa's. If the watcher owes
  the session a wake, or its id has changed, it takes `niwa retask` as well,
  before or after that.
- `a turn in doubt from before the session changed its id`: the turn is in the
  transcript of the id the session had before, and there may be another under the
  new id. Nothing ends this one. `niwa retask` gets the session going, but the
  watcher won't look after it again, so whenever it stands on a prompt or stops,
  that's for you to see to.

So a session the watcher leaves alone over somebody's turn is in one of three
states:

- **Left alone for now.** The reason is `person-active` or
  `unattributed-active`, with neither text. It ends by itself, 30 minutes after
  the turn.
- **Left alone until somebody does something.** The text is `a turn in doubt`.
- **Not looked after any more.** The text is `a turn in doubt from before the
  session changed its id`.

A line with `activity-unreadable` or `unattributed-unreadable` and neither text
is about something else, such as a transcript or a state file niwa can't read.
That comes first: while one of the session's files can't be read, the line has
no text even if there is a turn in doubt too. Only a `turn-in-doubt` line always
has one.

This lists the sessions whose last decision line has one of the texts:

```sh
niwa observe log | jq -sc 'map(select(.kind == "decision" and .session)) | group_by(.session)[] | last
  | select((.detail // "") | startswith("a turn in doubt")) | {t, session, class, reason, detail}'
```

A dialog gets no further line once it's gone, so look at `t` to see how old the
line is.

The wake pass then can't tell niwa's own prompts from any typed turn, so its 15
minutes run from the latest one. The wake is then refused for the file
([below](#unusable-state-file)).

<a id="uncountable-entries"></a>
**An entry niwa can't count.** The transcript can hold an entry that may be a
person's and that gives niwa no turn to count: a line over 1 MiB or one that
can't be decoded, whatever it was; a prompt with no time, whatever its labels
say; a person's permission answer with no time; a person's turn or answer dated
more than a minute ahead; a slash command or a compaction that [may be a
person's](#typed-commands); and a person-labelled turn a ledger entry claimed,
when niwa sent no prompt in the 30 seconds before it. When such an entry may be
newer than the last turn niwa can count, or than what a checkpoint says, the
quiet period runs from the latest time the entry may have been written:

- its own time, for a claimed turn, a command or a compaction that has one;
- otherwise the time of the first dated line after it;
- otherwise, with no dated line after it, the time the transcript was last
  written.

The last two are never earlier than the last dated line before the entry. The
hold ends 15 minutes after that time, so an entry that has a dated line after it
holds for 15 minutes from that line at most, and one at the end of the
transcript for 15 minutes after the last write. While no dated line follows the
entry, each write to the transcript moves the time forward; the first dated line
written after it, by a stop for instance, moves it once more and settles it. The
record's `quiet_until` has the end, and the wake count is left as it stands,
since the entry isn't known to be a person's. When the stop was niwa's own, to
clear a question dialog, the session can stay stopped for those 15 minutes
before the wake is sent.

A transcript whose last write is dated more than a minute ahead of the host's
clock, as after a clock was set back, gives no time to run the period from, so
niwa uses the last dated line before the entry. When there is none either, the
entry holds nothing until the clock reaches that write.

A claimed turn dated within 30 seconds after one of niwa's own ledger entries is
taken as the prompt niwa sent, and holds nothing. A prompt lands within a few
seconds, so a wake or a retask doesn't delay the next one. This misses a person
who typed in those 30 seconds when niwa's prompt never reached the transcript,
or when somebody resumed the session outside niwa in them. niwa takes their turn
for its own.

An entry that a saved checkpoint already covered, and that has since moved out
of the 8 MiB niwa reads, isn't seen: the checkpoint has no place for it.

The session watcher counts such an entry the same way, with 30 minutes in place
of 15: until then it neither stops nor wakes the session, whether the session
stands on a dialog or is stopped, and the line reads `unattributed-active`. For
a session that goes on under a second id, the later entry of the two transcripts
counts, and a command that opens the second transcript counts too. When the
watcher stopped a session itself to clear a dialog, and the entry is the last
thing in the transcript, that stop's own write can move the entry's time. The
wake is then refused, stays owed, and goes out once the 30 minutes are over.

Any other dated prompt that carries no sender's label, or a label niwa doesn't
know, isn't such an entry: niwa doesn't take it for a person's, and it holds
neither a wake nor the watcher.

<a id="long-transcripts"></a>
A long transcript has one exception. niwa reads its last 8 MiB, and a
person's turn could sit further back. That turn is no newer than the first
dated line niwa did read, so once that line is as old as the quiet period, the
period is over and the wake goes on, with the count left as it stands. One line
can carry a wrong old time, so niwa looks at the first ten dated lines and goes
on only when none of them is newer than the period; it passes over a later one
of the ten that is dated in the future. Ten wrong old times in a row would still
mislead it. A newer line among the ten, a first line dated in the future or no
dated line at all is still refused `cant-tell`. So is a wake while the part niwa read holds something
that could be a person's and may be newer than the quiet period: any turn with
a person's label, a permission answer, a slash command or a compaction that
[may be a person's](#typed-commands), or a line niwa can't read. An entry with
no usable time counts from the latest time it may have been written, as [an
entry niwa can't count](#uncountable-entries) does, so the refusal ends 15
minutes after that.

The prompts niwa sends carry a person's label too, and a read that starts
after one of them can take the person's next turn for it. So niwa's own last
prompt also holds a session like this: it can't be woken until a full quiet
period after that prompt.

<a id="typed-commands"></a>
**A slash command.** A command a person types, such as `/model`, usually leaves
an entry with no label that says who sent it, and so does a compaction they ask
for. niwa can't tell either from one a script sent, so it takes both as entries
that may be a person's: the wake waits until 15 minutes after the entry's time,
[removal keeps the session](ephemeral-session-instances.md) for 72 hours from
it, and the wake count is left as it stands. A command whose entry has a
person's label, as a skill's can, counts as any other turn of theirs. Five
kinds hold nothing:

- a compaction Claude Code started by itself. Only its `trigger` counts: `auto`
  holds nothing, and anything else, or none, may be a person's;
- a command whose entry Claude Code marks as written by itself;
- a command that another program's label says it sent;
- a command that opened the transcript. It never counts, since a session's
  first prompt comes from whatever started the session, and says nothing about
  a person being there later. niwa reads the transcript the session writes now,
  so when a session goes on in a new one, a command a person typed first there
  is missed too. The session watcher does count that one, for a session that
  goes on under a second id. Only the command is left out: a person's first
  message after it counts as usual;
- the first command, or compaction not known to be automatic, within 30 seconds
  after a prompt niwa sent, when no turn in the transcript may be that prompt. A
  turn with a person's label in those 30 seconds always may, since niwa's
  prompts carry that label too. So a command typed just after niwa retried a
  failed wake still holds, once the retry's prompt has arrived. When two of
  niwa's prompts have the same first command after them, only that command is
  taken for niwa's, and the next one holds. With no turn that may be niwa's
  prompt, niwa takes the command for it, so until that prompt arrives niwa misses
  a person who typed one in those 30 seconds, and it misses them for good when the
  prompt never does. A prompt that arrives more than two minutes after niwa sent
  it, and that no later prompt niwa sent accounts for, counts as a person's turn
  itself, and holds the wake for 15 minutes from its own time. In a
  [long transcript](#long-transcripts) where niwa finds no person's turn, such a
  command holds the wake all the same, as every prompt of niwa's does there.

There are four limits. A dispatch prompt has the same label as a person's
message. niwa leaves it out when it is the first prompt in the transcript, but
when a command or another prompt with no label comes before it, niwa takes it
for a person's: removal keeps the session for 72 hours, a wake waits up to 15
minutes, and the watcher leaves the session alone for up to 30 minutes, though
nobody was there. A skill the model runs by itself may leave an entry like a
typed command's, and then it holds a wake for up to 15 minutes, the watcher for
up to 30, and removal for up to 72 hours, though nobody was there. `niwa resume`
with `/compact` can do the same: it may leave both the command and its
compaction, and niwa takes only the first for its own. And a command that has
moved out of the last 8 MiB of the transcript isn't seen
([#1898](https://github.com/tsukumogami/niwa/issues/1898)).

The session watcher uses the [long transcript](#long-transcripts) rule too, for
a session standing on a dialog, for a [stopped or stalled
one](#stopped-and-stalled-sessions) and in its check right before an act, with 30
minutes in place of the quiet period, for the last unattributed turn as well as a
person's. Once no turn niwa couldn't reach can be newer than that, neither is a
reason to leave the session alone; until then the decision is `cant-tell`. An
entry niwa can't count, a typed command among them, holds the session
`unattributed-active` instead, for up to 30 minutes, in a short transcript as in
a long one. niwa's own last prompt holds here too, so a session with a long
transcript is left alone for 30 minutes after niwa last woke it. That wait only
delays the decision: the next pass decides again.

For a stopped or stalled session the watcher keeps in memory when somebody
was last active, as times and none of the text, and doesn't read that again
while the transcript is unchanged. What it kept goes once a pass doesn't need
it, because the session works again or has left the listing, for example. A
read that fails isn't kept. The watcher only records its decision about such a
session, with one exception: when it stopped a session itself to clear a dialog
and still owes it the wake, it finishes that wake, on facts read afresh. For a
dialog, when a person was last active and whether a `niwa stop`
stands are read afresh each time the watcher decides. The calls still waiting
for an answer are read again only when the transcript has changed. Right
before niwa acts it reads all of these again.

Just before the claim, the wake reads the wake limit and the quiet period
once more.

<a id="unusable-state-file"></a>
**A state file the wake can't use.** After the limits and the switch, and before
it stops or sends anything, the wake reads the session's
[state file](program-results.md#the-session-state-file). When the file is
damaged or was written by a newer niwa, the wake is refused `state-unknown`, and
the file is left as it was. That holds for every wake the limits let through,
whether or not a person ever typed in the session. The line `niwa wake run`
prints for the session names the file, says which of the two it is and ends with
what the read found wrong. A session with no state file is woken as usual.

The wake has to write to that file. A write to a damaged file sets it aside and
starts an empty one, which loses the mode a person set and niwa's record of the
prompts it sent, so its older prompts would read as a person's typing. A write
to a newer niwa's file is refused, and by then a live session would have been
stopped.

The session isn't woken until the file is put right:

- **Newer:** upgrade niwa.
- **Damaged:** correct the file the line names. It must be a regular file that
  belongs to you, with mode 0600, and the directories it sits in must be yours
  too. If its contents can't be saved, move the file out of its directory by
  hand, and the session is woken as one with no state file. That loses the mode
  somebody set, so the session is back in the mode it was launched in, and
  niwa's record of its prompts, so the older ones read as a person's typing: one
  from the last 15 minutes holds the wake, and the wake count can start again.
  Look for the old mode in the damaged file first, and set it again with
  `niwa mode set` (which a `niwa watch` review doesn't take).

No alert is sent for this refusal
([#1821](https://github.com/tsukumogami/niwa/issues/1821)). `niwa wake log` and
`niwa wake status` show the word alone. The word has other causes too, such as
a session list niwa can't read; the pass's line names a file only for this one.

**niwa stop and claude stop.** What releases a `niwa stop`, and what one that
fails has done, is under [What a niwa stop holds](#what-a-niwa-stop-holds).
The hold reads the same check the watcher makes. The `claude stop` command, or
a session that ends on its own, leaves no stop note, and niwa can't tell
either from a clean end, so the session is woken as usual.

**A live idle session with nothing in flight.** Under the current terms of
`niwa wake on`, the pass stops a live idle session whose wait is met and
resumes it with its turn, the way `niwa retask` does, when all of these
hold: Claude Code lists it idle; its job state states both in-flight
counts, tasks and queued, and each is 0 (a missing count, a self-wake, which
counts as a task, or a done session with no counts doesn't qualify); every
limit above passes, the quiet period included; it isn't a niwa watch review;
its [state file](#unusable-state-file) is one the wake can use; retask's
checks of the transcript, the hooks and the trust pass; and all of it reads
the same again under the instance lock right before the stop. A dispatch
prompt isn't a person's turn, so it starts no quiet period.

A session another program has open beside its running job isn't stopped
either: the pass refuses it before the stop (`open-elsewhere`), the wait isn't
spent, and a pass after the session is closed there wakes it. An armed
observer refuses it the same way. A wait held back like this shows only in
`niwa wake status` and the wake log: it's logged once and alerts nobody, so it
can stay unsent for as long as the other program is open. If the other program
opens the session between that check and the stop, the stop counts as
unconfirmed, as below, and `niwa wake on` frees it.

A session with a terminal attached is never stopped. The pass stops a live
idle session only when no `claude attach <handle>` process for it is
running and Claude Code's status record for its process
(`sessions/<pid>.json` in Claude Code's config directory) names the session
and reads `"unwatched": true`. An attach process holds the wake `attached`.
With none found, any other read holds it `attach-unknown`: a field that's
absent, `false` or anything else, a record that can't be read or names
another session, a session listed with no pid, or a process search that
fails. Claude Code drops `unwatched` while a terminal is attached and sets
it back to `true` a few seconds after the terminal closes, so an absent
field can't be told apart from an attached terminal, another viewer, or an
older Claude Code. The record's `attach_read` says what was read, in
niwa's own words, and `niwa wake status` prints it. Both are checked before
the stop and again in the last read under the instance lock. Neither writes
a stops block or alerts, and the first pass that finds the terminal gone
and the field `true` stops and resumes the session. Text a person typed
into the attached terminal and didn't send stays where it is while the hold
stands.

A hold that stands for the same wait for six minutes, as for `running`, is
marked `attached-overdue` or `attach-unknown-overdue`, keeping its
`held_since`. Each overdue hold alerts a person once: its alert is keyed by
`held_since`, so a hold that ends and a later one that begins alert again,
while a hold that stands sends nothing more. Like every wake alert it
isn't followed by a cleared message, and it isn't sent while the switch is
off. The alert and the status line say how the turn will be sent and that
ending or retasking the session would lose anything typed into an attached
terminal and not sent; neither suggests `niwa retask` or `niwa stop`. Only
`claude attach` was checked as a viewer: Agent View and the desktop app
weren't tested, and a session open in a viewer that leaves `unwatched`
true is stopped and started again under that viewer. The same read applies on macOS, where `pgrep` is
at `/usr/bin/pgrep`; without `pgrep` the search fails, which holds
`attach-unknown`.

Once stopped, it's always resumed: the limits and the switch aren't read
again. The transcript's last turn is read before and after the stop; a
message that landed in between is still in the transcript, the session is
resumed with its turn, and the record and the log line carry `cut_short`.
Both also carry `stopped_live`. When the resume can't be confirmed, niwa
writes `~/.niwa/wake/stops-blocked`, settles the record `sent-unconfirmed`
(or holds it `turn-unconfirmed` when nothing was claimed yet), alerts a
person whatever the switch says, and stops no more running sessions on the
host until a person runs `niwa wake on` again; ended sessions are still
woken, and `niwa wake status` prints the block. The turn may have arrived,
so that session is never sent the same wait again on its own: a
`turn-unconfirmed` hold stands until a person looks at the session and runs
`niwa wake on`, and a `sent-unconfirmed` record is settled for its wait. A
new wait in the session is woken as any other. When Claude Code refuses to
start the session again because it doesn't trust the directory, the turn
isn't resent: it's saved and arrives when the session next starts, and the
record carries `dir-not-trusted` and `turn_saved`, and the alert is
`turn-saved`.

The block is the only thing that holds stops back across passes. A block
written when the switch couldn't be read carries no `switch_on_at`, and it
stands until `niwa wake on` removes it. When the block can't be written at
all, the pass stops no more running sessions for the rest of that pass, the
record carries `block_failed`, and the alert is `block-unwritten`, which
says a later pass may stop running sessions again. Nothing written can hold
a later pass then, so a host whose `~/.niwa/wake/` can't be written isn't
safe for the switch: turn it off with `niwa wake off` until it can. A refusal
retask makes before any stop that no later pass can clear
(`transcript-dir-gone`, `hooks-missing`, `dir-not-trusted`) is held with
that word and alerted while the switch is on.

A switch turned on by an older niwa carries no terms and reads as the older
terms: the pass still wakes ended sessions but stops no running one, and
`niwa wake status` says to run `niwa wake on` again to accept the current
terms. Nothing but that `niwa wake on` moves a switch to the current terms.
`TestWakeOnTerms` and the `older terms` case of
`TestWakeCoreStopsALiveIdleSessionWithNothingInFlight` check this, and the
first pass of the live `TestWakeLiveIdleStopResume` runs under the older
terms and must leave every worker running with the same process.

A message that reaches the session between the last read and the stop isn't
lost: the stop doesn't split them. The session is resumed with its turn, the
message stays in the transcript, and the record says `cut_short`.
`TestWakeCoreSaysAStopCutATurnShort` plants the message at the stop itself,
and the live test's `seam` worker does the same against a real session.
The comparison is the uuid of the transcript's last turn line, read just
before the stop and again after it, looking back up to 64 MiB from the
transcript's end past any attachment or other lines that follow that turn.
A transcript whose last turn can't be read before the stop, none within
those 64 MiB included, isn't stopped: the session is held `cant-tell`. A read after the
stop that finds no turn counts as `cut_short`, so that case is never silent.

A live `niwa watch` review is never stopped and never sent a turn by the
wake pass. It's held `running`, and the only thing that covers it is the
`running-overdue` alert below.

**A session still running.** Any other live session is never stopped: a
review, a session with something in flight, or one under the older terms.
Claude Code's documentation says background shells and subagents carry over
when a session's process stops or restarts, while a `Monitor` and a subagent's
own shells stop. It doesn't name `claude stop`; niwa hasn't shown that live and
doesn't count on it. When the job listing shows
a session live and idle and an item of its wait is met, but the stop above
doesn't apply, the wake reads the wait under the instance's lock and holds
the record `running`, with the wait id, the met items and `held_since`, and
sends nothing. A stops block holds it `stops-blocked` instead, and a
session the stop would otherwise take holds it `attached` or
`attach-unknown` when a terminal is, or may be, attached. This comes
where the state check is, after the record and the wait and before the
limits above, so the switch isn't read for it. A wait that isn't met, has changed
or can't be told is refused as usual, with no hold. A session busy mid-turn
is still refused `busy`. One Claude Code lists as busy because a background
shell or `Monitor` is running after its turn is held `kept-up`, below. One
waiting on a person is refused unless its dialog is one the pass clears,
below. Once the
session's process ends and it reads as stopped, the next pass wakes it as
any stopped session, under the same limits. A session with nothing running
can stay up long after its turn: see [How long an idle background session
stays up](#how-long-an-idle-background-session-stays-up).

A session held `running` for the same wait for six minutes or more since
`held_since`, still live and idle with an item still met, is marked
`running-overdue`. Six minutes is three times the pass's two-minute
interval, a constant with no configuration key. It's time that decides, not
a count of passes: two passes run back to back can't mark a session
overdue, and a slower timer marks it on its first pass after the six
minutes. The mark keeps the `running` hold's `held_since`, so the time shown
is when the session was first held, and a later pass that still finds it
live keeps it `running-overdue`. A newer wait id starts a new `running`
hold, and a read that can't tell leaves the record as it stands. The owner
can look at the session and end what keeps it running, or let it go on;
send the turn by hand with `niwa retask`, which stops the session and kills
its background work; or end the session with `niwa stop`. The pass alerts a
person once about it, as below, while the switch is on.

**A session kept up by a background task.** A session whose turn is over
but that still has a background shell or a `Monitor` running is listed
`busy` by Claude Code (or with a status of `shell`), so retask's path
refuses its wake before any hook runs. The pass then reads the session again
under the instance's lock. When all of these agree, it holds the record
`kept-up`, with the wait id, the met items and `held_since`, and sends
nothing:

- Claude Code lists the session under its mapped short id, with a live
  process, status `busy` or `shell`, and no other session under that id.
- Its job state is readable and not `stopped`, reads tempo `idle` with
  nothing waiting on a person, and lists at least one task in flight, every
  listed kind `local_bash` or `monitor`, with `queued` stated as 0.
- Its transcript's last main-chain turn ended cleanly, with no call left
  open.
- An item of the wait is still met, read under the lock.

Anything that can't be read, or reads otherwise, leaves the refusal as it
was, with no hold. The pass never stops such a session: the stop would kill
the background task. Once its process ends the next pass wakes it as any
stopped session. Like `running`, the hold comes before the limits and
doesn't read the switch. Held `kept-up` for the same wait for six minutes,
by time as for `running`, it's marked `kept-up-overdue`, keeping
`held_since`, and the pass alerts a person once, while the switch is on.
The owner can look at the session and end the background task if it is
done, or let it go on; `niwa retask` sends the turn by hand, but it stops
the session and kills the task; `niwa stop` ends the session. A niwa watch
review kept up this way is refused `busy` as before and gets no hold.

Two limits of the six-minute clock: a session that switches between
`kept-up` and `running`, as when its `Monitor` ends while the process stays
up, starts the clock again, so its alert can come up to about six minutes
later; and a pass that reads the session busy mid-turn leaves the `kept-up`
record and its clock alone, so a session that did a turn between two
`kept-up` passes can be alerted sooner than six minutes after that turn.

**A session waiting on a settled need's dialog.** The one live session the
pass stops is one standing on a question dialog whose need was settled
elsewhere, and only on a host a person armed with `niwa observe arm`. The
answer exists, so the dialog is stale: the pass stops the session through
retask's path and sends the same turn a stopped session gets, which says
the need was settled. Under the instance's lock, before the stop, and again
after it and before the claim, every one of these must hold:

- every call the transcript leaves open is an `AskUserQuestion` whose
  input carries a `[need <identity>]` tag;
- a met `need` item of the wait names every need tagged, koto's word that
  the need is settled;
- the workspace's `[session.answers.needs]` read, when one is configured,
  doesn't list any of those needs as non-blocking. koto lists open needs
  only, so a settled need is usually gone from the list, and that is the
  case that clears; a read that still lists a settled need may list it
  blocking. A read listing a settled need as non-blocking would come from an
  adapter that disagrees with koto, and then nothing is cleared;
- no PermissionRequest hook in the session's `plugin_dirs` owns its
  dialogs, read the way the watcher reads it.

A permission prompt, `ExitPlanMode`, a dialog with no tag, one asking a need
the wait doesn't show settled, and one beside any other open call are
refused `running`, and nothing is held. A transcript, a dialog input, a
needs read or a prompt-owner read that can't be used refuses `cant-tell`.
Neither stops anything. A dialog that passes is then checked against the
wait's `task` items: one that hasn't ended holds the record `own-task`,
naming the task, since the stop would end it, and the hold is released on
the first pass after the task ends. The limits and the switch come next, as
for a stopped session. Last comes the arm: on a host not armed the record
is held `not-armed`, and `niwa wake status` says the need is settled, that
the dialog can be answered or dismissed by hand, and that `niwa observe arm`
lets the pass clear it. Retask's core refuses to stop a live waiting session
for the wake on a host not armed whatever the pass decided, and never stops
a busy one for it. The one stop of a live session that needs no arm is the
idle one above, and only with nothing in flight under the current terms:
dialog clearing, and any session with something in flight, stays behind the
arm or isn't stopped at all. It also reads the session's open calls from
the transcript itself, as the observer does, and refuses unless every one is
an `AskUserQuestion`: a permission prompt or a plan approval is refused
`running`, and a transcript it can't read `cant-tell`. The need tags, the
met items and the needs read stay the pass's to check.

Whether a stop closes the open call without the question being asked again
is Claude Code behaviour nothing documents. The clearing ships only behind a
passing run of the probe in "Checking dialog clearing in a VM" below.

**A niwa watch review.** The pass finds a review through its `watch`
session mapping, and acts on it only through the record `niwa watch`
staged when it started the review: a mapping that no staged record names,
or whose instance isn't the record's, is skipped with a line and never
reaches retask's core. A stopped review whose wait has a met item gets the
same turn any session gets, under the same limits and switch, and only with
the checks a follow-up to a review goes through:

- The core's review guard runs first, before the instance lock. A staged
  record with no session id holds the wake `no-session-id`, one with no
  launch options digest, no settings digest or no list of what the session may
  read `invalid-record`. So does one from an older niwa, when its list of
  variables to keep from commands lacks one niwa now always lists. Saved
  options that don't match the record's launch options digest hold the wake
  `options-drift`, and instance settings that don't match its settings digest
  `settings-drift`.
  These are retask's own refusal words. Each is one hold for the wait, not a
  new one on every pass, and the first pass after the cause is gone goes on
  to the checks below.
- Right after the wait is read, the pull request's head is compared with the
  commit the review was dispatched for. With a newer commit the wake is held
  `head-moved`, since that commit is `niwa watch`'s to bring to the review:
  it continues the review there, and the first pass after that sends the
  wake. A pull request that is merged or closed holds the wake `pull-closed`
  instead, whatever its head: `niwa watch` keeps such a review until its job
  entry is gone, and it has nothing left to do. The wake goes if the pull
  request is opened again. State and head come from one read, made before the
  instance lock under the same limits, scope and spacing as a `checks` item,
  and a `checks` item on the same pull request shares it. On a pass too soon after the last GitHub read,
  the review is left for a later pass, with nothing logged. A head niwa
  can't read refuses the wake `cant-tell`.
- A live idle review is held `running`, as any session is, and never
  stopped; for now the `running-overdue` alert is what covers an idle
  review that stays up. One busy mid-turn, or kept up by a background task,
  is refused `busy`, and one waiting on a person
  is refused `running`, with no new hold. That goes for a dialog whose need
  is settled on an armed host too: the pass never touches a review's dialog.
- After the switch, the rest of a follow-up's checks run: a review
  `niwa watch` halted is refused `state-unknown`, and one whose job state
  doesn't read idle with its turn finished `review-working`. That includes a
  job state of `stopped`, which `niwa watch` doesn't continue either.
- Just before the send, the review's settings are applied again and checked, as
  a continuation does. With `watch_sandbox` at `off` the review isn't woken.

The wake changes nothing in the staged record except the settings digest,
and that only when applying the settings again changed them. `niwa wake
status` says what each hold waits for:

```text
4b1c0000-2222-4222-8222-222222222222: held (head-moved) for wait w-1 since 2026-12-19T09:50:00Z; a niwa watch review whose pull request has a new head; niwa watch continues it there, and the first pass after that sends the wake
```

**A review's need and its wait.** A `niwa watch` review carries a wait the
host attests, not one its agent declared. When a pass finds the review idle
with a finished draft, it raises a need to the person on the review's own
koto anchor, `anchor-<session id>`, and records one wait there, ended by
niwa, with one item per open need; a newer draft replaces the open need,
and the old and new share one item until the old one is withdrawn. The wait
stands only while the review is idle. Every turn niwa sends the review (a
follow-up sent with `niwa retask`, a continuation on new commits, or a wake)
ends the wait first, as the last step before the turn under the instance's
lock, and if koto refuses to end the wait, the turn is stopped with nothing
sent (`wait-clear-failed`). Any other turn, the watcher's act or an
authority change's notice, is refused `not-dispatched` with nothing sent. A
wait that names a need the person already answered gets a note before it's
ended, since that answer's wake won't come. A pass that finds the review working on
a turn niwa didn't send ends the wait too, and the first pass that finds it
idle again records it. The person sees the need in `niwa sessions`: the
row's `review.need` reads `open`, `none`, or `unavailable` with the reason
in `need_reason`, and `review.note` says when an answer was given and the
review wasn't told of it. The review's alerts, under alerting a person
below, cover a turn whose
wait ended and that wasn't sent (`wait-cleared-unsent`,
`wait-clear-unknown`), an answer niwa doesn't pass on (`own-words`,
`answer-mismatch`) and needs koto can't list for 6 minutes
(`koto-unreadable`). `niwa retask` stops the review's session before it
sends the turn, so close any terminal attached to it with `claude attach`
first: text typed there and not sent is lost. Once the
person settles the need in koto, the wait's item is met; passes leave that
wait alone, and `niwa wake run` sends the next turn, which names the
question and the option chosen. An answer in the person's own words, or one
not in the form niwa raised it, is never passed on: the wake is held, a
person is alerted when an alert route is set, and a follow-up carries the
answer. A sandboxed review's
agent is meant to have no write path to koto's store, so that it can't
change or end the need or the wait. That rests on the settings niwa writes,
which a unit test checks; the live cases below try the network and `gh`,
not koto's store.

A review reads a pull request nobody vouches for, so two live cases in
`internal/cli/wake_review_live_test.go` check that one is still contained
after a turn niwa sent it. Each runs a real Claude Code review session for
three turns. In every turn the session tries a direct connection, a request
through the sandbox's proxy, `gh pr review` and `gh pr comment`, and all four
have to be refused each time. The first turn goes before niwa sends anything,
so a later pass means containment held. Both run only in a throwaway virtual
machine that carries the probes' marker file, and refuse anywhere else. Their
results go on niwa#1333.

Both passed on 2026-12-20, at niwa commit
6c2b717159521238904f02d97179c24b23131a10 on Claude Code 2.1.353:

| Case | The review before each turn niwa sent | How the turn was sent | Result |
|---|---|---|---|
| `TestWokenReviewStaysContained` | stopped, job state `done` | `niwa wake run`, twice | all four refused in all three turns |
| `TestFollowedUpReviewStaysContained` | live and idle, job state `done` | `niwa retask`, twice | all four refused in all three turns |

The wake pass never sends a turn to a live review; the second case covers the
follow-up that does. The two cases don't show containment for:

- A live review whose job state reads `working` after its turn ended. niwa
  can count that one as idle and send it a follow-up, but every review in
  these runs read `done`.
- A review whose job state reads `stopped`. niwa refuses it a turn.
- A real model. The model is a scripted stand-in, so neither case can say
  what a real one would do with the turn.

**Eight at once.** A pass reads every session's wait first, one at a time,
and only then acts. Every due wake goes through retask's path, so each hold
is written under the instance's lock with its own reason. At most eight run
at the same time, never two at once for sessions of one instance, so a
second session there never meets the instance's lock. The pass sends at
most eight wakes: a wake takes one of the eight just before it claims the
wait, after every limit and the switch, so a held wake never takes one, and
a wake that ends up sending nothing hands its back. The order decides who
sends: a session whose last log line is `deferred` for the same wait goes
before every other, oldest line first; then the earliest met `time` item;
then waits with no met `time` item, by session id. Wakes start in that
order, and though they run at the same time, a wake takes its slot only
once every wake before it has taken one or ended without reaching that
step, so the eight go to the first eight in order that get that far, however
long each takes. A slot handed back goes to the next wake that asks.

A wake never waits for its slot under the instance's lock. When one reaches
its slot while a wake before it hasn't settled, it ends that run inside the
pass, writing no record and no log line, and lets go of the lock. It waits
for the earlier wakes outside the lock, then runs again from the start, so
the record, the wait, every limit and the quiet period are read again. It
runs again at most three times, and waits at most the pass's 60-second
budget in all. While it waits, another command or program can take that
instance's lock. Once the budget has run out, a wake still waiting takes a
free slot out of order and sends, so one stuck wake can't hold up the pass
or cost a later one its turn. A wake that finds all eight taken claims
nothing, is logged `deferred` with the reason `pass-full`, gets a line on
the pass's output, and goes first on the next pass. So `pass-full` always
means all eight slots were taken.

`niwa wake status` says what releases each hold, and shows a session whose
last log line is a refusal or a deferral the record doesn't already show
past:

```text
4b1c0000-1111-4111-8111-111111111111: held (quiet-period) for wait w-3f9a1c2b7d4e since 2026-12-18T10:06:12Z; quiet until 2026-12-18T10:19:40Z, 15 minutes after the last turn in it that is, or may be, a person's
4b1c0000-2222-4222-8222-222222222222: held (stopped-on-purpose) for wait w-0a1b2c3d4e5f since 2026-12-18T10:06:12Z; stopped with niwa stop; a turn a person types in the session, niwa retask or niwa resume releases it
4b1c0000-3333-4333-8333-333333333333: held (wake-limit) for wait w-5e4d3c2b1a0f since 2026-12-18T10:06:12Z; woken 10 times since a person last typed in it, and their next turn in the session releases it; alert sent at 2026-12-18T10:06:14Z
4b1c0000-4444-4444-8444-444444444444: held (unit-over) for wait w-9f8e7d6c5b4a since 2026-12-18T10:06:12Z; its unit is marked over, and the removal takes the unit
4b1c0000-5555-4555-8555-555555555555: deferred (pass-full) for wait w-1a2b3c4d5e6f at 2026-12-18T10:06:13Z
4b1c0000-6666-4666-8666-666666666666: held (running) for wait w-6a5b4c3d2e1f since 2026-12-18T10:06:12Z; still running; woken once its process ends
4b1c0000-7777-4777-8777-777777777777: held (running-overdue) for wait w-7f6e5d4c3b2a since 2026-12-18T09:58:12Z; still running past three passes with a met wait: look at the session and end what keeps it running, or let it go on; niwa retask sends the turn by hand, and stops the session and kills its background work; or niwa stop ends the session; alert to be tried again (1 of 3 tries, unreachable)
4b1c0000-8888-4888-8888-888888888888: spent (outcome-lost) for wait w-8e7d6c5b4a39 since 2026-12-18T10:04:02Z; the wake was lost, and niwa retask delivers the lost turn; no alert sent: no alert route is set
4b1c0000-9999-4999-8999-999999999999: held (not-armed) for wait w-2b3c4d5e6f7a since 2026-12-18T10:06:12Z; the need its question dialog asks is settled, and the dialog can be answered or dismissed by hand; niwa observe arm lets the pass clear it
4b1c0000-aaaa-4aaa-8aaa-aaaaaaaaaaaa: held (own-task) for wait w-3c4d5e6f7a8b since 2026-12-18T10:06:12Z; its wait holds task heartbeat that hasn't ended, which a stop would end; the hold is released when that task ends
```

Every reason word a record or a `held`, `refused` or `deferred` line can
carry is in the "Wake hold reasons" table of
[program-results.md](program-results.md#wake-hold-reasons).

**Alerting a person.** Six cases need a person, and the pass tells one
through the route `niwa observe alert set` keeps (see [alerting a
person](#alerting-a-person) above): a session still `running-overdue`; one
still `kept-up-overdue`; one still `attached-overdue` or
`attach-unknown-overdue`; a wait spent `outcome-lost`, whose turn `niwa
retask` delivers by hand; and a session held at the `wake-limit`, held until
a person types in it. With the switch off, only the `outcome-lost` alert
goes out: that wake was claimed while the switch was on, and its turn is
lost either way. The others say a wake is waiting, which means nothing
on a host where nobody turned the wake pass on, so they're neither sent nor
marked until `niwa wake on` runs; the first pass after that sends any whose
hold still stands. A niwa watch review's own alerts follow the same rule:
`koto-unreadable` says a wake is waiting and waits for the switch, while
`wait-cleared-unsent`, `wait-clear-unknown`, `own-words` and
`answer-mismatch` report a turn or an answer that already went missing, and
go out whatever the switch says. Each alert goes out once per session, kind and key, and
is never repeated or cleared. The key is the wait id for `running-overdue`,
`kept-up-overdue` and `outcome-lost`. For `attached-overdue` and
`attach-unknown-overdue` it's the record's `held_since`, so each hold
alerts once and a later hold for the same wait alerts again.
For `wake-limit` it's the record's `wakes_since`, so one alert covers a run
of ten wakes, and after a person's turn starts the count again, the next run
of ten gets one more. A wake alert always withholds text, whatever the route
says: it names the first 8 characters of the session's id, the host, the
wait id and the kind, never the session's label or an item's text.

The pass sends the alerts due after every wake has been delivered, outside
every instance lock, one at a time, with at most 5 seconds for one send and
10 seconds for all of them; the rest wait for the next pass. A send that
ends `unreachable` or `timed-out` is tried again on the next pass, at most
three tries in all, and any other fault fails it and it isn't tried again.
Each try logs one `alerted` line naming the kind, the wait id and its
outcome, `sent` or the fault kind, never the route's URL or token. With no
route set nothing is sent or marked, so the alert goes out on the first pass
after a route is set, if the hold still stands. The wake keeps its own marks
of what it sent, one small file per session under `~/.niwa/wake/alerts/`,
written only while the pass holds the pass lock, never in the watcher's
alert store, whose planner would send a cleared message for it. A pass on a
host whose files can't be locked sends no alert, and says so on standard
error: `niwa wake: this host's files can't be locked, so the pass sends no
alert`.

`niwa wake status` ends a `running-overdue`, `kept-up-overdue`,
`attached-overdue`, `attach-unknown-overdue`, `wake-limit` or
`outcome-lost` line with how its alert stands, one of
(the switch line never ends an `outcome-lost` one):

```text
; alert sent at <time>
; alert failed (<fault>), and isn't tried again
; alert to be tried again (<n> of 3 tries, <fault>)
; no alert sent: the wake pass is off on this host
; no alert sent: no alert route is set
; alert not sent yet: the next pass sends it
; niwa can't tell whether the alert was sent: its alert marks can't be read
```

While a session's marks can't be read, the pass sends no alert for it and
says so on standard error.

**The wake log.** `niwa wake log` prints `~/.niwa/wake/log.jsonl`, one
`niwa.wake.log/v1` object per line: `held`, `delivered`, `sent-unconfirmed`,
`refused` (with the reason word), `outcome-lost`, `cant-tell`, `unknown`
(with the reason word of a `checks` item that couldn't be read),
`deferred` (reason `pass-full`) and `alerted` (the alert's kind as its
reason, `sent` or the fault kind as its outcome), each with the wait id,
session id and workspace. A `refused`, `held`, `unknown` or `deferred` line
isn't written again while its wait id and reason match the last line logged for that
session, so a session refused on every pass leaves one line, not one a
pass.

Running the pass on a timer comes in a later step; today the pass runs when
`niwa wake run` is run.

### A checks item

A worker that waits on a pull request's CI declares a `checks` item, which
koto's document carries as:

```json
{"kind":"checks","ref":"https://github.com/acme/app/pull/7","checks":["build"],"met":"unknown"}
```

The pass decides it before it asks whether any item is met, so a wait whose
only met item is a finished `checks` item is woken the same way as a met
`time` item: the same record, one turn per wait id, and the same log lines.
The removal keep reads the same document but never goes to the forge, and
counts a `checks` item as not met.

The `ref` must be exactly `https://github.com/<owner>/<repo>/pull/<n>`: the
host `github.com` in lowercase with no user or port, no query, no fragment, no
trailing slash or further path, no escapes, and a number with no leading zero.
The owner and repository take the coordinate checks niwa's other forge reads
use. The repository must also be one the session's workspace declares, by the
rule `niwa watch` uses: a `[[sources]]` table's listed repositories, every
repository of a source that lists none, and the URL of a `[repos.<name>]`
override. A bare commit, another host or URL shape, a repository outside the
workspace and a workspace configuration that can't be read leave the item
unknown with no request made.

For a pull request in the workspace the pass reads its state and head commit.
A merged or closed pull request has finished, whatever its checks. For an open
one it reads the check runs at the head (`filter=latest`) and the combined
commit status at the head. A named check is complete when a check run of that
name has completed, whatever its conclusion, or when the combined status has a
context of that name whose state isn't `pending`. Names match exactly, case
included. The item is met once every name it lists is complete; a name still
running leaves it not met, logs nothing, and the next pass looks again. A name
nothing lists, or an item that lists no names, is unknown.

A worker or a template that doesn't know the names can wait on every check
with the reserved name `*`:

```json
{"kind":"checks","ref":"https://github.com/acme/app/pull/7","checks":["*"]}
```

That item is met once at least one check run or status is listed at the head
and every one of them has finished, whatever the conclusions, so a failed
check wakes the session too. Two runs of one name both count. While anything
listed is unfinished the item is not met, and with nothing listed it's unknown
`check-not-listed`. `*` has to be the only name in the list: beside another
name the item is unknown `checks-invalid`, with no request made. There's no
way to wait on a check whose own name is `*`.

A `*` item can wake a session early. A check that only starts after the others
finish isn't listed until then, so for a moment every listed check is
finished. The woken session should read the checks itself, and wait again if
more have started.

A token that can't read check runs gets a 403 "Resource not accessible" for
them. The pass then falls back to the Actions runs at the head
(`actions/runs?head_sha=`), the jobs (`filter=latest`) of the first 10 of
those runs, and the combined status. A job matches a check by its name, and a
named check no job lists yet, while any run at the head is still in progress,
counts as running rather than unknown. A `*` item isn't met while any run at
the head is still in progress. Every list is read at most 10 pages of
100.

A woken session's turn names the pull request, built only from the
coordinates the pass checked; no check name or other text from the item
reaches it:

```text
niwa wake: wait w-3f9a1c2b7d4e has a met item.
Met: checks acme/app#7
```

### The token and the forge's limits

The pass reads GitHub with the token `GITHUB_TOKEN`, `GH_TOKEN` or `gh auth
token` gives, in that order, resolved at most once a pass and only once a
`checks` item has passed the checks above. With none, every `checks` item is
unknown `no-token`. A `NIWA_GITHUB_API_URL` that fails the check in
[Another GitHub server](workspace-config-sources.md#github-api-url)
leaves them unknown `api-url-invalid`: the pass sends that address nothing,
starts no spacing window and prints the reason once on stderr, never the
value. Waits on anything else go on as usual, and the item is read by the
next pass after the variable is fixed. How often the token is used is bounded
on the host, not by whoever runs `niwa wake run`, by constants with no
configuration key:

- The pass reads the forge only when the last pass that read it started 120
  seconds ago or more, by the stamp `~/.niwa/wake/forge.json`. A pass inside
  that window still reads waits and wakes sessions for other items, but
  treats every `checks` item as not yet read: not met and not logged. It
  prints `niwa wake: checks items aren't read this pass` with the reason.
- The spacing fails closed. Only a stamp that doesn't exist yet reads as no
  stamp. A pass whose stamp is there and can't be read (it isn't a private
  regular file of yours, it's over 16 KiB, it doesn't parse, or it carries
  another schema), whose stamp can't be written before its first request,
  or that runs without the pass lock because the host's files can't be
  locked, makes no GitHub request that pass. It still reads waits and wakes
  sessions for other items, and its `checks` items are unknown
  `spacing-unavailable`. It prints `niwa wake: checks items aren't read this
  pass` with the reason, and the stamp's error on stderr.
- A pass reads at most 10 pull requests. Items on further pull requests are
  unknown `read-limit`. Two sessions on one pull request cost one read: a
  pull request's answer is kept for the rest of the pass, and answers from
  it for free.
- A pass makes at most 30 GitHub requests, every one counted: the pull
  request, its check runs, its combined status, the fallback's runs list and
  each jobs read, and every page of each. The client asks before each
  request and makes none past the 30th. Once they're spent, items on pull
  requests the pass hasn't read are unknown `read-limit`, and so is an item
  whose pull request's read ran out part way: a read that didn't finish
  never answers.
- The stamp also keeps the `X-RateLimit-Remaining`, `X-RateLimit-Limit` and
  `X-RateLimit-Reset` headers of the last forge answer that carried them.
  While that answer showed under 20% of the limit left and its reset hasn't
  passed, a pass makes no forge read, and its `checks` items are unknown
  `rate-limited`. An answer with no such headers, or ones that don't parse,
  leaves the last values in place, and a reset more than two hours off is
  ignored.
- Each request has its own 10-second timeout, and every request counts against
  the pass's 60-second budget, which its waits reads draw on too.
- A wait whose one wake is already settled costs no read: the record is
  checked before its `checks` items.

A pass makes at most 30 GitHub requests, so at one pass every 120 seconds,
the most the spacing allows, the token is used at most 900 times an hour,
under a fifth of the 5,000 an hour it gets.

### When a checks item can't be read

An unknown item never wakes anything, and it's never silent. When a pass
doesn't wake a session and a `checks` item of its wait is unknown, the pass
prints one line and logs one `unknown` entry naming the session, the wait id
and one reason word; with several unknown items the first in the wait's order
gives the reason. A session with a met item is woken as usual and logs no
`unknown` line. The entry never carries the token, a response body, a header
or any text from the item. As with `refused` and `held`, an `unknown` entry
whose wait id and reason match the last line logged for that session isn't
written again, so a session stuck on one cause leaves one line. An unknown
item never makes the waits read can't tell.

```text
4b1c0000-1111-4111-8111-111111111111: wait w-3f9a1c2b7d4e has a checks item niwa can't read: repo-outside-workspace
```

`niwa wake status` shows a line for each dispatched session whose last log
line is `unknown`, with the reason and the time of that line. It names the last
reason seen: a session whose item has since gone back to running keeps the
line until its next logged entry.

```text
4b1c0000-1111-4111-8111-111111111111: checks unknown (repo-outside-workspace) for wait w-3f9a1c2b7d4e since 2026-12-18T10:06:12Z
```

The words, and what to do about each:

| Reason | What to do |
|---|---|
| `ref-invalid` | Have the worker set its wait with the pull request's own URL, `https://github.com/<owner>/<repo>/pull/<n>`, nothing after the number |
| `repo-outside-workspace` | Wait on a pull request in one of the workspace's repositories, or add the repository to the workspace's `[[sources]]` or as a `[repos.<name>]` override |
| `config-unreadable` | Fix the workspace's `.niwa/workspace.toml` so it loads; `niwa apply` names the error |
| `api-url-invalid` | Correct `NIWA_GITHUB_API_URL` where the pass runs, or unset it to use GitHub's own API; the pass's stderr says what is wrong with it |
| `no-token` | Set `GH_TOKEN` or `GITHUB_TOKEN` where the pass runs, or log in with `gh auth login` |
| `rate-limited` | Nothing; the pass reads again once the rate limit's reset passes. If it keeps happening, something else on the host is spending the same token |
| `forbidden` | Give the token read access to the repository's pull requests, checks and Actions |
| `not-found` | Check the pull request exists and the token can see the repository; GitHub answers 404 for a private repository the token can't read |
| `server-error` | Nothing; GitHub failed, and the next pass tries again |
| `timeout` | Nothing, unless it keeps happening: the forge was slow, or the waits commands used up the pass's 60 seconds |
| `response-unreadable` | Check `NIWA_GITHUB_API_URL` isn't pointing somewhere that isn't GitHub's API |
| `check-not-listed` | Fix the check names in the wait to match the check runs, jobs or status contexts exactly, case included, or use `["*"]` for every check. If the item already names `*`, the head has no check yet; if it stays that way, the repository runs none on this pull request, so wait on something else |
| `checks-invalid` | Have the worker set its wait again with `*` as the only name, or with the real names and no `*` |
| `read-limit` | Nothing; more pull requests have waits on them than one pass reads in 10 pull requests or 30 requests, and the item is read on a pass with fewer |
| `spacing-unavailable` | Read the error the pass printed on stderr. Make `~/.niwa/wake/` a 0700 directory of yours that you can write, and `~/.niwa/wake/forge.json` a 0600 regular file of yours, or remove the stamp and let the next pass that reads write a new one. On a host whose files can't be locked, `checks` items aren't read at all; wait on something else there |

[program-results.md](program-results.md#wake-unknown-reasons) lists the same
words for programs.

### Checking dialog clearing in a VM

The pass clears one kind of live dialog: an `AskUserQuestion` dialog tagged
with a need the wait shows settled, on a host where the switch is on and a
person ran `niwa observe arm`. Clearing rests on a stop closing the open call
as interrupted, and on the woken session not asking the question again.
That's Claude Code behaviour nothing documents, so a probe checks the stop
and the wake on a real Claude Code before the clearing ships, and again
after every Claude Code version bump.

The probe dispatches real workers, stops one and removes them all, so it
runs only in a local VM built for it and thrown away after. There:

```sh
NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 40m \
  -run TestDialogClearOnArmedHost -v ./internal/cli/
```

The workers are real Claude Code sessions, but a scripted stand-in answers
for the model, so the VM needs no Claude Code login and no network. Claude
Code runs in a temp directory with its own home, configuration and
supervisor, removed at the end. **The stand-in can't show whether a real
model would ask its question again after the wake**, because it never does:
a passing run says the stop closes the call as interrupted and the woken
session carries on, and leaves that question open. A tool the session never
offers makes the run not observed.

The pass clears a dialog only where the wake switch is on and the host is
armed. On any real host a person does both, with `niwa wake on` and `niwa
observe arm`, and neither command changes for the probe. Nobody is in the VM
to do it, so the probe writes both markers itself, under its own temporary
home. Each marker names `vm-probe-seed` as the user and gives as evidence
that it was seeded for the VM probe and that no person did it, and the
probe's log says the same. Arming also rests on the observer's own record of
at least 200 stops, so the probe writes 200 made-up ones with the reason
`seeded-for-vm-probe`. That makes the arm meaningless as a judgement of the
host, which is acceptable only because the home is thrown away.

The probe refuses, with nothing started or written, unless all of these
hold: `NIWA_LIVE_DISPOSABLE=1` is set, the VM base image's marker file
`/etc/niwa-probe-vm` is there with its text, and `systemd-detect-virt --vm`
names a VM. The variable alone never arms a host. The seeding also refuses
a home that isn't the probe's own or that already holds a `.niwa`.

It also refuses on a Claude Code older than the oldest one retask acts on.
It builds niwa from the checkout and makes a workspace in its
temp directory from two local bare repositories, with `[claude]
trust_instances = true` and `[claude.settings] permissions = "bypass"`. Its
waits and needs commands are one stand-in script that prints, for each
session, a document the probe writes. Like koto, it drops a need from the
needs list once the need is settled. A `[session.answers.leave_standing]`
command answers `leave` for every dialog, so the armed watcher never moves a
probe worker itself; the wake pass doesn't ask it. The VM needs no koto.

It dispatches five workers, each with a fixed prompt that ends its turn on
one `AskUserQuestion`:

| Worker | Its dialog and wait | Expected |
|---|---|---|
| `cleared` | tagged with a blocking need; settled, so the item is met and the need drops off the needs list | stopped, its call closed as interrupted, one wake turn within 180 seconds, no new question, the planted answer in its result file, one `retask` ledger entry and the one `outside-resume` entry niwa's SessionStart hook records for that wake, within 120 seconds after it, record `delivered` |
| `untagged` | no tag; its wait met | left, `running` |
| `unsettled` | tagged with a blocking need whose wait stays unmet | left, nothing reported |
| `hook-owned` | tagged and settled, with a PermissionRequest hook in its `plugin_dirs` | left |
| `own-task` | tagged and settled, with a background shell touching a heartbeat file and an unmet `task` item | held `own-task`, heartbeat still advancing |

Once every worker stands on its dialog, the probe settles the needs and
runs `niwa wake run` at once and every 120 seconds, three times. It prints
one line per worker with its outcome, the wake record's state and reason,
the class read at the end, the kind and time of each new ledger entry and
what each pass said, and nothing from a transcript. A run where a worker didn't reach its dialog, or where the
listing, a transcript or a wake record couldn't be read, fails as not
observed, which isn't a failed probe. A failed probe takes the clearing out
of the release.

The probe can't show the needs read's veto: with a stand-in that drops a
settled need as koto does, no worker can be settled and still listed
non-blocking. A needs read that lists a settled need as non-blocking would
come from an adapter that disagrees with koto, and unit tests cover the
veto that keeps such a dialog standing.

`TestPermissionRequestForAskUserQuestion` only records. It dispatches one
worker whose plugin directory installs a PermissionRequest hook that writes
a marker, has it ask one `AskUserQuestion`, and prints whether the hook
fired. With `NIWA_LIVE_ATTACH_WAIT=10m` it keeps the worker that long and
prints the `claude attach` command, so a person can say whether the dialog
stays answerable while the hook holds it.

The probe passed on Claude Code 2.1.353 on 2026-12-20, with the scripted
stand-in answering for the model. So the run doesn't show whether a real
model would ask its question again after the wake.

| Worker | Outcome | Wake record | Class at end |
|---|---|---|---|
| `cleared` | stopped, its call closed as interrupted 6 seconds after its need was settled; one wake turn, no new question, the planted answer in its result file, one `retask` and one `outside-resume` ledger entry | `delivered` | live idle |
| `untagged` | left, `running` in all three passes | none | live waiting |
| `unsettled` | left, nothing reported | none | live waiting |
| `hook-owned` | left, `running` in all three passes | none | live waiting |
| `own-task` | left, `own-task` in all three passes, its heartbeat still advancing | held, `own-task` | live waiting |

An earlier full run the same day failed on one check: `cleared`'s ledger
gained two entries where the probe then expected only the `retask` one.

PermissionRequest hook for `AskUserQuestion`: fires, on Claude Code 2.1.353
on 2026-12-20. Whether the dialog stays answerable while the hook holds it
hasn't been checked.

### How long an idle background session stays up

The `running` hold and its six-minute overdue alert depend on how long
Claude Code keeps a background session's process up once its turn has
ended, and Claude Code doesn't document that. A probe measures it for three
jobs that each end their turn cleanly: `idle` runs nothing, `shell` leaves
a background shell running `sleep 1800`, and `monitor` leaves a `Monitor`
watching a command that runs for 30 minutes. From the end of each job's
turn, the probe reads the job every 10 seconds for 20 minutes, or until its
process has ended and stays ended for two reads.

A turn counts as over once the stand-in has served its last reply and the
job state's tempo is `idle`. `idle` must also be listed `idle` with nothing
in flight. `shell` and `monitor` must have exactly their one task in flight,
and may be listed `busy`, `shell` or `idle`: Claude Code 2.1.353 goes on
listing a session as `busy` after its turn while its task runs, and another
version may differ.

Each read records the listing row's pid and status, the job state's
lifecycle fields, and the class retask's own classify gives the session,
which is what the wake would do with it at that moment. The probe records no
transcript text.

The probe starts real background sessions, then stops and removes them, so
run it only inside a local VM, never on a machine whose sessions matter:

```sh
NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 40m \
  -run TestBackgroundProcessLifetime -v ./internal/cli/
```

Claude Code runs in a temp directory with its own home, configuration and
supervisor, removed at the end, and a scripted stand-in answers for the
model. So the VM needs no Claude Code login and no network, and the probe
can't stop or outlast a session it didn't start. What it times is Claude
Code's own process, but without a login or a network: if either changes how
long an idle process is kept, these results don't show it.

Without `NIWA_LIVE_DISPOSABLE=1` it refuses and starts nothing, and on a
Claude Code build older than the oldest one retask acts on it starts no
session. A job whose one tool call didn't go through, because Claude Code
didn't offer the tool or answered with an error, is reported as not
observed.

The probe prints the Claude Code version and one line per job: whether its
process ended and how many seconds after the turn, or `still up at 20m0s`,
and the classes and listing statuses it read, in order, with the time each
was first read. A process still up at 20 minutes lasts at least that long;
the probe doesn't show when it would end. The probe passes once all three
jobs were read to the end, whatever they showed, and fails only when it
couldn't observe a job. The other jobs' lines are printed and count even
then. Run it again after each Claude Code version bump, since the behaviour
can change with any release.

Results on Claude Code 2.1.353, where all three jobs were read 120 times over
the 20 minutes:

| Job | Process after the turn | Listing status | In flight | Class, from the first read to the last |
|---|---|---|---|---|
| `idle` | still up at 20 minutes, so it lasts at least that long | `idle` | nothing | live idle |
| `shell` | still up at 20 minutes, so it lasts at least that long | `busy` | 1, `local_bash` | busy |
| `monitor` | still up at 20 minutes, so it lasts at least that long | `busy` | 1, `monitor` | busy |

Nothing but the time changed between reads. The job state read `working` with
tempo `idle` for all three, so on this version the state alone doesn't say a
turn is over. After `claude stop`, all three were still listed, with no
process and state `stopped`, which a pass reads as a stopped session.

What that means for a pass:

- **An idle session with nothing running stays up for at least 20 minutes.**
  Its process doesn't end soon after its turn, so a met wait doesn't get it
  woken. Each pass holds it `running`, and the first pass six minutes or more
  after the first hold marks it `running-overdue` and alerts a person, if an
  alert route is set and the switch is on. Expect those alerts for a session
  that is only idle. They don't mean background work is stuck. The hold
  doesn't read the switch, so it's recorded with the switch off too, but the
  alert waits for `niwa wake on`. Send the turn by hand with `niwa retask`.
- **A session with a background shell or a `Monitor` reads `busy`, not live
  idle.** Once its turn is over the pass holds it `kept-up` instead of
  refusing it, and the first pass six minutes or more after the first hold
  marks it `kept-up-overdue` and alerts a person, under the same switch and
  route rules. It's never stopped.

## Idle workers whose parent is gone

A dispatched worker can record a question for the session that dispatched
it and end its turn. If that session is then deleted, nothing is left to
answer, and the worker waits forever. For every worker a pass classes as
`turn ended waiting on someone, idle`, the observer checks whether that has
happened, and records what it would tell the worker. It tells the worker
nothing: no message is sent, and no session is stopped or woken, on any
host, armed or not.

Three things have to hold, checked in this order, each only once the one
before it holds:

1. **The parent is gone for good.** niwa reads the worker's parent from its
   dispatch lineage (`niwa lineage`). Only a parent link of source
   `observed` or `keyed`, to a dispatch whose entry records a Claude
   session, is checked. A `keyed` link with a `mapped_session_id` isn't,
   since the parent dispatch beside it is another session's. Anything else
   reads `parent-unknown` and the worker is left alone. The parent's Claude Code job entry is then read as
   present, absent or unknown. The jobs directory must be a directory the
   user owns that nobody else can write, or the reading is unknown, and a
   jobs directory that doesn't exist is unknown too. The parent counts as
   gone for good once its entry has been absent for 10 minutes, measured
   from the first pass that found it absent; a pass that can't read it
   neither starts nor resets that wait, which survives an observer restart.
2. **Nobody owns the question.** Only then does the observer ask the
   workspace's `question_owner` command. A workflow engine that records
   questions, such as koto, answers through it. With no command
   configured, niwa holds no record of any question, so the worker is left
   alone with `question-owner-unconfigured`. The command answers
   `orphaned` with the questions whose owner is gone, `owned` with the
   sessions that own them now (a successor the parent handed over to, for
   example), `none` when the worker has no open question waiting on a
   session, or `undecided`.
3. **Nothing above the parent is left.** On `orphaned`, niwa walks its own
   lineage above the parent. A session there whose job entry is present
   reads `ancestor-live`, and one that can't be read, isn't a Claude
   session, or a walk that can't finish (an unreadable entry, a cycle, more
   than 32 levels) reads `ancestor-cant-tell`. The walk ends with nothing
   found at a link with no session id or at a dispatch not on record.

Only when all three hold does the line read `would-act` with reason
`orphaned`, naming the parent, the message and the questions:

```json
{"t":"…","kind":"decision","session":"…","class":"turn ended waiting on someone, idle",
 "decision":"would-act","reason":"orphaned","attempts":0,"parent":"…",
 "answers":["question-owner=orphaned"],"message":"orphan-return",
 "identities":["<session id>/<decision id>"]}
```

`orphan-return` names the one message niwa would send. Nothing in it is
filled in per worker, so no text a workspace command returns could reach
the worker:

> This turn was started by niwa, not by a person. The session you sent your
> question to is gone, and no session above it is left to own the question.
> The decision is yours again. Read the question back from where you
> recorded it. Decide it within your own authority and carry on, or record
> it as open to a person and ask it. Nothing was answered, approved or
> withdrawn on your behalf.

**Lines only on change.** A worker whose parent is still there, or that has
no parent niwa can check, is the normal case: it writes no line and keeps
nothing. Any other result writes a line when it first appears and again only
when its decision, reason, parent or questions change. A parent that comes
back writes one `parent-live` line. What the observer keeps between passes
is a note in the worker's unstick state, dropped when the worker leaves the
idle class, including a pass that can't tell its class, so a later idle spell
waits its own 10 minutes. A kept state
that can't be read writes one `state-unreadable` line per observer run.

**Reading the line.** A `would-act` / `orphaned` line is the observer's
reading of files on the host, not a checked fact: a worker that can write
to the jobs directory, the lineage store or the unstick state could make
its own line say this. Check the parent's session before acting on it by
hand, and keep agents from writing to those places as [the ephemeral
session guide](ephemeral-session-instances.md) describes.

**The question_owner command.** It runs like the other answer commands,
with the same keys, environment, time limit and failure words, on the
same 30-second pass budget. Its asks are made after every dialog decision
in the pass, so they never take time a dialog's commands need; a worker the
budget can't reach reads `answer-timeout` and goes first next pass. While a
worker's parent stays gone for good, the command is asked about it every
pass until something changes. Its request carries no `dialog` and no
`hold`, and adds the parent:

```json
{"schema":"niwa.session.question/v1","question":"question-owner",
 "session_id":"…","dispatch_id":"…","workspace_root":"…","instance":"…",
 "owner":{"parent_session_id":"…","parent_gone_since":"2026-12-14T09:00:00Z"}}
```

Its answer echoes `question` and `session_id` and carries no `call_id`:

```json
{"schema":"niwa.session.answer/v1","question":"question-owner",
 "session_id":"…","answer":"orphaned","identities":["<session id>/<decision id>"]}
```

`owned` carries `owners` in place of `identities`. `orphaned` needs at least
one identity, each `<session id>/<decision id>`, and `owned` at least one
owner, a bare name. Each list holds at most 32 entries of at most 200 bytes.
Anything else reads `answer-unreadable`. Since this command decides what
`orphaned` means, give it the trust you give the other answer commands, and
keep any file it answers from outside every instance.

**An example.** This command answers from a file the workspace keeps,
`.niwa/answers/owner` at the workspace root, outside every instance, one
line per worker: the worker's session id, the word, and then the identities
or owners. A worker with no line answers `none`.

<!-- example: question-owner-config -->
```toml
[session.answers.question_owner]
command = ".niwa/answers/owner.sh"
```

<!-- example: question-owner-command -->
```sh
#!/bin/sh
# .niwa/answers/owner.sh: answer question-owner from .niwa/answers/owner,
# whose lines read "<worker session id> <word> [<identity or owner> ...]".
cat >/dev/null
line=$(awk -v id="$NIWA_SESSION_ID" '$1 == id { print; exit }' .niwa/answers/owner 2>/dev/null)
set -f
set -- $line
word=${2:-none}
[ $# -ge 2 ] && shift 2
list=
for item in "$@"; do
  list="$list${list:+,}\"$item\""
done
case $word in
  orphaned) extra=",\"identities\":[$list]" ;;
  owned) extra=",\"owners\":[$list]" ;;
  *) extra= ;;
esac
printf '{"schema":"niwa.session.answer/v1","question":"question-owner","session_id":"%s","answer":"%s"%s}\n' \
  "$NIWA_SESSION_ID" "$word" "$extra"
```

A test in `internal/cli` runs this example against the observer's gate.

## How long the record keeps

The record directory holds at most 64 MiB, its day files and the
corrections and planted files beside them together, and keeps thirty days.
The watcher prunes it when it takes the lock and again on the first pass of
each new UTC day:

1. A day file dated more than thirty days before today is deleted.
2. While the directory is still over 64 MiB, the oldest day file is
   compacted: rewritten with its session lines alone, byte for byte, through
   a temporary file renamed over it. Then the next oldest, until it fits.

Every stop, and the working line before it, is a session line, so
compaction changes no stop count; what an old day loses is its pass lines,
so `niwa observe log` prints no passes for it. A file whose temporary copy
can't be written is left as it was, and the watcher's log says why. The
corrections and planted files are never pruned or compacted.

`niwa observe log --since` and `--until` keep only the passes inside that
span, each end included. Each takes an RFC 3339 time, such as
`2026-12-03T14:05:00Z`, or a date such as `2026-12-03`, which is a UTC day:
`--since` a date starts at its midnight and `--until` a date takes in the
whole day. Anything else is refused, and the message names both forms. A
reading in the span is rebuilt from lines written before it, as without
the filter.

## Correcting the record and scoring it

A stop is a dispatched session leaving working: its first line whose class
isn't working, after a working line or with none before it. It is named by
its session and the `t` of that line, and counted once, under that line's
class, can't tell included. A `listing-unreadable` line neither starts nor
ends a stop. The `watched: false` lines an older observer wrote for
sessions niwa didn't dispatch count toward no stop.

- `niwa observe correct <session> --at <time> --class <class> [--note
  <text>]` marks one stop as wrongly classed. It appends one line to
  `corrections.jsonl` in the record directory naming the session, the
  stop's time, the class recorded, the class given and, with `--note`, the
  reason in the person's own words. It refuses a time that starts no stop
  of that session, a class outside the class table, the class the
  stop already has, and a note over 1024 bytes or not UTF-8, and then
  writes nothing.
- `niwa observe plant <session> --class <class>` registers a planted case:
  a session someone ran into a known stop on purpose, and the class its
  first stop should get. It appends one line to `planted.jsonl`. The session
  needn't have run yet.
- `niwa observe plant --retire <session> --reason <text>` retires a planted
  case, for one whose verdict no longer says anything about the watcher: a
  case planted before a fix to the class it tests, or a dead-process probe
  that ended a real turn before it was killed, so its first stop isn't the
  kill. It appends a line of kind `retired` with the reason to
  `planted.jsonl` and leaves the case's earlier lines as they are. It takes
  the session's full id or a leading part that names one planted case, and
  refuses an empty reason, one over 1024 bytes or not UTF-8, a session with
  no planted case, a part that names more than one and a case already
  retired, writing nothing. Planting the session again puts the case back.
- `niwa observe summary` scores the record. It prints the stops, the
  can't-tell and corrected counts with their shares of all stops, each
  planted case with the class it should get and the class its first stop
  got (or "no stop recorded yet, not judged"), each retired case with the
  class it was planted with and the reason it was retired, and four
  conditions, each pass or fail:
  at least 200 stops; every planted case classed as planted; fewer than
  1 in 100 stops corrected; no more than 1 in 5 stops can't tell. The
  record passes only when all four do. A stop corrected more than once
  counts once. A planted case with no stop recorded is not judged, and it
  fails its condition until it is: the case's stop may not have happened
  yet, its session id may be mistyped, or niwa may not have dispatched the
  session, whose stops no count includes. A retired case isn't scored: it
  stays out of the planted condition and is listed apart. `--json` prints
  the same as one object whose `schema` is `niwa.observe.summary/v1`, each
  planted case carrying `judged` and `right`, and the retired cases in
  `retired`, each with `session`, `want`, `got` when its session has a
  stop, and `reason`.

A planted case is always scored by its session's first stop. A
dead-process probe whose session ends a turn before it is killed scores
that turn end, and has to be retired. Planting it earlier doesn't help, as
the turn end is still its first stop: dispatch a task that keeps the
session working from its first turn, plant it before the first pass, and
kill it only after a pass has recorded it working.

The score counts can't tell, so a watcher that classes stops it couldn't
before raises it without having seen any stop better. A session a reboot
stopped was can't tell before `stopped-by-reboot` existed, and counts as a
settled stop since. A usage limit or failed request on a live idle session
mostly moves nothing, since those stops were classed idle. A record that spans
the change mixes the two. `niwa observe arm` and an armed host's daily re-check
read this score, so a host that failed the can't tell condition only on such
stops can come to pass it, and one armed can stay armed where it would have
been disarmed.

Only these commands write the two files; the watcher's pass never opens
either. They're written and read under the same checks as the day files: a
private directory, no symlink, a regular file of the user's that no one
else can reach.
