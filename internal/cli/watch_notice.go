package cli

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// watchFailureThreshold is the streak of failed watch passes at which every
// niwa command run in the workspace starts saying so.
const watchFailureThreshold = 3

// printWatchFailureNotice is the root hook's streak check: when the workspace
// holding the working directory has a watch schedule installed and its last
// watchFailureThreshold or more passes failed, it prints one line on w naming
// the streak and the error.
//
// It never fails the command and never says why it stayed quiet: no
// workspace, no install record, or a record (either one) that is missing,
// unreadable or holds values no pass writes all print nothing. The install
// record is read first, so a workspace with no schedule costs the workspace
// walk and one failed open, and a hand-run pass failing where nothing is
// scheduled is never announced.
//
// The workspace is found with enclosingWorkspaceRoot, which only stats, rather
// than config.Discover, which can rename an interrupted refresh's .niwa.prev
// back under the snapshot lock: a check every command runs must not change
// the workspace it is looking at.
func printWatchFailureNotice(w io.Writer, home, cwd string) {
	if home == "" || cwd == "" {
		return
	}
	root, err := enclosingWorkspaceRoot(cwd)
	if err != nil || root == "" {
		return
	}
	if _, err := watch.LoadScheduleRecord(home, root); err != nil {
		return
	}
	st, err := watch.LoadPassStatus(home, root)
	if err != nil || st == nil {
		return
	}
	if line, ok := watchFailureNoticeLine(st); ok {
		fmt.Fprintln(w, line)
	}
}

// watchFailureNoticeLine is the notice for st, and false when st holds no
// streak worth announcing or one no pass would write: a streak with no start
// time is a hand-edited or damaged record, and saying nothing about it is
// safer than inventing a time.
func watchFailureNoticeLine(st *watch.PassStatus) (string, bool) {
	if st.ConsecutiveFailures < watchFailureThreshold || st.FailingSince == nil || st.FailingSince.IsZero() {
		return "", false
	}
	return fmt.Sprintf("niwa: watch has failed %d passes in a row since %s: %s",
		st.ConsecutiveFailures, st.FailingSince.UTC().Format(time.RFC3339), watch.SanitizeErrorLine(st.Error)), true
}

// watchNoticeCwd is the working directory the notice is checked for; a var so
// a test can tell whether the hook reached the check at all.
var watchNoticeCwd = os.Getwd
