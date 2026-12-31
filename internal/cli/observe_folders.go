package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// Which folders the session watcher works in.
//
// The watcher serves the whole account and most niwa commands may start it, so
// it never gets CLAUDE_CONFIG_DIR, XDG_CONFIG_HOME, XDG_STATE_HOME or TMPDIR
// from the command that does. The three folders come from what a person
// chose, the record niwa observe folders set and niwa observe at-login
// write or else a login item installed before there was a record, and
// otherwise are the defaults under HOME.
//
// With nothing chosen, a command whose own folders aren't the defaults starts
// and replaces no watcher: niwa can't tell a person who keeps their folders
// elsewhere from a program running niwa under temporary ones, and a watcher
// with the wrong folders misjudges every session, where a missing one is said
// and is put right by one command. The commands that settle the folders do
// start or replace one from such a shell: niwa observe folders set and niwa
// observe at-login on have recorded its folders by then, and niwa observe
// folders clear is the exception, since a person ran it to choose the
// defaults, whatever their shell has.

// accountFolders is the folders a watcher started now gets. chosen says a
// person chose them; from says how, for a person to read.
type accountFolders struct {
	set    observe.WatcherFolders
	chosen bool
	from   string
}

// readAccountFolders finds the account's folders and checks each one that
// isn't a default as the login item's are checked. The error is a choice that
// can't be read or a folder that fails, which is never answered with the
// defaults: they aren't what the person chose.
func readAccountFolders(home string) (accountFolders, error) {
	set, ok, err := observe.ReadWatcherFolders(home)
	if err != nil {
		return accountFolders{}, err
	}
	a := accountFolders{set: set, chosen: true, from: "recorded in " + watch.ShowPath(hostdir.ObserverFoldersPath(home))}
	if !ok {
		env, ok, err := scheduler.LoginEnv(home, observe.WatcherFolderNames)
		switch {
		case err != nil:
			return accountFolders{}, fmt.Errorf("the login item's folders can't be read: %w", err)
		case ok:
			a.set, a.from = env, "from the login item"
		default:
			return accountFolders{from: "the defaults; none are recorded"}, nil
		}
	}
	if err := checkFolders(home, a.set); err != nil {
		return accountFolders{}, fmt.Errorf("the session watcher's folders (%s) failed their check: %w", a.from, err)
	}
	return a, nil
}

