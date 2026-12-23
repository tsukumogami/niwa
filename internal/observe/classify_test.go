package observe

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

const sessA = "aaaaaaaa-1111-4111-8111-111111111111"

// classifyCase is one snapshot and the reading it must give.
type classifyCase struct {
	snap   Snapshot
	class  Class
	reason string
}

func row(pid int, status, state string) runner.Row {
	return runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: pid, Status: status, State: state}
}

func waitingRow(waitingFor string) runner.Row {
	r := row(4242, "waiting", "working")
	r.WaitingFor = waitingFor
	return r
}

func one(r runner.Row) []runner.Row { return []runner.Row{r} }

// quiet is the tree reading of a row with no pid and a quiet tree.
var quiet = TreeReading{Tree: TreeQuiet}

// classifyCases reaches every class and every reason, the can't tell ones
// each by the case its reason names.
var classifyCases = map[string]classifyCase{
	// What decides alone.
	"unreadable listing":   {Snapshot{Session: sessA, ListingUnreadable: true, Rows: one(row(4242, "busy", "working"))}, ClassCantTell, ReasonListingUnreadable},
	"duplicate rows":       {Snapshot{Session: sessA, Rows: []runner.Row{row(1, "busy", "working"), row(2, "busy", "working")}}, ClassCantTell, ReasonDuplicateRows},
	"unusable field":       {Snapshot{Session: sessA, Rows: one(runner.Row{SessionID: sessA, PID: 4242, Status: "busy", Unusable: true})}, ClassCantTell, ReasonUnusableField},
	"unusable stopped row": {Snapshot{Session: sessA, Rows: one(runner.Row{SessionID: sessA, State: "done", Unusable: true}), Tree: quiet, TurnEnd: sources.TurnEndClean}, ClassCantTell, ReasonUnusableField},

	// No row: removal's verdict and the tree.
	"gone":                      {Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeQuiet, Liveness: LivenessGone}}, ClassGone, ReasonRemovalGone},
	"no row, removal live":      {Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeQuiet, Liveness: LivenessLive}}, ClassCantTell, ReasonNoRowLive},
	"no row, verdict unread":    {Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeQuiet}}, ClassCantTell, ReasonLivenessUnreadable},
	"no row, unreadable":        {Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeQuiet, Liveness: LivenessUnreadable}}, ClassCantTell, ReasonLivenessUnreadable},
	"no row, gone, tree busy":   {Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeBusy, Liveness: LivenessGone}}, ClassCantTell, ReasonTreeBusy},
	"no row, gone, tree unread": {Snapshot{Session: sessA, Tree: TreeReading{Liveness: LivenessGone}}, ClassCantTell, ReasonTreeUnreadable},
	"no row, nothing read":      {Snapshot{Session: sessA}, ClassCantTell, ReasonLivenessUnreadable},

	// No process listing, but the instance directory is gone: the tree
	// reads quiet for a session with no live row.
	"no row, gone, unreadable tree, instance gone": {Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeUnreadable, Liveness: LivenessGone, InstanceGone: true, ListFailure: "missing"}},
		ClassGone, ReasonInstanceGone},
	"no row, live, unreadable tree, instance gone": {Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeUnreadable, Liveness: LivenessLive, InstanceGone: true}},
		ClassCantTell, ReasonNoRowLive},
	"no row, gone, busy tree, instance gone": {Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeBusy, Liveness: LivenessGone, InstanceGone: true}},
		ClassCantTell, ReasonTreeBusy},
	"done, unreadable tree, instance gone": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: TreeReading{Tree: TreeUnreadable, InstanceGone: true, ListFailure: "failed"}, TurnEnd: sources.TurnEndClean},
		ClassFinished, ReasonDoneQuietTree},
	"done with a pid, unreadable tree, instance gone": {Snapshot{Session: sessA, Rows: one(row(4242, "", "done")), Tree: TreeReading{Tree: TreeUnreadable, Process: ProcessUnreadable, InstanceGone: true}, TurnEnd: sources.TurnEndClean},
		ClassCantTell, ReasonProcessUnreadable},

	// A live process.
	"busy live row":                {Snapshot{Session: sessA, Rows: one(row(4242, "busy", "working"))}, ClassWorking, ReasonBusyLivePID},
	"busy, any state":              {Snapshot{Session: sessA, Rows: one(row(4242, "busy", "done"))}, ClassWorking, ReasonBusyLivePID},
	"busy live row ignores a tree": {Snapshot{Session: sessA, Rows: one(row(4242, "busy", "working")), Tree: TreeReading{Tree: TreeBusy}}, ClassWorking, ReasonBusyLivePID},
	"permission prompt":            {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthSame, Pending: PendingYes}, ClassPermissionPrompt, ReasonWaitingPermission},

	// A permission prompt checked against the transcript (the R1 table).
	"prompt, transcript grew, call pending":    {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthGrew, Pending: PendingYes}, ClassWorking, ReasonPromptCallRunning},
	"prompt, transcript same, nothing pending": {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthSame, Pending: PendingNo}, ClassPermissionPrompt, ReasonWaitingPermission},
	"prompt, transcript grew, nothing pending": {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthGrew, Pending: PendingNo}, ClassCantTell, ReasonListingTranscriptDisagree},
	"prompt, size unreadable":                  {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthUnreadable, Pending: PendingYes}, ClassCantTell, ReasonTranscriptUnreadable},
	"prompt, pending unreadable":               {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthSame, Pending: PendingUnreadable}, ClassCantTell, ReasonTranscriptUnreadable},
	"prompt, transcript unread":                {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt"))}, ClassCantTell, ReasonTranscriptUnreadable},
	"prompt, no earlier size":                  {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthFirst, Pending: PendingYes}, ClassCantTell, ReasonNoEarlierSize},
	"prompt, no earlier size, none pending":    {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthFirst, Pending: PendingNo}, ClassCantTell, ReasonNoEarlierSize},

	// The status record decides where the transcript can't tell.
	"prompt, no earlier size, record waiting":   {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthFirst, Pending: PendingYes, Record: sources.StatusRecordPermission}, ClassPermissionPrompt, ReasonRecordPermission},
	"prompt, disagree, record waiting":          {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthGrew, Pending: PendingNo, Record: sources.StatusRecordPermission}, ClassPermissionPrompt, ReasonRecordPermission},
	"prompt, transcript unread, record waiting": {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Record: sources.StatusRecordPermission}, ClassPermissionPrompt, ReasonRecordPermission},
	"prompt, call running, record waiting":      {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthGrew, Pending: PendingYes, Record: sources.StatusRecordPermission}, ClassWorking, ReasonPromptCallRunning},
	"prompt, no earlier size, record other":     {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthFirst, Pending: PendingYes, Record: sources.StatusRecordOther}, ClassCantTell, ReasonNoEarlierSize},
	"prompt, no earlier size, no record":        {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthFirst, Pending: PendingYes, Record: sources.StatusRecordNone}, ClassCantTell, ReasonNoEarlierSize},
	"prompt, no earlier size, record unread":    {Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Growth: GrowthFirst, Pending: PendingYes, Record: sources.StatusRecordUnreadable}, ClassCantTell, ReasonNoEarlierSize},
	"sandbox request":                           {Snapshot{Session: sessA, Rows: one(waitingRow("sandbox request"))}, ClassPermissionPrompt, ReasonWaitingPermission},
	"input needed":                              {Snapshot{Session: sessA, Rows: one(waitingRow("input needed"))}, ClassQuestionDialog, ReasonWaitingQuestion},
	"dialog open":                               {Snapshot{Session: sessA, Rows: one(waitingRow("dialog open"))}, ClassQuestionDialog, ReasonWaitingQuestion},
	"goal proposal":                             {Snapshot{Session: sessA, Rows: one(waitingRow("goal proposal"))}, ClassQuestionDialog, ReasonWaitingQuestion},
	"waiting on something unknown":              {Snapshot{Session: sessA, Rows: one(waitingRow("weird"))}, ClassCantTell, ReasonUnknownWaitingFor},
	"waiting on nothing":                        {Snapshot{Session: sessA, Rows: one(waitingRow(""))}, ClassCantTell, ReasonUnknownWaitingFor},
	"idle, asked":                               {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "working")), Ask: sources.AskAsked}, ClassTurnEndedAsked, ReasonIdleAsked},
	"idle, not asked":                           {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "working")), Ask: sources.AskNone}, ClassTurnEndedIdle, ReasonIdleNotAsked},
	"idle on a usage limit":                     {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "blocked")), Ask: sources.AskNone, TurnEnd: sources.TurnEndRateLimit}, ClassUsageLimit, ReasonIdleRateLimitLine},
	"idle on a usage limit, asked before":       {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "blocked")), Ask: sources.AskAsked, TurnEnd: sources.TurnEndRateLimit}, ClassUsageLimit, ReasonIdleRateLimitLine},
	"idle on a failed request":                  {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "blocked")), Ask: sources.AskNone, TurnEnd: sources.TurnEndRequestError}, ClassFailedRequest, ReasonIdleRequestErrorLine},
	"idle on an error of an unknown kind":       {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "blocked")), Ask: sources.AskNone, TurnEnd: sources.TurnEndUnknownError}, ClassTurnEndedIdle, ReasonIdleNotAsked},
	"idle, transcript unreadable":               {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "blocked")), Ask: sources.AskNone, TurnEnd: sources.TurnEndUnreadable}, ClassTurnEndedIdle, ReasonIdleNotAsked},
	"busy on a usage limit":                     {Snapshot{Session: sessA, Rows: one(row(4242, "busy", "working")), TurnEnd: sources.TurnEndRateLimit}, ClassWorking, ReasonBusyLivePID},
	"question dialog on a usage limit":          {Snapshot{Session: sessA, Rows: one(waitingRow("input needed")), TurnEnd: sources.TurnEndRateLimit}, ClassQuestionDialog, ReasonWaitingQuestion},
	"idle with a waitingFor": {Snapshot{Session: sessA, Rows: one(runner.Row{SessionID: sessA, PID: 4242, Status: "idle", WaitingFor: "input needed"}), Ask: sources.AskNone},
		ClassCantTell, ReasonIdleWaitingFor},
	"idle, no job entry":         {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "working")), Ask: sources.AskNoEntry}, ClassCantTell, ReasonNoJobEntry},
	"idle, job state unreadable": {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "working")), Ask: sources.AskUnreadable}, ClassCantTell, ReasonJobStateUnreadable},
	"idle, job state unread":     {Snapshot{Session: sessA, Rows: one(row(4242, "idle", "working"))}, ClassCantTell, ReasonJobStateUnreadable},
	"unknown status":             {Snapshot{Session: sessA, Rows: one(row(4242, "thinking", "working"))}, ClassCantTell, ReasonUnknownStatus},

	// No live process: the tree first.
	"stopped, tree busy":         {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: TreeReading{Tree: TreeBusy}}, ClassCantTell, ReasonTreeBusy},
	"done, tree busy":            {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: TreeReading{Tree: TreeBusy}, TurnEnd: sources.TurnEndClean}, ClassCantTell, ReasonTreeBusy},
	"done, tree unread":          {Snapshot{Session: sessA, Rows: one(row(0, "", "done"))}, ClassCantTell, ReasonTreeUnreadable},
	"done, tree unreadable":      {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: TreeReading{Tree: TreeUnreadable}, TurnEnd: sources.TurnEndClean}, ClassCantTell, ReasonTreeUnreadable},
	"relaunched, busy":           {Snapshot{Session: sessA, Rows: one(row(4242, "busy", "working")), Relaunched: true}, ClassProcessDied, ReasonRunnerRelaunched},
	"busy with no pid":           {Snapshot{Session: sessA, Rows: one(row(0, "busy", "working")), Tree: quiet}, ClassCantTell, ReasonStatusNoPID},
	"negative pid":               {Snapshot{Session: sessA, Rows: one(row(-1, "busy", "working")), Tree: quiet}, ClassCantTell, ReasonStatusNoPID},
	"done with a status, no pid": {Snapshot{Session: sessA, Rows: one(row(0, "idle", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean}, ClassCantTell, ReasonStatusNoPID},

	// A pid with no status: the pid's process.
	"pid still live": {Snapshot{Session: sessA, Rows: one(row(4242, "", "done")), Tree: TreeReading{Tree: TreeQuiet, Process: ProcessLive}, TurnEnd: sources.TurnEndClean},
		ClassCantTell, ReasonPIDLive},
	"pid unreadable": {Snapshot{Session: sessA, Rows: one(row(4242, "", "working")), Tree: TreeReading{Tree: TreeQuiet, Process: ProcessUnreadable}},
		ClassCantTell, ReasonProcessUnreadable},
	"pid unread": {Snapshot{Session: sessA, Rows: one(row(4242, "", "working")), Tree: quiet}, ClassCantTell, ReasonProcessUnreadable},
	"pid gone": {Snapshot{Session: sessA, Rows: one(row(4242, "", "working")), Tree: TreeReading{Tree: TreeQuiet, Process: ProcessGone}},
		ClassProcessDied, ReasonPIDGone},
	"pid gone, rate-limit line": {Snapshot{Session: sessA, Rows: one(row(4242, "", "working")), Tree: TreeReading{Tree: TreeQuiet, Process: ProcessGone}, TurnEnd: sources.TurnEndRateLimit},
		ClassProcessDied, ReasonPIDGone},

	// The daemon log.
	"daemon log unreadable": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonUnreadable},
		ClassCantTell, ReasonDaemonLogUnreadable},
	"daemon still running": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonRunning},
		ClassCantTell, ReasonDaemonRunning},
	"working with no process, daemon running": {Snapshot{Session: sessA, Rows: one(row(0, "", "working")), Tree: quiet, TurnEnd: sources.TurnEndNotClean, Daemon: sources.DaemonRunning, SeenLive: true},
		ClassProcessDied, ReasonWorkingNoProcess},
	"launching, never seen live": {Snapshot{Session: sessA, Rows: one(row(0, "", "working")), Tree: quiet, TurnEnd: sources.TurnEndNotClean, Daemon: sources.DaemonRunning},
		ClassCantTell, ReasonDaemonRunning},
	"working with no process, tree busy": {Snapshot{Session: sessA, Rows: one(row(0, "", "working")), Tree: TreeReading{Tree: TreeBusy}, Daemon: sources.DaemonRunning, SeenLive: true},
		ClassCantTell, ReasonTreeBusy},
	"stopped with no process, daemon running": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndNotClean, Daemon: sources.DaemonRunning},
		ClassCantTell, ReasonDaemonRunning},
	"stopped by a reboot, done": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonRunning, Rebooted: true},
		ClassProcessDied, ReasonStoppedByReboot},
	"stopped by a reboot, pid gone": {Snapshot{Session: sessA, Rows: one(row(4242, "", "failed")), Tree: TreeReading{Tree: TreeQuiet, Process: ProcessGone}, TurnEnd: sources.TurnEndNotClean, Daemon: sources.DaemonRunning, Rebooted: true},
		ClassProcessDied, ReasonStoppedByReboot},
	"rebooted, but seen live since": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonRunning, Rebooted: true, SeenLive: true},
		ClassCantTell, ReasonDaemonRunning},
	"rebooted, tree busy": {Snapshot{Session: sessA, Rows: one(row(0, "", "failed")), Tree: TreeReading{Tree: TreeBusy}, Daemon: sources.DaemonRunning, Rebooted: true},
		ClassCantTell, ReasonTreeBusy},
	"daemon retiring": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonRetiring},
		ClassCantTell, ReasonDaemonRetiring},
	"unknown settle": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndNotClean, Daemon: sources.DaemonUnknownSettle},
		ClassCantTell, ReasonUnknownSettle},
	"crashed": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndNotClean, Daemon: sources.DaemonCrashed},
		ClassProcessDied, ReasonSettledCrashed},
	"crashed after a clean end": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonCrashed},
		ClassProcessDied, ReasonSettledCrashed},

	// The transcript's error line.
	"usage limit": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndRateLimit, Daemon: sources.DaemonKilled},
		ClassUsageLimit, ReasonRateLimitLine},
	"usage limit, no daemon event": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndRateLimit},
		ClassUsageLimit, ReasonRateLimitLine},
	"failed request": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndRequestError, Daemon: sources.DaemonKilled},
		ClassFailedRequest, ReasonRequestErrorLine},
	"unknown error kind": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndUnknownError, Daemon: sources.DaemonKilled},
		ClassCantTell, ReasonUnknownErrorLine},

	// A transcript not read could hide an error line, so nothing past the
	// error lines is decided without it.
	"killed, transcript unreadable": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndUnreadable, Daemon: sources.DaemonKilled},
		ClassCantTell, ReasonTranscriptUnreadable},
	"killed, transcript unread": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, Daemon: sources.DaemonKilled},
		ClassCantTell, ReasonTranscriptUnreadable},
	"retired, transcript unreadable": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndUnreadable, Daemon: sources.DaemonRetired},
		ClassCantTell, ReasonTranscriptUnreadable},
	"no daemon event, transcript unreadable": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndUnreadable},
		ClassCantTell, ReasonTranscriptUnreadable},

	// A retire.
	"retired": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonRetired},
		ClassRetired, ReasonRetiredThenDone},

	// The row's state.
	"finished": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean},
		ClassFinished, ReasonDoneQuietTree},
	"finished, settled done": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonDone},
		ClassFinished, ReasonDoneQuietTree},
	"finished, process killed after": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonKilled},
		ClassFinished, ReasonDoneQuietTree},
	"done, no clean turn end": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndNotClean},
		ClassCantTell, ReasonNoCleanTurnEnd},
	"done, transcript unreadable": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndUnreadable},
		ClassCantTell, ReasonTranscriptUnreadable},
	"done, transcript unread": {Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet},
		ClassCantTell, ReasonTranscriptUnreadable},
	"stopped on purpose": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndNotClean, Daemon: sources.DaemonKilled},
		ClassStoppedOnPurpose, ReasonStoppedKilled},
	"stopped on purpose after a clean turn": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonKilled},
		ClassStoppedOnPurpose, ReasonStoppedKilled},
	"stopped, no kill": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndClean},
		ClassCantTell, ReasonNoLiveProcess},
	"stopped, settled done": {Snapshot{Session: sessA, Rows: one(row(0, "", "stopped")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonDone},
		ClassCantTell, ReasonNoLiveProcess},
	"working state, no process": {Snapshot{Session: sessA, Rows: one(row(0, "", "working")), Tree: quiet, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonKilled},
		ClassCantTell, ReasonNoLiveProcess},
}

