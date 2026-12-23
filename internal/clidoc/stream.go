package clidoc

// The progress stream's event words: the event field of a
// niwa.create.progress/v1 line.
const (
	EventStepStarted  = "step-started"
	EventStepFinished = "step-finished"
	EventRepos        = "repos"
	EventRepoStarted  = "repo-started"
	EventRepoFinished = "repo-finished"
)

// The step words. A make run reports config, register, clone and content; a
// retry reports clone, content and state.
const (
	StepConfig   = "config"
	StepRegister = "register"
	StepClone    = "clone"
	StepContent  = "content"
	StepState    = "state"
)

// The results a step-finished line carries.
const (
	ResultOK     = "ok"
	ResultFailed = "failed"
)

// The outcome words a repository carries, on a repo-finished line and in a
// final result. OutcomeNotTried appears only in a retry's result.
const (
	OutcomeCloned   = "cloned"
	OutcomeFailed   = "failed"
	OutcomeNotTried = "not-tried"
)

// The clone reason words a failed repository carries. They are not refusal
// reasons and never appear in a niwa.refusal/v1 document.
const (
	CloneReasonUnreachable = "unreachable"
	CloneReasonNetwork     = "network"
	CloneReasonOther       = "other"
)

// The exit statuses niwa workspace make and niwa workspace retry use.
// ExitIncomplete is theirs alone: 3 to 6 already mean other things on other
// niwa commands.
const (
	ExitSuccess    = 0
	ExitRefusal    = 1
	ExitUsage      = 2
	ExitIncomplete = 7
)

// ExitDraftUnreadable is niwa watch draft's alone: the review's draft is
// there but can't be read. 7 is workspace make's and retry's.
const ExitDraftUnreadable = 8

// ExitNoticePending is niwa authority change's alone: the change was written
// and stands, but the session wasn't told of it. 7 and 8 are taken.
const ExitNoticePending = 9

// Steps returns every step word, in the order the reference page lists them.
func Steps() []string {
	return []string{StepConfig, StepRegister, StepClone, StepContent, StepState}
}

// Outcomes returns every outcome word, in the order the reference page lists
// them.
func Outcomes() []string {
	return []string{OutcomeCloned, OutcomeFailed, OutcomeNotTried}
}

// CloneReasons returns every clone reason word, in the order the reference
// page lists them.
func CloneReasons() []string {
	return []string{CloneReasonUnreachable, CloneReasonNetwork, CloneReasonOther}
}

// ExitStatuses returns every exit status the reference page's exit code table
// lists, in its order.
func ExitStatuses() []int {
	return []int{ExitSuccess, ExitRefusal, ExitUsage, ExitIncomplete, ExitDraftUnreadable, ExitNoticePending}
}

// Progress is one niwa.create.progress/v1 line. Event says which other
// members it carries; a member an event doesn't carry is left out.
type Progress struct {
	Schema  string   `json:"schema"`
	Event   string   `json:"event"`
	Step    string   `json:"step,omitempty"`
	Result  string   `json:"result,omitempty"`
	Repos   []string `json:"repos,omitempty"`
	Repo    string   `json:"repo,omitempty"`
	Outcome string   `json:"outcome,omitempty"`
	Reason  string   `json:"reason,omitempty"`
	Detail  string   `json:"detail,omitempty"`
}

// RepoResult is one repository in a niwa.workspace.make/v1 or
// niwa.workspace.retry/v1 result. Reason and Detail are there only for a
// failed repository.
type RepoResult struct {
	Name    string `json:"name"`
	Group   string `json:"group"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// WorkspaceMake is the niwa.workspace.make/v1 result.
type WorkspaceMake struct {
	Schema        string       `json:"schema"`
	Workspace     string       `json:"workspace"`
	WorkspaceRoot string       `json:"workspace_root"`
	InstanceName  string       `json:"instance_name"`
	InstancePath  string       `json:"instance_path"`
	Repos         []RepoResult `json:"repos"`
}

// WorkspaceRetry is the niwa.workspace.retry/v1 result. Repos lists every
// repository in the configuration's order; one the retry didn't clone and
// that still isn't cloned is OutcomeNotTried.
type WorkspaceRetry struct {
	Schema        string       `json:"schema"`
	WorkspaceRoot string       `json:"workspace_root"`
	InstanceName  string       `json:"instance_name"`
	InstancePath  string       `json:"instance_path"`
	Repo          string       `json:"repo"`
	Repos         []RepoResult `json:"repos"`
}