// checkFolders checks each folder that isn't a default: there, absolute, and
// writable by nobody else. A default needs no check, since spelling one out
// says the same as leaving it unset, which has none.
func checkFolders(home string, set observe.WatcherFolders) error {
	var errs []string
	for _, name := range observe.WatcherFolderNames {
		dir, ok := set[name]
		if !ok || isDefaultFolder(home, name, dir) {
			continue
		}
		if err := watch.CheckPathValue(name, dir, "", scheduleUID()); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// isDefaultFolder reports whether value, name's value, is the folder name
// stands for when it is unset: the same path, or the same directory by
// another.
func isDefaultFolder(home, name, value string) bool {
	def := observe.DefaultWatcherFolder(home, name)
	if value == "" || filepath.Clean(value) == def {
		return true
	}
	a, err := os.Stat(value)
	if err != nil {
		return false
	}
	b, err := os.Stat(def)
	return err == nil && os.SameFile(a, b)
}

// foldersIn is the folder variables environ sets to something.
func foldersIn(environ []string) observe.WatcherFolders {
	set := observe.WatcherFolders{}
	for _, kv := range environ {
		if name, value, ok := strings.Cut(kv, "="); ok && slices.Contains(observe.WatcherFolderNames, name) {
			delete(set, name)
			if value != "" {
				set[name] = value
			}
		}
	}
	return set
}

// ownFolders is the names in set whose folder isn't the default.
func ownFolders(home string, set observe.WatcherFolders) []string {
	var names []string
	for _, name := range observe.WatcherFolderNames {
		if !isDefaultFolder(home, name, set[name]) {
			names = append(names, name)
		}
	}
	return names
}

// foldersRefusal is why a command starts no watcher and stops none, on
// account of the folders. caller says it is this command's own folders with
// nothing chosen, rather than a choice that can't be used.
type foldersRefusal struct {
	why    string
	caller bool
}

// foldersRecordAdvice is how a person puts a choice that can't be used right.
const foldersRecordAdvice = "`niwa observe folders set`, run in a shell with the account's own folders, records them again"

// foldersForStart decides whether this command may start a watcher, and with
// whose choice of folders. The refusal is nil when it may.
func foldersForStart(home string) (accountFolders, *foldersRefusal) {
	a, err := readAccountFolders(home)
	if err != nil {
		return a, &foldersRefusal{why: oneLineErr(err) + "; " + foldersRecordAdvice}
	}
	if a.chosen {
		return a, nil
	}
	if own := ownFolders(home, foldersIn(os.Environ())); len(own) > 0 {
		return a, &foldersRefusal{caller: true, why: fmt.Sprintf(
			"this command's folders aren't this account's defaults (%s) and none are recorded for the watcher; if that's where the account really keeps them, run `niwa observe folders set` in this shell",
			strings.Join(own, ", "))}
	}
	return a, nil
}

// watcherNotStartedFoldersLine is the line for a watcher a command would have
// started.
const watcherNotStartedFoldersLine = "niwa: no session watcher was started, so dispatched sessions aren't being watched: "

// watcherDefaultedLine is the line for a replacement made with nothing
// recorded. The old watcher may have had folders of the person's own, which
// niwa can't tell, so it has to read right to somebody on the defaults too.
const watcherDefaultedLine = "niwa: no folders are recorded for the session watcher, so the new one uses this account's defaults (~/.claude, ~/.config and ~/.local/state); if yours are elsewhere, run `niwa observe folders set` in a shell that has them"

// foldersVoice is how a command says a line about the folders.
type foldersVoice int

const (
	// foldersOnce says each line once for the account: any command.
	foldersOnce foldersVoice = iota
	// foldersEachTime says it each time: the niwa observe commands, and
	// dispatch and resume once they have handed their session over.
	foldersEachTime
	// foldersLater leaves a watcher that wasn't started to the command,
	// which makes the check again and says it itself.
	foldersLater
)

// foldersVoiceOf is cmd's voice in the root's hook.
func foldersVoiceOf(cmd *cobra.Command) foldersVoice {
	if cmd == dispatchCmd || cmd == resumeCmd || cmd == observeAlertSetCmd {
		return foldersLater
	}
	for c := cmd; c != nil; c = c.Parent() {
		if c == observeCmd {
			return foldersEachTime
		}
	}
	return foldersOnce
}

// markFoldersTold keeps that the account was told. A variable so a test can
// have it fail.
var markFoldersTold = observe.MarkFoldersTold

// sayFolders prints out's line about the folders, if it has one. A choice
// that can't be used is said by every command, like any other fault of the
// watcher's, but a dispatch or a resume that hands no session to the watcher;
// the other two are each news only once. A mark that can't be written costs the
// line again at the next command, and nothing else.
func sayFolders(stderr io.Writer, home string, out watcherOutcome, voice foldersVoice) {
	line, notice := out.refusedLine, observe.FoldersRefused
	if out.defaulted {
		line, notice = watcherDefaultedLine, observe.FoldersDefaulted
	}
	if line == "" || (voice == foldersLater && !out.defaulted) {
		return
	}
	once := voice == foldersOnce && (out.defaulted || out.refusedCaller)
	if once && observe.FoldersTold(home, notice) {
		return
	}
	fmt.Fprintln(stderr, line)
	if once {
		_ = markFoldersTold(home, notice)
	}
}

// watcherEnviron is environ with the account's folders in place of whatever
// folders it has, and tmp in place of its TMPDIR (none for "").
func watcherEnviron(environ []string, set observe.WatcherFolders, tmp string) []string {
	out := slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name == "TMPDIR" || slices.Contains(observe.WatcherFolderNames, name)
	})
	for _, name := range observe.WatcherFolderNames {
		if dir, ok := set[name]; ok {
			out = append(out, name+"="+dir)
		}
	}
	if tmp != "" {
		out = append(out, "TMPDIR="+tmp)
	}
	return out
}

