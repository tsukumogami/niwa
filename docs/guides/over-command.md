# The over command

A dispatched session that stops doesn't go away. Claude Code keeps listing it,
so a reap keeps its instance, and an instance whose work moved on sits on disk
until someone removes it by hand. The over command is how a workspace tells
niwa that a stopped unit's work is over: the removal pass asks it about each
stopped unit, and when it says yes niwa writes the unit's retire mark. The mark
lets the unit go through the removal rule as a gone session's unit does. It
removes nothing on its own.

This guide is the command's contract, as niwa runs it. The command is the
workspace's own: niwa only runs it and reads its exit status and last line, and
doesn't need koto or any other program to do that. The guide also defines one
answer a command can give, the takeover key, and shows an example command a
workspace could configure that answers it from koto and git. A person who wants
one unit gone now, without waiting for a pass to ask, runs `niwa retire`; see
[ephemeral-session-instances.md](ephemeral-session-instances.md#niwa-retire).

## Configuring it

The command lives in the workspace configuration, `.niwa/workspace.toml` at the
workspace root:

```toml
[session.over]
command = '/bin/sh "$HOME/.local/libexec/niwa-takeover"'
timeout = "20s"
env = ["KOTO_HOME"]
```

- `command` is a shell command line. niwa runs it under `/bin/sh -c`.
- `timeout` bounds one run. It's a Go duration (`"20s"`, `"1m"`), and the
  default is `"20s"`. A value that doesn't parse, or isn't positive, fails the
  configuration load with a message naming `session.over.timeout`.
- `env` lists the names of variables to pass through from niwa's own
  environment. A name that isn't set there is left out.

Leaving the table out turns marking off, and so does a table whose `command`
is empty. niwa then asks nothing, writes no mark, and records each stopped
unit's answer as `no_command` in the listing. Only a person's `niwa retire`
marks a unit then.

Keep the command's script outside the workspace and its instances, somewhere
the agents can't write: the pass runs it as you.

A workspace that configures `[session.over]` for shirabe's workflows should set
this in the same file:

```toml
[session.removal]
job_scratch = "unique"
```

An over answer lets a unit reach the removal rule while its session is still
listed, and job scratch a unit has no handoff brief for is disposable by
default. With `unique`, the rule keeps a unit whose job scratch holds files, so
a workflow's notes that never made it into a commit or a handoff stay on disk
until a person looks at them.

## Which units niwa asks, and when

Every acting `niwa reap` pass asks about each stopped unit. A unit is stopped
when it's an ephemeral instance with a Claude session mapped to it, Claude
Code still lists the session's job entry, and that entry's state isn't
`working` and its tempo isn't `active`. A unit whose session is gone doesn't
need the question: the rule already judges it.

Of the stopped units, niwa skips:

- a unit carrying a valid mark, one niwa wrote that nothing has voided since;
- a unit the dispatch-retain marker, `.niwa/dispatch-retain`, holds;
- a unit its keep record, `.niwa/keep.json`, holds, until a session mapped to
  it works after the record was written. `niwa list` shows the hold;
- a unit whose instance lock another command or program holds. The pass takes the
  lock without waiting and asks again next time;
- a unit whose session another program has open, or may have open
  ([held sessions](held-sessions.md)).

A session keep (an interactive mode, a wait record, a person's recent turn)
doesn't stop the question. The unit is asked all the same, and the rule keeps
it afterwards.

A unit isn't asked either while the workspace's session records can't be read,
or while a damaged one may name it: the command would get an incomplete
`NIWA_SESSION_IDS`. The unit stays, and no mark is written.

Each other stopped unit is asked at every pass, so a command that answers not
over or unknown is asked again next time. A yes is never asked again: once the
mark is in place the unit carries a valid mark and is skipped. If later work
voids the mark (a session active after it, or a branch named in its basis that
moved or went away) the unit reads as unmarked and is asked again at the next
pass.

The units go in the order the pass reached them, the ones no pass has reached
first and then the ones reached longest ago, so a unit the pass's deadline cut
off is first in line next time. A unit the pass had no time left for isn't
asked and is recorded as skipped. `niwa reap --verdict-only` asks nothing.

## How niwa runs it

niwa runs the command once per unit, under the unit's instance lock:

- **Shell and directory.** `/bin/sh -c '<command>'`, from the workspace root,
  with standard input at `/dev/null`. Standard error is dropped.
- **Process group.** The command runs in its own process group. When the run
  ends, niwa kills whatever the command left running in that group.
- **Environment.** Only these variables, nothing else from niwa's environment:
  - `PATH` and `HOME`, as niwa has them;
  - `NIWA_REMOVE_PATH`, the instance's path;
  - `NIWA_SESSION_IDS`, the Claude session ids mapped to the instance,
    space-separated, well-formed ids only;
  - `NIWA_VERSION`, the version of the niwa that asks (see
    [Which niwa is asking](#which-niwa-is-asking));
  - each name in `env` that is set in niwa's environment.
- **Deadline.** The run gets `timeout`, or less when the pass's own deadline is
  closer. When it runs out, niwa sends `SIGTERM` to the whole group, then
  `SIGKILL` two seconds later if anything is still there.

### Which niwa is asking

`NIWA_VERSION` is the version of the niwa that runs the command. Use it when an
answer is only safe to give from some release on. Running `niwa version` in the
script doesn't tell, because the `niwa` on the `PATH` needn't be the one asking.

The value is what `niwa version` prints after the word `niwa`. A release binary
gives three numbers, such as `0.72.0`. Anything else isn't a release binary: a
build of one's own gives `dev`, `dev-<commit>` or a longer version that names
the commit, `go install` puts a `v` in front, and `unknown` means niwa couldn't
tell. When another program asks through [niwa's library](library.md), the value
is the version of the niwa it was built with.

niwa sets the variable from 0.72.0 on. An older niwa sets nothing, so read a
missing value as a niwa that's too old, and give the answer that keeps the unit.
Do the same for a value the script can't compare:

```sh
case ${NIWA_VERSION-} in
  '') echo "this niwa is too old to say its version"; exit 2 ;;
  *[!0-9.]*) echo "can't compare niwa version $NIWA_VERSION"; exit 2 ;;
esac
```

What's left is a release's three numbers. Compare them one by one and not as
text, since `0.100.0` is newer than `0.72.0`. With this sample a niwa that
`go install` built never gets a yes. To accept one, take the leading `v` off
first.

niwa sets the value itself, so a `NIWA_VERSION` in the environment niwa was
started in never reaches the command. The name doesn't belong in `env`: niwa
refuses a name starting with `NIWA_` there, and the configuration doesn't load.
Older versions refuse it too, so none of them can pass on a value it found.

## The answer

The exit status is the answer:

| Outcome | Answer | What niwa does |
|---|---|---|
| exit 0 | over | Writes the unit's retire mark. The unit then goes through the removal rule, in the same pass when it has time left. |
| exit 1 | not over | Writes no mark. The unit stays. |
| anything else | unknown | Writes no mark. The unit stays. |

Anything else covers every other exit status, a command killed by a signal, a
command that can't start, and a run the deadline ended. An unknown answer
always keeps the unit, so a command that isn't sure should exit 2.

The reason is the last non-empty line the command prints on standard output.
niwa removes escape sequences, control characters and anything shaped like a
credential, cuts it to 200 characters, and stores it in the unit's record.
`niwa list` shows it beside the answer, and `niwa list --json` carries it in the
unit's `reason` field (see
[program-results.md](program-results.md#the-unit-object-in-niwa-list---json)).
niwa keeps only the last 4 KiB of the output, so print the reason last.

An over answer is a claim, not a removal. The marked unit still goes through
every check of the removal rule: an unpushed commit, a dirty tree, a file only
the instance holds, a live process or a session keep still keeps it, and the
pre-removal command is still asked.

The mark records the instance's branches, so niwa writes none when it can't read
them all: a path it can't read, a repository that fails its configuration check,
or a `.git` entry in another letter case, such as `.GIT`. The unit stays,
`niwa list` shows it as `over, but not marked` with the reason, and it is asked
again at the next pass.

## The mark is niwa's

niwa writes `<instance>/.niwa/retired.json` itself, with an entry in its record
ledger at `~/.niwa/w-<key>/ledger/<instance>.json`: the mark's hash, size,
write time and writer. A command should answer and never write the mark:

- A mark the command writes during a run that doesn't exit 0 is removed after
  the run, whoever wrote it. So is one written during an over run when niwa
  can't write its own.
- A mark with no matching ledger entry counts as no mark. A unit whose
  `retired.json` niwa didn't write reads as unmarked, the listing says the mark
  wasn't written by niwa, and the unit is asked again.

## Treat the instance as untrusted input

Everything inside the instance is the agent's. It wrote the files, the
repositories' configuration and the scripts, and a command that runs them runs
whatever the agent chose, as you, outside any sandbox the agent had. So:

- Read the instance as data. Read files, list directories, and run your own
  programs against them from outside.
- Never `cd` into the instance and run `git`, `make` or a script from there.
  A repository's configuration can name a program git runs on a plain
  `git status` (an fsmonitor hook, a filter driver), and a makefile or script
  does what it says.
- Never source a file from the instance, an `.envrc` or a `.env` included.

`git -C <dir>` and `git --git-dir` don't make a read safe on their own: git still
reads that repository's configuration. The example below turns off the settings
it can with `-c`, reads the configuration as a file first, and answers unknown
when a key names a program, rather than run git against it. That still trusts
the repository's refs: an agent that writes a remote-tracking branch makes a
local commit look pushed. The removal rule checks pushes against the remote
itself, so a forged ref can win the over answer but not the removal.

## The ledger is advisory without a sandbox

The ledger lives outside the instance, under `~/.niwa/`, so an agent that writes
`retired.json` can't vouch for it. That only holds when the agent can't write
under `~/.niwa/` either. A worker that runs without sandbox write restrictions
covering Bash can write a ledger entry as easily as a record: `echo` from Bash
gets past a permission rule on Claude Code's file tools. For such a worker the
ledger is advisory, and a mark it forges reads as niwa's. The places to deny,
`~/.niwa/` first among them, are listed in
[What to deny the agent writes to](ephemeral-session-instances.md#what-to-deny-the-agent-writes-to).

## The takeover key

A takeover is one agent session picking up another's work: a successor, in its
own instance, takes over the koto runs a predecessor left, and the
predecessor's instance is no longer where the work happens. The takeover key
is an over command's answer for the predecessor's unit.

A takeover has **landed** when the migration finished, which takes both of
these:

1. **Every koto session of the unit is anchored outside the predecessor's
   instance.** The successor takes each one over with `koto init <succ>
   --continues <name> --supersede`, run from its own checkout, which fences
   the old session and writes `koto/superseded-carry-complete` once it has
   carried the old session's context. A session counts as moved out when it
   is
   - superseded by a successor anchored elsewhere that holds
     `koto/superseded-carry-complete`; or
   - one an older koto moved whole into the successor's worktree, a move that
     took the session's anchor, its holder and its `/workflows` publish
     location together and has finished.
2. **Nothing unique to the unit is left there.** No unpushed commit, no dirty
   tree, no file only that instance holds.

Anything short of that is a takeover **in progress** and must answer not over
(exit 1): a session still anchored in the instance, a fence whose successor
doesn't hold the carry key, a move that hasn't finished, or anything unique
left in the instance.

A unit no successor touched isn't a takeover. Answer it on its own run, the way
the workspace judges any finished run; the example below answers it not over.
A unit with no koto run at all has nothing a takeover could move, so the
answer is unknown (exit 2) with the reason `no takeover found`.

## A takeover example

This is an example of a command a workspace could write for itself; niwa doesn't
ship it and doesn't need koto. It answers the takeover key for a workspace whose
agents run koto workflows. It needs `koto`, `jq`, `git` and `realpath` on the
`PATH` niwa runs it with, and `KOTO_HOME` passed through with `env` when you set
it. Save it as the file the configuration above names:

```sh
#!/bin/sh
# niwa-takeover: answers niwa's over question for one unit from koto and git.
# Exit 0: the takeover landed. Exit 1: a takeover is in progress, or no
# successor took the unit's runs over. Exit 2: unknown. The last line on
# standard output is the reason niwa stores.
set -u

inst=${NIWA_REMOVE_PATH:?NIWA_REMOVE_PATH is not set}
ids=${NIWA_SESSION_IDS-}

over() { echo "takeover landed: $1"; exit 0; }
not_over() { echo "takeover in progress: $1"; exit 1; }
unknown() { echo "$1"; exit 2; }

for tool in koto jq git realpath; do
  command -v "$tool" >/dev/null 2>&1 || unknown "$tool is not on PATH"
done

# koto records canonical paths, so compare against the canonical instance
# path. realpath reads the path; nothing runs in the instance.
canon=$(realpath "$inst" 2>/dev/null) || unknown "the instance path can't be resolved"

inside() {
  case $1 in "$canon" | "$canon"/*) return 0 ;; esac
  return 1
}

# header NAME: the first line of the session's state file in koto's own
# store, which holds its anchor and the anchors it moved away from.
header() {
  hdir=$(koto session dir "$1" 2>/dev/null) || return 1
  head -n 1 "$hdir/koto-$1.state.jsonl" 2>/dev/null
}

# where NAME: "in" when the session is anchored in the instance, "moved"
# when it was anchored there and a rebind moved it out, "other" otherwise,
# then its whole-move epoch and whether that move still owes parts.
where() {
  header "$1" | jq -r --arg c "$canon" '
    def under: . == $c or startswith($c + "/");
    [ (if (.execution_dir // "") | under then "in"
       elif any(.origin.retired_anchors[]?; under) then "moved"
       else "other" end),
      (.origin.whole_epoch // 0 | tostring),
      (.origin.whole_parts_owed // false | tostring) ] | join(" ")' 2>/dev/null
}

list=$(koto session list 2>/dev/null) || unknown "koto session list failed"
names=$(printf '%s\n' "$list" | jq -r '.[] | select(.kind == null) | .id') ||
  unknown "koto session list printed something jq can't read"

found=0
while IFS= read -r name; do
  [ -n "$name" ] || continue
  facts=$(where "$name") && [ -n "$facts" ] ||
    unknown "the header of koto session $name can't be read"
  read -r place epoch owed <<FACTS
$facts
FACTS
  case $place in
  in)
    found=1
    # Still anchored here: only a fence whose successor sits elsewhere and
    # finished its carry moves the work out.
    fence=$(koto context get "$name" koto/superseded-by 2>/dev/null) ||
      not_over "koto session $name is still anchored in the instance"
    succ=$(printf '%s\n' "$fence" | jq -r '.successor.name // empty' 2>/dev/null)
    [ -n "$succ" ] || unknown "the fence on koto session $name names no successor"
    sfacts=$(where "$succ") && [ -n "$sfacts" ] ||
      not_over "successor $succ of koto session $name can't be read"
    [ "${sfacts%% *}" = in ] &&
      not_over "successor $succ of koto session $name is anchored in the instance"
    koto context exists "$succ" koto/superseded-carry-complete >/dev/null 2>&1 ||
      not_over "successor $succ hasn't finished carrying koto session $name"
    ;;
  moved)
    found=1
    [ "$epoch" -gt 0 ] || not_over "koto session $name was rebound, not superseded or moved whole"
    [ "$owed" = false ] || not_over "the move of koto session $name hasn't finished"
    if loc=$(koto context get "$name" workflows/publish-location 2>/dev/null); then
      inside "$loc" && not_over "koto session $name still publishes into the instance"
      for id in $ids; do
        case $loc in */"$id"/*) not_over "koto session $name still publishes to session $id" ;; esac
      done
    fi
    ;;
  esac
done <<NAMES
$names
NAMES
[ "$found" = 1 ] || unknown "no takeover found"

# gitread GITDIR WORKTREE ARGS...: one read of a repository in the
# instance, run from here, with no configuration but the repository's own
# and the settings that would run a program turned off.
gitread() {
  gd=$1 wt=$2
  shift 2
  env -i PATH="$PATH" HOME="$HOME" GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
    git --git-dir="$gd" --work-tree="$wt" --no-optional-locks \
    -c core.fsmonitor=false -c core.hooksPath=/dev/null -c core.untrackedCache=false "$@"
}

repos=$(find "$canon" -maxdepth 3 -path "$canon/.niwa" -prune -o -name .git -print 2>/dev/null) ||
  unknown "the instance's repositories can't be listed"
while IFS= read -r g; do
  [ -n "$g" ] || continue
  wt=${g%/.git}
  rel=${wt#"$canon"/}
  [ -d "$g" ] && [ ! -L "$g" ] || unknown "$rel/.git isn't a plain directory; read it by hand"
  keys=$(env -i PATH="$PATH" GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
    git config --file "$g/config" --name-only --list 2>/dev/null) ||
    unknown "$rel's git configuration can't be read"
  if printf '%s\n' "$keys" | grep -Eiq \
    -e '^include' -e '^filter\.' -e '^diff\.external$' \
    -e '^core\.(fsmonitor|worktree|askpass|editor|pager|gitproxy|sshcommand|hookspath)$' \
    -e '(textconv|driver|helper|program|cmd|command|uploadpack|vcs)$'; then
    unknown "$rel's git configuration names a program"
  fi
  ahead=$(gitread "$g" "$wt" rev-list --max-count=1 HEAD --branches --not --remotes 2>/dev/null) ||
    unknown "$rel's history can't be read"
  [ -z "$ahead" ] || not_over "$rel has a commit no remote-tracking branch holds"
  dirty=$(gitread "$g" "$wt" status --porcelain --untracked-files=all 2>/dev/null) ||
    unknown "$rel's working tree can't be read"
  [ -z "$dirty" ] || not_over "$rel has uncommitted changes"
done <<REPOS
$repos
REPOS

over "every koto run moved out of the instance and nothing unpushed is left there"
```

What it reads, and what it leaves to the removal rule:

- **The unit's koto sessions.** koto's store is the person's, not the agent's,
  so the example reads it freely. `koto session list` names every session, and
  the first line of each session's state file is its header (see koto's
  session feed reference): `execution_dir` is where it's anchored now, and
  `origin.retired_anchors` the anchors rebinds moved it away from. A session
  anchored in the instance, or moved out of it, is the unit's. A header it
  can't read answers unknown, since that session could be the unit's.
- **A fence.** For a session still anchored in the instance, `koto context get
  <name> koto/superseded-by` names the successor that fenced it. The successor
  has to be anchored outside the instance and hold
  `koto/superseded-carry-complete`.
- **A move.** Sessions an older koto moved whole are still around. For a
  session moved out, `origin.whole_epoch` says the move was a whole one and
  `origin.whole_parts_owed` says whether it finished; a session a plain rebind
  moved out answers not over, since only a supersede or a finished whole move
  takes the work with it. A stored `workflows/publish-location` that still points into the instance, or
  at the folder of one of the unit's own Claude sessions, means the publish
  location wasn't rewritten.
- **The repositories.** It finds each `.git` directory down to the instance's
  `<group>/<repo>` depth and reads it with `--git-dir` and `--work-tree` from the
  workspace root, never from inside. A commit that no remote-tracking branch
  holds, or any change `git status` reports with every untracked file listed,
  is work left behind.

It doesn't look for files outside the repositories, or for ignored files. A
finished session that stays anchored in the instance counts as not moved, as
the definition says; a workspace whose finished runs stay behind can skip
sessions whose `koto session list --state` status is `terminal` or
`cancelled`, as `koto session needed` does. The removal rule still checks
everything once the mark is written, and keeps the unit for whatever it finds.

Treat the example as a starting point, not a tested part of niwa. It reads
koto's session headers and context keys as koto documents them today, so check
it against the koto you run, and against what your own workflows leave behind,
before you rely on it.
