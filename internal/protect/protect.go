// Package protect keeps a workspace's list of protected instances: the ones no
// niwa command removes, whatever happened to their session, job entry and
// records.
//
// The list is one file in niwa's own folder for the workspace,
// ~/.niwa/w-<key>/protected.json, outside every instance. A list that isn't
// there protects nothing. One that is there and can't be read protects every
// instance, since niwa can't tell which ones it names.
//
// The key comes from the workspace root's path, so a workspace whose folder was
// moved gets a new one and its list stays behind under the old. Read therefore
// also looks at the lists of roots that are gone (Older). One that may be this
// workspace's stops every removal until it's taken over.
//
// The package imports leaf packages only, so internal/workspace can ask it right
// before it deletes. It knows an instance by the facts its caller read (Facts).
package protect

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// Facts are what identifies an instance to the list.
type Facts struct {
	// Folder is the name of the instance's directory.
	Folder string
	// Name and Created are the ones in the instance's own state. Both are empty
	// when Readable is false.
	Name    string
	Created time.Time
	// Readable says the instance's state could be read.
	Readable bool
}

// Entry is one protection: which instance, who added it, when and why.
type Entry struct {
	Instance string                  `json:"instance"`
	Name     string                  `json:"name,omitempty"`
	Created  time.Time               `json:"created,omitzero"`
	By       attribution.Attribution `json:"by"`
	At       time.Time               `json:"at"`
	Reason   string                  `json:"reason"`
}

// Matches reports whether e names the instance f describes. Any of the folder's
// name, the name in the state and the creation time is enough: apply can write a
// renamed folder's new name into the state, but it keeps the creation time.
func (e Entry) Matches(f Facts) bool {
	return e.Instance == f.Folder || e.sameState(f)
}

// sameState is Matches without the folder's name.
func (e Entry) sameState(f Facts) bool {
	return f.Name != "" && (e.Name == f.Name || e.Instance == f.Name) ||
		!f.Created.IsZero() && e.Created.Equal(f.Created)
}

// IsFor reports whether e names exactly the instance f describes, by its folder and
// its creation time. An entry that only Matches may stop matching: another
// instance's does once apply writes a renamed folder's new name into the state, and
// one made while the state couldn't be read does once the folder is renamed.
func (e Entry) IsFor(f Facts) bool {
	return e.Instance == f.Folder && (f.Created.IsZero() || e.Created.Equal(f.Created))
}

// PersonOnly reports whether only a person may take e off: a person put it on,
// or a caller niwa couldn't identify.
func (e Entry) PersonOnly() bool { return !e.By.Identified() }

// Withdrawal is an entry that was taken off, with who did it, when and why.
type Withdrawal struct {
	Entry  Entry                   `json:"entry"`
	By     attribution.Attribution `json:"by"`
	At     time.Time               `json:"at"`
	Reason string                  `json:"reason"`
}

// The states of a workspace's list.
const (
	StateNone       = "none"
	StateEmpty      = "empty"
	StateReadable   = "readable"
	StateUnreadable = "unreadable"
	StateMoved      = "moved"
)

// List is a workspace's list as one read found it.
type List struct {
	// Path is the file, whether or not it's there.
	Path    string
	Entries []Entry
	// Err says why the list can't be read. It's nil for one that isn't there.
	Err error
	// Older are the lists of other roots that may be this workspace's from
	// before its folder was moved. Applies says which of them are.
	Older []Older

	found bool
}

// Older is the list of a root that is gone, or one niwa can't read and can't
// place.
type Older struct {
	Path    string
	Root    string
	Entries []Entry
	Err     error
}

// applies reports whether o may be the list of the workspace that holds
// instances. A creation time in common shows it. Where one side has none, for an
// instance whose state can't be read or an entry made while it couldn't be, a
// name in common is enough.
func (o Older) applies(instances []Facts) bool {
	if o.Err != nil {
		return true
	}
	for _, e := range o.Entries {
		for _, f := range instances {
			if !f.Created.IsZero() && e.Created.Equal(f.Created) ||
				(e.Created.IsZero() || !f.Readable) && e.Matches(f) {
				return true
			}
		}
	}
	return false
}

// Moved returns the older lists that apply to the workspace holding instances,
// which is called only when there is an older list at all.
func (l List) Moved(instances func() ([]Facts, error)) ([]Older, error) {
	if len(l.Older) == 0 {
		return nil, nil
	}
	all, err := instances()
	if err != nil {
		return nil, err
	}
	var out []Older
	for _, o := range l.Older {
		if o.applies(all) {
			out = append(out, o)
		}
	}
	return out, nil
}

// State is the word for what the read found, given the older lists that apply.
func (l List) State(moved []Older) string {
	switch {
	case l.Err != nil:
		return StateUnreadable
	case len(moved) > 0:
		return StateMoved
	case !l.found:
		return StateNone
	case len(l.Entries) == 0:
		return StateEmpty
	}
	return StateReadable
}