// observerTempDir is the TMPDIR a watcher gets, "" for none.
func observerTempDir() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	return accountTempDir("/usr/bin/getconf")
}

// accountTempDir is the user's own temporary directory on macOS, as getconf
// gives it. launchd puts it in the environment of everything it starts, and a
// program there may keep a socket in it, so a watcher with no TMPDIR would
// look in /tmp and miss it. "" when getconf gives no directory.
func accountTempDir(getconf string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, getconf, "DARWIN_USER_TEMP_DIR")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	dir := strings.TrimSpace(string(out))
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

func init() {
	observeFoldersCmd.AddCommand(observeFoldersSetCmd, observeFoldersClearCmd)
	observeCmd.AddCommand(observeFoldersCmd)
}

var observeFoldersCmd = &cobra.Command{
	Use:   "folders",
	Short: "Show which folders the session watcher works in",
	Long: `Show which folders the session watcher works in.

One session watcher serves your whole account, and most niwa commands may start
it, so it never takes its folders from that command. A watcher that starts
gets the folders recorded with niwa observe folders set or niwa observe
at-login on. With none recorded it gets the ones a login item was installed
with, and with no login item the defaults: ~/.claude, ~/.config and
~/.local/state.

With none recorded and no login item, a niwa command run with
CLAUDE_CONFIG_DIR, XDG_CONFIG_HOME or XDG_STATE_HOME set to another folder
starts no watcher and leaves an older one running. niwa dispatch, niwa resume
and the niwa observe commands say so each time, and any other command that
checks for the watcher says so once for the account.
Only the commands that settle the folders start or replace one there: niwa
observe folders set and niwa observe at-login on record that shell's folders
first, and niwa observe folders clear goes by the defaults.
If you keep your folders elsewhere, run niwa observe folders set once.

This prints the folders the next watcher gets. It exits 1 when they can't be
read or one of them can't be used; no watcher starts until that is put right.
The command itself changes nothing.
` + watcherCheckHelp,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		a, err := readAccountFolders(home)
		if err != nil {
			return fmt.Errorf("niwa observe folders: %w; %s", err, foldersRecordAdvice)
		}
		printFolders(cmd.OutOrStdout(), home, a)
		return nil
	},
}

var observeFoldersSetCmd = &cobra.Command{
	Use:   "set",
	Short: "Record this shell's folders as the session watcher's",
	Long: `Record this shell's folders as the ones the session watcher works in.

It takes CLAUDE_CONFIG_DIR, XDG_CONFIG_HOME and XDG_STATE_HOME as this shell
has them; one that isn't set is recorded as the default. Each folder that
isn't a default has to be there and be writable by nobody else. The record is
~/.niwa/observer/watcher-folders (0600) and holds the folders' paths and
nothing else.

A running session watcher is replaced by one with these folders. When it
can't be, the folders stay recorded, the watcher goes on with the ones it
has, and this exits 1 and says why.

An agent session can't run it: where the account keeps its folders is a
person's decision.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := foldersCaller("set")
		if err != nil {
			return err
		}
		set := foldersIn(scheduleEnviron())
		if err := checkFolders(home, set); err != nil {
			return fmt.Errorf("niwa observe folders set: %w; nothing was changed", err)
		}
		if err := observe.WriteWatcherFolders(home, set); err != nil {
			return fmt.Errorf("niwa observe folders set: %w; nothing was changed", err)
		}
		return finishFolders(cmd, home, "set", "the folders are recorded")
	},
}

var observeFoldersClearCmd = &cobra.Command{
	Use:   "clear",
	Short: "Remove the record of the session watcher's folders",
	Long: `Remove the record of the folders the session watcher works in.

The watcher then gets the folders a login item was installed with, or the
defaults with no login item. A running session watcher is replaced by one with
those folders. When it can't be, the record stays removed, the watcher goes on
with the folders it has, and this exits 1 and says why. Run it again to have
the watcher replaced then: with nothing recorded it does that alone.

An agent session can't run it: where the account keeps its folders is a
person's decision.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := foldersCaller("clear")
		if err != nil {
			return err
		}
		removed, err := observe.RemoveWatcherFolders(home)
		if err != nil {
			return fmt.Errorf("niwa observe folders clear: %w", err)
		}
		// With no record it still goes on to the running watcher: a clear
		// that couldn't replace it has removed the record already, and says
		// to run this again.
		changed := "the record is removed"
		if !removed {
			changed = "no folders were recorded"
			fmt.Fprintln(cmd.OutOrStdout(), "No folders were recorded.")
		}
		return finishFolders(cmd, home, "clear", changed)
	},
}

