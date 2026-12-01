---
schema: plan/v1
status: Active
execution_mode: coordinated
split_mode_source: intent
split_rationale: |
  Hard Constraint. The dispatch --json change and the functional-suite step
  registration edit internal/cli/dispatch.go and test/functional/suite_test.go,
  which the open pull request niwa#591 rewrites; they can only be written
  against that pull request's merged state. The other nine issues touch none of
  its files and must not wait on it, so one pull request can't carry both.
tracking_level: none
upstream: docs/designs/DESIGN-niwa-program-results.md
milestone: "Program-readable session results"
issue_count: 11
---

# PLAN: niwa-program-results

## Status

Active

## Scope Summary

Programs that drive niwa (a desktop front end, an editor extension, a script)
get one versioned, parseable output form: a JSON kind per command and one
shared refusal kind with a closed set of reason words. `niwa dispatch`,
`niwa retask` and `niwa resume` gain `--json`, and without the flag each prints
and exits byte-identically to today, pinned by golden tests recorded before the
flag lands. New verbs `niwa stop`, `niwa cleanup`, `niwa sessions` and
`niwa workspace list|check` cover stopping one session, removing one stopped
session's instance and record, and listing what's on the host, without
changing what `niwa reap`, `niwa destroy` or `niwa list` do.

## Decomposition Strategy

Horizontal. The design names loosely coupled components with stable
interfaces, and every command needs the shared form first, so each issue
builds one component fully on top of it. Issue 1 builds the shared form
(`internal/clidoc`, the refusal emitter and the reference page). Issue 2
extracts retask's worker observation and stop-wait without changing retask.
Issue 3 adds the session resolver and the one root probe, and Issue 6 adds the
workspace commands on top of that probe. A group's issues run in number order,
so the probe lives in the earlier issue rather than being split across two.
Issues 4, 5 and 7 to 9 each add one command or flag on that base.

The work lands as two pull requests in tsukumogami/niwa. Group `core`
(Issues 1 to 9) touches none of the files the open pull request niwa#591
changes and doesn't wait on it. Group `dispatch` (Issues 10 and 11) edits
`internal/cli/dispatch.go` and registers functional steps in
`test/functional/suite_test.go`, so it waited for niwa#591 to merge (it did,
as b98b0db9) and is written against that pull request's merged state.

Each `--json` issue records the flagless command's standard output, standard
error and exit codes in golden tests in its first commit, against the
unchanged command, and adds the flag in a later commit. The flag branches only
where output is printed and on the way out, so the flagless path doesn't
change. `niwa stop` and `niwa cleanup` share helpers with retask and destroy
but don't edit the reap, destroy, retask or dispatch code paths.

Every issue that adds a kind or reason word adds it to
`docs/guides/program-results.md`; the page test from Issue 1 fails if one is
missing. Issue 5 also updates `docs/guides/ephemeral-session-instances.md`.

## Issue Outlines

### Issue 1: feat(clidoc): add the shared program-result form and reference page

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Add the `internal/clidoc` package, the shared refusal emitter and the `docs/guides/program-results.md` reference page, with a test that keeps the package and the page in step.

**Acceptance Criteria**:

- [ ] `internal/clidoc` defines a kind constant for each of `niwa.retask/v1`, `niwa.resume/v1`, `niwa.stop/v1`, `niwa.cleanup/v1`, `niwa.workspace.list/v1`, `niwa.session.list/v1`, `niwa.workspace.check/v1` and `niwa.refusal/v1`, plus the reserved `niwa.session.facts/v1` and `niwa.create.progress/v1`. A test asserts each constant's string value. `niwa.dispatch/v1` is added with `dispatch --json` (Issue 10).
- [ ] `Session` has exactly the eight identity fields (`dispatch_id`, `session_id`, `short_id`, `session_name`, `instance_name`, `instance_path`, `workspace_root`, `agent`), each `omitempty`. A test encodes an empty `Session` as `{}` and a partly filled one with only the filled keys.
- [ ] `Refusal`, `Loss` and `RecordOutcome` exist with the field names and JSON tags in the design's Key Interfaces. `Loss.repo` is `omitempty`, left out when the repository's name fails `Clean`. The `Refusal` `session` member is added with `dispatch --json` (Issue 10), the only command whose refusal carries it. A test encodes a `Refusal` carrying `losses`, `records` and `root` and checks `"schema":"niwa.refusal/v1"` is the first key in the output.
- [ ] `Encode` writes one JSON object followed by one newline, with HTML escaping off: a test encodes a value containing `<`, `>` and `&` and finds them unescaped in the output.
- [ ] The closed reason set is a table of word and one-line meaning containing every word in the design's reason table except dispatch's `detach-required` and `session-unknown`, which Issue 10 adds, and including retask's published state words unchanged. The lookup maps any word not in the table to `failed`; a test passes an unlisted word and gets `failed`, and passes `unknown-target` and `ambiguous-target` and gets them back unchanged.
- [ ] `Clean(s)` returns `("", false)` for a value holding a control character, invalid UTF-8 or a bidirectional override character (for example U+202E), and returns the value and `true` otherwise. A table test covers each of the three failure classes and a plain accepted value.
- [ ] Format checks exist for the short id, the dispatch id and the session name: ids accept a fixed character set only, and a name accepts letters, digits, spaces and `-_.:/` up to a length cap. A table test accepts a value niwa writes today (a short id and dispatch id from an existing test fixture or generator) and rejects an over-long name, a name with a character outside the set, and an id with a path separator.
- [ ] `emitRefusalIfJSON` in `internal/cli/json_refusal.go` does nothing when the flag is off. When it is on, it writes a `niwa.refusal/v1` document to the writer it is given, taking `reason` from a `workerRefusal`'s `State`, from a typed error that names its own reason word (the path later issues use for `usage` and dispatch's typed errors), and `failed` from any other error, and returns the error value it was given unchanged (same value, so `cli.Execute` prints the same line and exit code). Tests cover flag off, a `workerRefusal`, a typed error naming its reason, and a plain `fmt.Errorf`.
- [ ] A string echoed into `request` or `detail` passes through `Clean`: a test gives `emitRefusalIfJSON` a target containing a control character and asserts the document does not contain it and is still valid JSON.
- [ ] `docs/guides/program-results.md` lists every kind with its fields, every reason word with its meaning and the command that prints it, the row-state words (`ok`, `root-missing`, `root-unreadable`, `mid-refresh`, `not-a-workspace`, `sessions-unreadable`), the exit codes (0, 1, 2 and the dispatch/retask/resume exception), the versioning rule (a new field keeps the version; removing, renaming or changing meaning bumps it; readers ignore unknown fields), and tells programs to read only standard output.
- [ ] The page describes `niwa.session.facts/v1` as reserved and creation progress as JSON Lines whose lines are complete `niwa.create.progress/v1` documents, the last line the ordinary result or a `niwa.refusal/v1`. It states that every string in a document is untrusted display text to render as plain text, never as markup or a link.
- [ ] A test in `internal/clidoc` reads the page and fails when a kind or reason word in the package is absent from it, and fails when the page names a kind or reason word the package lacks. Add a reason word to the package without the page, and the test fails. The test reads the reason words and the row-state words from separate parts of the page, so a row-state word such as `ok` isn't taken for a missing reason.
- [ ] The guide list in `CLAUDE.md` gains an entry for `docs/guides/program-results.md` in the existing entry style.
- [ ] No command prints any of these documents yet: `go vet` passes, existing tests pass with no changed assertions, and no existing command file other than the new `json_refusal.go` is edited.
- [ ] Must deliver: the kind constants, `Session`, `Refusal`, `Loss`, `RecordOutcome`, the reason set, `Encode`, `Clean`, the three format checks and `emitRefusalIfJSON`, with the reference page and its sync test (required by Issue 3, Issue 4, Issue 5, Issue 6, Issue 7, Issue 8, Issue 9, Issue 10)