// Blocked is the refusal that holds for every instance of the workspace,
// whichever one is asked about: the list can't be read, or an older one applies.
// It's nil when the list can be asked about one instance.
func (l List) Blocked(instances func() ([]Facts, error)) error {
	if l.Err != nil {
		return &Kept{Why: fmt.Sprintf("niwa can't read the list of protected instances at %s, so it can't tell which ones are on it: %v. "+
			"Nothing is removed until that file can be read. %s", l.Path, l.Err, l.Repair())}
	}
	moved, err := l.Moved(instances)
	if err != nil {
		return &Kept{Why: fmt.Sprintf("there is an older list of protected instances, and niwa can't list this workspace's instances to tell whether it names them: %v", err)}
	}
	if len(moved) == 0 {
		return nil
	}
	return &Kept{Why: moved[0].why()}
}

// Repair says what a person does about a list whose Err is set.
func (l List) Repair() string {
	return repair(l.Err, ", or move the file aside and put the instances on the list again with niwa protect. In between, nothing is protected")
}

func (o Older) why() string {
	if o.Err != nil {
		return fmt.Sprintf("niwa can't read the list of protected instances at %s and can't tell which workspace it belongs to: %v. "+
			"Nothing is removed until a person repairs that file or moves it out of ~/.niwa. %s", o.Path, o.Err, repair(o.Err, ""))
	}
	return fmt.Sprintf("this workspace's folder seems to have been moved: the list of protected instances at %s was written for %s, which is gone, and it names instances here. "+
		"Nothing is removed until that list is taken over. A person can do that with: niwa protect --take-over %s", o.Path, o.Root, shellWord(o.Path))
}

// TakeOff is the command that takes e off the list, as it is typed in a shell.
func (e Entry) TakeOff() string {
	return "niwa unprotect " + shellWord(e.Instance) + ` --reason "<why>"`
}

// shellWord quotes s for a shell when it holds anything but plain characters.
func shellWord(s string) string {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("/._-+@", r) {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

// Check says whether niwa has to keep the instance f. It returns a *Kept, which
// matches ErrProtected, or nil. instances lists every instance of the workspace;
// it's called only when the answer needs it.
func (l List) Check(f Facts, instances func() ([]Facts, error)) error {
	if err := l.Blocked(instances); err != nil {
		return err
	}
	if e, ok := l.Entry(f); ok {
		return &Kept{Instance: f.Folder, Entry: &e}
	}
	if f.Readable || len(l.Entries) == 0 {
		return nil
	}
	// The instance's own state can't be read, so an entry that matches nothing
	// may be this one under an earlier name.
	all, err := instances()
	if err != nil {
		return &Kept{Instance: f.Folder, Why: fmt.Sprintf("its own state can't be read, and niwa can't list the workspace's instances to tell whether an entry in %s means it: %v", l.Path, err)}
	}
	if left := l.Unmatched(all); len(left) > 0 {
		return &Kept{Instance: f.Folder, Why: fmt.Sprintf("its own state can't be read, and the entry %s in %s matches no instance, so niwa can't tell whether it means this one", left[0].Instance, l.Path)}
	}
	return nil
}

// Entry is the entry that protects f. One only a person may take off comes
// first, so a refusal names the one that counts.
func (l List) Entry(f Facts) (Entry, bool) {
	var found *Entry
	for i, e := range l.Entries {
		if e.Matches(f) && (found == nil || !found.PersonOnly() && e.PersonOnly()) {
			found = &l.Entries[i]
		}
	}
	if found == nil {
		return Entry{}, false
	}
	return *found, true
}

// Names reports whether an entry carries name.
func (l List) Names(name string) bool {
	for _, e := range l.Entries {
		if e.Instance == name || e.Name == name {
			return true
		}
	}
	return false
}

// Unmatched lists the entries that match none of instances.
func (l List) Unmatched(instances []Facts) []Entry {
	var out []Entry
entries:
	for _, e := range l.Entries {
		for _, f := range instances {
			if e.Matches(f) {
				continue entries
			}
		}
		out = append(out, e)
	}
	return out
}

// ErrProtected is matched by every refusal to remove a protected instance.
var ErrProtected = errors.New("the instance is protected")

// Kept is the refusal to remove an instance. Entry is the entry that protects
// it. Without one, Why says what niwa can't tell. Instance is empty when the
// refusal holds for every instance.
type Kept struct {
	Instance string
	Entry    *Entry
	Why      string
}

// Unwrap returns ErrProtected.
func (k *Kept) Unwrap() error { return ErrProtected }

// Error says that the instance is protected, by whom, since when and why, and
// whom to ask.
func (k *Kept) Error() string {
	if k.Entry == nil {
		if k.Instance == "" {
			return k.Why
		}
		return fmt.Sprintf("%s is kept: %s", k.Instance, k.Why)
	}
	e := k.Entry
	ask := "To have it removed, ask a person"
	if !e.PersonOnly() {
		ask = "To have it removed, ask that session or a person"
	}
	return fmt.Sprintf("%s is protected: %s put it on this workspace's list on %s, with the reason %q. No niwa command removes it while it's there. %s",
		k.Instance, Who(e.By), e.At.UTC().Format("2006-01-02"), e.Reason, ask)
}

// Who names the maker of an entry in a sentence.
func Who(a attribution.Attribution) string {
	switch {
	case a.IsPerson():
		return "a person"
	case a.Identified():
		return "the agent session " + a.Session
	}
	return "a caller niwa couldn't identify"
}

// fileName is the list's name in the workspace's key directory.
const fileName = "protected.json"

// path is the list in the key directory key under home.
func path(home, key string) string {
	return filepath.Join(home, ".niwa", key, fileName)
}
