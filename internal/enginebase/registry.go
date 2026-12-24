package enginebase

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
)

// Refusal is an engine's refusal: its reason word, niwa-written detail, and
// for not-workspace-root, which workspace check gives, the root of the
// workspace the folder is inside.
type Refusal struct {
	Reason string
	Detail string
	Root   string
}

func (e *Refusal) Error() string { return "niwa: error: " + e.Detail }

// RefusalReason is the word the command package puts in the refusal document
// (emitRefusalIfJSON).
func (e *Refusal) RefusalReason() string { return e.Reason }

// RefusalRoot is the document's root member; empty for every reason but
// not-workspace-root.
func (e *Refusal) RefusalRoot() string { return e.Root }

// Refuse is a *Refusal with the reason word and the formatted detail.
func Refuse(reason, format string, args ...any) error {
	return &Refusal{Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// LoadRegistry reads niwa's global config. A missing file is an empty
// registry. A file that can't be read, or a home directory that can't be
// found, refuses global-config-unreadable; one that doesn't parse refuses
// global-config-invalid. The class comes from the error's type, never its
// text.
func LoadRegistry() (*config.GlobalConfig, error) {
	path, err := config.GlobalConfigPath()
	if err != nil {
		return nil, Refuse(clidoc.ReasonGlobalConfigUnreadable, "can't find niwa's global config: %v", err)
	}
	gc, err := config.LoadGlobalConfigFrom(path)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			return nil, Refuse(clidoc.ReasonGlobalConfigUnreadable, "can't read niwa's global config: %v", err)
		}
		return nil, Refuse(clidoc.ReasonGlobalConfigInvalid, "niwa's global config doesn't parse: %v", err)
	}
	return gc, nil
}

// RegistryRoot is one workspace root the registry binds, with every
// registered name bound to it.
type RegistryRoot struct {
	// Root is the root after filelock.CanonicalPath.
	Root string
	// Names are the registered names whose entry resolves to Root, sorted.
	Names []string
}

// GroupRegistryRoots walks the registry and binds every registered name to
// its canonical root, so a root registered under two names, or under a path
// through a symlink, is one entry with both names. The entries are ordered by
// root. A name whose entry has no absolute root names no root and is left out.
func GroupRegistryRoots(gc *config.GlobalConfig) []RegistryRoot {
	byRoot := map[string]*RegistryRoot{}
	for _, name := range gc.RegisteredNames() {
		e := gc.LookupWorkspace(name)
		if e == nil || !filepath.IsAbs(e.Root) {
			continue
		}
		root := filelock.CanonicalPath(e.Root)
		g, ok := byRoot[root]
		if !ok {
			g = &RegistryRoot{Root: root}
			byRoot[root] = g
		}
		// RegisteredNames is sorted, so Names stays sorted.
		g.Names = append(g.Names, name)
	}
	out := make([]RegistryRoot, 0, len(byRoot))
	for _, g := range byRoot {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Root < out[j].Root })
	return out
}
