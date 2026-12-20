package removal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/diskspace"
	"golang.org/x/sys/unix"
)

func sumOf(body string) string {
	h := sha256.Sum256([]byte(body))
	return hex.EncodeToString(h[:])
}

// testKeptSet is a kept set under a temporary home.
func testKeptSet(t *testing.T) KeptSet {
	t.Helper()
	home := t.TempDir()
	return KeptSet{
		Dir:      filepath.Join(home, ".niwa", "w-test", "kept-files"),
		LockPath: filepath.Join(home, ".niwa", "locks", "k-test.lock"),
		MaxBytes: 1 << 30,
		Holder:   "test",
		LogPath:  filepath.Join(home, ".niwa", "w-test", "kept-files.log"),
	}
}

// keptInstance is an instance directory holding the given files.
func keptInstance(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(dir, "ws-1")
	for p, body := range files {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(p)), body)
	}
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	return inst
}

func readEntry(t *testing.T, dir string) KeptEntryRecord {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, keptEntryName))
	if err != nil {
		t.Fatal(err)
	}
	var rec KeptEntryRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func storeFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// The open takes only a regular file the user owns, on the base's device,
// with one link, reached through real directories; every other thing at a
// named path is refused, named for what it is, and a missing one is told
// apart.
func TestOpenNamedRefusals(t *testing.T) {
	inst := keptInstance(t, map[string]string{"ok.txt": "ok\n", "dir/inner.txt": "in\n", "linked.txt": "l\n"})
	outside := filepath.Join(t.TempDir(), "elsewhere")
	writeFile(t, filepath.Join(outside, "inner.txt"), "out\n")
	if err := os.Symlink(filepath.Join(outside, "inner.txt"), filepath.Join(inst, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(inst, "linkdir")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(inst, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(inst, "linked.txt"), filepath.Join(inst, "second.txt")); err != nil {
		t.Fatal(err)
	}
	base := Base{Instance: inst}

	n, err := openNamed(base, "ok.txt")
	if err != nil {
		t.Fatalf("a plain file was refused: %v", err)
	}
	if sum, _, err := n.hash(); err != nil || sum != sumOf("ok\n") {
		t.Fatalf("hash %s %v", sum, err)
	}
	n.close()

	for p, want := range map[string]string{
		"link.txt":          "it is a symlink",
		"linkdir/inner.txt": "linkdir is a symlink",
		"dir":               "it is a directory",
		"fifo":              "it is a FIFO",
		"linked.txt":        "2 hard links",
		"ok.txt/x":          "not a directory",
		"../ok.txt":         `".."`,
		"job:x":             "no job directory",
	} {
		_, err := openNamed(base, p)
		var r *namedRefusal
		if !errors.As(err, &r) || !strings.Contains(r.what, want) {
			t.Errorf("%s: %v, want a refusal saying %q", p, err, want)
		}
	}
	if _, err := openNamed(base, "gone/x.txt"); !errors.Is(err, errNamedMissing) {
		t.Errorf("a missing path: %v, want missing", err)
	}

	// A device is refused from its type, before it is opened.
	restore := namedTypeStat
	namedTypeStat = func(dirfd int, name string, st *unix.Stat_t) error {
		err := restore(dirfd, name, st)
		if name == "ok.txt" {
			st.Mode = unix.S_IFCHR | 0o600
		}
		return err
	}
	_, err = openNamed(base, "ok.txt")
	namedTypeStat = restore
	if err == nil || !strings.Contains(err.Error(), "it is a device") {
		t.Errorf("a device: %v", err)
	}

	// Another user's file.
	uid := currentUID
	currentUID = func() int { return os.Getuid() + 1 }
	_, err = openNamed(base, "ok.txt")
	currentUID = uid
	if err == nil || !strings.Contains(err.Error(), "another user's") {
		t.Errorf("another user's file: %v", err)
	}

	// A file on another device than the base.
	dev := statDevice
	statDevice = func(st *unix.Stat_t) uint64 {
		if st.Mode&unix.S_IFMT == unix.S_IFREG {
			return uint64(st.Dev) + 1
		}
		return uint64(st.Dev)
	}
	_, err = openNamed(base, "ok.txt")
	statDevice = dev
	if err == nil || !strings.Contains(err.Error(), "another device") {
		t.Errorf("another device: %v", err)
	}
}

// A named file whose hash matches its record no longer keeps the unit: it
// is classed kept, not unique, in the clone, outside the repositories and in
// the job directory. A changed, missing or unhashed one keeps it, named.
func TestNamedFilesCheck(t *testing.T) {
	f := newFixture(t)
	jobDir := filepath.Join(filepath.Dir(f.instance), "jobs", "s1")
	writeFile(t, filepath.Join(jobDir, "notes.md"), "notes\n")
	writeFile(t, filepath.Join(f.clone, "untracked.txt"), "u\n")
	writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
	files := []any{
		map[string]any{"path": "tools/app/untracked.txt", "sha256": sumOf("u\n"), "bytes": 2},
		map[string]any{"path": "bench/results.csv", "sha256": strings.ToUpper(sumOf("a,b\n")), "bytes": 4},
		map[string]any{"path": "job:notes.md", "sha256": sumOf("notes\n"), "bytes": 6},
	}
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{"protects": []string{ProtectsFiles}, "files": files}))
	u := f.unit()
	u.JobDir = jobDir
	p := f.policy(t)
	p.JobScratchUnique = true
	v := Evaluate(context.Background(), u, p)
	if v.Kind != Reap {
		t.Fatalf("verdict %s, checks %+v; want reap", v.Kind, v.Checks)
	}
	classOf := map[string]Class{}
	for _, pc := range v.Paths {
		classOf[pc.Path] = pc.Class
	}
	for _, path := range []string{"tools/app/untracked.txt", "bench/results.csv", "job:notes.md"} {
		if classOf[path] != ClassKept {
			t.Errorf("%s classed %q, want kept", path, classOf[path])
		}
	}

	for name, tc := range map[string]struct {
		change func()
		want   string
	}{
		"changed": {func() { writeFile(t, filepath.Join(f.clone, "untracked.txt"), "v\n") }, "changed since it was recorded"},
		"missing": {func() { os.Remove(filepath.Join(f.clone, "untracked.txt")) }, "missing"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.change()
			defer writeFile(t, filepath.Join(f.clone, "untracked.txt"), "u\n")
			v := Evaluate(context.Background(), u, p)
			if v.Kind == Reap {
				t.Fatal("reaped")
			}
			cs := checksNamed(v, CheckNamedFiles)
			if len(cs) != 1 || !strings.Contains(cs[0].Evidence, tc.want) || cs[0].Paths[0] != "tools/app/untracked.txt" {
				t.Fatalf("named-files keeps %+v, want one saying %q", cs, tc.want)
			}
		})
	}

	// A workspace unique pattern still keeps a named file whose hash
	// matches: either reading that keeps the unit wins, in the clone,
	// outside the repositories and in the job directory alike.
	pu := p
	pu.Unique = []string{"untracked.txt", "bench/results.csv", "notes.md"}
	v = Evaluate(context.Background(), u, pu)
	if v.Kind != Keep {
		t.Fatalf("named and unique: verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	wantClass(t, v, "tools/app/untracked.txt", ClassUnique, "")
	wantClass(t, v, "bench/results.csv", ClassUnique, "")
	wantClass(t, v, "job:notes.md", ClassUnique, "")

	files[0] = map[string]any{"path": "tools/app/untracked.txt", "bytes": 2}
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{"files": files}))
	v = Evaluate(context.Background(), u, p)
	if cs := checksNamed(v, CheckNamedFiles); v.Kind == Reap || len(cs) != 1 || !strings.Contains(cs[0].Evidence, "no sha256") {
		t.Fatalf("a file with no hash: %s %+v", v.Kind, cs)
	}
}

