package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/hostlog"
)

// kotoDispatcherLogFile is the log of what the session-start hooks' koto
// dispatcher correction came to, kept under ~/.niwa/. It is one file per
// machine, and its lines are found by session id.
const kotoDispatcherLogFile = "koto-dispatcher.log"

// kotoDispatcherLogMax is the size at which the log rotates to
// koto-dispatcher.log.1.
const kotoDispatcherLogMax = 1 << 20

// kotoLogMessageMax bounds a line's message, which can carry koto's text.
const kotoLogMessageMax = 2048

// What a correction came to: a kotoDispatcherOutcome's result.
const (
	kotoWritten      = "written"
	kotoNotWritten   = "not-written"
	kotoMaybeWritten = "unknown"
	// kotoUnchanged is koto's record already naming the right dispatcher, so
	// nothing was written. An outcome's left can still name something open.
	kotoUnchanged = "unchanged"
)

// Which dispatcher koto's record names once the correction is over: a
// kotoDispatcherOutcome's stands. A session with no dispatcher where its launch
// record names one has the wrong one too. It says nothing about the workspace
// prefix or the link, which a kotoDispatcherOutcome's left does.
const (
	kotoStandsRight   = "right"
	kotoStandsWrong   = "wrong"
	kotoStandsUnknown = "unknown"
)

// What a correction leaves undone or unchecked: a kotoDispatcherOutcome's left.
const (
	kotoLeftPushOwed        = "push-owed"
	kotoLeftPushRefused     = "push-refused"
	kotoLeftLinkMissing     = "link-missing"
	kotoLeftLinkUnchecked   = "link-unchecked"
	kotoLeftPrefixUnchecked = "prefix-unchecked"
)

// kotoStanding is the stands value for koto recording the dispatcher recorded
// where the launch record names want.
func kotoStanding(recorded, want string) string {
	if recorded == want {
		return kotoStandsRight
	}
	return kotoStandsWrong
}

// kotoDispatcherOutcome is what a koto dispatcher correction has to report.
type kotoDispatcherOutcome struct {
	dispatcher string // the launch record's
	stands     string
	result     string
	left       []string
	command    string // the koto command the outcome rests on, "" without koto on PATH
	exit       *int   // its exit code, nil when it didn't start or exit by itself
	message    string // the same in words, without koto's storage error text
}

// kotoLogLine is one line of the log.
type kotoLogLine struct {
	Time       string   `json:"time"`
	SessionID  string   `json:"session_id"`
	Source     string   `json:"source,omitempty"`
	Dispatcher string   `json:"dispatcher"`
	Stands     string   `json:"stands"`
	Result     string   `json:"result"`
	Left       []string `json:"left,omitempty"`
	Command    string   `json:"command,omitempty"`
	ExitCode   *int     `json:"exit_code,omitempty"`
	Message    string   `json:"message"`
}

// logKotoOutcome appends o to ~/.niwa/koto-dispatcher.log as one line for
// payload's session.
func logKotoOutcome(now time.Time, payload instanceHookPayload, o *kotoDispatcherOutcome) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if home == "" {
		return errors.New("the home directory is empty")
	}
	// The source comes from the hook's input, so only a known one is kept.
	source := payload.Source
	switch source {
	case "startup", "resume", "clear", "compact":
	default:
		source = ""
	}
	message := o.message
	if len(message) > kotoLogMessageMax {
		message = strings.ToValidUTF8(message[:kotoLogMessageMax], "")
	}
	line, err := json.Marshal(kotoLogLine{
		Time:       now.UTC().Format(time.RFC3339),
		SessionID:  payload.SessionID,
		Source:     source,
		Dispatcher: o.dispatcher,
		Stands:     o.stands,
		Result:     o.result,
		Left:       o.left,
		Command:    o.command,
		ExitCode:   o.exit,
		Message:    message,
	})
	if err != nil {
		return err
	}
	return hostlog.Append(filepath.Join(home, ".niwa", kotoDispatcherLogFile), kotoDispatcherLogMax, append(line, '\n'), hostdir.OwnedByUser)
}