// foldersCaller gives set and clear the home they work in, or refuses a
// caller in an agent session. A caller niwa can't place goes through, as for
// the login item.
func foldersCaller(verb string) (string, error) {
	if a := observeAtLoginPlace(); a.Kind == attribution.Agent {
		return "", fmt.Errorf("niwa observe folders %s: where the account keeps its folders is a person's decision, and this runs in an agent session (%s); ask a person to run it; nothing was changed", verb, a.Evidence)
	}
	return observeHome()
}

// finishFolders is the rest of set and clear once they're done with the record:
// it prints the folders that now apply and replaces a running watcher. changed
// is what became of the record, for its errors to say.
func finishFolders(cmd *cobra.Command, home, verb, changed string) error {
	failed := func(err error) error {
		return fmt.Errorf("niwa observe folders %s: %s, but %w", verb, changed, err)
	}
	a, err := readAccountFolders(home)
	if err != nil {
		return failed(err)
	}
	printFolders(cmd.OutOrStdout(), home, a)
	did, err := renewWatcher(home)
	if err != nil {
		return failed(err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), did)
	return nil
}

func printFolders(out io.Writer, home string, a accountFolders) {
	fmt.Fprintf(out, "The session watcher's folders (%s):\n", a.from)
	for _, name := range observe.WatcherFolderNames {
		dir, note := a.set[name], ""
		if dir == "" {
			dir, note = observe.DefaultWatcherFolder(home, name), " (default)"
		}
		fmt.Fprintf(out, "  %-18s %s%s\n", name, watch.ShowPath(dir), note)
	}
}

// renewWatcher gives a host with watched sessions a watcher that has the
// account's folders now, replacing one that is running: its folders can't
// change while it runs, and no other command compares them. It says what it
// did. The error is a running watcher left as it is, or one that was stopped
// with no new one started.
//
// What keeps an upgrade from replacing a watcher keeps this from it too
// (replacementBlock, an act in flight). So does a watcher from a newer niwa,
// or one whose version can't be told, since the new one would be this niwa's.
func renewWatcher(home string) (string, error) {
	now := time.Now()
	if err := observe.ForgetStart(home, now); err != nil {
		return "", err
	}
	c, err := observe.CheckWatcher(home, now)
	if err != nil {
		return "", err
	}
	if !c.Running {
		if !c.Need {
			return "No session is watched, so no session watcher is running. The next one gets these folders.", nil
		}
		if err := observe.StartWatcher(home, now, spawnObserver); err != nil {
			return "", fmt.Errorf("the session watcher couldn't be started: %w", err)
		}
		return "Started the session watcher with these folders.", nil
	}
	left := func(format string, a ...any) (string, error) {
		return "", fmt.Errorf("the running session watcher wasn't replaced and keeps the folders it has: "+format, a...)
	}
	if c.PID <= 0 {
		return left("its process can't be told")
	}
	installed, v := bareVersion(installedNiwaVersion()), runningWatcherVersion(home, c.PID)
	if v.Version == "" {
		return left("its niwa version can't be told; stop it (kill %d) and, once it has ended, run niwa observe ensure to start one with these folders", c.PID)
	}
	running, released := parseRelease(v.Version)
	if this, ok := parseRelease(installed); bareVersion(v.Version) != installed && (!released || !ok || !olderRelease(running, this)) {
		return left("it is niwa %s and this is niwa %s; run this with that niwa, or stop the watcher (kill %d) and, once it has ended, run niwa observe ensure to start one", bareVersion(v.Version), installed, c.PID)
	}
	if why := replacementBlock(home, c.PID, v); why != "" {
		return left("it is niwa %s, %s", bareVersion(v.Version), why)
	}
	if busy, err := observe.ActInFlight(home); busy {
		if err != nil {
			return left("whether it's acting on a session can't be told (%s)", oneLineErr(err))
		}
		return left("it's acting on a session; run this again in a minute")
	}
	stopped, err := swapWatcher(home, c.PID, now)
	switch {
	case err != nil && !stopped:
		return left("%w", err)
	case err != nil:
		return "", fmt.Errorf("the session watcher was stopped and a new one couldn't be started: %w; a niwa command run a minute from now tries again", err)
	}
	return "Replaced the running session watcher with one that has these folders.", nil
}

