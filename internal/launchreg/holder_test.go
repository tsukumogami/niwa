package launchreg

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	holderSession  = "11111111-1111-4111-8111-111111111111"
	holderDispatch = "00000000-0000-4000-8000-000000000001"
)

func aHolder(root string) HolderRecord {
	return HolderRecord{
		Program: "a.program", CopyID: "copy-1", SessionID: holderSession, DispatchID: holderDispatch,
		Instance: filepath.Join(root, "ws+a"), PreparedAt: time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC),
	}
}

func holdersDir(root string) string { return filepath.Join(workspace.LaunchDir(root), HolderDirName) }

// putHolder writes text as the holder record of holderSession.
func putHolder(t *testing.T, root, text string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(holdersDir(root), holderSession+".json")
	if err := workspace.PrepareStoreDirs(root, HolderDirName); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// The record goes from unfinished to held to ended, is private to its owner,
// and is made only once for a session.
func TestHolderRecord_Life(t *testing.T) {
	root := t.TempDir()
	if holders, unread, err := ListHolders(root); len(holders)+len(unread) != 0 || err != nil {
		t.Fatalf("a workspace with no record lists %v, %v, %v", holders, unread, err)
	}
	if _, err := ReadHolder(root, holderSession); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a record that isn't there: %v", err)
	}
	h := aHolder(root)
	if err := createHolder(root, h); err != nil {
		t.Fatal(err)
	}
	second := h
	second.CopyID = "copy-2"
	if err := createHolder(root, second); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a second registration of the session: %v, want one that wraps fs.ErrExist", err)
	}
	at := h.PreparedAt.Add(time.Minute)
	for _, step := range []struct {
		name   string
		change func()
		holds  bool
	}{
		{"unfinished", func() {}, false},
		{"finished", func() { h.RegisteredAt = &at }, true},
		{"ended", func() { h.ReleasedAt = &at }, false},
	} {
		step.change()
		if err := replaceHolder(root, h); err != nil {
			t.Fatal(err)
		}
		got, err := ReadHolder(root, holderSession)
		if err != nil || got.CopyID != "copy-1" || got.Instance != h.Instance || got.DispatchID != holderDispatch || !got.PreparedAt.Equal(h.PreparedAt) {
			t.Errorf("%s: read %+v, %v", step.name, got, err)
		}
		if got.Holds() != step.holds {
			t.Errorf("%s: it holds: %v", step.name, got.Holds())
		}
	}
	defer func() {
		for range 2 {
			if err := RemoveHolder(root, holderSession); err != nil {
				t.Errorf("removing the record, or one that isn't there: %v", err)
			}
		}
		if _, err := ReadHolder(root, holderSession); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("after the removal: %v", err)
		}
		if RemoveHolder(root, "../"+holderSession) == nil {
			t.Error("an id that climbs was taken")
		}
	}()
	entries, err := os.ReadDir(holdersDir(root))
	if err != nil || len(entries) != 1 {
		t.Fatalf("the folder holds %v, %v; want the record alone", entries, err)
	}
	for path, want := range map[string]os.FileMode{
		workspace.LaunchDir(root): 0o700, holdersDir(root): 0o700, filepath.Join(holdersDir(root), entries[0].Name()): 0o600,
	} {
		if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v; want mode %04o", path, info, err, want)
		}
	}
}

