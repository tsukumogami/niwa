package watch

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func storeCopyOptions() CopyOptions {
	return CopyOptions{FileMode: 0o600, DirMode: 0o700, DeniedNames: IsDeniedStoreName}
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// unsealForCleanup gives a sealed tree its write bits back so TempDir's
// cleanup can remove it.
func unsealForCleanup(t *testing.T, dir string) {
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type()&fs.ModeSymlink == 0 {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
	})
}

func TestCopyTreeCopiesRegularFilesAndDirectories(t *testing.T) {
	base := t.TempDir()
	writeTestFile(t, filepath.Join(base, "live", "sessions", "s1", "koto-s1.state.jsonl"), "header\n")
	writeTestFile(t, filepath.Join(base, "live", "cache", "t.json"), "{}")
	dst := filepath.Join(t.TempDir(), "copy")

	stats, err := CopyTree(base, "live", dst, storeCopyOptions())
	if err != nil {
		t.Fatalf("CopyTree: %v", err)
	}
	if stats.Files != 2 || stats.Bytes != int64(len("header\n")+2) {
		t.Errorf("stats = %+v", stats)
	}
	got, err := os.ReadFile(filepath.Join(dst, "sessions", "s1", "koto-s1.state.jsonl"))
	if err != nil || string(got) != "header\n" {
		t.Errorf("copied file = %q, %v", got, err)
	}
	fi, _ := os.Stat(filepath.Join(dst, "cache", "t.json"))
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("copied file mode = %v, want 0600", fi.Mode().Perm())
	}
}

func TestCopyTreeRefusesAnExistingDestination(t *testing.T) {
	base := t.TempDir()
	writeTestFile(t, filepath.Join(base, "live", "a"), "x")
	dst := t.TempDir()
	if _, err := CopyTree(base, "live", dst, storeCopyOptions()); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("err = %v, want fs.ErrExist", err)
	}
}