// A move within one filesystem renames each file into the entry, keeps its
// permission bits less setuid, setgid and sticky, and writes entry.json and
// the rewritten keep record 0600 in 0700 directories.
// After the move, a moved path that is gone is what the tombstone re-check
// expects. Anything found at it again, a file or a link, counts as back.
func TestMovedPathsBack(t *testing.T) {
	inst := keptInstance(t, map[string]string{"bench/results.csv": "a,b\n"})
	job := keptInstance(t, map[string]string{"notes.md": "n\n"})
	base := Base{Instance: inst, JobDir: job}
	files := []string{"bench/results.csv", "job:notes.md", "gone/dir/x.txt"}

	if back := MovedPathsBack(base, files); len(back) != 2 || back[0] != "bench/results.csv" || back[1] != "job:notes.md" {
		t.Fatalf("before the move: back %v, want the two files still there", back)
	}
	if err := os.Remove(filepath.Join(inst, "bench", "results.csv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(job, "notes.md")); err != nil {
		t.Fatal(err)
	}
	if back := MovedPathsBack(base, files); len(back) != 0 {
		t.Fatalf("after the move: back %v, want none", back)
	}

	// Something put back at a moved path: a new file, then a link.
	writeFile(t, filepath.Join(inst, "bench", "results.csv"), "new\n")
	if back := MovedPathsBack(base, files); len(back) != 1 || back[0] != "bench/results.csv" {
		t.Fatalf("a file put back: back %v", back)
	}
	if err := os.Remove(filepath.Join(inst, "bench", "results.csv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(job, "notes.md")); err != nil {
		t.Fatal(err)
	}
	if back := MovedPathsBack(base, files); len(back) != 1 || back[0] != "job:notes.md" {
		t.Fatalf("a link put back: back %v", back)
	}
}

// recordKeep writes a keep record naming files into inst and returns it as
// niwa reads it.
func recordKeep(t *testing.T, inst string, files ...KeepFile) *KeepRecord {
	t.Helper()
	writeKeep(t, inst, keepAt(time.Now(), map[string]any{"instance": filepath.Base(inst), "files": files}))
	k := ReadKeep(Base{Instance: inst})
	if k.Err != nil {
		t.Fatal(k.Err)
	}
	return k.Record
}

// A record rewritten or deleted since the files were judged moves nothing.
func TestKeptMoveRefusesAChangedRecord(t *testing.T) {
	inst := keptInstance(t, map[string]string{"a.txt": "a\n"})
	a := KeepFile{Path: "a.txt", SHA256: sumOf("a\n"), Bytes: 2}
	rec := recordKeep(t, inst, a)
	k := testKeptSet(t)
	refused := func(when string) {
		t.Helper()
		_, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1",
			Keep: rec, Files: rec.Files, Now: time.Now(), Window: time.Hour})
		var r *KeptRefusal
		if !errors.As(err, &r) || r.Evidence != "changed during the pass: .niwa/keep.json" {
			t.Errorf("%s: %v, want a refusal naming the record", when, err)
		}
		if _, err := os.Lstat(filepath.Join(inst, "a.txt")); err != nil {
			t.Errorf("%s: the move took the file: %v", when, err)
		}
	}
	recordKeep(t, inst, a, KeepFile{Path: "b.txt", SHA256: sumOf("b\n"), Bytes: 2})
	refused("rewritten")
	if err := os.Remove(filepath.Join(inst, KeepRecordPath)); err != nil {
		t.Fatal(err)
	}
	refused("deleted")
}