// Nothing is written for a record no read would take, and an id that isn't one
// never becomes part of a path.
func TestHolderRecord_RefusedBeforeAnyWrite(t *testing.T) {
	for name, change := range map[string]func(*HolderRecord){
		"a session id that climbs":    func(h *HolderRecord) { h.SessionID = "../../../" + holderSession },
		"no session id":               func(h *HolderRecord) { h.SessionID = "" },
		"an uppercase session id":     func(h *HolderRecord) { h.SessionID = strings.ToUpper("aaaaaaaa" + holderSession[8:]) },
		"a session id with a line":    func(h *HolderRecord) { h.SessionID += "\n" },
		"a dispatch id that climbs":   func(h *HolderRecord) { h.DispatchID = "../../" + holderDispatch },
		"an instance that's a name":   func(h *HolderRecord) { h.Instance = "ws+a" },
		"more than a read would take": func(h *HolderRecord) { h.Program = strings.Repeat("p", maxHolderBytes) },
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "ws")
			h := aHolder(root)
			change(&h)
			if createHolder(root, h) == nil || replaceHolder(root, h) == nil {
				t.Error("it was written")
			}
			if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the refusal made something: %v", err)
			}
		})
	}
	if _, err := ReadHolder(t.TempDir(), "../"+holderSession); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("reading an id that climbs: %v, want a refusal that isn't a missing file", err)
	}
}

// A record that is there and says nothing is never taken for one that isn't
// there: whoever asks has to count it as a hold.
func TestHolderRecord_Unread(t *testing.T) {
	good := `{"schema":"niwa.holder/v1","session_id":"` + holderSession + `","dispatch_id":"` + holderDispatch + `","instance":"/ws/a","prepared_at":"2026-10-23T12:00:00Z"}`
	for name, c := range map[string]struct {
		text string
		mode os.FileMode
	}{
		"another version":     {strings.Replace(good, "/v1", "/v2", 1), 0o600},
		"no version":          {"{}", 0o600},
		"cut short":           {good[:len(good)/2], 0o600},
		"empty":               {"", 0o600},
		"text after it":       {good + "{}", 0o600},
		"another session":     {strings.Replace(good, holderSession, "2"+holderSession[1:], 1), 0o600},
		"no dispatch":         {strings.Replace(good, holderDispatch, "", 1), 0o600},
		"no instance":         {strings.Replace(good, "/ws/a", "", 1), 0o600},
		"open to others":      {good, 0o644},
		"larger than allowed": {good + strings.Repeat(" ", maxHolderBytes), 0o600},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			putHolder(t, root, c.text, c.mode)
			holders, unread, err := ListHolders(root)
			if err != nil || len(holders) != 0 || len(unread) != 1 || unread[0].SessionID != holderSession || unread[0].Err == nil {
				t.Errorf("listed %v, %v, %v; want it unread", holders, unread, err)
			}
		})
	}
	root := t.TempDir()
	path := putHolder(t, root, good, 0o600)
	if err := os.WriteFile(filepath.Join(holdersDir(root), "notes.json"), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1.tmp", []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	holders, unread, err := ListHolders(root)
	if err != nil || len(holders) != 1 || len(unread) != 1 || unread[0].SessionID != "" || unread[0].File != "notes.json" {
		t.Errorf("listed %v, %v, %v; want the record, notes.json unread and the temporary file skipped", holders, unread, err)
	}

	// Names that can be listed say nothing when no record can be reached.
	if os.Geteuid() == 0 {
		return // root reaches every file
	}
	if err := os.Chmod(holdersDir(root), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(holdersDir(root), 0o700) })
	var folder *FolderError
	if holders, unread, err := ListHolders(root); !errors.As(err, &folder) || len(holders)+len(unread) != 0 {
		t.Errorf("listed %v, %v, %v; want the folder's error", holders, unread, err)
	}
}