func TestCopyTreeRefusesLinksAndNonRegularFiles(t *testing.T) {
	cases := map[string]func(t *testing.T, live string){
		"file symlink": func(t *testing.T, live string) {
			if err := os.Symlink("/etc/passwd", filepath.Join(live, "link")); err != nil {
				t.Fatal(err)
			}
		},
		"dir symlink": func(t *testing.T, live string) {
			if err := os.Symlink(t.TempDir(), filepath.Join(live, "sessions")); err != nil {
				t.Fatal(err)
			}
		},
		"hard link": func(t *testing.T, live string) {
			writeTestFile(t, filepath.Join(live, "a"), "x")
			if err := os.Link(filepath.Join(live, "a"), filepath.Join(live, "b")); err != nil {
				t.Fatal(err)
			}
		},
		"fifo": func(t *testing.T, live string) {
			if err := syscall.Mkfifo(filepath.Join(live, "pipe"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"denied config.toml": func(t *testing.T, live string) {
			writeTestFile(t, filepath.Join(live, "config.toml"), "x")
		},
		"denied owner dir": func(t *testing.T, live string) {
			writeTestFile(t, filepath.Join(live, "owner", "x"), "x")
		},
		"denied host-id glob, other case": func(t *testing.T, live string) {
			writeTestFile(t, filepath.Join(live, ".HOST-ID.tmp"), "x")
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			live := filepath.Join(base, "live")
			if err := os.Mkdir(live, 0o700); err != nil {
				t.Fatal(err)
			}
			plant(t, live)
			dst := filepath.Join(t.TempDir(), "copy")
			_, err := CopyTree(base, "live", dst, storeCopyOptions())
			if !errors.Is(err, ErrTampered) {
				t.Fatalf("err = %v, want ErrTampered", err)
			}
			if _, serr := os.Lstat(dst); !os.IsNotExist(serr) {
				t.Errorf("the partial copy was left at %s", dst)
			}
			if cerr := CheckStoreTree(live); !errors.Is(cerr, ErrTampered) {
				t.Errorf("CheckStoreTree = %v, want ErrTampered", cerr)
			}
		})
	}
}

func TestCopyTreeRefusesALinkedComponentOfRel(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "docs", "secret"), "x")
	if err := os.Symlink(outside, filepath.Join(base, "repo")); err != nil {
		t.Fatal(err)
	}
	_, err := CopyTree(base, "repo/docs", filepath.Join(t.TempDir(), "out"), CopyOptions{FileMode: 0o666, DirMode: 0o777, SkipNonRegular: true})
	if !errors.Is(err, ErrTampered) {
		t.Fatalf("err = %v, want ErrTampered", err)
	}
	if err := os.Mkdir(filepath.Join(base, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = CopyTree(base, "real/docs", filepath.Join(t.TempDir(), "out"), CopyOptions{FileMode: 0o666, DirMode: 0o777})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing docs: err = %v, want fs.ErrNotExist", err)
	}
}

func TestCopyTreeSkipModeForTheExport(t *testing.T) {
	base := t.TempDir()
	docs := filepath.Join(base, "repo", "docs")
	writeTestFile(t, filepath.Join(docs, "briefs", "BRIEF-a.md"), "brief")
	if err := os.Symlink("/etc/passwd", filepath.Join(docs, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(docs, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	dst := filepath.Join(t.TempDir(), "export")
	stats, err := CopyTree(base, "repo/docs", dst, CopyOptions{FileMode: 0o666, DirMode: 0o777, SkipNonRegular: true})
	if err != nil {
		t.Fatalf("CopyTree: %v", err)
	}
	if stats.Files != 1 || stats.Skipped != 2 {
		t.Errorf("stats = %+v, want 1 file and 2 skipped", stats)
	}
	fi, err := os.Stat(filepath.Join(dst, "briefs", "BRIEF-a.md"))
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("export file = %v, %v; want mode 0644 under umask 022", fi, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "link")); !os.IsNotExist(err) {
		t.Errorf("a link was exported")
	}

	// A hard link is refused even in skip mode.
	if err := os.Link(filepath.Join(docs, "briefs", "BRIEF-a.md"), filepath.Join(docs, "twin")); err != nil {
		t.Fatal(err)
	}
	if _, err := CopyTree(base, "repo/docs", filepath.Join(t.TempDir(), "e2"), CopyOptions{FileMode: 0o666, DirMode: 0o777, SkipNonRegular: true}); !errors.Is(err, ErrTampered) {
		t.Errorf("hard link in export: err = %v, want ErrTampered", err)
	}
}

func TestCopyTreeFileCap(t *testing.T) {
	base := t.TempDir()
	live := filepath.Join(base, "live")
	if err := os.Mkdir(live, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < CopyMaxFiles; i++ {
		if err := os.WriteFile(filepath.Join(live, "f"+strings.Repeat("0", 5-len(itoa(i)))+itoa(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := CopyTree(base, "live", filepath.Join(t.TempDir(), "c"), storeCopyOptions()); err != nil {
		t.Fatalf("exactly %d files: %v", CopyMaxFiles, err)
	}
	if err := CheckStoreTree(live); err != nil {
		t.Fatalf("CheckStoreTree at the cap: %v", err)
	}
	if err := os.WriteFile(filepath.Join(live, "one-more"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "c")
	if _, err := CopyTree(base, "live", dst, storeCopyOptions()); !errors.Is(err, ErrCopyLimit) {
		t.Fatalf("one over: err = %v, want ErrCopyLimit", err)
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Errorf("partial copy left behind")
	}
	if err := CheckStoreTree(live); !errors.Is(err, ErrCopyLimit) {
		t.Errorf("CheckStoreTree one over = %v, want ErrCopyLimit", err)
	}
}

func TestCopyTreeByteCap(t *testing.T) {
	base := t.TempDir()
	live := filepath.Join(base, "live")
	if err := os.Mkdir(live, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(live, "big"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(CopyMaxBytes); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := CopyTree(base, "live", filepath.Join(t.TempDir(), "c"), storeCopyOptions()); err != nil {
		t.Fatalf("exactly %d bytes: %v", CopyMaxBytes, err)
	}
	if err := os.WriteFile(filepath.Join(live, "small"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CopyTree(base, "live", filepath.Join(t.TempDir(), "c"), storeCopyOptions()); !errors.Is(err, ErrCopyLimit) {
		t.Fatalf("one byte over: err = %v, want ErrCopyLimit", err)
	}
}

func TestCheckStoreTreeRefusesAnAimedEntry(t *testing.T) {
	live := t.TempDir()
	writeTestFile(t, filepath.Join(live, "sessions", "s1", "ctx", "koto", "q.json"), "{}")
	if err := CheckStoreTree(live); err != nil {
		t.Fatalf("clean store: %v", err)
	}
	writeTestFile(t, filepath.Join(live, "sessions", "s1", "ctx", "koto", "aimed", "a1"), "{}")
	if err := CheckStoreTree(live); !errors.Is(err, ErrTampered) {
		t.Fatalf("aimed entry: err = %v, want ErrTampered", err)
	}
}

func TestCheckStoreTreeRefusesALinkedTop(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "live")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := CheckStoreTree(link); !errors.Is(err, ErrTampered) {
		t.Fatalf("err = %v, want ErrTampered", err)
	}
}

func TestRewriteTemplatePaths(t *testing.T) {
	live := filepath.Join(t.TempDir(), "live")
	cp := filepath.Join(t.TempDir(), "decided")
	state := filepath.Join(cp, "sessions", "s1", "koto-s1.state.jsonl")
	header := `{"schema_version":1,"template_path":"` + live + `/cache/abc.json","name":"x"}`
	writeTestFile(t, state, header+"\n{\"event\":1}\n")

	if err := RewriteTemplatePaths(cp, live, cp); err != nil {
		t.Fatalf("RewriteTemplatePaths: %v", err)
	}
	got, _ := os.ReadFile(state)
	want := strings.Replace(header, live+"/cache/", cp+"/cache/", 1) + "\n{\"event\":1}\n"
	if string(got) != want {
		t.Errorf("rewritten state:\n%s\nwant:\n%s", got, want)
	}

	// A template outside live/cache is refused.
	writeTestFile(t, state, `{"template_path":"/etc/x.json"}`+"\n")
	if err := RewriteTemplatePaths(cp, live, cp); !errors.Is(err, ErrTampered) {
		t.Errorf("foreign template_path: err = %v, want ErrTampered", err)
	}
	writeTestFile(t, state, `{"template_path":"`+live+`/cache/../../x.json"}`+"\n")
	if err := RewriteTemplatePaths(cp, live, cp); !errors.Is(err, ErrTampered) {
		t.Errorf("dot-dot template_path: err = %v, want ErrTampered", err)
	}
	// A header with no template_path is left alone.
	writeTestFile(t, state, `{"schema_version":1}`+"\n")
	if err := RewriteTemplatePaths(cp, live, cp); err != nil {
		t.Errorf("no template_path: %v", err)
	}
}

func TestSealTree(t *testing.T) {
	dir := t.TempDir()
	unsealForCleanup(t, dir)
	writeTestFile(t, filepath.Join(dir, "sessions", "s1", "f"), "x")
	outside := filepath.Join(t.TempDir(), "outside")
	writeTestFile(t, outside, "x")
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := SealTree(dir); err != nil {
			t.Fatalf("SealTree run %d: %v", i+1, err)
		}
	}
	for path, want := range map[string]os.FileMode{
		dir:                                  0o500,
		filepath.Join(dir, "sessions"):       0o500,
		filepath.Join(dir, "sessions", "s1"): 0o500,
		filepath.Join(dir, "sessions", "s1", "f"): 0o400,
		outside: 0o600,
	} {
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s mode = %v (%v), want %v", path, fi.Mode().Perm(), err, want)
		}
	}
}

func TestValidDocumentHandle(t *testing.T) {
	good := []string{
		"doc_briefs_alpha-0a1b2c3d",
		"doc_1-deadbeef",
		"doc_" + strings.Repeat("a", 36) + "-01234567",
	}
	for _, h := range good {
		if !ValidDocumentHandle(h) {
			t.Errorf("ValidDocumentHandle(%q) = false, want true", h)
		}
	}
	bad := []string{
		"", "../x", "doc_a-ABCDEF12", "doc_a-1234567", "doc_a-123456789",
		"doc_" + strings.Repeat("a", 37) + "-01234567",
		"doc_a_-01234567", "doc-a-01234567", "pr_a-01234567", "doc_a/b-01234567",
		"-doc_a-01234567",
	}
	for _, h := range bad {
		if ValidDocumentHandle(h) {
			t.Errorf("ValidDocumentHandle(%q) = true, want false", h)
		}
	}
}

func TestDecideLockHolderReadsBackItsStart(t *testing.T) {
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	h := DecideLockHolder("doc_a-01234567", 42, at)
	if h != "niwa watch decide doc_a-01234567 (pid 42, started 2026-12-14T10:00:00Z)" {
		t.Errorf("holder = %q", h)
	}
	got, ok := HolderStarted(h)
	if !ok || !got.Equal(at) {
		t.Errorf("HolderStarted = %v, %v", got, ok)
	}
}

func TestTakePassLockAsWritesTheHolder(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	holder := DecideLockHolder("doc_a-01234567", 7, time.Now())
	release, err := TakePassLockAs(home, root, holder)
	if err != nil {
		t.Fatalf("TakePassLockAs: %v", err)
	}
	defer release()
	_, err = TakePassLock(home, root, 8, time.Now())
	if got := HolderFromLockError(err); got != holder {
		t.Errorf("a pass sees holder %q, want %q", got, holder)
	}
}

func TestKotoStoreDecidedAndDraftsDir(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	s, err := NewKotoStore(home, root, filepath.Join(home, ".koto"), "doc_a-01234567")
	if err != nil {
		t.Fatal(err)
	}
	if s.Decided() != filepath.Join(s.Dir(), "decided") {
		t.Errorf("Decided = %s", s.Decided())
	}
	d, err := DraftsDir(home, root, "doc_a-01234567")
	if err != nil || filepath.Base(filepath.Dir(d)) != DraftsDirName || !bytes.HasPrefix([]byte(d), []byte(home)) {
		t.Errorf("DraftsDir = %s, %v", d, err)
	}
	if _, err := DraftsDir(home, root, "../x"); err == nil {
		t.Errorf("DraftsDir accepted ../x")
	}
}