**Dependencies**: None

### Issue 2: refactor(cli): extract worker observation and stop-wait from retask

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Split retask's `classify` into a facts-only `observeWorker` plus retask's policy, and turn `waitStopped` into the free function `waitSessionStopped`, without changing anything retask does or prints.

**Acceptance Criteria**:

- [ ] `observeWorker` exists as a function that takes the listed rows, the job state and the session mapping and returns a facts-only value. It calls no refusal helper and returns no error that names a verb.
- [ ] The observation reports each of these facts, and a unit test asserts each one directly: listed or not, another listed session sharing the short id, whether the listed short id matches the mapped one, activity (busy, idle, awaiting input, attached), whether a live process is reported, whether the job state was readable (with a missing file told apart from an unreadable one), and the stray sessions rooted at the instance.
- [ ] retask's `classify` is reduced to policy over the observation. For every input that refused before, it refuses in the same order (shared short id, then unlisted or missing job state, then short-id mismatch, then awaiting input, then unreadable status, then busy, then busy without a process, then strays) with the same state word and the same text, byte for byte. A table test feeds one input per refusal and compares the state word and message.
- [ ] A worker that is busy but has no live process still refuses with `state-unknown`, and a busy worker without `--interrupt` still refuses with `busy`. These cases fail if the policy reads the wrong fact or reorders the checks.
- [ ] The three states retask acts on, busy with `--interrupt`, idle with a process, and stopped with an entry, still come out of `classify` as `liveBusy`, `liveIdle` and `stoppedWithEntry`.
- [ ] `waitSessionStopped(ctx, list, sessionID, shortID, bound, poll)` is a free function that takes the listing function, the settle bound and the poll interval as arguments. It returns settled when the row shows no pid and no status, gone when the row is absent or listed under another short id, and timed out when the bound passes or the context ends.
- [ ] Unit tests drive `waitSessionStopped` through settled, gone, short-id-changed, listing-error-then-settled and timeout, using a stub listing and a short bound and poll.
- [ ] `(*retaskRun).waitStopped` stays as a thin method that calls `waitSessionStopped` with retask's existing listing seam, settle bound and poll values, and returns the same `waitResult` values it returns today.
- [ ] No existing retask test changes an assertion or a fixture. The retask tests in `internal/cli` that pass today pass unchanged, and the diff touches no `_test.go` file other than the new observation test file.
- [ ] No new refusal word, no `--json` flag and no change to retask's flags, output or exit codes is introduced, and `internal/cli/dispatch.go`, `internal/cli/create.go`, `internal/config/config.go`, `internal/config/registry.go`, `internal/config/session.go`, `test/functional/suite_test.go` and `test/functional/dispatch_steps_test.go` are not edited.
- [ ] A worker whose job state reads stopped is reported as stopped by the observation, as a fact of its own, so a later caller can tell a stopped job from an unreadable one. retask's policy still refuses such a worker exactly as it does today (the behaviour niwa#602 describes is not changed here); a unit test asserts both the observed fact and retask's unchanged refusal.
- [ ] Must deliver: `observeWorker` returning the facts listed above, and `waitSessionStopped(ctx, list, sessionID, shortID, bound, poll)`, both callable without a `*retaskRun` (required by Issue 4).
- [ ] Must deliver: `observeWorker`'s listing facts (listed, short-id match, shared short id, live process, job state readable) usable on their own, without retask's busy or awaiting-input policy (required by Issue 5).
- [ ] Must deliver: retask's policy and refusal behaviour unchanged, so the later `--json` work on retask can branch at the print site and the error path only (required by Issue 8).

**Dependencies**: None

### Issue 3: feat(cli): add session target and workspace flag resolution

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Add `resolveSessionTarget` and `resolveWorkspaceFlag` in `internal/cli/session_target.go`, so stop and cleanup can turn a target word and a `--workspace` value into exactly one session in exactly one registered workspace root.

**Acceptance Criteria**:

- [ ] `resolveSessionTarget(root, verb, arg)` returns one `sessionCandidate` built from session records (`workspace.ListSessionMappings`) joined to launch records (`workspace.ListLaunchRecords`) by session id and dispatch id. A test shows a session with a session record and no launch record resolves, and so does a launch record with no session record.
- [ ] A test matches each of the six identifiers (instance name, full instance path whose parent is the root, session id, session name, short id, dispatch id) and gets the right candidate for each.
- [ ] An argument that matches nothing refuses with a `workerRefusal` whose state is `unknown-target`; one that matches two sessions within a class refuses with `ambiguous-target`. The state words and the refusal's `Verb` and `Target` fields match what `resolveLaunchRecord` produces for the same inputs.
- [ ] A cross-class collision refuses: with one session named the same as a different session's short id, resolving that word returns `ambiguous-target`. The same word through `resolveLaunchRecord` still picks by class order, so the test shows the two differ only here and resume and retask are unchanged.
- [ ] A shared table test runs the identifier cases through `resolveLaunchRecord` and `resolveSessionTarget` and fails if they pick different sessions for any session that has a launch record.
- [ ] An argument starting with `-` is a usage error, not an `unknown-target`, and no session record or launch record is read before it is refused. No shared usage-error value exists yet, so this issue adds the minimal one: it implements `RefusalReason() string` returning `usage` (the interface `emitRefusalIfJSON` in `internal/cli/json_refusal.go` already reads), and a test passes it through `emitRefusalIfJSON` and gets reason `usage`.
- [ ] The candidate's instance path is derived as the canonical root joined with the instance name, and a test shows a record whose stored path disagrees with the derived one does not change the path the candidate reports. An instance name that isn't a single path element is not accepted as a match.
- [ ] `resolveWorkspaceFlag` canonicalises an absolute path with `workspace.CanonicalPath` and returns it only when it equals the canonical `Root` of some registry entry. A test passes a directory that holds a valid workspace file but isn't registered and gets `workspace-unknown`.
- [ ] `resolveWorkspaceFlag` resolves a non-path value with `LookupWorkspace` and returns the canonicalised `Root`; a path through a symlink to a registered root returns the same root as the direct path.
- [ ] A registered root whose probe isn't `ok` (`root-missing`, `root-unreadable`, `mid-refresh`, `not-a-workspace`) refuses with `workspace-unknown` and the probe word appears in the detail. An unreadable or invalid global config also refuses with `workspace-unknown`.
- [ ] This issue defines `probeWorkspaceRoot(root) string` in `internal/cli/workspace_probe.go`, the only definition (a grep for `func probeWorkspaceRoot` finds one). It returns exactly one of `ok`, `root-missing`, `root-unreadable`, `mid-refresh` (no `.niwa/workspace.toml` but `.niwa.prev/workspace.toml` present) or `not-a-workspace`, using only `os.Lstat`, `os.Stat` and `os.ReadDir`, and a table test covers each word. Issue 6 and Issue 7 call it.
- [ ] `resolveWorkspaceFlag` calls `probeWorkspaceRoot`. A test registers a root holding `.niwa.prev/workspace.toml` and no `.niwa/workspace.toml`, passes it to `--workspace`, gets `workspace-unknown` with `mid-refresh` in the detail, and finds the directory tree identical afterwards: `.niwa.prev` left in place, no file created, no lock taken.
- [ ] `workspace-unknown` and the five probe words are on `docs/guides/program-results.md` (the probe words as row states), and the reference-page test in `internal/clidoc` passes. Any reason word this issue adds goes into `internal/clidoc/reasons.go` and the page together.
- [ ] Registry reads go through `config.LoadGlobalConfig`, `RegisteredNames` and `LookupWorkspace` only; `internal/config/registry.go` and the other files the open pull request changes are not edited.
- [ ] Must deliver: `resolveSessionTarget(root, verb, arg) (sessionCandidate, error)` and `resolveWorkspaceFlag(value) (root string, err error)` (required by Issue 4, Issue 5)
- [ ] Must deliver: `probeWorkspaceRoot(root) string` with its five words fixed (required by Issue 6, Issue 7)