// Neither a read nor a write goes through a link, at the record or at either of
// its folders.
func TestHolderRecord_LinksAreNotFollowed(t *testing.T) {
	const kept = "somebody else's"
	for _, at := range []string{"record", "folder", "store"} {
		t.Run(at, func(t *testing.T) {
			root, away := t.TempDir(), t.TempDir()
			h := aHolder(root)
			target, link := away, map[string]string{"folder": holdersDir(root), "store": workspace.LaunchDir(root)}[at]
			if at == "record" {
				target = filepath.Join(away, "file")
				link = filepath.Join(holdersDir(root), holderSession+".json")
				if err := os.WriteFile(target, []byte(kept), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadHolder(root, holderSession); err == nil || errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the read answered %v; want an error that isn't a missing file", err)
			}
			if err := createHolder(root, h); err == nil {
				t.Error("a record was made")
			}
			if at != "record" && RemoveHolder(root, holderSession) == nil {
				t.Error("a removal went through the link")
			}
			if at == "record" {
				// A rename takes the link's place and leaves what it leads to.
				if err := replaceHolder(root, h); err != nil {
					t.Fatal(err)
				}
				if text, err := os.ReadFile(target); err != nil || string(text) != kept {
					t.Errorf("the file behind the link holds %q, %v", text, err)
				}
				return
			}
			if replaceHolder(root, h) == nil {
				t.Error("a record was written")
			}
			if left, err := os.ReadDir(away); err != nil || len(left) != 0 {
				t.Errorf("behind the link there is %v, %v", left, err)
			}
		})
	}
}

// What killed writes left goes once it is old. Nothing else in the folder does.
func TestRemoveDrafts(t *testing.T) {
	root := t.TempDir()
	before := time.Now().Add(time.Hour)
	if err := RemoveDrafts(root, before); err != nil {
		t.Errorf("a workspace with no holders folder: %v", err)
	}
	record := putHolder(t, root, "{", 0o600)
	put := func(name string) string {
		path := filepath.Join(holdersDir(root), name)
		if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	draft := holderSession + ".json." + holderDispatch + ".tmp"
	goes := []string{put(draft), put(draft + ".123.tmp"), put(holderSession + ".json.456.tmp")}

	young := put("22222222-2222-4222-8222-222222222222.json." + holderDispatch + ".tmp")
	if err := os.Chtimes(young, before.Add(time.Minute), before.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	stays := []string{
		record, young, put(holderSession + ".json.tmp"), put(holderSession + ".json.12x.tmp"),
		put(holderSession + ".json.456.tmp.bak"), put("notes.json.456.tmp"), put("x" + draft),
		put(strings.Repeat("a", 36) + ".json.456.tmp"),
		put(holderSession + ".json." + strings.Repeat("a", 36) + ".tmp"),
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(holdersDir(root), holderSession+".json.789.tmp")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	stays = append(stays, target, link)

	if err := RemoveDrafts(root, before); err != nil {
		t.Fatal(err)
	}
	for _, path := range goes {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the draft %s stayed: %v", filepath.Base(path), err)
		}
	}
	for _, path := range stays {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s went: %v", filepath.Base(path), err)
		}
	}
}

// Of many registrations of one session at once one goes on, and a read beside a
// write finds a whole record every time.
func TestHolderRecord_AtOnce(t *testing.T) {
	root := t.TempDir()
	var wg sync.WaitGroup
	made := make(chan string, 8)
	for i := range 8 {
		wg.Go(func() {
			h := aHolder(root)
			h.DispatchID = holderDispatch[:len(holderDispatch)-1] + string(rune('1'+i))
			switch err := createHolder(root, h); {
			case err == nil:
				made <- h.DispatchID
			case !errors.Is(err, fs.ErrExist):
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(made)
	var winners []string
	for id := range made {
		winners = append(winners, id)
	}
	h, err := ReadHolder(root, holderSession)
	if err != nil || len(winners) != 1 || h.DispatchID != winners[0] {
		t.Fatalf("%v went on and the record is %+v, %v", winners, h, err)
	}

	done := make(chan struct{})
	wg.Go(func() {
		defer close(done)
		for i := range 200 {
			h.Program = strings.Repeat("p", 1+i*50)
			if err := replaceHolder(root, h); err != nil {
				t.Error(err)
			}
		}
	})
	for reading := true; reading; {
		select {
		case <-done:
			reading = false
		default:
		}
		if _, err := ReadHolder(root, holderSession); err != nil {
			t.Fatalf("a read beside a write: %v", err)
		}
	}
	wg.Wait()
}