// TestWaitingOnPersonFromStateAlone holds the waiting-on-a-person rule to
// the row and the job state: a needsAsk object, a block record, a non-empty
// needs, a question-dialog row or a permission prompt the transcript confirms
// sets the flag on the reading Classify gives, with no other source and no
// time; nothing else sets it, and a state or tempo that only reads blocked
// never does.
func TestWaitingOnPersonFromStateAlone(t *testing.T) {
	jobs := []sources.JobBlock{sources.JobBlockUnread, sources.JobBlockNone, sources.JobBlockRecord, sources.JobBlockStateBlocked, sources.JobBlockNeeds, sources.JobBlockNoEntry, sources.JobBlockUnreadable}
	asks := []sources.Ask{sources.AskUnread, sources.AskNone, sources.AskAsked, sources.AskNoEntry, sources.AskUnreadable}
	for _, status := range []string{"busy", "idle", "waiting"} {
		for _, waiting := range []string{"", "permission prompt", "input needed", "dialog open", "goal proposal", "sandbox request"} {
			for _, job := range jobs {
				for _, ask := range asks {
					r := runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: 4242, Status: status, State: "working", WaitingFor: waiting}
					// The transcript confirms the prompt here; the prompt
					// rows it doesn't confirm are TestPromptRowFlag's.
					got := Classify(Snapshot{Session: sessA, Rows: one(r), Job: job, Ask: ask, Growth: GrowthSame, Pending: PendingYes})
					want := waiting == "permission prompt" || job == sources.JobBlockRecord || job == sources.JobBlockNeeds ||
						ask == sources.AskAsked || questionWaits[waiting]
					if got.WaitingOnPerson != want {
						t.Fatalf("status %q waitingFor %q job %q ask %q: waiting_on_person %v, want %v", status, waiting, job, ask, got.WaitingOnPerson, want)
					}
					if got.Sources.JobBlock != job {
						t.Fatalf("job state %q not recorded: %q", job, got.Sources.JobBlock)
					}
					if got.Sources.Ask != ask {
						t.Fatalf("open question %q not recorded: %q", ask, got.Sources.Ask)
					}
					// The job state's hold changes no session's class; an
					// unreadable one turns nothing into can't tell. The open
					// question decides only an idle row's.
					base := Classify(Snapshot{Session: sessA, Rows: one(r), Ask: ask, Growth: GrowthSame, Pending: PendingYes})
					if got.Class != base.Class {
						t.Fatalf("status %q waitingFor %q job %q: class %q, %q without the job state", status, waiting, job, got.Class, base.Class)
					}
					if status != "idle" {
						if noAsk := Classify(Snapshot{Session: sessA, Rows: one(r), Growth: GrowthSame, Pending: PendingYes}); got.Class != noAsk.Class {
							t.Fatalf("status %q waitingFor %q ask %q: class %q, %q without the question", status, waiting, ask, got.Class, noAsk.Class)
						}
					}
				}
			}
		}
	}
	// No live process: nothing waits on a person, whatever the job says.
	got := Classify(Snapshot{Session: sessA, Rows: one(row(0, "", "blocked")), Job: sources.JobBlockRecord, Ask: sources.AskAsked, Tree: quiet})
	if got.WaitingOnPerson {
		t.Fatal("a row with no live process waits on a person")
	}
}

