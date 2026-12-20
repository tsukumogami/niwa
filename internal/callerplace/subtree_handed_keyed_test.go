package callerplace

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// handedKeyHash is a caller key hash as dispatch records one.
var handedKeyHash = strings.Repeat("a", 64)

// writeMapping writes m, dispatched as name.
func writeMapping(t *testing.T, root, name, session, origin, keyHash string) {
	t.Helper()
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: session, Origin: origin, DispatchID: dispatchOf(name), CallerKeySHA256: keyHash}); err != nil {
		t.Fatal(err)
	}
}

// addAnchoredWorker writes a mapping for the worker first dispatched as name
// and its lineage entry, with parentSession as the parent session under
// sessionSource and parent's dispatch as a handed parent dispatch: the shape
// an older dispatch left with --parent-from.
func addAnchoredWorker(t *testing.T, root, name, parentSession, sessionSource, parent string) string {
	t.Helper()
	session := sessionOf(name)
	writeMapping(t, root, name, session, workspace.MappingOriginDispatch, strings.Repeat("b", 64))
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     dispatchOf(name),
		Instance:       "ws-" + name,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-12-01T12:00:00Z",
		SessionID:      session,
		ParentSession:  lineage.Link{ID: parentSession, Source: sessionSource},
		ParentDispatch: lineage.Link{ID: dispatchOf(parent), Source: linksource.Handed},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone},
	}); err != nil {
		t.Fatal(err)
	}
	return session
}

// storeFiles is every file under root with its mode and content.
func storeFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = fi.Mode().String() + " " + fi.ModTime().String() + "\n" + string(b)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestLinks_HandedParentOfAKeyedSession: a handed parent dispatch is followed
// when the entry's parent session is keyed and that session's own mapping,
// written by dispatch with a caller key hash, names the same dispatch. The
// worker is in that session's subtree, with what it dispatched, and in no
// other's; it reaches nothing but its own. Reading the links changes no file.
func TestLinks_HandedParentOfAKeyedSession(t *testing.T) {
	root := t.TempDir()
	manager, other := sessionOf("manager"), sessionOf("other")
	writeMapping(t, root, "manager", manager, workspace.MappingOriginDispatch, handedKeyHash)
	writeMapping(t, root, "other", other, workspace.MappingOriginDispatch, strings.Repeat("c", 64))
	worker := addAnchoredWorker(t, root, "worker", manager, linksource.Keyed, "manager")
	below := addAnchoredWorker(t, root, "below", worker, linksource.Keyed, "worker")

	before := storeFiles(t, root)
	l, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if after := storeFiles(t, root); !reflect.DeepEqual(after, before) {
		t.Errorf("reading the links changed the store:\n%v\nwant\n%v", after, before)
	}
	for _, tc := range []struct {
		caller string
		want   []string
	}{
		{manager, sorted(manager, worker, below)},
		{worker, sorted(worker, below)},
		{other, []string{other}},
	} {
		if got := keys(l.Subtree(tc.caller)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("subtree of %s = %v, want %v", tc.caller, got, tc.want)
		}
	}
	if got := l.Children(manager); !reflect.DeepEqual(got, []string{worker}) {
		t.Errorf("children = %v, want the worker once", got)
	}
	if got := l.NamedChildren(manager); !reflect.DeepEqual(got, []string{worker}) {
		t.Errorf("named children = %v, want the worker once", got)
	}
	if !l.HasDispatcher(worker) || !l.DispatchHasDispatcher(dispatchOf("worker")) || l.HasDispatcher(manager) {
		t.Error("want the worker, and not the manager, to have a dispatcher")
	}
}

// TestLinks_HandedParentOfAKeyedSession_Reaped: the worker's own mapping
// plays no part, so a worker that ended still links what it dispatched.
func TestLinks_HandedParentOfAKeyedSession_Reaped(t *testing.T) {
	root := t.TempDir()
	manager := sessionOf("manager")
	writeMapping(t, root, "manager", manager, workspace.MappingOriginDispatch, handedKeyHash)
	worker := addAnchoredWorker(t, root, "worker", manager, linksource.Keyed, "manager")
	addSession(t, root, "below", sessionOf("below"), "worker", linksource.Keyed)
	if err := workspace.DeleteSessionMapping(root, worker); err != nil {
		t.Fatal(err)
	}
	l, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keys(l.Subtree(manager)), sorted(manager, sessionOf("below")); !reflect.DeepEqual(got, want) {
		t.Errorf("subtree = %v, want %v", got, want)
	}
	if !l.DispatchHasDispatcher(dispatchOf("worker")) {
		t.Error("the reaped worker's dispatch has no dispatcher")
	}
}