func TestKeptMoveSameVolume(t *testing.T) {
	inst := keptInstance(t, map[string]string{"bench/results.csv": "a,b\n"})
	job := keptInstance(t, map[string]string{"notes.md": "n\n"})
	src := filepath.Join(inst, "bench", "results.csv")
	if err := os.Chmod(src, 0o4754); err != nil {
		t.Fatal(err)
	}
	k := testKeptSet(t)
	rec := recordKeep(t, inst,
		KeepFile{Path: "bench/results.csv", SHA256: sumOf("a,b\n"), Bytes: 4},
		KeepFile{Path: "job:notes.md", SHA256: sumOf("n\n"), Bytes: 2})
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	created := now.Add(-48 * time.Hour)
	dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst, JobDir: job}, Instance: "ws-1", Created: created,
		Keep: rec, Files: rec.Files, Now: now, Window: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(k.Dir, "ws-1", "20261201T100000Z"); dir != want {
		t.Fatalf("entry %s, want %s", dir, want)
	}
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("the source is still there: %v", err)
	}
	moved := filepath.Join(dir, "files", "bench", "results.csv")
	b, err := os.ReadFile(moved)
	if err != nil || string(b) != "a,b\n" {
		t.Fatalf("moved file %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "files", "job:", "notes.md")); err != nil || string(b) != "n\n" {
		t.Fatalf("moved job file %q %v", b, err)
	}
	if info, _ := os.Stat(moved); info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || info.Mode().Perm() != 0o754 {
		t.Fatalf("moved file mode %s, want 0754 with no setuid", info.Mode())
	}
	for _, d := range []string{filepath.Join(k.Dir, "ws-1"), dir, filepath.Join(dir, "files"), filepath.Join(dir, "files", "bench")} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("%s mode %v %v, want 0700", d, info.Mode(), err)
		}
	}
	for _, name := range []string{keptEntryName, keepName} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v, want 0600", name, info, err)
		}
	}
	e := readEntry(t, dir)
	if e.Schema != KeptEntrySchema || e.Instance != "ws-1" || !e.Moved.Equal(now) || !e.Created.Equal(created) ||
		!e.Due.Equal(now.Add(7*24*time.Hour)) || e.FirstShownDue != "" || len(e.Files) != 2 ||
		e.Files[0] != (KeptEntryFile{Path: "bench/results.csv", SHA256: sumOf("a,b\n"), Bytes: 4}) {
		t.Fatalf("entry.json %+v", e)
	}
	var kr KeepRecord
	b, _ = os.ReadFile(filepath.Join(dir, keepName))
	if err := json.Unmarshal(b, &kr); err != nil || kr.Files[0].Path != "files/bench/results.csv" || kr.Files[1].Path != "files/job:/notes.md" {
		t.Fatalf("rewritten keep record %+v %v", kr.Files, err)
	}
}