// TestPromptRowFlag holds a dispatched permission-prompt row to the R1 table
// for every growth, pending and status record value: the class and reason the
// table gives, the status record deciding only where the transcript can't
// tell, and the waiting-on-a-person flag only where a real prompt is read. A
// job state that holds the session for a person still sets the flag whatever
// the transcript says, and other rows don't read the transcript or the
// record.
func TestPromptRowFlag(t *testing.T) {
	growths := []Growth{GrowthUnread, GrowthGrew, GrowthSame, GrowthFirst, GrowthUnreadable}
	pendings := []Pending{PendingUnread, PendingYes, PendingNo, PendingUnreadable}
	records := []sources.StatusRecord{sources.StatusRecordUnread, sources.StatusRecordPermission, sources.StatusRecordOther, sources.StatusRecordNone, sources.StatusRecordUnreadable}
	for _, g := range growths {
		for _, p := range pendings {
			for _, rec := range records {
				want, reason := ClassCantTell, ReasonTranscriptUnreadable
				switch {
				case g == GrowthUnread || g == GrowthUnreadable || p == PendingUnread || p == PendingUnreadable:
				case g == GrowthFirst:
					reason = ReasonNoEarlierSize
				case g == GrowthSame:
					want, reason = ClassPermissionPrompt, ReasonWaitingPermission
				case p == PendingYes:
					want, reason = ClassWorking, ReasonPromptCallRunning
				default:
					reason = ReasonListingTranscriptDisagree
				}
				if want == ClassCantTell && rec == sources.StatusRecordPermission {
					want, reason = ClassPermissionPrompt, ReasonRecordPermission
				}
				got := Classify(Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Job: sources.JobBlockNone, Growth: g, Pending: p, Record: rec})
				t.Logf("growth %q pending %q record %q: class %q reason %q waiting_on_person %v", g, p, rec, got.Class, got.Reason, got.WaitingOnPerson)
				if got.Class != want || got.Reason != reason || got.WaitingOnPerson != (want == ClassPermissionPrompt) {
					t.Fatalf("growth %q pending %q record %q: %q / %q flag %v, want %q / %q", g, p, rec, got.Class, got.Reason, got.WaitingOnPerson, want, reason)
				}
				if got.Sources.Record != rec {
					t.Fatalf("growth %q pending %q record %q: sources record %q", g, p, rec, got.Sources.Record)
				}
				if held := Classify(Snapshot{Session: sessA, Rows: one(waitingRow("permission prompt")), Job: sources.JobBlockNeeds, Growth: g, Pending: p, Record: rec}); !held.WaitingOnPerson || held.Class != want {
					t.Fatalf("growth %q pending %q record %q with a job state needing a person: %q flag %v", g, p, rec, held.Class, held.WaitingOnPerson)
				}
				for _, other := range []runner.Row{row(4242, "busy", "working"), waitingRow("input needed"), waitingRow("sandbox request"), row(4242, "idle", "working")} {
					base := Classify(Snapshot{Session: sessA, Rows: one(other), Ask: sources.AskNone})
					if r := Classify(Snapshot{Session: sessA, Rows: one(other), Ask: sources.AskNone, Growth: g, Pending: p, Record: rec}); r != base {
						t.Fatalf("status %q waitingFor %q read the transcript or record: %+v, want %+v", other.Status, other.WaitingFor, r, base)
					}
				}
			}
		}
	}
}