// TestLinks_HandedParentNotFollowed: with any one condition failing, or a
// record niwa can't read, the link isn't followed: the worker is in nobody's
// subtree and has no dispatcher.
func TestLinks_HandedParentNotFollowed(t *testing.T) {
	const dispatchOrigin = workspace.MappingOriginDispatch
	manager := sessionOf("manager")
	mappingFile := func(root, session string) string {
		return filepath.Join(root, ".niwa", "sessions", session+".json")
	}
	keyedManager := func(t *testing.T, root string) {
		writeMapping(t, root, "manager", manager, dispatchOrigin, handedKeyHash)
	}
	anchored := func(t *testing.T, root string) {
		addAnchoredWorker(t, root, "worker", manager, linksource.Keyed, "manager")
	}
	bySource := func(source string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			keyedManager(t, root)
			id := manager
			if source == linksource.None || source == linksource.Stripped {
				id = ""
			}
			addAnchoredWorker(t, root, "worker", id, source, "manager")
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root string)
	}{
		{"session link observed", bySource(linksource.Observed)},
		{"session link handed", bySource(linksource.Handed)},
		{"session link unverified", bySource(linksource.Unverified)},
		{"session link stripped", bySource(linksource.Stripped)},
		{"session link none", bySource(linksource.None)},
		{"session has no mapping", anchored},
		{"session resumed under a new id", func(t *testing.T, root string) {
			writeMapping(t, root, "manager", sessionOf("manager resumed"), dispatchOrigin, handedKeyHash)
			anchored(t, root)
		}},
		{"mapping not written by dispatch", func(t *testing.T, root string) {
			writeMapping(t, root, "manager", manager, "", handedKeyHash)
			anchored(t, root)
		}},
		{"mapping holds no key hash", func(t *testing.T, root string) {
			writeMapping(t, root, "manager", manager, dispatchOrigin, "")
			anchored(t, root)
		}},
		{"mapping's key hash isn't one", func(t *testing.T, root string) {
			writeMapping(t, root, "manager", manager, dispatchOrigin, "yes")
			anchored(t, root)
		}},
		{"anchor names another dispatch", func(t *testing.T, root string) {
			keyedManager(t, root)
			writeMapping(t, root, "third", sessionOf("third"), dispatchOrigin, strings.Repeat("c", 64))
			addAnchoredWorker(t, root, "worker", manager, linksource.Keyed, "third")
		}},
		{"anchor names the worker itself", func(t *testing.T, root string) {
			addAnchoredWorker(t, root, "worker", sessionOf("worker"), linksource.Keyed, "worker")
		}},
		{"worker names itself as the parent session", func(t *testing.T, root string) {
			keyedManager(t, root)
			addAnchoredWorker(t, root, "worker", sessionOf("worker"), linksource.Keyed, "manager")
		}},
		{"mapping can't be parsed", func(t *testing.T, root string) {
			keyedManager(t, root)
			anchored(t, root)
			if err := os.WriteFile(mappingFile(root, manager), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"mapping filed under another session's name", func(t *testing.T, root string) {
			keyedManager(t, root)
			anchored(t, root)
			if err := os.Rename(mappingFile(root, manager), mappingFile(root, sessionOf("elsewhere"))); err != nil {
				t.Fatal(err)
			}
		}},
		{"mapping's file names another session", func(t *testing.T, root string) {
			writeMapping(t, root, "manager", sessionOf("elsewhere"), dispatchOrigin, handedKeyHash)
			anchored(t, root)
			if err := os.Rename(mappingFile(root, sessionOf("elsewhere")), mappingFile(root, manager)); err != nil {
				t.Fatal(err)
			}
		}},
		{"entry can't be read", func(t *testing.T, root string) {
			keyedManager(t, root)
			anchored(t, root)
			if err := os.Chmod(filepath.Join(workspace.LineageDir(root), dispatchOf("worker")+".json"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			l, err := ReadLinks(root)
			if err != nil {
				t.Fatal(err)
			}
			worker := sessionOf("worker")
			for s := range l.dispatchOf {
				if s != worker && l.Subtree(s)[worker] {
					t.Errorf("the worker is in the subtree of %s", s)
				}
			}
			if l.HasDispatcher(worker) || l.DispatchHasDispatcher(dispatchOf("worker")) {
				t.Error("the worker has a dispatcher")
			}
			if got := keys(l.Subtree(worker)); !reflect.DeepEqual(got, []string{worker}) {
				t.Errorf("the worker's subtree = %v, want only itself", got)
			}
		})
	}
}

// TestReadLinks_HandedParentStoresUnreadable: stores that can't be listed
// are an error, never a link.
func TestReadLinks_HandedParentStoresUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory of any mode")
	}
	for _, dir := range []string{"sessions", "lineage"} {
		t.Run(dir, func(t *testing.T) {
			root := t.TempDir()
			writeMapping(t, root, "manager", sessionOf("manager"), workspace.MappingOriginDispatch, handedKeyHash)
			addAnchoredWorker(t, root, "worker", sessionOf("manager"), linksource.Keyed, "manager")
			p := filepath.Join(root, ".niwa", "sessions")
			if dir == "lineage" {
				p = workspace.LineageDir(root)
			}
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o700) })
			if _, err := ReadLinks(root); err == nil {
				t.Error("want an error")
			}
		})
	}
}