// Across volumes the file is copied from its descriptor, the copy's hash
// checked, and the source deleted last; a failed write keeps the source in
// place and leaves no file in the kept set.
func TestKeptMoveAcrossVolumes(t *testing.T) {
	keptForceCopy = true
	defer func() { keptForceCopy = false }()
	files := []KeepFile{{Path: "out/report.txt", SHA256: sumOf("report\n"), Bytes: 7}}

	inst := keptInstance(t, map[string]string{"out/report.txt": "report\n"})
	k := testKeptSet(t)
	dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1", Files: files, Now: time.Now(), Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "files", "out", "report.txt")); err != nil || string(b) != "report\n" {
		t.Fatalf("copy %q %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(inst, "out", "report.txt")); !os.IsNotExist(err) {
		t.Fatalf("the source is still there after the copy: %v", err)
	}

	inst = keptInstance(t, map[string]string{"out/report.txt": "report\n"})
	k = testKeptSet(t)
	keptCopyWriter = func(w io.Writer) io.Writer { return failingWriter{} }
	defer func() { keptCopyWriter = func(w io.Writer) io.Writer { return w } }()
	_, err = k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1", Files: files, Now: time.Now(), Window: time.Hour})
	var r *KeptRefusal
	if !errors.As(err, &r) || !r.CouldNotCheck {
		t.Fatalf("a failed write: %v, want a could-not-check refusal", err)
	}
	if b, err := os.ReadFile(filepath.Join(inst, "out", "report.txt")); err != nil || string(b) != "report\n" {
		t.Fatalf("the source after a failed write: %q %v", b, err)
	}
	if got := storeFiles(t, k.Dir); len(got) != 0 {
		t.Fatalf("the kept set holds %v after a failed write", got)
	}

	// A copy whose bytes don't match the recorded hash isn't kept.
	keptCopyWriter = func(w io.Writer) io.Writer { return flipWriter{w} }
	_, err = k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1", Files: files, Now: time.Now(), Window: time.Hour})
	if !errors.As(err, &r) || !strings.Contains(r.Evidence, "doesn't match its SHA-256") {
		t.Fatalf("a bad copy: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(inst, "out", "report.txt")); err != nil || string(b) != "report\n" {
		t.Fatalf("the source after a bad copy: %q %v", b, err)
	}
	if got := storeFiles(t, k.Dir); len(got) != 0 {
		t.Fatalf("the kept set holds %v after a bad copy", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

type flipWriter struct{ w io.Writer }

func (f flipWriter) Write(b []byte) (int, error) {
	c := append([]byte(nil), b...)
	if len(c) > 0 {
		c[0] ^= 0xff
	}
	return f.w.Write(c)
}

// A move refuses as a whole: one file that can't be taken moves none of
// them, and every source stays.
func TestKeptMoveRefusesAsAWhole(t *testing.T) {
	inst := keptInstance(t, map[string]string{"a.txt": "a\n", "b.txt": "changed\n"})
	k := testKeptSet(t)
	files := []KeepFile{{Path: "a.txt", SHA256: sumOf("a\n")}, {Path: "b.txt", SHA256: sumOf("b\n")}}
	_, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1", Files: files, Now: time.Now(), Window: time.Hour})
	var r *KeptRefusal
	if !errors.As(err, &r) || r.CouldNotCheck || !strings.Contains(r.Evidence, "changed since it was recorded: b.txt") {
		t.Fatalf("refusal %v", err)
	}
	for _, p := range []string{"a.txt", "b.txt"} {
		if _, err := os.Lstat(filepath.Join(inst, p)); err != nil {
			t.Fatalf("%s left the instance: %v", p, err)
		}
	}
	if got := storeFiles(t, k.Dir); len(got) != 0 {
		t.Fatalf("the kept set holds %v", got)
	}
}

// A move takes none of niwa's own files or Claude Code's, whichever record
// names one, and moves nothing beside it: a removal that stops later still
// finds them where they were.
func TestKeptMoveRefusesOwnFiles(t *testing.T) {
	for _, own := range []string{".niwa/instance.json", ".NIWA/instance.json", "job:state.json", "tools/app/.git/config"} {
		for _, by := range []string{"keep", "discard"} {
			t.Run(own+" in the "+by+" record", func(t *testing.T) {
				inst := keptInstance(t, map[string]string{"a.txt": "a\n"})
				job := keptInstance(t, nil)
				at := filepath.Join(inst, own)
				if rel, ok := strings.CutPrefix(own, jobPrefix); ok {
					at = filepath.Join(job, rel)
				}
				writeFile(t, at, "own\n")
				k := testKeptSet(t)
				m := KeptMove{Base: Base{Instance: inst, JobDir: job}, Instance: "ws-1", Created: time.Now().Add(-time.Hour), Now: time.Now(), Window: time.Hour}
				if by == "keep" {
					m.Files = []KeepFile{{Path: "a.txt", SHA256: sumOf("a\n")}, {Path: own, SHA256: sumOf("own\n")}}
				} else {
					m.Discarded = []string{"a.txt", own}
				}
				refused := func() {
					t.Helper()
					_, err := k.Move(context.Background(), m)
					var r *KeptRefusal
					if !errors.As(err, &r) || r.CouldNotCheck || !strings.Contains(r.Evidence, by+" record names") || !strings.Contains(r.Evidence, own) {
						t.Fatalf("refusal %v, want one naming the %s record and %s", err, by, own)
					}
				}
				refused()
				for _, p := range []string{at, filepath.Join(inst, "a.txt")} {
					if _, err := os.Lstat(p); err != nil {
						t.Errorf("the move took %s: %v", p, err)
					}
				}
				if got := storeFiles(t, k.Dir); len(got) != 0 {
					t.Errorf("the kept set holds %v", got)
				}
				// Gone already, as an earlier niwa's move left it.
				if err := os.Remove(at); err != nil {
					t.Fatal(err)
				}
				refused()
				// And with a link there, which nothing could resolve.
				if err := os.Symlink("elsewhere", at); err != nil {
					t.Fatal(err)
				}
				refused()
			})
		}
	}
}

// A move that fits the size limit goes ahead; one that would pass it moves
// nothing, keeps the source in place and names the size and the limit. The
// store's size is counted from disk, with links skipped.
func TestKeptMoveSizeLimit(t *testing.T) {
	k := testKeptSet(t)
	k.MaxBytes = 20
	first := keptInstance(t, map[string]string{"a.txt": "0123456789"})
	if _, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: first}, Instance: "ws-1",
		Files: []KeepFile{{Path: "a.txt", SHA256: sumOf("0123456789")}}, Now: time.Now(), Window: time.Hour}); err != nil {
		t.Fatalf("a move that fits: %v", err)
	}
	size, err := k.Size()
	if err != nil {
		t.Fatal(err)
	}
	// entry.json counts toward the store's size too, so the store is past
	// ten bytes already.
	if size <= 10 {
		t.Fatalf("size %d", size)
	}
	// A link in the store, to a large tree, isn't counted or listed.
	big := t.TempDir()
	writeFile(t, filepath.Join(big, "x"), strings.Repeat("x", 4096))
	if err := os.Symlink(big, filepath.Join(k.Dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(big, filepath.Join(k.Dir, "ws-1", "20990101T000000Z")); err != nil {
		t.Fatal(err)
	}
	if again, _ := k.Size(); again != size {
		t.Fatalf("size with links %d, want %d", again, size)
	}
	if entries, _ := k.List(time.Now()); len(entries) != 1 {
		t.Fatalf("listing %+v, want the one real entry", entries)
	}

	k.MaxBytes = size + 5
	second := keptInstance(t, map[string]string{"b.txt": "0123456789"})
	_, err = k.Move(context.Background(), KeptMove{Base: Base{Instance: second}, Instance: "ws-2",
		Files: []KeepFile{{Path: "b.txt", SHA256: sumOf("0123456789")}}, Now: time.Now(), Window: time.Hour})
	var r *KeptRefusal
	if !errors.As(err, &r) || !strings.Contains(r.Evidence, FormatBytes(size)+" of its "+FormatBytes(size+5)+" limit") ||
		!strings.Contains(r.Evidence, "kept_set_max_gib") || !strings.Contains(r.Evidence, "clear entries that are due") {
		t.Fatalf("a move past the limit: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(second, "b.txt")); err != nil {
		t.Fatalf("the source left: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(k.Dir, "ws-2")); !os.IsNotExist(err) {
		t.Fatalf("an entry was made for the refused move: %v", err)
	}
	s, _ := k.Summary(time.Now())
	if s.Entries != 1 || s.AtLimit() {
		t.Fatalf("summary %+v", s)
	}
	k.MaxBytes = size
	if s, _ := k.Summary(time.Now()); !s.AtLimit() || !strings.Contains(s.LimitWarning(), FormatBytes(size)) {
		t.Fatalf("summary at the limit %+v %q", s, s.LimitWarning())
	}
}

// Whatever the size limit allows, a move that would leave the kept set's
// volume under the free-disk floor moves nothing and keeps the source, named
// with the floor; one that leaves it above goes ahead. A free-disk reading
// that fails refuses the move, and no floor reads nothing.
func TestKeptMoveDiskFloor(t *testing.T) {
	prev := diskspace.Free
	t.Cleanup(func() { diskspace.Free = prev })
	const floor = 15 << 30
	for _, tc := range []struct {
		name   string
		floor  int64
		free   uint64
		err    error
		refuse string
	}{
		{name: "above the floor", floor: floor, free: floor + 1<<20},
		{name: "the move would pass the floor", floor: floor, free: floor + 5, refuse: "free-disk floor (launch admission's, built-in default)"},
		{name: "already under the floor", floor: floor, free: 1 << 30, refuse: "free-disk floor"},
		{name: "reading failed", floor: floor, err: errors.New("statfs failed"), refuse: "free disk on the kept set's volume couldn't be read"},
		{name: "no floor", err: errors.New("never read")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diskspace.Free = func(string) (uint64, error) { return tc.free, tc.err }
			k := testKeptSet(t)
			k.FloorBytes, k.FloorFrom = tc.floor, "built-in default"
			inst := keptInstance(t, map[string]string{"a.txt": "0123456789"})
			dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1",
				Files: []KeepFile{{Path: "a.txt", SHA256: sumOf("0123456789")}}, Now: time.Now(), Window: time.Hour})
			if tc.refuse == "" {
				if err != nil || dir == "" {
					t.Fatalf("move %q %v; want it to go ahead", dir, err)
				}
				return
			}
			var r *KeptRefusal
			if !errors.As(err, &r) || !strings.Contains(r.Evidence, tc.refuse) || !strings.Contains(r.Evidence, "nothing was moved") {
				t.Fatalf("move %q %v; want it refused with %q", dir, err, tc.refuse)
			}
			if _, err := os.Lstat(filepath.Join(inst, "a.txt")); err != nil {
				t.Fatalf("the source left: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(k.Dir, "ws-1")); !os.IsNotExist(err) {
				t.Fatalf("an entry was made for the refused move: %v", err)
			}
		})
	}
}

// A review day past the ceiling is capped at the move plus 365 days, and the
// entry records both dates; one inside it is recorded as the due date alone.
func TestKeptMoveReviewCeiling(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		review time.Time
		due    time.Time
		capped bool
	}{
		{"inside", now.Add(180 * 24 * time.Hour), now.Add(180 * 24 * time.Hour), false},
		{"past", time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), now.Add(KeptReviewCeiling), true},
		{"none", time.Time{}, now.Add(7 * 24 * time.Hour), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := keptInstance(t, map[string]string{"r.txt": "r\n"})
			k := testKeptSet(t)
			dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1",
				Files: []KeepFile{{Path: "r.txt", SHA256: sumOf("r\n")}}, Review: tc.review, Now: now, Window: 7 * 24 * time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			rec := readEntry(t, dir)
			if !rec.Due.Equal(tc.due) {
				t.Fatalf("due %s, want %s", rec.Due, tc.due)
			}
			if tc.capped != !rec.Review.IsZero() || (tc.capped && !rec.Review.Equal(tc.review)) {
				t.Fatalf("review %s, capped %v", rec.Review, tc.capped)
			}
			entries, err := k.List(now)
			if err != nil || len(entries) != 1 {
				t.Fatalf("list %+v %v", entries, err)
			}
			if got := !entries[0].Files.ReviewCapped.IsZero(); got != tc.capped {
				t.Fatalf("listed capped %v, want %v", got, tc.capped)
			}
		})
	}
}

