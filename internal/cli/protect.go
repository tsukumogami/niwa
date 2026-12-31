package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	protectReasonFlag    = "reason"
	protectTakeOverFlag  = "take-over"
	protectWorkspaceFlag = "workspace"
)

var verbUnprotect = removalpass.InstanceVerb{Cmd: "unprotect", Past: "unprotected"}

// protectPlace places the caller of niwa protect and niwa unprotect against the
// workspace at root. A variable so a test can place its caller.
var protectPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

func init() {
	rootCmd.AddCommand(newProtectCmd(), newUnprotectCmd())
}

func newProtectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "protect <instance> --reason <text>",
		Short: "Put an instance on the list of the ones niwa never removes",
		Long: `Put an instance on the workspace's list of protected instances. No niwa
command removes an instance on the list, or the sessions, job entries and
records that belong to it, whatever flags it's given and whoever runs it.

Two things in it still go: idle build trees, and a worktree that niwa worktree
destroy names or whose agent session has ended.

Anyone who can run niwa in the workspace may protect an instance. The entry
holds who did it, when and why, and niwa list shows it. niwa unprotect takes it
off again.

protect waits a short while for a command that is working on the instance. When
that command is still at it, or is removing the instance, protect fails and the
instance isn't protected.

When the workspace's folder was moved, its old list stays behind under
~/.niwa, and nothing in the workspace is removed until it's taken over.
--take-over <file> does that: it copies that list's entries into this
workspace's list as they are, and takes no instance and no --reason.`,
		Args: cobra.MaximumNArgs(1),
		RunE: runProtect,
	}
	cmd.Flags().String(protectReasonFlag, "", "why the instance has to stay")
	cmd.Flags().String(protectTakeOverFlag, "", "take over the list this workspace had before its folder was moved")
	cmd.Flags().StringP(protectWorkspaceFlag, "w", "", "workspace root or registered name")
	return cmd
}

func newUnprotectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "unprotect <instance> --reason <text>",
		Short: "Take an instance off the list of the ones niwa never removes",
		Long: `Take an instance off the workspace's list of protected instances, so niwa's
commands judge it again as they judge any other. Nothing is removed by this.

A person may take off any entry. An agent's session may take off an entry it
made itself, and one another session made when every session of the instance is
in its own dispatch subtree. An entry a person made, or a caller niwa couldn't
identify, comes off only by a person.

The name may also be that of an entry that matches no instance.`,
		Args: cobra.ExactArgs(1),
		RunE: runUnprotect,
	}
	cmd.Flags().String(protectReasonFlag, "", "why the instance no longer has to stay")
	cmd.Flags().StringP(protectWorkspaceFlag, "w", "", "workspace root or registered name")
	return cmd
}

// protectRoot is the root of the workspace cmd acts on.
func protectRoot(cmd *cobra.Command) (string, error) {
	value, _ := cmd.Flags().GetString(protectWorkspaceFlag)
	return sessionWorkspaceRoot(cmd.Name(), protectWorkspaceFlag, cmd.Flags().Changed(protectWorkspaceFlag), value)
}

// protectCaller is the caller as the list records it. One whose placement can't
// stand in a record reads unknown, so its entry comes off only by a person.
func protectCaller(root string) attribution.Attribution {
	a := protectPlace(root)
	if a.Check(workspace.ValidSessionID) != nil {
		return attribution.Attribution{Kind: attribution.Unknown, Evidence: evidenceUnrecordablePlacement}
	}
	return a
}

func protectReason(cmd *cobra.Command) (string, error) {
	reason, _ := cmd.Flags().GetString(protectReasonFlag)
	if err := protect.CheckReason(reason); err != nil {
		return "", usageError("niwa: error: %s needs --%s with a text: %v", cmd.Name(), protectReasonFlag, err)
	}
	return reason, nil
}