**Dependencies**: Issue 1

### Issue 4: feat(cli): add niwa stop

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Add `niwa stop <target>`, which stops one named Claude Code session, including busy, awaiting-input and attached ones, and reports the outcome as a flagless human line or a `niwa.stop/v1` document under `--json`.

**Acceptance Criteria**:

- [ ] `niwa stop <target>` resolves the target through `resolveSessionTarget` with the six identifiers, and accepts `--workspace`/`-w` (a root path or a registry name, resolved by `resolveWorkspaceFlag`) and `--json`; a missing target, or one starting with `-`, exits 2, and under `--json` also prints a `niwa.refusal/v1` with reason `usage`. Both refusals reuse `usageRefusal` and `workspaceUnknownError` from `internal/cli/session_target.go`; this issue adds no second usage or workspace error type.
- [ ] An unknown or ambiguous target refuses with `unknown-target` or `ambiguous-target`, exit 1; under `--json` standard output holds one `niwa.refusal/v1` document (`command` `stop`, `request.target` as given, cleaned) and standard error holds the human line.
- [ ] A session that has a session record but no launch record is stopped successfully (a test with no launch record passes); stop does not run the profile, permission, saved-option or transcript checks that retask's resolver runs.
- [ ] A busy session, an awaiting-input session and an attached session are each stopped: `stopSessionFunc` is called with the validated short id from the record, never the raw argument, and the document's `prior_state` reads `busy`, `awaiting-input` or `attached`; an idle session reads `idle`.
- [ ] An already-stopped session exits 0 with `stop_issued: false` and `prior_state: stopped`, and `stopSessionFunc` is not called; a stop that was issued has `stop_issued: true`. A session whose job state reads stopped (the observation's `JobStopped` fact from `internal/cli/worker_observe.go`) is reported as `stopped`, never as `state-unknown`; a test with a stopped job state asserts this.
- [ ] A session whose agent isn't Claude refuses with `agent-unsupported`; a launch record with no session record (no short id) or an unreadable job state refuses with `state-unknown`; neither calls `stopSessionFunc`.
- [ ] When another listed session shares the target's short id, stop refuses with `short-id-shared` and does not call `stopSessionFunc` (a test with a shared short id passes).
- [ ] A held instance lock refuses with `concurrency`, and the detail names the holder reported by the lock; the lock is taken through `tryInstanceLockFunc` keyed by the derived canonical instance path under the home directory, so two spellings of one instance contend for the same lock, and a session whose instance directory was removed can still be locked and stopped.
- [ ] A `stopSessionFunc` error refuses with `stop-failed`; a stop that doesn't show within the 15-second bound of `waitSessionStopped` refuses with `settle-timeout`.
- [ ] Flagless output is a single human line on standard output and exit 0 on success; under `--json` standard output is exactly one `niwa.stop/v1` document with `schema` as the first key, a `session` object holding only the identity fields niwa knows, `prior_state` and `stop_issued`, ending in a newline.
- [ ] Stop uses `observeWorker`, `waitSessionStopped` and the existing listing seam from retask without editing their behaviour: all existing retask, reap, watch and dispatch tests pass with no changed assertions, and `TestOnReap_CallSites` passes unchanged. If any of those anchors is missing, this issue adds the minimal definition.
- [ ] Every reason word and the `niwa.stop/v1` fields this issue prints (`agent-unsupported`, `short-id-shared`, `stop-failed`, `settle-timeout`, `state-unknown`, `concurrency`, `workspace-unknown`) appear on `docs/guides/program-results.md`, together with the advice to run niwa with an explicit `PATH` the program controls, and the reference-page test passes.
- [ ] Must deliver: the `niwa stop` flags (`--workspace`/`-w`, `--json`), the `niwa.stop/v1` document and the documented stop reason words on the reference page (required by Issue 11).

**Dependencies**: Issue 1, Issue 2, Issue 3

### Issue 5: feat(cli): add niwa cleanup for one session

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Add `niwa cleanup <target>`, which removes one named session's agent entry, instance and session record after every check passes, printing `niwa.cleanup/v1` or a `niwa.refusal/v1`.

**Acceptance Criteria**:

- [ ] `niwa cleanup <target> [--workspace/-w <root path or registry name>] [--discard-unpushed] [--json]` exists; an empty target, a target starting with `-`, or a missing argument is a usage error with exit 2 (and a `usage` refusal document under `--json`). Success and "nothing left to remove" exit 0; every refusal exits 1. The usage and workspace refusals reuse `usageRefusal` and `workspaceUnknownError` from `internal/cli/session_target.go`, as `niwa stop` does in `internal/cli/stop.go`.
- [ ] `emitRefusalIfJSON` in `internal/cli/json_refusal.go` carries only `command`, `request`, `reason` and `detail` today. This issue extends it the same way it already reads `RefusalReason() string`: an error that also implements a small optional interface supplies `losses` and `records` for the refusal document. An error that doesn't implement it prints exactly as before, so the existing `json_refusal_test.go` cases pass unchanged, and a new test shows an `unpushed-work` refusal carrying `losses` and a `cleanup-incomplete` refusal carrying `records`.
- [ ] Target resolution uses the session-target resolver from Issue 3: an unknown target refuses `unknown-target` and an ambiguous one (including a cross-class collision between two sessions) refuses `ambiguous-target`, with nothing removed.
- [ ] A `--workspace` path that isn't the canonical root of a registry entry refuses `workspace-unknown` and runs no gate, on-reap command or removal; a registry name resolves through `LookupWorkspace`; the registry is read only through `LoadGlobalConfig`, `RegisteredNames` and `LookupWorkspace`.
- [ ] The instance path is derived as canonical root joined with the instance name; a symlinked instance directory or a directory that isn't a niwa instance refuses `state-unknown`, and a name that isn't a single path element or a record whose stored path disagrees with the derived one refuses `invalid-record`, the word stop and retask give a record fault. A test with a record holding a different stored path shows the derived directory (not the recorded one) is the only one considered.
- [ ] Session state is read as the design specifies: a running session refuses `session-running` (detail points at `niwa stop`); a session absent from an empty or failed listing while its job record is still present, or an unparseable row, refuses `state-unknown` and removes nothing; a Codex session uses reap's `sessionState` (live is running, unreadable is `state-unknown`).
- [ ] Another session record naming the same instance that is live or unreadable refuses `instance-shared`; a gone one is left alone and not removed.
- [ ] The before-removal gate is asked with step `removeStepDestroy` (`destroy`), then the process listing (live process refuses `instance-in-use`, listing failure refuses `state-unknown`), then `workspace.ScanInstance` with destroy's options. A gate refusal gives `removal-gate` with the gate's reason cut to a fixed length and cleaned. `removal_gate.go` is not edited, and a test shows a gate that refuses only `destroy` also refuses cleanup.
- [ ] A table test covers each of `session-running`, `instance-shared`, `instance-in-use` and `removal-gate`: each case exits 1 with that reason, and afterwards the instance directory, the session record and the agent entry are all still present and the `claude rm` seam was never called. An implementation that removes anything before its checks finish fails this test.
- [ ] Unpushed work refuses `unpushed-work` with `losses` listed and nothing removed; with `--discard-unpushed` the removal proceeds and the `niwa.cleanup/v1` result lists the losses. A test shows `--discard-unpushed` does not bypass the gate, the live-process rule or the running-session refusal.
- [ ] After the scan and before the first removal, the linked worktrees are read again, the processes are listed a second time and, when `claude rm` is to run, the job directory gets destroy's vet. A changed or unreadable worktree or a failed vet refuses `state-unknown`, and a process appearing at the second listing refuses `instance-in-use`, each with nothing removed.
- [ ] Removal runs in this order (agent entry via guarded `claude rm`, then linked worktrees and `workspace.DestroyInstance`, then the single-record settle helper in `destroy_session.go`). A failure injected at each of the three steps stops there and refuses `cleanup-incomplete` with `records` marking that record `failed`, earlier ones with their outcome and later ones `not-attempted`. A test where the session's row reads running when the guarded `claude rm` lists it refuses with the instance, its work and the session record all still present. A test where `claude rm` succeeds and the instance removal fails reports the instance `failed` and keeps the session record. Under `--discard-unpushed` the refusal lists the scanned losses only once the instance's removal has started.
- [ ] A success test sets up a stopped session whose instance directory, session record and agent entry all exist before the run, and after `niwa cleanup` exits 0 finds the instance directory absent on disk, the session record gone from the store, and the `claude rm` seam called exactly once with the short id from the record (never the raw argument). An implementation that skips `DestroyInstance`, the agent-entry removal or the record settle while still reporting `removed` fails this test.
- [ ] Each `records` outcome matches what happened: a test where Claude Code no longer lists the session and no job record remains reports the agent entry `already-gone` (with `claude rm` not called), not `removed`, and still removes the instance directory and the session record.
- [ ] The success document has `schema` first, a `session` object built from an allow-list of the eight identity fields, `records` with outcomes from `removed`, `already-gone`, `not-applicable`, `kept`, and kept records (launch record, lineage entry, authority copy, transcript) each carrying a reason.
- [ ] A test with a link inside the instance pointing outside it shows the link's target survives the cleanup.
- [ ] A sentinel test plants distinctive values in a launch record's environment and settings document and asserts none appears in any `--json` document, human line or `detail` from success or any refusal; `detail` never includes captured output of a gate, an on-reap command or `claude`.
- [ ] `cleanup` is added to `removalCallers` as a gated caller and `TestRemovalCallers_EveryCallerIsAccountedFor` passes; `TestOnReap_CallSites` passes with no edit; `niwa reap`, `niwa destroy` and their existing tests are unchanged (the diff touches none of their test files).
- [ ] `docs/guides/ephemeral-session-instances.md` says cleanup asks the before-removal gate with step `destroy` as `niwa destroy` does, and `docs/guides/program-results.md` notes that `--discard-unpushed` covers whatever the scan finds at call time, tells programs to show the result's `losses`, and lists `session-running`, `instance-shared`, `instance-in-use`, `removal-gate`, `unpushed-work`, `cleanup-incomplete` and `workspace-unknown`; the reference-page test passes.
- [ ] Must deliver: the `niwa cleanup` flags, the `niwa.cleanup/v1` document and the cleanup reason words stable and documented on the reference page (required by Issue 11)

**Dependencies**: Issue 1, Issue 2, Issue 3

### Issue 6: feat(cli): add niwa workspace list and niwa workspace check

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Add `niwa workspace list` and `niwa workspace check <folder>`, both read-only, using the stat-only `probeWorkspaceRoot` that Issue 3 added.

**Acceptance Criteria**:

- [ ] Both commands classify a registered root with `probeWorkspaceRoot` from Issue 3 and add no second probe (a grep for `func probeWorkspaceRoot` finds one definition).
- [ ] A test builds a mid-refresh folder and asserts that `niwa workspace list` and `niwa workspace check` both leave `.niwa.prev` in place, create no file, and take no lock (the directory tree is identical before and after).
- [ ] `niwa workspace list --json` prints one `niwa.workspace.list/v1` document with `schema` as its first key and a `workspaces` array of `name`, `root`, `state`, `instances`, `repos` and `unreadable_instances`. Registry names come from `RegisteredNames`, entries from `LookupWorkspace`, and the root is the entry's `Root`; `internal/config/registry.go` and `internal/config/config.go` are not edited.
- [ ] With no global config file, `workspace list` prints an empty listing and exits 0. A global config that can't be read or parsed refuses with `global-config-unreadable` or `global-config-invalid` (one test each) as a `niwa.refusal/v1` document under `--json`, exit 1.
- [ ] A stale registry entry (root deleted) appears as a row with state `root-missing` and no counts, and the command still exits 0. The same holds for `root-unreadable`, `mid-refresh` and `not-a-workspace` rows.
- [ ] For a healthy root, the instance count equals the `EnumerateInstances` results plus one when `IsSingleInstanceLayout` holds, and `repos` counts distinct repositories across each instance's recorded state. An instance whose state can't be read still counts as an instance, adds no repositories and is tallied in `unreadable_instances`.
- [ ] A root registered under two names (and a root reached through a symlink) is grouped by `workspace.CanonicalPath` so the registry walk yields one root bound to both names; the test asserts the grouping function returns one entry with both names, and that the listing reports each registered name without double-counting that root's instances.
- [ ] `workspace check` refuses at the first applicable step, one test per word: `folder-missing` (absent or not a directory), `mid-refresh`, `not-workspace-root` (carrying the enclosing `root`) versus `not-in-workspace`, told apart by `workspace.ClassifyCwd`, `config-unreadable`, `config-syntax` (a syntax-only TOML decode into a generic map) and `config-invalid` (from `config.Parse`). Each prints `niwa.refusal/v1` under `--json` with the folder as `request` and exits 1.
- [ ] The `not-workspace-root` refusal's `root` member reaches the document through `emitRefusalIfJSON` in `internal/cli/json_refusal.go`. That emitter already reads optional interfaces on the error (`RefusalReason() string`, and `refusalExtras` for `losses` and `records`); this issue adds one more, a single method that supplies `root`, read with `errors.As` the same way. An error that doesn't implement it prints exactly as before, so the existing `json_refusal_test.go` and `json_refusal_extras_test.go` cases pass unchanged, and a new test shows a `not-workspace-root` refusal carrying `root` and a `not-in-workspace` refusal without it.
- [ ] Usage errors reuse `usageRefusal` from `internal/cli/session_target.go`, as `niwa stop` and `niwa cleanup` do, and add no second usage error type.
- [ ] A TOML file that is well formed but fails validation yields `config-invalid`, and a file with broken TOML yields `config-syntax`, so a wrong implementation that matches on error text or merges the two words fails.
- [ ] A successful `workspace check` prints `niwa.workspace.check/v1` with `folder`, `root`, `names` (registry names bound to the canonical root) and `warnings` (including `config.Parse` warnings). When the global config can't be read, `names` is left out and a warning says why, and the check still succeeds.
- [ ] A test gives the check a configuration whose `vault://` references and overlay names point at nothing reachable and asserts it still succeeds offline, with no provider run, no network call and no other file opened. The test fails if `config.Parse` is replaced by a call that resolves references, or if the check calls `config.Discover` or `config.Load`.
- [ ] A usage error (missing folder argument, or a folder argument starting with `-`) exits 2 on both subcommands, with a `usage` refusal under `--json`; each command also prints readable human text without the flag.
- [ ] Every new kind and reason word this issue adds (`niwa.workspace.list/v1`, `niwa.workspace.check/v1`, `global-config-unreadable`, `global-config-invalid`, `folder-missing`, `mid-refresh`, `not-workspace-root`, `not-in-workspace`, `config-unreadable`, `config-syntax`, `config-invalid`, `workspace-unknown` if not already present, and the row-state words) is listed on `docs/guides/program-results.md`, and the reference-page test passes.
- [ ] Must deliver: a registry walk that groups roots by `CanonicalPath` and binds every registered name to each canonical root (required by Issue 7).
- [ ] Must deliver: stable `niwa.workspace.list/v1` and `niwa.workspace.check/v1` documents and stable reason and row-state words (required by Issue 11).

**Dependencies**: Issue 1, Issue 3

### Issue 7: feat(cli): add niwa sessions

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Add `niwa sessions`, a read-only host-wide listing that prints one `niwa.session.list/v1` document naming every session record across the registered workspaces.

**Acceptance Criteria**:

- [ ] `niwa sessions` is a top-level command with no subcommands, and `niwa sessions --json` prints one object on standard output whose first key is `"schema": "niwa.session.list/v1"`, followed by a newline, with exit 0. Without `--json` it prints a human table or lines and also exits 0.
- [ ] The document has a `workspaces` array (one entry per canonical root: `root`, `names`, `state`) and a `sessions` array (one row per session record: a `session` object, `exists`, `has_instance`, `created`), ordered by canonical root and then session id.
- [ ] Each row's `session` object is built from the `clidoc.Session` allow-list struct with the eight identity fields, and a field niwa doesn't know is left out rather than guessed. A test asserts the row's JSON keys are a subset of the documented fields.
- [ ] A root registered under two names, and a root reached through a symlink, each appear as one `workspaces` entry listing every bound name, and their sessions appear once. A test with a duplicate registration and a symlinked root fails if a session is listed twice.
- [ ] The registry walk, the root probe and the global-config refusals reuse what `internal/cli/workspace_cmd.go` and `internal/cli/workspace_probe.go` already define: `loadRegistry` (missing file is an empty registry, unreadable or invalid refuses through `workspaceRefusal`), `groupRegistryRoots` for the canonical-root grouping, and `probeWorkspaceRoot` for each root's state word. The issue adds no second grouping, probe or global-config error type (a grep for `func groupRegistryRoots` and `func probeWorkspaceRoot` each finds one definition). Usage errors reuse `usageRefusal` from `internal/cli/session_target.go`.
- [ ] A session record or launch record holding a control character, invalid UTF-8 or a bidirectional override character in a field loses that field only; the row and its other fields are still listed. A test plants a control character in a session name and checks the name is absent and the row remains.
- [ ] An identifier that fails the format check for its field (the short id, the dispatch id, the session name's length and character set) is dropped. A launch record that fails the store's owner and mode check contributes no fields to any row.
- [ ] `instance_path` is the canonical root joined with the instance name, never copied from a record, and `has_instance` comes from an `os.Lstat` of that derived path.
- [ ] `exists` is `yes`, `no` or `unknown` from `sessionState`, so a Codex session inside its idle grace reads as it does under reap. A Claude listing that is unreadable gives `unknown`, never `no`.
- [ ] A registered workspace whose session store can't be read gets state `sessions-unreadable`, a warning goes to standard error, and the other workspaces' sessions are still listed with exit 0. A registry entry whose root is gone is listed with the probe's word (`root-missing` and so on) and no sessions.
- [ ] A sentinel test plants distinctive values in a launch record's environment and settings document and asserts that neither the `--json` output, the human output, nor any warning contains them.
- [ ] An unreadable or invalid global config refuses with `global-config-unreadable` or `global-config-invalid` as a `niwa.refusal/v1` under `--json` (exit 1), and a missing global config prints an empty listing with exit 0. Both words are on `docs/guides/program-results.md`.
- [ ] A test run over a workspace tree shows the command writes nothing, takes no lock and doesn't rename a `.niwa.prev` directory. The command reads the registry only through `LoadGlobalConfig`, `RegisteredNames` and `LookupWorkspace`, and edits none of the files niwa#591 changes.
- [ ] `docs/guides/program-results.md` documents `niwa.session.list/v1`, every row field, the state words (`ok`, `root-missing`, `root-unreadable`, `mid-refresh`, `not-a-workspace`, `sessions-unreadable`), that `workspace_root` can be passed back through `--workspace`, and that output holds local absolute paths and every string is untrusted display text. The reference-page test passes.
- [ ] Must deliver: a stable, documented `niwa.session.list/v1` with its row fields, including `workspace_root` (required by Issue 11)

**Dependencies**: Issue 1, Issue 6

### Issue 8: feat(cli): add --json to niwa retask

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Add `--json` to `niwa retask` so a program gets a `niwa.retask/v1` document on success and a `niwa.refusal/v1` document on refusal, while the flagless command prints and exits byte-identically to today.

**Acceptance Criteria**:

- [ ] The first commit adds golden tests that record retask's flagless standard output, standard error and exit code against the unchanged command, for a delivered retask and for every refusal retask has today: the test iterates over `retaskStateWords` and fails for any word that has neither a golden case nor an entry in an explicit skip list that names why the seams can't reach it, plus the stateless prompt refusals (empty prompt, over-long prompt, NUL byte) and a refusal from the shared resolver. Ids and paths are fixed by the test. Golden files live under `internal/cli/testdata/retask_flagless/`.
- [ ] The flag lands in a later commit than the golden tests, and those tests pass in that commit with the golden files unchanged byte for byte, standard output, standard error and exit code included. A reviewer can check this by diffing the golden directory between the two commits and seeing no change.
- [ ] Existing retask tests (including the ones asserting the refusal prefix `niwa: error: cannot retask "<target>": <word>: ...` and the state-word list) pass with no changed assertions.
- [ ] `niwa retask --json <target> <prompt>` on a delivered retask prints exactly one `niwa.retask/v1` document on standard output, with `"schema"` as its first key and a trailing newline, and exits 0. The document carries one `session` object with the identity fields retask holds (`dispatch_id`, `session_id`, `short_id`, `session_name`, `instance_name`, `instance_path`, `workspace_root`, `agent`, each left out when unknown) and `stopped_first`, which is true exactly when the core's `Stopped` field was true.
- [ ] Under `--json`, a delivered retask prints none of the human lines (`Retasked session ...`, the `instance:` line, the re-entry hints) on standard output, and any notice or warning retask already prints still goes to standard error.
- [ ] Under `--json`, a retask refusal that carries a state word prints a `niwa.refusal/v1` document on standard output with `command` `retask`, `request` holding the target as given, `reason` equal to the state word, and a non-contractual `detail`. A table test runs every state word retask can emit and asserts `reason` equals the word, so a word reported as `failed` fails the test.
- [ ] Under `--json`, a refusal's standard error line and exit code are byte-identical to the flagless run of the same case, and the exit code is non-zero (1). A test runs each refusal case with and without the flag and compares the two standard error captures.
- [ ] Under `--json`, a refusal with no state word (an empty, over-long or NUL-holding prompt, or any other error that isn't a `workerRefusal` with a state) prints `niwa.refusal/v1` with a reason from the closed set defined in Issue 1 (`usage` for prompt and argument errors, `failed` otherwise), and still exits 1 with today's standard error text. An argument-count error under `--json` also prints a `usage` refusal and keeps exit 1.
- [ ] `emitRefusalIfJSON` returns the error value it was given unchanged (same pointer for a `workerRefusal`), asserted by a test, so the single place that decides standard-error text and exit codes stays `cli.Execute`.
- [ ] retask's `usage` reason comes from an error implementing `RefusalReason() string` (the interface `internal/cli/json_refusal.go` already reads) that keeps today's text and exit code 1. `usageRefusal` from `internal/cli/session_target.go` is not used here, because it exits 2 and retask's flagless exit codes must not change. The argument-count check is `cobra.ExactArgs(2)` today and runs before `RunE`; a `--json` usage document for it must not change the flagless text or exit code, and the golden tests pin both.
- [ ] A session whose job state reads stopped is refused exactly as today (the golden tests record it); this issue does not change how retask treats a stopped job.
- [ ] The `--json` flag is registered on `retaskCmd` alongside `--interrupt`, and `niwa retask --help` lists it. Flagless runs read `false` and take the existing branch with no other statement reordered.
- [ ] Every kind and reason word this issue uses (`niwa.retask/v1`, the retask state words, `usage`, `failed`) appears on `docs/guides/program-results.md` with retask's fields (`session`, `stopped_first`) described; the reference-page test from Issue 1 passes. If a retask state word is missing from the page or the closed set, this issue adds the minimal entry.
- [ ] `internal/cli/dispatch.go`, `test/functional/suite_test.go` and the other files niwa#591 changed are not edited; this branch is based before that merge, and the dispatch work item takes those files.
- [ ] Must deliver: a stable `niwa.retask/v1` document and a documented mapping from every retask state word to the same-named refusal reason (required by Issue 11).

**Dependencies**: Issue 1, Issue 2

### Issue 9: feat(cli): add --json to niwa resume

**Repo**: tsukumogami/niwa

**Group**: core

**Goal**: Add `--json` to `niwa resume` so a program gets one `niwa.resume/v1` document on success and one `niwa.refusal/v1` document on a refusal, while the flagless command prints and exits exactly as it does today.

**Acceptance Criteria**:

- [ ] The first commit adds golden tests and no change to `internal/cli/resume.go`. They record resume's flagless standard output, standard error and exit code, against the unchanged command, under `internal/cli/testdata/resume_flagless/`, with ids, paths and the session name fixed by the test.
- [ ] The golden tests cover a success into a present instance and a success that restores a destroyed instance. The restore case pins the `Restored instance <path>` line, the per-repository lines and the `unpushed work from the destroyed instance isn't restored` line on standard output, ahead of the `Resumed session <id>` lines.
- [ ] The golden tests cover every refusal resume has today, each with its exact standard error text and exit code 1: an unknown target, an ambiguous target, an invalid prompt (`validateDispatchPrompt` and the oversized or NUL-holding prompt), a held instance lock, an instance directory occupied by something other than the instance, a running session, a stopped session whose job entry Claude Code still lists, a failed session listing, a missing agent binary, a failed instance restore (with the restored instance rolled back), a failed mapping write, and a failed launch. A refusal that comes from `resolveWorkerTarget` (profile, permission or saved-option drift) has at least one case.
- [ ] The second commit adds the `--json` boolean to `niwa resume` and the flag lands with every golden test from the first commit passing without any change to the recorded files or their assertions. Without `--json`, the restore lines stay on standard output and no byte of standard output, standard error or any exit code differs from the recording.
- [ ] `niwa resume <target> --json` on success exits 0 and prints exactly one `niwa.resume/v1` document on standard output, with `"schema"` as its first key, a `session` object built from the clidoc allow-list struct (dispatch id, session id, short id when known, session name, instance name, instance path, workspace root, agent), the permission mode, and a `restored` boolean that is true only when resume restored the instance.
- [ ] Under `--json` with a restored instance, the `Restored instance` line, the per-repository lines and the unpushed-work line are written to standard error, and standard output holds only the document: a test decodes all of standard output as a single JSON value and fails if any restore text is in it. The `restored` field is tested both ways: in the destroyed-instance case the decoded document has `restored: true` and the instance directory exists afterwards, and in the present-instance case it has `restored: false`. An implementation that always reports one value fails one of the two.
- [ ] When Claude Code reports a new session id after launch, the document's `session.session_id` is the new id and `session.dispatch_id` is the unchanged dispatch id.
- [ ] Under `--json`, each refusal listed in the golden tests prints one `niwa.refusal/v1` document on standard output (`command` `resume`, `request` carrying the target as given, a `reason`, a `detail`) through `emitRefusalIfJSON`, returns the same error value, and leaves standard error text and exit code 1 byte-identical to the flagless recording for that case. A test asserts the standard error text and exit code with and without the flag are equal.
- [ ] Unknown and ambiguous targets give the reasons `unknown-target` and `ambiguous-target` under `--json`. A refusal with no published word gives `failed` with its detail. A refusal that carries a retask state word keeps that word.
- [ ] A usage error under `--json` (a missing target, more than two arguments, an invalid prompt) prints a refusal with reason `usage` and still exits 1.
- [ ] The `usage` reason and the argument-count document reuse what `niwa retask` added in `internal/cli/retask.go`: the usage error that implements `RefusalReason() string` while keeping cobra's text and exit 1, and the `Args` wrapper that emits the refusal under `--json` before returning cobra's own error. Where those are named for retask, this issue renames them to a neutral name in place and points retask at them, adding no second usage error type or wrapper; retask's golden files and tests stay unchanged. `usageRefusal` from `internal/cli/session_target.go` is not used, because it exits 2. The resume golden test reuses the retask golden test's harness (the helper that mirrors `cli.Execute`'s error handling) rather than a copy of it.
- [ ] A test plants sentinel values in a launch record's environment and settings document and asserts that neither appears anywhere in `--json` standard output or standard error.
- [ ] Every reason word resume can print and the `niwa.resume/v1` fields (including `restored` and the restore lines moving to standard error) are on `docs/guides/program-results.md`, and the reference-page test from Issue 1 passes. If a word resume uses isn't yet in the clidoc reason set, this issue adds it to the set and the page together.
- [ ] `internal/cli/dispatch.go`, `internal/cli/create.go`, `test/functional/suite_test.go` and the other files niwa#591 changed are not edited.
- [ ] Must deliver: the `niwa.resume/v1` document and resume's refusal reasons, stable and documented on the reference page (required by Issue 11).

**Dependencies**: Issue 1

Group `dispatch` waited on pull request tsukumogami/niwa#591, which merged to
main as b98b0db9, so that wait is met.

### Issue 10: feat(cli): add --json to niwa dispatch

**Repo**: tsukumogami/niwa

**Group**: dispatch

**Goal**: Add `--json` to `niwa dispatch` so a detached dispatch prints one `niwa.dispatch/v1` document and every refusal prints `niwa.refusal/v1`, with the flagless command unchanged byte for byte. Refusals go through the helpers retask and resume already use in `internal/cli/json_refusal.go`: `emitRefusalIfJSON`, an error implementing `refusalReasoner` for a typed error's own word, `documentedError` for a clean detail, and `documentingFlagError` for flag errors, since dispatch's usage errors exit 1.

**Acceptance Criteria**:

- [ ] The first commit adds golden tests that record dispatch's flagless standard output, standard error and exit code, with ids and paths fixed by the test, for a detached success, a foreground success, and every refusal the merged command has. Each refusal path is listed in the test with its exact wording. They live under `internal/cli/testdata/dispatch_flagless/` and are recorded against the command before any flag work.
- [ ] After the flag lands, the same golden tests pass with no edit to the golden files or their assertions. The headline still reads exactly `Dispatched session <uuid>`.
- [ ] `niwa dispatch --detach --json "<task>"` prints exactly one JSON object on standard output whose first key is `"schema": "niwa.dispatch/v1"`, with a `session` object carrying `dispatch_id`, `session_id`, `short_id`, `session_name`, `instance_name`, `instance_path`, `workspace_root` and `agent`, and exits 0. A field niwa doesn't know is left out rather than guessed.
- [ ] `niwa dispatch --json "<task>"` without `--detach` refuses with reason `detach-required` as the first step, before any instance, launch record, session record, lineage entry or authority record exists. A test asserts the instance directory and mapping store are untouched, and that niwa did not add `--detach` itself.
- [ ] Flagless `niwa dispatch "<task>"` without `--detach` still runs a foreground dispatch exactly as before; a test shows the `detach-required` check isn't reached without `--json`.
- [ ] The detached session-id capture failure is a typed error whose `Error()` text is identical to today's and which carries the dispatch id, instance name and instance path. Under `--json` it prints a `niwa.refusal/v1` with reason `session-unknown` whose `session` member holds those three fields. A test compares the flagless text with the golden file.
- [ ] Under `--json`, any other error from dispatch prints a `niwa.refusal/v1` on standard output with `command` set to `dispatch` and reason `failed`, with the human message in `detail`. The same error value is returned, so standard error and the exit code match the flagless run (exit 1).
- [ ] A bad argument or flag combination under `--json` prints a refusal with reason `usage` and still exits 1, as it does without the flag.
- [ ] This issue adds to `internal/clidoc` what only dispatch prints, which Issue 1 left out: the `KindDispatch` constant (`niwa.dispatch/v1`), the optional `Refusal` `session` member (`*Session`, `omitempty`), and the reason words `detach-required` and `session-unknown`. A test asserts the constant's value and encodes a `Refusal` with a `session` member, `schema` still first. The tests that pinned dispatch's absence go: `TestPageDocumentsNoDispatchJSON` in `internal/clidoc/page_test.go` is removed, the kinds test in `clidoc_test.go` loses its check that `Kinds()` has no `niwa.dispatch/v1` and counts 11 kinds, and `TestReasonWord` no longer lists `detach-required` and `session-unknown` among the words that fall back to `failed`.
- [ ] Each of `detach-required` and `session-unknown` is listed in `internal/clidoc`'s reason table and on `docs/guides/program-results.md`; the reference-page test from Issue 1 passes. The `niwa.dispatch/v1` fields and the refusal's `session` member are on the page too, and the page says that a `session-unknown` refusal's `instance_path` names a directory the dispatch's rollback has already removed, while the worker it launched may still be running.
- [ ] The disk-space admission refusal gets its own reason word, `disk-floor`: dispatch wraps the admission error at its call site with `Error()` text unchanged and byte-compared, `Unwrap` to the original, and one clean detail that says what to free. A comment says the wrap relies on admission having only the floor refusal. A test compares the wrapped error's `Error()` with the unwrapped admission error's, byte for byte, and checks `errors.Is` or `errors.As` still reaches the original. A `dispatch --json` test reaches the floor refusal and finds `disk-floor`, and the reference page lists the word. `internal/cli/admission_gate.go`, create, retask and resume are not edited.
- [ ] `TestCleanupRefusesARunningRowAtClaudeRm` pins why it refuses: it stubs `newClaudeEnvFunc` with a fake `claude` that records every call, and asserts the refusal's reason and that no vet call and no `rm` call ran. The test's other assertions are unchanged and no cleanup code changes.
- [ ] Notices, warnings and the authority audit line that dispatch prints today stay on standard error under `--json`, and standard output holds only the document. A test with a warning-producing setup asserts that standard output parses as one JSON object.
- [ ] Must deliver: `niwa.dispatch/v1` and the `detach-required` and `session-unknown` refusals, stable and documented on the reference page (required by Issue 11).

**Dependencies**: Issue 1

### Issue 11: test(functional): add program-result scenarios

**Repo**: tsukumogami/niwa

**Group**: dispatch

**Goal**: Add `@critical` Gherkin scenarios in `test/functional/features/program_results.feature` that drive the new stop, cleanup, workspace, folder-check and sessions commands and the `--json` flag on dispatch, retask and resume through the compiled binary. Everything they drive is on the branch: `niwa stop`, `niwa cleanup`, `niwa workspace list`, `niwa workspace check` and `niwa sessions` with `--json`, and `--json` on dispatch (detached only), retask and resume. The flagless golden files the earlier issues pinned are `internal/cli/testdata/dispatch_flagless/`, `retask_flagless/` and `resume_flagless/`; a flagless scenario reuses their wording rather than restating it. Dispatch's command-line refusals exit 1 with or without `--json`. Under `--json`, a command line cobra can't parse refuses with `usage` before the `detach-required` check, and a run outside a workspace gives `not-in-workspace`. The suite registers step files through `register<Name>Steps(ctx)` calls in `test/functional/suite_test.go`, and dispatch, retask and resume already have step files that seed the fake `claude`.

**Acceptance Criteria**:

- [ ] `test/functional/features/program_results.feature` exists, every scenario in it is tagged `@critical`, and `make test-functional-critical` runs them all and passes.
- [ ] Stop scenario: with a session seeded as `idle`, `niwa stop <target> --json` exits 0 and prints one JSON object whose `schema` is `niwa.stop/v1`, with `prior_state` equal to `idle` and `stop_issued` true, and the fake claude recorded exactly one stop call carrying the session's short id. A second stop of the same session exits 0 with `prior_state` `stopped` and `stop_issued` false, and the fake claude recorded no further stop call.
- [ ] Stop refusal scenario: `niwa stop` on an unknown target exits non-zero and the document's refusal reason is `unknown-target`.
- [ ] Cleanup scenario: the scenario first asserts the stopped session's instance directory and session record exist; `niwa cleanup <target> --json` then exits 0, prints `niwa.cleanup/v1`, and afterwards the instance directory and the session record are gone; the `records` entries report each removed record and each kept record with its `reason`.
- [ ] Cleanup refusal scenario: `niwa cleanup` on a session that is still running exits non-zero with reason `session-running`, and the instance directory and records are all still present afterwards (a wrong implementation that removes before checking fails this).
- [ ] Workspace list scenario: with one registered workspace whose folder has been deleted, `niwa workspace list --json` exits 0, prints `niwa.workspace.list/v1`, includes the live entry with state `ok`, and lists the stale entry with state `root-missing` rather than dropping it or failing.
- [ ] Workspace check scenarios: `niwa workspace check <folder> --json` on a valid workspace folder exits 0 and prints `niwa.workspace.check/v1` whose `folder` and `root` equal the fixture workspace's canonical paths; on a missing folder it exits non-zero with reason `folder-missing`.
- [ ] Sessions scenario: with two named sessions seeded in a registered workspace, `niwa sessions --json` exits 0, prints `niwa.session.list/v1`, and lists each seeded session exactly once (an empty listing fails), and each row carries a `session` object with its `session_id` and `workspace_root`, and an `exists` value of `yes`, `no` or `unknown`.
- [ ] `--json` scenarios: `niwa dispatch --detach --json`, `niwa retask --json` and `niwa resume --json` each exit 0 and print exactly one JSON object on standard output; the scenario parses it and checks the `schema` value (`niwa.dispatch/v1`, `niwa.retask/v1`, `niwa.resume/v1`) and the required members named in `docs/guides/program-results.md`.
- [ ] Flagless-unchanged scenarios: for each of dispatch, retask and resume, one refusal run without `--json` asserts the existing refusal wording on standard error, empty standard output, and exit code 1, matching the golden files pinned by the earlier `--json` issues (the same refusal fails if `--json` leaks into the flagless path).
- [ ] Dispatch refusal scenario: `niwa dispatch --json "<task>"` without `--detach` exits 1 with reason `detach-required`, and no new instance directory exists afterwards.
- [ ] Every refusal scenario checks the reason word and a non-zero exit code.
- [ ] New step definitions live in a new step file and register through `test/functional/suite_test.go` as merged from niwa#591; no other existing step file changes beyond that registration. If a step this issue needs is missing from the merged suite, this issue adds the minimal definition.
- [ ] Scenarios run offline, using `localGitServer` and the existing fake `claude` helper, with no network access.

**Dependencies**: Issue 4, Issue 5, Issue 6, Issue 7, Issue 8, Issue 9, Issue 10

## Dependency Graph

```mermaid
graph TD
    subgraph core["Group core"]
        I1["1: shared program-result form"]
        I2["2: extract retask observation"]
        I3["3: session target resolution"]
        I4["4: niwa stop"]
        I5["5: niwa cleanup"]
        I6["6: workspace list and check"]
        I7["7: niwa sessions"]
        I8["8: --json on retask"]
        I9["9: --json on resume"]
    end
    subgraph dispatch["Group dispatch"]
        I10["10: --json on dispatch"]
        I11["11: functional scenarios"]
    end

    I1 --> I3
    I1 --> I4
    I1 --> I5
    I1 --> I6
    I1 --> I7
    I1 --> I8
    I1 --> I9
    I1 --> I10
    I2 --> I4
    I2 --> I5
    I2 --> I8
    I3 --> I6
    I6 --> I7
    I3 --> I4
    I3 --> I5
    I4 --> I11
    I5 --> I11
    I6 --> I11
    I7 --> I11
    I8 --> I11
    I9 --> I11
    I10 --> I11

    class I1,I2 ready
    class I3,I4,I5,I6,I7,I8,I9,I10,I11 blocked

    classDef done fill:#c8e6c9
    classDef ready fill:#bbdefb
    classDef blocked fill:#fff9c4
```

**Legend**: Green = done, Blue = ready, Yellow = blocked

Both Group dispatch issues waited on pull request tsukumogami/niwa#591, which
merged to main as b98b0db9.

## Implementation Sequence

**Critical path:** Issue 1, Issue 3, Issue 6, Issue 7, Issue 11.
That's five issues. The wait on niwa#591 before Issues 10 and 11 is met.

**Merge order:** the `core` pull request (Issues 1 to 9) merges first. The
`dispatch` pull request (Issues 10 and 11) opens once niwa#591 has merged and
the `core` pull request is in, and merges last.

**Parallelization:**

- Immediately: Issues 1 and 2.
- After Issue 1: Issues 6 and 9; Issue 8 once Issue 2 is also done.
- After Issue 6: Issues 3 and 7.
- After Issues 2 and 3: Issues 4 and 5.
- After Issue 1: Issue 10.
- After Issues 4 to 10: Issue 11.