func TestClassify(t *testing.T) {
	for name, tc := range classifyCases {
		t.Run(name, func(t *testing.T) {
			got := Classify(tc.snap)
			if got.Class != tc.class || got.Reason != tc.reason {
				t.Fatalf("Classify = %q / %q, want %q / %q", got.Class, got.Reason, tc.class, tc.reason)
			}
			if got.Would != tc.class.Would() {
				t.Fatalf("would = %q, want %q", got.Would, tc.class.Would())
			}
		})
	}
}

// TestEveryReasonIsReached holds the reason table to Classify: every case's
// reason is in the table with the class the case gave, and every reason in
// the table is reached by some case. Every class is reached too.
func TestEveryReasonIsReached(t *testing.T) {
	inTable := map[string]Class{}
	for _, r := range reasonTable {
		if _, dup := inTable[r.reason]; dup {
			t.Fatalf("reason %q is in the table twice", r.reason)
		}
		if !r.class.Known() {
			t.Fatalf("reason %q names class %q, which isn't in the class table", r.reason, r.class)
		}
		inTable[r.reason] = r.class
	}
	reached := map[string]bool{}
	classes := map[Class]bool{}
	for name, tc := range classifyCases {
		got := Classify(tc.snap)
		class, ok := inTable[got.Reason]
		if !ok {
			t.Fatalf("%s: reason %q isn't in the reason table", name, got.Reason)
		}
		if class != got.Class {
			t.Fatalf("%s: reason %q gave class %q, the table says %q", name, got.Reason, got.Class, class)
		}
		reached[got.Reason] = true
		classes[got.Class] = true
	}
	for _, r := range reasonTable {
		if !reached[r.reason] {
			t.Errorf("no case reaches reason %q", r.reason)
		}
	}
	for _, c := range Classes() {
		if !classes[c] {
			t.Errorf("no case reaches class %q", c)
		}
	}
}