// loginFolders keeps the folder record in step with niwa observe at-login on:
// a person ran it, so the folders it captured are the account's.
type loginFolders struct {
	home string
	// had is the record undo writes and hadOK that there is one.
	had   observe.WatcherFolders
	hadOK bool
	// lost is why an older item's folders can't stand in for a record.
	lost error
	// before is the folders a watcher would have had, unknown that they
	// couldn't be read or used, which counts as a change, and pid the watcher
	// that was running.
	before  observe.WatcherFolders
	unknown bool
	pid     int
}

// loginItemOnlyFolders is folders that aren't the defaults and that only the
// login item holds, with no record: at-login on and off remove the item, and a
// person chose them. ok is false when there are none. The error is an item
// that can't be read, whose folders are lost with it.
func loginItemOnlyFolders(home string) (set observe.WatcherFolders, ok bool, err error) {
	if _, recorded, err := observe.ReadWatcherFolders(home); recorded || err != nil {
		return nil, false, nil
	}
	env, ok, err := scheduler.LoginEnv(home, observe.WatcherFolderNames)
	if err != nil {
		return nil, false, fmt.Errorf("the older login item's folders can't be read, so they weren't recorded: %w; if yours aren't the defaults, run `niwa observe folders set` in a shell that has them", err)
	}
	if !ok || len(ownFolders(home, env)) == 0 {
		return nil, false, nil
	}
	return env, true, nil
}

// newLoginFolders reads what is there before on changes anything. A record
// that can't be read is an error: on couldn't put it back if it failed. An
// older item's folders stand in for a record, since on removes that item.
func newLoginFolders(home string) (*loginFolders, error) {
	l := &loginFolders{home: home}
	var err error
	if l.had, l.hadOK, err = observe.ReadWatcherFolders(home); err != nil {
		return nil, fmt.Errorf("%w; run `niwa observe folders set` first", err)
	}
	if !l.hadOK {
		l.had, l.hadOK, l.lost = loginItemOnlyFolders(home)
	}
	a, err := readAccountFolders(home)
	l.before, l.unknown = a.set, err != nil
	if c, err := observe.CheckWatcher(home, time.Now()); err == nil && c.Running {
		l.pid = c.PID
	}
	return l, nil
}

// undo puts the record back as it was, or records the folders only the item
// that on removed had.
func (l *loginFolders) undo() error {
	if l.hadOK {
		return observe.WriteWatcherFolders(l.home, l.had)
	}
	_, err := observe.RemoveWatcherFolders(l.home)
	return errors.Join(err, l.lost)
}

// renew replaces the watcher that was running before on when the folders are
// other ones now and the item's own run didn't replace it.
func (l *loginFolders) renew(now observe.WatcherFolders) error {
	if l.pid == 0 || (!l.unknown && maps.Equal(l.changed(l.before), l.changed(now))) {
		return nil
	}
	c, err := observe.CheckWatcher(l.home, time.Now())
	if err != nil || !c.Running || c.PID != l.pid || c.SpawnedRecently {
		return err
	}
	_, err = renewWatcher(l.home)
	return err
}

// changed is set without the folders that are the defaults anyway.
func (l *loginFolders) changed(set observe.WatcherFolders) observe.WatcherFolders {
	out := observe.WatcherFolders{}
	for _, name := range ownFolders(l.home, set) {
		out[name] = filepath.Clean(set[name])
	}
	return out
}