// files/ is due on the review day when the record gives one, else after the
// restore window; discarded/ always after the window.
func TestKeptDueDates(t *testing.T) {
	moved := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	review := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	w := 30 * 24 * time.Hour
	// A review day inside the ceiling is the due date, even one past the
	// restore window.
	if got, capped := FilesDue(moved, review, w); !got.Equal(review) || capped {
		t.Fatalf("with a review day %s %v", got, capped)
	}
	late := moved.Add(200 * 24 * time.Hour)
	if got, capped := FilesDue(moved, late, w); !got.Equal(late) || capped {
		t.Fatalf("with a review day past the window %s %v", got, capped)
	}
	// One past the ceiling is capped at the move plus 365 days.
	far := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	if got, capped := FilesDue(moved, far, w); !got.Equal(moved.Add(KeptReviewCeiling)) || !capped {
		t.Fatalf("with a review day past the ceiling %s %v", got, capped)
	}
	// None: the restore window.
	if got, capped := FilesDue(moved, time.Time{}, w); !got.Equal(moved.Add(w)) || capped {
		t.Fatalf("without one %s %v", got, capped)
	}
	if got := DiscardedDue(moved, w); !got.Equal(moved.Add(w)) {
		t.Fatalf("discarded %s", got)
	}
}

// The restore window is cleanupPeriodDays, 30 days when unset or unusable,
// and an override wins.
func TestRestoreWindow(t *testing.T) {
	dir := t.TempDir()
	if got := RestoreWindow(dir, 0); got != DefaultRestoreWindow {
		t.Fatalf("no settings: %s", got)
	}
	writeFile(t, filepath.Join(dir, "settings.json"), `{"cleanupPeriodDays": 7, "other": true}`)
	if got := RestoreWindow(dir, 0); got != 7*24*time.Hour {
		t.Fatalf("7 days: %s", got)
	}
	if got := RestoreWindow(dir, time.Hour); got != time.Hour {
		t.Fatalf("override: %s", got)
	}
	for _, body := range []string{`{"cleanupPeriodDays": 0}`, `{"cleanupPeriodDays": -3}`, `{"cleanupPeriodDays": "x"}`, `not json`} {
		writeFile(t, filepath.Join(dir, "settings.json"), body)
		if got := RestoreWindow(dir, 0); got != DefaultRestoreWindow {
			t.Fatalf("%s: %s", body, got)
		}
	}
}

