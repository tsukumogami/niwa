package cli

import (
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

var watchStagedJSON bool

func init() {
	watchStagedCmd.Flags().BoolVar(&watchStagedJSON, "json", false, "print one niwa.watch.staged/v1 JSON object")
	watchCmd.AddCommand(watchStagedCmd)
}

// watchStagedCmd lists the workspace's staged reviews in the order a
// developer should look at them. It reads the staged records only: the order
// inputs and the state were written by the last pass, so the list needs no
// network, no token and no lock, and works while a pass runs or offline.
var watchStagedCmd = &cobra.Command{
	Use:   "staged",
	Short: "List the workspace's staged sessions, the one to look at first on top",
	Long: `List the staged reviews and document sessions in this workspace, one row
each: the source (github or documents), the request, the handle, the state,
the reason for its place and the command that opens it.

Ready pull requests come before drafts. Within each group the one opened
longest ago comes first, then by repository and number. A pull request's
title, body and labels are never read, so they can't change the order. A
document session's request is its repository and path; it has no open time,
so it ranks after the ready pull requests that have one.

The state is what the last watch pass found: fresh (still requested and not
force-pushed away), stale (kept because its session is still live) or halted
(its continuation halted).

The list reads only the staged records in .niwa/watch/: no network call, no
GitHub token, no schedule and no lock. With nothing staged it prints
"nothing staged". --json prints the same rows as a niwa.watch.staged/v1
document.`,
	Args: cobra.NoArgs,
	RunE: runWatchStaged,
}

func runWatchStaged(cmd *cobra.Command, _ []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("niwa watch staged: getting working directory: %w", err)
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return fmt.Errorf("niwa watch staged: classifying working directory: %w", err)
	}
	if class.WorkspaceRoot == "" {
		return fmt.Errorf("niwa watch staged: not inside a niwa workspace; run it from within a workspace")
	}
	recs, err := loadStagedRecords(class.WorkspaceRoot, cmd.ErrOrStderr())
	if err != nil {
		return fmt.Errorf("niwa watch staged: reading staged records: %w", err)
	}
	rows := stagedRows(watch.Order(recs))
	out := cmd.OutOrStdout()
	if watchStagedJSON {
		return clidoc.Encode(out, clidoc.WatchStaged{Schema: clidoc.KindWatchStaged, Sessions: rows})
	}
	printStagedRows(out, rows)
	return nil
}

// loadStagedRecords reads every staged record in the workspace. A record that
// fails to load is skipped with one line on errOut rather than failing the
// list: one torn or hand-broken file must not hide the rest.
func loadStagedRecords(root string, errOut io.Writer) ([]watch.StagedRecord, error) {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return nil, err
	}
	recs := make([]watch.StagedRecord, 0, len(handles))
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			fmt.Fprintf(errOut, "niwa watch staged: skipped unreadable staged record %s\n", safeText(h))
			continue
		}
		// The file name is the handle the store validated and the one open
		// resolves, so it wins over whatever the record's body claims.
		rec.Handle = h
		recs = append(recs, rec)
	}
	return recs, nil
}

// stagedRows turns ranked records into the list's rows. Every value that came
// from a record passes the pass's sanitizer, since a record can be edited by
// hand; the handle already passed the store's charset check.
func stagedRows(ranked []watch.Ranked) []clidoc.WatchStagedSession {
	rows := make([]clidoc.WatchStagedSession, 0, len(ranked))
	for _, r := range ranked {
		rec := r.Record
		rows = append(rows, clidoc.WatchStagedSession{
			Source:  safeText(watch.SourceOf(rec)),
			Request: safeText(watch.RequestIdentity(rec)),
			Handle:  rec.Handle,
			State:   watch.RecordState(rec),
			Reason:  safeText(r.Reason),
			Open:    "niwa watch open " + rec.Handle,
		})
	}
	return rows
}

// printStagedRows prints the text form: a table with a header row, or
// "nothing staged" when there are no rows.
func printStagedRows(out io.Writer, rows []clidoc.WatchStagedSession) {
	if len(rows) == 0 {
		fmt.Fprintln(out, "nothing staged")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tREQUEST\tHANDLE\tSTATE\tREASON\tOPEN")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Source, r.Request, r.Handle, r.State, r.Reason, r.Open)
	}
	_ = tw.Flush()
}