// stopClasses are the classes that say a session stopped and how.
var stopClasses = map[Class]bool{
	ClassFinished: true, ClassUsageLimit: true, ClassFailedRequest: true, ClassStoppedOnPurpose: true,
	ClassRetired: true, ClassProcessDied: true, ClassGone: true,
}

// TestClassifyGivesNoStopClassFromTheListing holds the classifier to the
// live classes and can't tell for every row shape the listing can carry: no
// stop class is read from the listing alone, and a dialog class needs the
// row's own waitingFor.
func TestClassifyGivesNoStopClassFromTheListing(t *testing.T) {
	for _, pid := range []int{-1, 0, 1, 4242} {
		for _, status := range []string{"", "busy", "idle", "waiting", "stopped", "done", "BUSY"} {
			for _, state := range []string{"", "done", "stopped", "working", "blocked", "crashed"} {
				for _, waiting := range []string{"", "permission prompt", "input needed", "weird"} {
					r := Classify(Snapshot{Session: sessA, Rows: one(runner.Row{SessionID: sessA, PID: pid, Status: status, State: state, WaitingFor: waiting}), Growth: GrowthSame, Pending: PendingYes})
					if stopClasses[r.Class] {
						t.Fatalf("pid %d status %q state %q waitingFor %q: %q from the listing alone", pid, status, state, waiting, r.Class)
					}
					want := ClassCantTell
					switch {
					case pid > 0 && status == "busy":
						want = ClassWorking
					case pid > 0 && status == "waiting" && waiting == "permission prompt":
						want = ClassPermissionPrompt
					case pid > 0 && status == "waiting" && waiting == "input needed":
						want = ClassQuestionDialog
					}
					if r.Class != want {
						t.Fatalf("pid %d status %q state %q waitingFor %q: %q, want %q", pid, status, state, waiting, r.Class, want)
					}
				}
			}
		}
	}
}

