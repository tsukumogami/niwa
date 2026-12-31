package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/protect"
)

// ProtectFacts reads what identifies the instance at dir to the workspace's list
// of protected instances. For a directory that's gone, whose records may still
// be there, only its name is known, and it stands for the state's name too.
func ProtectFacts(dir string) protect.Facts {
	f := protect.Facts{Folder: filepath.Base(dir)}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		f.Name, f.Readable = f.Folder, true
		return f
	}
	if st, err := LoadState(dir); err == nil {
		f.Name, f.Created, f.Readable = st.InstanceName, st.Created, true
	}
	return f
}

// AllProtectFacts returns ProtectFacts for every directory of the workspace that
// is an instance or may have been one.
func AllProtectFacts(workspaceRoot string) ([]protect.Facts, error) {
	dirs, err := EnumerateInstances(workspaceRoot)
	if err != nil {
		return nil, err
	}
	unlisted, err := UnlistedDirs(workspaceRoot)
	if err != nil {
		return nil, err
	}
	facts := make([]protect.Facts, 0, len(dirs)+len(unlisted))
	for _, dir := range append(dirs, unlisted...) {
		facts = append(facts, ProtectFacts(dir))
	}
	return facts, nil
}

// ReadProtected reads the workspace's list of protected instances, as it is now.
func ReadProtected(workspaceRoot string) protect.List {
	home, _ := os.UserHomeDir()
	return protect.Read(home, workspaceRoot, registeredKeys)
}

// HasProtected reports whether the workspace has a list that may keep something:
// anything but no list, or a readable one without an entry.
func HasProtected(workspaceRoot string) bool {
	list := ReadProtected(workspaceRoot)
	return len(list.Entries) > 0 || list.Err != nil || len(list.Older) > 0
}

// registeredKeys lists the key directories of the registered workspaces that are
// still there. A registry that can't be read names none, so a list niwa can't
// place counts as possibly this workspace's.
func registeredKeys() map[string]bool {
	keys := map[string]bool{}
	cfg, err := config.LoadGlobalConfig()
	if err != nil {
		return keys
	}
	for _, name := range cfg.RegisteredNames() {
		root := cfg.LookupWorkspace(name).Root
		if info, err := os.Stat(filepath.Join(root, StateDir)); root != "" && err == nil && info.IsDir() {
			keys[hostdir.WorkspaceKey(root)] = true
		}
	}
	return keys
}

// CheckProtected reads the workspace's list and returns the refusal to remove the
// instance at dir, or anything recorded about it: a *protect.Kept, which matches
// protect.ErrProtected. It returns nil when nothing protects it. Every command
// that removes an instance asks it right after taking the instance's lock, before
// anything else goes, and the deletion itself asks again (PrepareDestroy,
// DestroyPlan.Remove).
func CheckProtected(workspaceRoot, dir string) error {
	return ReadProtected(workspaceRoot).Check(ProtectFacts(dir), func() ([]protect.Facts, error) {
		return AllProtectFacts(workspaceRoot)
	})
}

// CheckNewProtected is CheckProtected for a directory that isn't an instance yet:
// a claim, or what a create made so far. That its state can't be read says nothing,
// since no entry can mean it under an earlier name.
func CheckNewProtected(workspaceRoot, dir string) error {
	f := ProtectFacts(dir)
	f.Readable = true
	return ReadProtected(workspaceRoot).Check(f, func() ([]protect.Facts, error) {
		return AllProtectFacts(workspaceRoot)
	})
}

// CheckWorkspaceProtected returns the refusal to remove the workspace whole: it
// names every protected instance in it, and every entry that matches none, whose
// instance may be on a disk that isn't mounted. A list that can't be read, or an
// older one that may be this workspace's, refuses too, whatever the workspace holds.
func CheckWorkspaceProtected(workspaceRoot string) error {
	list := ReadProtected(workspaceRoot)
	facts, err := AllProtectFacts(workspaceRoot)
	if err != nil {
		return fmt.Errorf("looking for protected instances: %w", err)
	}
	instances := func() ([]protect.Facts, error) { return facts, nil }
	if err := list.Blocked(instances); err != nil {
		return err
	}
	var kept []error
	for _, f := range facts {
		if err := list.Check(f, instances); err != nil {
			kept = append(kept, err)
		}
	}
	for _, e := range list.Unmatched(facts) {
		kept = append(kept, &protect.Kept{Instance: e.Instance, Why: fmt.Sprintf("%s put it on this workspace's list on %s, with the reason %q, and niwa finds no such instance. "+
			"It may be on a disk that isn't mounted. If it's gone, a person can take the entry off the list with: %s", protect.Who(e.By), e.At.UTC().Format("2006-01-02"), e.Reason, e.TakeOff())})
	}
	if len(kept) == 0 {
		return nil
	}
	return fmt.Errorf("a workspace with a protected instance is never removed whole: %w", errors.Join(kept...))
}