func runProtect(cmd *cobra.Command, args []string) error {
	if cmd.Flags().Changed(protectTakeOverFlag) {
		return runTakeOver(cmd, args)
	}
	if len(args) != 1 {
		return usageError("niwa: error: protect takes one instance, or --%s", protectTakeOverFlag)
	}
	reason, err := protectReason(cmd)
	if err != nil {
		return err
	}
	root, err := protectRoot(cmd)
	if err != nil {
		return err
	}
	dir, err := protectInstanceDir(root, args[0])
	if err != nil {
		return err
	}
	name := cleanOrEmpty(filepath.Base(dir))
	// The removals take the same lock and look at the list under it. So either
	// the entry is there when one looks, or it's done before the entry is made.
	release, err := provision.TakeRealLock(dir, "protect")
	if err != nil {
		return fmt.Errorf("%s is NOT protected: %w. Nothing was changed; run the same command again once that is done", name, provision.BusyError(dir, err))
	}
	defer release()
	if err := protectable(dir); err != nil {
		return fmt.Errorf("%s is NOT protected: %w", name, err)
	}
	if err := workspace.ReadProtected(root).Blocked(func() ([]protect.Facts, error) { return workspace.AllProtectFacts(root) }); err != nil {
		return fmt.Errorf("%s wasn't put on the list: %w", name, err)
	}
	f := workspace.ProtectFacts(dir)
	existing, err := protect.Add(enginebase.HomeDir(), root, f, protect.Entry{
		Instance: f.Folder,
		Name:     f.Name,
		Created:  f.Created,
		By:       protectCaller(root),
		At:       time.Now().UTC(),
		Reason:   reason,
	})
	if err != nil {
		return fmt.Errorf("%s is NOT protected: %w", name, err)
	}
	if existing != nil {
		fmt.Fprintf(cmd.OutOrStdout(), "%s was protected already: %s. That entry stays as it is.\n", name, protectedBy(*existing))
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s is protected: no niwa command removes it while it's on the list.\n", name)
	return nil
}

// protectInstanceDir finds the instance arg names, by its folder's name first
// and then by the name in its state. Unlike a removal's lookup it also finds one
// whose state can't be read.
func protectInstanceDir(root, arg string) (string, error) {
	dirs, err := workspace.EnumerateInstances(root)
	if err != nil {
		return "", fmt.Errorf("listing the workspace's instances: %w", err)
	}
	for _, dir := range dirs {
		if filepath.Base(dir) == arg {
			return dir, nil
		}
	}
	return resolveInstanceByNameAtRoot(root, dirs, arg)
}

// protectable says why the instance at dir can't be protected any more, or
// returns nil. The caller holds its lock.
func protectable(dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, workspace.StateDir, workspace.StateFile)); errors.Is(err, fs.ErrNotExist) {
		return errors.New("it has been removed, or its removal has begun")
	}
	if st, err := workspace.LoadState(dir); err == nil && st.EffectiveLifecycle() == workspace.LifecycleRemoving {
		return errors.New("its removal has begun, and parts of it may be gone")
	}
	return nil
}

// protectedBy says who made e, when and why.
func protectedBy(e protect.Entry) string {
	return fmt.Sprintf("%s, %s, reason %q", protect.Who(e.By), e.At.UTC().Format("2006-01-02"), e.Reason)
}

func runTakeOver(cmd *cobra.Command, args []string) error {
	if len(args) > 0 || cmd.Flags().Changed(protectReasonFlag) {
		return usageError("niwa: error: protect --%s takes no instance and no --%s", protectTakeOverFlag, protectReasonFlag)
	}
	root, err := protectRoot(cmd)
	if err != nil {
		return err
	}
	from, _ := cmd.Flags().GetString(protectTakeOverFlag)
	if from, err = filepath.Abs(from); err != nil {
		return err
	}
	copied, err := protect.TakeOver(enginebase.HomeDir(), root, from, protectCaller(root), time.Now().UTC())
	if err != nil {
		return fmt.Errorf("nothing was taken over: %w", err)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "took over %d %s from %s, which stays as it is.\n", len(copied), plural(len(copied), "entry", "entries"), from)
	for _, e := range copied {
		fmt.Fprintf(out, "  %s: %s\n", e.Instance, protectedBy(e))
	}
	return nil
}