// TestClassifyFinishedNeedsEveryPiece holds finished to the class table's
// evidence: state done, no live pid, a clean turn end, a quiet tree, and a
// daemon log with no word on the job but a plain done or killed settle,
// every one of them. Any other combination is never finished, and a busy
// tree on a row with no live process is always tree-busy.
func TestClassifyFinishedNeedsEveryPiece(t *testing.T) {
	trees := []Tree{TreeUnread, TreeQuiet, TreeBusy, TreeUnreadable}
	ends := []sources.TurnEnd{sources.TurnEndUnread, sources.TurnEndClean, sources.TurnEndNotClean, sources.TurnEndUnreadable, sources.TurnEndRateLimit}
	daemons := []sources.DaemonEvent{sources.DaemonNone, sources.DaemonDone, sources.DaemonKilled, sources.DaemonRetired, sources.DaemonRunning, sources.DaemonUnreadable}
	for _, pid := range []int{-1, 0, 4242} {
		for _, status := range []string{"", "busy", "idle"} {
			for _, state := range []string{"", "done", "stopped", "working"} {
				for _, tree := range trees {
					for _, end := range ends {
						for _, d := range daemons {
							r := Classify(Snapshot{Session: sessA, Rows: one(runner.Row{SessionID: sessA, PID: pid, Status: status, State: state}),
								Tree: TreeReading{Tree: tree, Process: ProcessGone}, TurnEnd: end, Daemon: d})
							wantFinished := pid <= 0 && status == "" && state == "done" && tree == TreeQuiet && end == sources.TurnEndClean &&
								(d == sources.DaemonNone || d == sources.DaemonDone || d == sources.DaemonKilled)
							if (r.Class == ClassFinished) != wantFinished {
								t.Fatalf("pid %d status %q state %q tree %q turn end %q daemon %q: %q", pid, status, state, tree, end, d, r.Class)
							}
							if (pid <= 0 || status == "") && tree == TreeBusy && r.Reason != ReasonTreeBusy {
								t.Fatalf("pid %d status %q state %q with a busy tree: %q", pid, status, state, r.Reason)
							}
						}
					}
				}
			}
		}
	}
}