// files/ and discarded/ expire apart, each a day after it was first shown
// due: files/ (due first) goes, discarded/ stays until a day after it was
// first shown due, and the entry directory goes last.
func TestKeptExpiryDayNotice(t *testing.T) {
	inst := keptInstance(t, map[string]string{"kept.txt": "k\n", "released.log": "r\n"})
	k := testKeptSet(t)
	moved := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	review := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1",
		Files: []KeepFile{{Path: "kept.txt", SHA256: sumOf("k\n")}}, Review: review,
		Discarded: []string{"released.log"}, Now: moved, Window: 5 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	rec := readEntry(t, dir)
	if !rec.Due.Equal(review) || !rec.DiscardedDue.Equal(moved.Add(5*24*time.Hour)) || rec.Discarded[0].SHA256 != sumOf("r\n") {
		t.Fatalf("entry %+v", rec)
	}
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	expire := func(at time.Time) {
		t.Helper()
		if res, err := k.Expire(context.Background(), at); err != nil || len(res.Problems) > 0 {
			t.Fatalf("expire at %s: %+v %v", at, res, err)
		}
	}

	expire(review.Add(-time.Hour))
	if rec := readEntry(t, dir); rec.FirstShownDue != "" {
		t.Fatalf("shown due before its date: %+v", rec)
	}
	if s, _ := k.Summary(review.Add(-time.Hour)); s.Due != 0 || s.Entries != 1 {
		t.Fatalf("summary before the due date %+v", s)
	}

	shown := review.Add(time.Hour)
	expire(shown)
	if rec := readEntry(t, dir); rec.FirstShownDue != shown.Format(time.RFC3339) || rec.DiscardedFirstShownDue != "" {
		t.Fatalf("after the first due pass %+v", rec)
	}
	if s, _ := k.Summary(shown); s.Due != 1 {
		t.Fatalf("summary when due %+v", s)
	}
	expire(shown.Add(20 * time.Hour))
	if !exists(filepath.Join(dir, "files", "kept.txt")) {
		t.Fatal("files/ went the same day it was first shown due")
	}
	expire(shown.Add(24 * time.Hour))
	if exists(filepath.Join(dir, "files")) || !exists(filepath.Join(dir, "discarded", "released.log")) {
		t.Fatal("after a day's notice files/ should be gone and discarded/ still there")
	}

	dShown := rec.DiscardedDue.Add(time.Minute)
	expire(dShown)
	if rec := readEntry(t, dir); rec.DiscardedFirstShownDue != dShown.Format(time.RFC3339) {
		t.Fatalf("discarded not shown due %+v", rec)
	}
	expire(dShown.Add(23 * time.Hour))
	if !exists(filepath.Join(dir, "discarded", "released.log")) {
		t.Fatal("discarded/ went before its day's notice")
	}
	expire(dShown.Add(24 * time.Hour))
	if exists(dir) || exists(filepath.Join(k.Dir, "ws-1")) {
		t.Fatal("the entry and the instance's directory should be gone once both parts are")
	}
	if !exists(k.Dir) {
		t.Fatal("the store itself went")
	}
}

