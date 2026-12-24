package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

const (
	// verbKeptClear names niwa kept clear in its refusals.
	verbKeptClear = "kept clear"

	keptClearDueFlag       = "due"
	keptClearJSONFlag      = "json"
	keptClearWorkspaceFlag = "workspace"
)

func init() {
	rootCmd.AddCommand(newKeptCmd())
}

// newKeptCmd builds the niwa kept group. A function rather than a package
// variable so each test gets its own flags.
func newKeptCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "kept",
		Short: "Act on the workspace's kept set",
		Long: `Act on the workspace's kept set, the files reaped units named in their keep
records and the ones a person discarded with niwa discard, held at
~/.niwa/w-<key>/kept-files/. niwa list --kept shows it.`,
	}
	cmd.AddCommand(newKeptClearCmd())
	return cmd
}

func newKeptClearCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "clear [--workspace <root-or-name>] [--json] (--due | <instance>/<entry>...)",
		Short: "Remove due or named entries from the kept set",
		Long: `Remove entries from the workspace's kept set.

With --due, every part of an entry whose due date has come is removed now,
without the day's notice a reap pass gives. With one or more names, each
named entry is removed whole, whatever its due dates. An entry's name is the
instance and the entry directory, as niwa list --kept prints them:
<instance>/<entry>.

Either way a part is removed only once each of its files, opened without
following a link, has the SHA-256 its entry.json records; a part that can't
be checked or doesn't match stays and is named. An entry whose entry.json
can't be read is never removed. Each removal is written to the kept set's
removal log, ~/.niwa/w-<key>/kept-files.log.

Removing a named entry before its due date deletes files before the date the
keep record asked for, or before the restore window of discarded files ends,
so it is a person's decision: niwa asks for a code typed at the controlling
terminal, refuses an agent session, and refuses when there is no terminal. No
flag skips the confirmation. --due needs none.

niwa kept clear refuses inside an instance of the workspace, so a session
can't clear what its own unit kept. It runs under the kept set's lock.

--json prints one niwa.kept.clear/v1 document, and one niwa.refusal/v1
document on a refusal.`,
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          runKeptClear,
	}
	cmd.Flags().Bool(keptClearDueFlag, false, "remove every part whose due date has come, without the day's notice")
	cmd.Flags().Bool(keptClearJSONFlag, false, "print a niwa.kept.clear/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.Flags().String(keptClearWorkspaceFlag, "", "the workspace, by its root path or its registry name")
	return cmd
}

// keptClearRefusal is a refusal of kept clear's own.
type keptClearRefusal struct {
	reason string
	text   string
}

func (e *keptClearRefusal) Error() string         { return e.text }
func (e *keptClearRefusal) RefusalReason() string { return e.reason }
func (e *keptClearRefusal) RefusalDetail() string { return strings.TrimPrefix(e.text, "niwa: ") }

func keptClearRefuse(reason, format string, args ...any) error {
	return &keptClearRefusal{reason: reason, text: "niwa: " + fmt.Sprintf(format, args...)}
}

// keptClearPlace places the caller of niwa kept clear and of niwa discard,
// which ask for the same person. A variable so a test can place its caller.
var keptClearPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

// keptClearNow is the time a clear judges due dates by. A variable so a test
// can move it.
var keptClearNow = time.Now

// keptClearConfirmed runs between the confirmation and the clear. A variable
// so a test can change the kept set there.
var keptClearConfirmed = func() {}