func runUnprotect(cmd *cobra.Command, args []string) error {
	reason, err := protectReason(cmd)
	if err != nil {
		return err
	}
	root, err := protectRoot(cmd)
	if err != nil {
		return err
	}
	matches, dir, err := protectMatcher(root, args[0])
	if err != nil {
		return err
	}
	list := workspace.ReadProtected(root)
	if list.Err != nil {
		return fmt.Errorf("nothing was unprotected: the list of protected instances at %s can't be read: %w", list.Path, list.Err)
	}
	place := protectCaller(root)
	name := filepath.Base(dir)
	if err := unprotectCallerRefusal(name, place); err != nil {
		return err
	}
	var refusal error
	off, stayed, err := protect.Withdraw(enginebase.HomeDir(), root, matches, func(e protect.Entry) bool {
		err := unprotectEntryRefusal(root, dir, e, place)
		if refusal == nil {
			refusal = err
		}
		return err == nil
	}, protect.Withdrawal{By: place, At: time.Now().UTC(), Reason: reason})
	if err != nil {
		return fmt.Errorf("nothing was unprotected: %w", err)
	}
	if len(off) == 0 && len(stayed) == 0 {
		return fmt.Errorf("nothing was unprotected: no entry in %s names %q", list.Path, args[0])
	}
	out := cmd.OutOrStdout()
	for _, e := range off {
		fmt.Fprintf(out, "took %s off the list of protected instances: %s\n", e.Instance, protectedBy(e))
	}
	if len(stayed) > 0 {
		if len(off) == 0 {
			return refusal
		}
		return destroyRefuse(clidoc.ReasonProtected, "%s is still protected by another entry: %s", name, protectedBy(stayed[0]))
	}
	return nil
}

// protectMatcher says which entries arg names, and the folder they stand for.
// Those are the ones that match the instance of that name, or, when there is
// none, the ones that carry the name themselves.
func protectMatcher(root, arg string) (func(protect.Entry) bool, string, error) {
	facts, err := workspace.AllProtectFacts(root)
	if err != nil {
		return nil, "", fmt.Errorf("listing the workspace's instances: %w", err)
	}
	for _, named := range []func(protect.Facts) bool{
		func(f protect.Facts) bool { return f.Folder == arg },
		func(f protect.Facts) bool { return f.Name == arg },
	} {
		for _, f := range facts {
			if named(f) {
				return func(e protect.Entry) bool { return e.Matches(f) }, filepath.Join(root, f.Folder), nil
			}
		}
	}
	return func(e protect.Entry) bool { return e.Instance == arg || e.Name == arg }, filepath.Join(root, filepath.Base(arg)), nil
}

// unprotectCallerRefusal refuses a caller niwa can place neither as a person nor
// as an agent's session: it may take off no entry at all.
func unprotectCallerRefusal(name string, place attribution.Attribution) error {
	if place.IsPerson() || place.Identified() {
		return nil
	}
	reason := clidoc.ReasonUnboundSession
	if place.Kind == attribution.Unknown {
		reason = clidoc.ReasonCallerUnplaced
	}
	return destroyRefuse(reason, "cannot unprotect %s: niwa can't place this caller as a person at a terminal or as a dispatched session (%s); %s; nothing was unprotected",
		name, place.Evidence, personRuns("unprotect "+name))
}

// unprotectEntryRefusal is the refusal for a caller that may not take e off, or
// nil when it may. dir is the instance e stands for.
func unprotectEntryRefusal(root, dir string, e protect.Entry, place attribution.Attribution) error {
	name := filepath.Base(dir)
	switch {
	case place.IsPerson():
		return nil
	case e.PersonOnly():
		return destroyRefuse(clidoc.ReasonProtected, "cannot unprotect %s: %s protected it on %s, with the reason %q, and only a person takes that off; %s; nothing was unprotected",
			name, protect.Who(e.By), e.At.UTC().Format("2006-01-02"), e.Reason, personRuns("unprotect "+name))
	case e.By.Session == place.Session:
		return nil
	}
	return instanceCallerRefusal(verbUnprotect, root, dir, place)
}