// The expiry finds entries only by listing directories: a link among the
// instances or the entries is left alone, and so is what it points to.
func TestKeptExpirySkipsLinks(t *testing.T) {
	k := testKeptSet(t)
	if err := os.MkdirAll(filepath.Join(k.Dir, "ws-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	writeFile(t, filepath.Join(target, "files", "x"), "x")
	if err := os.Symlink(target, filepath.Join(k.Dir, "ws-1", "20000101T000000Z")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(k.Dir, "ws-2")); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Expire(context.Background(), time.Now().Add(1000*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "files", "x")); err != nil {
		t.Fatalf("a link's target was touched: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(k.Dir, "ws-1", "20000101T000000Z")); err != nil {
		t.Fatalf("the link was removed: %v", err)
	}
}

// keptDueEntry moves one file into k, due at moved plus a day, and returns
// the entry's directory and its due date.
func keptDueEntry(t *testing.T, k KeptSet, moved time.Time) (string, time.Time) {
	t.Helper()
	inst := keptInstance(t, map[string]string{"kept.txt": "k\n"})
	dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1",
		Files: []KeepFile{{Path: "kept.txt", SHA256: sumOf("k\n")}}, Now: moved, Window: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return dir, moved.Add(24 * time.Hour)
}

func readRemovals(t *testing.T, path string) []KeptRemoval {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []KeptRemoval
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var r KeptRemoval
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatalf("log line %q: %v", l, err)
		}
		out = append(out, r)
	}
	return out
}

// A pass removes a part only past its due date and a day after it was first
// shown due, and records the removal.
func TestKeptExpiryRecordsEachRemoval(t *testing.T) {
	k := testKeptSet(t)
	moved := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dir, due := keptDueEntry(t, k, moved)
	shown := due.Add(time.Minute)
	if res, err := k.Expire(context.Background(), shown); err != nil || res.Shown != 1 || len(res.Removed) != 0 {
		t.Fatalf("first due pass %+v %v", res, err)
	}
	if got := readRemovals(t, k.LogPath); len(got) != 0 {
		t.Fatalf("a removal was logged before any: %+v", got)
	}
	at := shown.Add(24 * time.Hour)
	res, err := k.Expire(context.Background(), at)
	if err != nil || len(res.Removed) != 1 || res.Entries != 1 {
		t.Fatalf("pass after the notice %+v %v", res, err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("the entry is still there: %v", err)
	}
	got := readRemovals(t, k.LogPath)
	want := KeptRemoval{At: at, Entry: "ws-1/" + filepath.Base(dir), Part: "files", Due: due, FirstShownDue: shown.Format(time.RFC3339), Bytes: 2, By: KeptByPass}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("removal log %+v, want %+v", got, want)
	}
}

// A due part whose file no longer matches entry.json, or is gone, stays and
// is reported, by a pass and by both clears. So does a part holding a file
// or a link entry.json doesn't list, and one entry.json lists no file for.
func TestKeptRemovalHoldsAPartThatDoesNotMatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		want  string
		spoil func(t *testing.T, dir, f string)
	}{
		{"changed", "kept.txt", func(t *testing.T, _, f string) { writeFile(t, f, "other\n") }},
		{"missing", "kept.txt", func(t *testing.T, _, f string) {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}},
		{"link", "kept.txt", func(t *testing.T, _, f string) {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/etc/hostname", f); err != nil {
				t.Fatal(err)
			}
		}},
		{"unlisted file", "holds sub/extra.txt, which entry.json doesn't list", func(t *testing.T, dir, _ string) {
			if err := os.MkdirAll(filepath.Join(dir, "files", "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, "files", "sub", "extra.txt"), "extra\n")
		}},
		{"unlisted link", "holds other, which entry.json doesn't list", func(t *testing.T, dir, _ string) {
			if err := os.Symlink("/etc/hostname", filepath.Join(dir, "files", "other")); err != nil {
				t.Fatal(err)
			}
		}},
		{"no file listed", "entry.json lists no file for files/", func(t *testing.T, dir, _ string) {
			rec := readEntry(t, dir)
			rec.Files = []KeptEntryFile{}
			b, err := json.Marshal(rec)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, keptEntryName), string(b))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := testKeptSet(t)
			moved := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			dir, due := keptDueEntry(t, k, moved)
			tc.spoil(t, dir, filepath.Join(dir, "files", "kept.txt"))
			name := "ws-1/" + filepath.Base(dir)
			runs := []func() (KeptExpiry, error){
				func() (KeptExpiry, error) { return k.Expire(context.Background(), due.Add(time.Minute)) },
				func() (KeptExpiry, error) { return k.Expire(context.Background(), due.Add(48*time.Hour)) },
				func() (KeptExpiry, error) { return k.ClearDue(context.Background(), due.Add(72*time.Hour)) },
				func() (KeptExpiry, error) {
					return k.ClearNamed(context.Background(), moved, []string{name}, confirmedAt(t, k, moved))
				},
			}
			for i, run := range runs {
				res, err := run()
				if err != nil || len(res.Removed) != 0 {
					t.Fatalf("run %d removed %+v %v", i, res, err)
				}
				if i > 0 && (len(res.Held) != 1 || !strings.Contains(res.Held[0], tc.want)) {
					t.Fatalf("run %d held %+v", i, res.Held)
				}
			}
			if _, err := os.Lstat(filepath.Join(dir, "files")); err != nil {
				t.Fatalf("files/ went: %v", err)
			}
			if got := readRemovals(t, k.LogPath); len(got) != 0 {
				t.Fatalf("logged %+v", got)
			}
		})
	}
}

// An entry whose entry.json can't be read is never removed, by a pass or a
// clear, and is reported.
func TestKeptRemovalLeavesAnUnreadableEntry(t *testing.T) {
	k := testKeptSet(t)
	moved := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dir, due := keptDueEntry(t, k, moved)
	writeFile(t, filepath.Join(dir, keptEntryName), "{not json")
	name := "ws-1/" + filepath.Base(dir)
	for i, run := range []func() (KeptExpiry, error){
		func() (KeptExpiry, error) { return k.Expire(context.Background(), due.Add(100*24*time.Hour)) },
		func() (KeptExpiry, error) { return k.ClearDue(context.Background(), due.Add(100*24*time.Hour)) },
		func() (KeptExpiry, error) {
			return k.ClearNamed(context.Background(), due, []string{name}, confirmedAt(t, k, due))
		},
	} {
		res, err := run()
		if err != nil || len(res.Removed) != 0 || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "entry.json can't be read") {
			t.Fatalf("run %d %+v %v", i, res, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "files", "kept.txt")); err != nil {
		t.Fatalf("the file went: %v", err)
	}
}

