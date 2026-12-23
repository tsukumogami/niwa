// Package sessionlist builds the sessions listing: the registered workspaces
// and the sessions each has a record of. niwa sessions prints it and the
// exported package returns it, both from List.
//
// It holds the reads the listing is made of as well, one session's identity,
// state, mode, hold, wake and activity, since other commands show the same
// facts and have to agree with it.
//
// It writes no file and takes no lock. A warning goes to a writer the caller
// passes.
package sessionlist

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/filelock"
)

// Document is the niwa.session.list/v1 document.
type Document struct {
	Schema     string      `json:"schema"`
	Workspaces []Workspace `json:"workspaces"`
	Sessions   []Row       `json:"sessions"`
}

// Workspace is one canonical root with every name bound to it.
type Workspace struct {
	Root  string   `json:"root"`
	Names []string `json:"names"`
	State string   `json:"state"`
}

// Encode writes doc as niwa sessions --json prints it.
func Encode(w io.Writer, doc Document) error { return clidoc.Encode(w, doc) }

// Options says what List lists.
type Options struct {
	// Workspace, when set, is the root of the one workspace to list.
	Workspace string
	// Warnings takes each warning, one per line; nil drops them.
	Warnings io.Writer
}

// List is the listing's one entry point: the document of every workspace the
// registry binds, or of the one opts names. The error is an
// *enginebase.Refusal for a registry that can't be used and for a workspace
// that isn't registered, and the context's when ctx ends.
//
// It is a variable so a test can put another listing in its place and see
// that a caller prints what this returns. Nothing else sets it.
var List = list

func list(ctx context.Context, opts Options) (Document, error) {
	gc, err := enginebase.LoadRegistry()
	if err != nil {
		return Document{}, err
	}
	roots := enginebase.GroupRegistryRoots(gc)
	if opts.Workspace != "" {
		if roots, err = only(roots, opts.Workspace); err != nil {
			return Document{}, err
		}
	}
	warnings := opts.Warnings
	if warnings == nil {
		warnings = io.Discard
	}
	return listRoots(ctx, roots, warnings, time.Now())
}

// only is the entry of roots for workspace, compared in canonical form. A
// relative path names no workspace: it is never resolved against the working
// directory.
func only(roots []enginebase.RegistryRoot, workspace string) ([]enginebase.RegistryRoot, error) {
	if !filepath.IsAbs(workspace) {
		return nil, enginebase.Refuse(clidoc.ReasonWorkspaceUnknown, "the workspace %q isn't an absolute path", workspace)
	}
	root := filelock.CanonicalPath(workspace)
	for _, r := range roots {
		if r.Root == root {
			return []enginebase.RegistryRoot{r}, nil
		}
	}
	return nil, enginebase.Refuse(clidoc.ReasonWorkspaceUnknown, "no workspace is registered with the root %s", workspace)
}

// listRoots builds the document from the registry's canonical roots. Each
// root is probed once; a root that holds a workspace has its session records
// read, and a store that can't be read marks the root sessions-unreadable
// with a warning on warnings. A root that can't be printed safely is left out
// with its sessions.
func listRoots(ctx context.Context, roots []enginebase.RegistryRoot, warnings io.Writer, now time.Time) (Document, error) {
	doc := Document{
		Schema:     clidoc.KindSessionList,
		Workspaces: []Workspace{},
		Sessions:   []Row{},
	}
	warn := &GraceWarning{Out: warnings}
	for _, g := range roots {
		if err := ctx.Err(); err != nil {
			return Document{}, err
		}
		root, ok := clidoc.Clean(g.Root)
		if !ok {
			continue
		}
		entry := Workspace{Root: root, Names: []string{}, State: ProbeWorkspaceRoot(g.Root)}
		for _, name := range g.Names {
			if cleaned, ok := clidoc.Clean(name); ok {
				entry.Names = append(entry.Names, cleaned)
			}
		}
		if entry.State == clidoc.RowOK {
			rows, err := ListWorkspaceSessions(ctx, g.Root, now, warn)
			if ctx.Err() != nil {
				return Document{}, ctx.Err()
			}
			if err != nil {
				entry.State = clidoc.RowSessionsUnreadable
				fmt.Fprintf(warnings, "niwa: warning: the session records of the workspace at %s can't be read; its sessions are left out\n", root)
			}
			doc.Sessions = append(doc.Sessions, rows...)
		}
		doc.Workspaces = append(doc.Workspaces, entry)
	}
	return doc, ctx.Err()
}