// protectView is the list as niwa list shows it: what one read found, set
// against the workspace's instances.
type protectView struct {
	list   protect.List
	facts  []protect.Facts
	older  []protect.Older
	state  string
	detail string
}

func readProtectView(root string) protectView {
	v := protectView{list: workspace.ReadProtected(root)}
	facts, err := workspace.AllProtectFacts(root)
	instances := func() ([]protect.Facts, error) { return facts, err }
	v.facts = facts
	v.older, _ = v.list.Moved(instances)
	v.state = v.list.State(v.older)
	if blocked := v.list.Blocked(instances); blocked != nil {
		v.detail = blocked.Error()
	}
	return v
}

// protected says whether the list protects the instance at dir, with the entry
// that does. It's nil when niwa can't tell.
func (v protectView) protected(dir string) (*bool, *protect.Entry) {
	err := v.list.Check(workspace.ProtectFacts(dir), func() ([]protect.Facts, error) { return v.facts, nil })
	yes := err != nil
	var kept *protect.Kept
	if !errors.As(err, &kept) {
		return &yes, nil
	}
	if kept.Entry == nil {
		return nil, nil
	}
	return &yes, kept.Entry
}

// footer is what niwa list says about the list as a whole.
func (v protectView) footer(w io.Writer) {
	switch v.state {
	case protect.StateNone:
		fmt.Fprintln(w, "protected instances: no list (niwa protect starts one)")
		return
	case protect.StateEmpty:
		fmt.Fprintf(w, "protected instances: the list is empty (%s)\n", v.list.Path)
		return
	case protect.StateReadable:
		n := len(v.list.Entries)
		fmt.Fprintf(w, "protected instances: %d %s (niwa list --protected)\n", n, plural(n, "entry", "entries"))
	}
	if v.detail != "" {
		fmt.Fprintf(w, "warning: %s\n", v.detail)
	}
	for _, e := range v.list.Unmatched(v.facts) {
		fmt.Fprintf(w, "warning: the protected entry %s matches no instance: %s\n", e.Instance, protectedBy(e))
	}
}

// matching is the folder of the instance e protects, or "".
func (v protectView) matching(e protect.Entry) string {
	for _, f := range v.facts {
		if e.Matches(f) {
			return f.Folder
		}
	}
	return ""
}

// runListProtected is niwa list --protected: the list's file, its state and every
// entry with the instance it matches.
func runListProtected(w io.Writer, root string, asJSON bool) error {
	v := readProtectView(root)
	doc := clidoc.Protected{Schema: clidoc.KindProtected, File: cleanOrEmpty(v.list.Path), State: v.state, Detail: cleanOrEmpty(v.detail), OlderFiles: []string{}, Entries: []clidoc.ProtectedEntry{}}
	for _, o := range v.older {
		doc.OlderFiles = append(doc.OlderFiles, cleanOrEmpty(o.Path))
	}
	for _, e := range v.list.Entries {
		d := clidoc.ProtectedEntry{Entry: cleanOrEmpty(e.Instance), Reason: cleanOrEmpty(e.Reason), At: e.At.UTC().Format(time.RFC3339), Attribution: e.By}
		if m := cleanOrEmpty(v.matching(e)); m != "" {
			d.Instance = &m
		}
		doc.Entries = append(doc.Entries, d)
	}
	if asJSON {
		return clidoc.Encode(w, doc)
	}
	if v.state != protect.StateReadable {
		v.footer(w)
		return nil
	}
	fmt.Fprintf(w, "protected instances: %s\n", doc.File)
	for _, e := range v.list.Entries {
		m := v.matching(e)
		switch m {
		case "":
			m = " (matches no instance)"
		case e.Instance:
			m = ""
		default:
			m = " (now " + m + ")"
		}
		fmt.Fprintf(w, "%s%s: %s\n", e.Instance, m, protectedBy(e))
	}
	return nil
}