// clear --due takes a due part with no day's notice and leaves one not due;
// a named clear takes an entry whole before its due date; a name the set
// doesn't hold is listed unknown.
func TestKeptClear(t *testing.T) {
	k := testKeptSet(t)
	moved := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dir, due := keptDueEntry(t, k, moved)
	if res, err := k.ClearDue(context.Background(), due.Add(-time.Minute)); err != nil || len(res.Removed) != 0 {
		t.Fatalf("clear before due %+v %v", res, err)
	}
	res, err := k.ClearDue(context.Background(), due)
	if err != nil || len(res.Removed) != 1 || res.Removed[0].By != KeptByClear {
		t.Fatalf("clear --due %+v %v", res, err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("the entry is still there: %v", err)
	}

	later := moved.Add(time.Hour)
	dir2, _ := keptDueEntry(t, k, later)
	name := "ws-1/" + filepath.Base(dir2)
	res, err = k.ClearNamed(context.Background(), later, []string{name, "ws-1/20000101T000000Z"}, confirmedAt(t, k, later))
	if err != nil || len(res.Removed) != 1 || res.Entries != 1 || len(res.Unknown) != 1 || res.Unknown[0] != "ws-1/20000101T000000Z" {
		t.Fatalf("named clear %+v %v", res, err)
	}
	if _, err := os.Lstat(dir2); !os.IsNotExist(err) {
		t.Fatalf("the named entry is still there: %v", err)
	}
	if got := readRemovals(t, k.LogPath); len(got) != 2 || got[1].Entry != name || got[1].FirstShownDue != "" {
		t.Fatalf("removal log %+v", got)
	}
}

// The removal log is renamed to .1 once it reaches its size, so the two
// files hold at most twice it.
func TestKeptRemovalLogRotates(t *testing.T) {
	k := testKeptSet(t)
	if err := os.MkdirAll(filepath.Dir(k.LogPath), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, k.LogPath+".1", "old\n")
	writeFile(t, k.LogPath, strings.Repeat("x", KeptLogRotateSize))
	if err := k.logRemoval(KeptRemoval{Entry: "ws-1/e", Part: "files", By: KeptByPass}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(k.LogPath + ".1"); err != nil || st.Size() != KeptLogRotateSize {
		t.Fatalf("the full log wasn't moved to .1: %v %v", st, err)
	}
	if got := readRemovals(t, k.LogPath); len(got) != 1 || got[0].Entry != "ws-1/e" {
		t.Fatalf("new log %+v", got)
	}
}

// A file the keep record named in the job directory checks against its
// place under files/job:/ and goes with its entry.
func TestKeptClearChecksJobFiles(t *testing.T) {
	inst := keptInstance(t, map[string]string{"a.txt": "a\n"})
	job := keptInstance(t, map[string]string{"notes.md": "n\n"})
	k := testKeptSet(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	files := []KeepFile{{Path: "a.txt", SHA256: sumOf("a\n")}, {Path: "job:notes.md", SHA256: sumOf("n\n")}}
	dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst, JobDir: job}, Instance: "ws-1", Files: files, Now: now, Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	res, err := k.ClearNamed(context.Background(), now, []string{"ws-1/" + filepath.Base(dir)}, confirmedAt(t, k, now))
	if err != nil || len(res.Held) != 0 || len(res.Removed) != 1 || res.Removed[0].Bytes != 4 {
		t.Fatalf("clear %+v %v", res, err)
	}
}

// confirmedAt is what a person confirming every entry of k as of now would
// have confirmed.
func confirmedAt(t *testing.T, k KeptSet, now time.Time) map[string]string {
	t.Helper()
	entries, err := k.List(now)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		out[e.Instance+"/"+e.Name] = e.Confirmation()
	}
	return out
}

// A named clear re-checks under the lock that each entry not yet due is the
// one a person confirmed: one never confirmed, or one whose entry.json
// changed since, refuses the clear and removes nothing. A due entry needs no
// confirmation.
func TestKeptClearNamedNeedsTheConfirmedEntry(t *testing.T) {
	moved := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t.Run("never confirmed", func(t *testing.T) {
		k := testKeptSet(t)
		dir, _ := keptDueEntry(t, k, moved)
		name := "ws-1/" + filepath.Base(dir)
		res, err := k.ClearNamed(context.Background(), moved, []string{name}, nil)
		var u *KeptUnconfirmed
		if !errors.As(err, &u) || len(u.Entries) != 1 || u.Entries[0] != name || len(res.Removed) != 0 {
			t.Fatalf("clear %+v %v; want it refused as unconfirmed", res, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "files", "kept.txt")); err != nil {
			t.Fatalf("the file went: %v", err)
		}
	})
	t.Run("changed since confirmed", func(t *testing.T) {
		k := testKeptSet(t)
		dir, due := keptDueEntry(t, k, moved)
		name := "ws-1/" + filepath.Base(dir)
		confirmed := confirmedAt(t, k, moved)
		rec := readEntry(t, dir)
		rec.Due = due.Add(30 * 24 * time.Hour)
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, keptEntryName), string(b))
		res, err := k.ClearNamed(context.Background(), moved, []string{name}, confirmed)
		var u *KeptUnconfirmed
		if !errors.As(err, &u) || len(res.Removed) != 0 {
			t.Fatalf("clear %+v %v; want it refused as unconfirmed", res, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "files", "kept.txt")); err != nil {
			t.Fatalf("the file went: %v", err)
		}
	})
	t.Run("due needs none", func(t *testing.T) {
		k := testKeptSet(t)
		dir, due := keptDueEntry(t, k, moved)
		res, err := k.ClearNamed(context.Background(), due, []string{"ws-1/" + filepath.Base(dir)}, nil)
		if err != nil || len(res.Removed) != 1 {
			t.Fatalf("clear %+v %v; want the due entry removed", res, err)
		}
	})
}

// Holds names a file an entry of this instance holds: the same instance
// name and creation time, the path with the keep record's SHA-256, and a
// copy that still has it. Another creation time, another hash or a changed
// copy holds nothing, and so does an unknown creation time.
func TestKeptHolds(t *testing.T) {
	created := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	files := []KeepFile{{Path: "a.txt", SHA256: sumOf("a\n")}}
	k := testKeptSet(t)
	inst := keptInstance(t, map[string]string{"a.txt": "a\n"})
	dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1", Created: created,
		Files: files, Now: created.Add(time.Hour), Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if held, err := k.Holds("ws-1", created, files); err != nil || held["a.txt"] != dir {
		t.Fatalf("holds %v %v; want a.txt held in %s", held, err, dir)
	}
	for name, tc := range map[string]struct {
		instance string
		created  time.Time
		files    []KeepFile
	}{
		"another instance":      {"ws-2", created, files},
		"another creation time": {"ws-1", created.Add(time.Second), files},
		"unknown creation time": {"ws-1", time.Time{}, files},
		"another hash":          {"ws-1", created, []KeepFile{{Path: "a.txt", SHA256: sumOf("b\n")}}},
	} {
		if held, err := k.Holds(tc.instance, tc.created, tc.files); err != nil || len(held) != 0 {
			t.Errorf("%s: holds %v %v; want none", name, held, err)
		}
	}
	writeFile(t, filepath.Join(dir, "files", "a.txt"), "changed\n")
	if held, err := k.Holds("ws-1", created, files); err != nil || len(held) != 0 {
		t.Fatalf("a changed copy: holds %v %v; want none", held, err)
	}
}