func runKeptClear(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(keptClearJSONFlag)
	due, _ := cmd.Flags().GetBool(keptClearDueFlag)
	wsValue, _ := cmd.Flags().GetString(keptClearWorkspaceFlag)
	wsSet := cmd.Flags().Changed(keptClearWorkspaceFlag)
	out := cmd.OutOrStdout()

	request := map[string]string{}
	if due {
		request["due"] = "true"
	}
	if len(args) > 0 {
		request["entries"] = strings.Join(args, " ")
	}
	if wsSet {
		request["workspace"] = wsValue
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	err := keptClearCommand(ctx, out, jsonOut, due, args, wsSet, wsValue)
	return emitRefusalIfJSON(jsonOut, out, verbKeptClear, request, err)
}

// keptClearCommand checks the command line, finds the workspace, refuses a
// caller inside one of its instances, confirms a named entry that isn't due
// yet with a person, clears and prints the result.
func keptClearCommand(ctx context.Context, out io.Writer, jsonOut, due bool, names []string, wsSet bool, wsValue string) error {
	switch {
	case due && len(names) > 0:
		return &usageRefusal{err: usageError("niwa: error: %s takes --%s or entry names, not both", verbKeptClear, keptClearDueFlag)}
	case !due && len(names) == 0:
		return &usageRefusal{err: usageError("niwa: error: %s needs --%s or one or more <instance>/<entry> names", verbKeptClear, keptClearDueFlag)}
	case wsSet && wsValue == "":
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", keptClearWorkspaceFlag)}
	}
	for _, n := range names {
		if !validKeptName(n) {
			return &usageRefusal{err: usageError("niwa: error: %q isn't an <instance>/<entry> name as niwa list --kept prints it", n)}
		}
	}
	root, err := sessionWorkspaceRoot(verbKeptClear, keptClearWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	if inside, why := insideInstanceStrict(ctx, root); inside {
		return keptClearRefuse(clidoc.ReasonInsideInstance, "cannot clear the kept set from inside an instance of the workspace; run it from a shell outside them (%s); nothing was removed", why)
	}
	cfg, _ := sessionlist.LoadWorkspaceConfig(root)
	ks := removalpass.WorkspaceKeptSet(root, cfg, "kept clear")
	now := keptClearNow()

	var res removal.KeptExpiry
	if due {
		res, err = ks.ClearDue(ctx, now)
	} else {
		confirmed, err := confirmKeptClear(root, ks, names, now)
		if err != nil {
			return err
		}
		keptClearConfirmed()
		res, err = ks.ClearNamed(ctx, now, names, confirmed)
		var u *removal.KeptUnconfirmed
		if errors.As(err, &u) {
			return keptClearRefuse(clidoc.ReasonNotConfirmed, "cannot clear %s before its due date: the kept set changed after the confirmation, so it isn't what was confirmed; run niwa kept clear again; nothing was removed", keptScrub(strings.Join(u.Entries, ", ")))
		}
	}
	if err != nil {
		if len(res.Removed) == 0 {
			return keptClearRefuse(retaskConcurrency, "%s; nothing was removed", keptScrub(err.Error()))
		}
		res.Problems = append(res.Problems, err.Error())
	}
	if jsonOut {
		return clidoc.Encode(out, keptClearDocument(res))
	}
	for _, l := range keptClearLines(res) {
		fmt.Fprintln(out, l)
	}
	return nil
}

// validKeptName reports whether n is <instance>/<entry>, two path elements
// that are neither empty nor dot names.
func validKeptName(n string) bool {
	inst, entry, ok := strings.Cut(n, "/")
	if !ok || strings.Contains(entry, "/") {
		return false
	}
	for _, p := range []string{inst, entry} {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "\x00\\") {
			return false
		}
	}
	return true
}

// confirmKeptClear refuses names the kept set doesn't hold, and asks a person
// at the terminal to confirm removing any named entry with a part not yet
// due. It returns what was confirmed, each entry's Confirmation by name. It
// runs before the clear takes the kept set's lock, so a person typing holds
// no pass back; the clear re-reads every entry under the lock and refuses
// one not yet due that isn't the entry confirmed here.
func confirmKeptClear(root string, ks removal.KeptSet, names []string, now time.Time) (map[string]string, error) {
	entries, err := ks.List(now)
	if err != nil {
		return nil, keptClearRefuse(clidoc.ReasonFailed, "the kept set can't be read: %s; nothing was removed", keptScrub(err.Error()))
	}
	byName := map[string]removal.KeptEntry{}
	for _, e := range entries {
		byName[e.Instance+"/"+e.Name] = e
	}
	var early []string
	for _, n := range names {
		e, ok := byName[n]
		if !ok {
			return nil, keptClearRefuse(clidoc.ReasonKeptEntryUnknown, "the kept set holds no entry %s; niwa list --kept names its entries; nothing was removed", keptScrub(n))
		}
		if e.Err != "" {
			continue
		}
		if e.Early() {
			early = append(early, n)
		}
	}
	if len(early) == 0 {
		return nil, nil
	}
	shown := strings.Join(early, ", ")
	place := keptClearPlace(root)
	switch {
	case place.Kind == attribution.Agent:
		return nil, keptClearRefuse(clidoc.ReasonSessionContext, "cannot clear %s before its due date: that is a person's decision, and this runs in an agent session (%s); ask a person; nothing was removed", keptScrub(shown), place.Evidence)
	case !place.IsPerson():
		return nil, keptClearRefuse(clidoc.ReasonCallerUnplaced, "cannot clear %s before its due date: that is a person's decision, and niwa can't place this caller as a person at a terminal (%s); nothing was removed", keptScrub(shown), place.Evidence)
	}
	var b strings.Builder
	for _, n := range early {
		e := byName[n]
		last := e.Files.Due
		if e.Discarded.Present && (!e.Files.Present || e.Discarded.Due.After(last)) {
			last = e.Discarded.Due
		}
		fmt.Fprintf(&b, "niwa: %s is not due until %s; removing it deletes:\n", keptScrub(n), last.UTC().Format(time.RFC3339))
		for _, part := range []struct {
			what string
			p    removal.KeptPart
		}{{"files the keep record named", e.Files}, {"discarded files", e.Discarded}} {
			if !part.p.Present {
				continue
			}
			fmt.Fprintf(&b, "  %s, due %s:\n", part.what, part.p.Due.UTC().Format(time.RFC3339))
			for _, f := range part.p.Files {
				fmt.Fprintf(&b, "    %s %s\n", keptScrub(f.Path), formatSize(f.Bytes))
			}
		}
	}
	switch err := confirmOnTerminal(b.String(), "remove "+fmt.Sprint(len(early))+" kept-set "+plural(len(early), "entry", "entries")+" before "+plural(len(early), "its", "their")+" due date"); {
	case errors.Is(err, errNoTerminal):
		return nil, keptClearRefuse(clidoc.ReasonNoTerminal, "cannot clear %s before its due date: no controlling terminal; nothing was removed", keptScrub(shown))
	case errors.Is(err, errNotConfirmed):
		return nil, keptClearRefuse(clidoc.ReasonNotConfirmed, "cannot clear %s: the code typed didn't match; nothing was removed", keptScrub(shown))
	case err != nil:
		return nil, keptClearRefuse(clidoc.ReasonFailed, "%v", err)
	}
	confirmed := make(map[string]string, len(early))
	for _, n := range early {
		confirmed[n] = byName[n].Confirmation()
	}
	return confirmed, nil
}

// keptClearDocument is the niwa.kept.clear/v1 document for res.
func keptClearDocument(res removal.KeptExpiry) clidoc.KeptClear {
	doc := clidoc.KeptClear{Schema: clidoc.KindKeptClear, Removed: []clidoc.KeptRemoved{}, Held: []string{}, Unknown: []string{}, Problems: []string{}}
	for _, r := range res.Removed {
		doc.Removed = append(doc.Removed, clidoc.KeptRemoved{Entry: keptScrub(r.Entry), Part: r.Part, Due: r.Due.UTC().Format(time.RFC3339), FirstShownDue: r.FirstShownDue, Bytes: r.Bytes})
	}
	for _, h := range res.Held {
		doc.Held = append(doc.Held, keptScrub(h))
	}
	for _, u := range res.Unknown {
		doc.Unknown = append(doc.Unknown, keptScrub(u))
	}
	for _, p := range res.Problems {
		doc.Problems = append(doc.Problems, keptScrub(p))
	}
	return doc
}

// keptClearLines is the text form of a clear's result.
func keptClearLines(res removal.KeptExpiry) []string {
	var lines []string
	for _, r := range res.Removed {
		lines = append(lines, fmt.Sprintf("removed %s/%s (%s)", keptScrub(r.Entry), r.Part, formatSize(r.Bytes)))
	}
	for _, h := range res.Held {
		lines = append(lines, "kept "+keptScrub(h))
	}
	for _, u := range res.Unknown {
		lines = append(lines, "gone before the clear reached it: "+keptScrub(u))
	}
	for _, p := range res.Problems {
		lines = append(lines, "niwa: warning: "+keptScrub(p))
	}
	if len(res.Removed) == 0 && len(res.Held) == 0 && len(res.Problems) == 0 && len(res.Unknown) == 0 {
		lines = append(lines, "Nothing in the kept set was due.")
	}
	return lines
}