// TestClassifyGoneNeedsEveryPiece holds gone to its evidence: no row,
// removal's gone verdict and a quiet tree.
func TestClassifyGoneNeedsEveryPiece(t *testing.T) {
	for _, l := range []Liveness{LivenessUnread, LivenessGone, LivenessLive, LivenessUnreadable} {
		for _, tree := range []Tree{TreeUnread, TreeQuiet, TreeBusy, TreeUnreadable} {
			for _, rows := range [][]runner.Row{nil, one(row(0, "", "done"))} {
				r := Classify(Snapshot{Session: sessA, Rows: rows, Tree: TreeReading{Tree: tree, Liveness: l}, TurnEnd: sources.TurnEndClean})
				want := rows == nil && l == LivenessGone && tree == TreeQuiet
				if (r.Class == ClassGone) != want {
					t.Fatalf("rows %d liveness %q tree %q: %q", len(rows), l, tree, r.Class)
				}
			}
		}
	}
}

func TestClassifyRecordsTheSourcesItRead(t *testing.T) {
	r := Classify(Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: TreeReading{Tree: TreeQuiet, Liveness: LivenessLive}, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonKilled, Ask: sources.AskAsked})
	want := Sources{ID: "aaaaaaaa", State: "done", Tree: TreeQuiet, Daemon: sources.DaemonKilled, TurnEnd: sources.TurnEndClean}
	if r.Sources != want {
		t.Fatalf("stopped row: sources = %+v, want %+v", r.Sources, want)
	}
	// A live row records none of the stop sources, whatever the snapshot
	// carries, and records the job state's open question whatever its
	// status.
	r = Classify(Snapshot{Session: sessA, Rows: one(row(3, "busy", "")), Tree: TreeReading{Tree: TreeBusy}, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonKilled, Ask: sources.AskAsked})
	if want := (Sources{ID: "aaaaaaaa", PID: 3, Status: "busy", Ask: sources.AskAsked}); r.Sources != want {
		t.Fatalf("busy row: sources = %+v, want %+v", r.Sources, want)
	}
	// An idle row records the job state's answer.
	r = Classify(Snapshot{Session: sessA, Rows: one(row(3, "idle", "working")), Ask: sources.AskAsked})
	if want := (Sources{ID: "aaaaaaaa", PID: 3, Status: "idle", State: "working", Ask: sources.AskAsked}); r.Sources != want {
		t.Fatalf("idle row: sources = %+v, want %+v", r.Sources, want)
	}
	// No row records removal's verdict and tree.
	r = Classify(Snapshot{Session: sessA, Tree: TreeReading{Tree: TreeQuiet, Liveness: LivenessGone, Process: ProcessGone}})
	if want := (Sources{Liveness: LivenessGone, Tree: TreeQuiet}); r.Sources != want {
		t.Fatalf("no row: sources = %+v, want %+v", r.Sources, want)
	}
	// A tree that isn't quiet keeps the stop sources off the record.
	r = Classify(Snapshot{Session: sessA, Rows: one(row(0, "", "done")), Tree: TreeReading{Tree: TreeBusy}, TurnEnd: sources.TurnEndClean, Daemon: sources.DaemonKilled})
	if want := (Sources{ID: "aaaaaaaa", State: "done", Tree: TreeBusy}); r.Sources != want {
		t.Fatalf("busy tree: sources = %+v, want %+v", r.Sources, want)
	}
}

func TestClassifyKeepsTheDecisiveSources(t *testing.T) {
	r := Classify(Snapshot{Session: sessA, Rows: one(runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: 7, Status: "waiting", State: "blocked", WaitingFor: "dialog open"})})
	want := Sources{ID: "aaaaaaaa", PID: 7, Status: "waiting", State: "blocked", WaitingFor: "dialog open"}
	if r.Sources != want {
		t.Fatalf("sources = %+v, want %+v", r.Sources, want)
	}
	if r := Classify(Snapshot{Session: sessA, ListingUnreadable: true}); r.Sources != (Sources{}) {
		t.Fatalf("an unreadable listing kept sources %+v", r.Sources)
	}
}
