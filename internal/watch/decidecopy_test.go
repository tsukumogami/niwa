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
	for _, entry := range []string{"aimed/a1", "copies/r1/a1"} {
		live := t.TempDir()
		writeTestFile(t, filepath.Join(live, "sessions", "s1", "ctx", "koto", entry), "{}")
		if err := CheckStoreTree(live); !errors.Is(err, ErrTampered) {
			t.Errorf("%s: err = %v, want ErrTampered", entry, err)
		}
	}
}

// A koto store's copies are recognised whatever the letter case of their names.
func TestCheckStoreTreeRefusesAnAimedEntryInAnyLetterCase(t *testing.T) {
	for _, entry := range []string{
		"sessions/s1/ctx/koto/AIMED/a1",
		"Sessions/s1/CTX/Koto/Copies/r1/a1",
		"\u017fe\u017f\u017fions/s1/ctx/\u212aoto/copie\u017f/r1/a1",
	} {
		live := t.TempDir()
		writeTestFile(t, filepath.Join(live, entry), "{}")
		if err := CheckStoreTree(live); !errors.Is(err, ErrTampered) {
			t.Errorf("%s: err = %v, want ErrTampered", entry, err)
		}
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

// kotoLogs are logs koto wrote for a workflow just started, with the paths, the
// host and the ids replaced. STORE stands for the koto home.
var kotoLogs = map[string]string{
	"koto 0.51": `{"schema_version":1,"workflow":"s1","template_hash":"9e7799e2697da9a68cb958c8c00cc007902046be221a52cfdea6a86e2e65f827","created_at":"2026-12-30T08:16:05.413Z","template_source_dir":"/work","execution_dir":"/work","session_id":"00000000-0000-4000-8000-000000000001","template_name":"draft","template_source_file":"work.md","origin":{"anchor":"/work","store":{"kind":"local","base":"STORE/sessions"}},"dispatch_epoch":0}
{"seq":1,"timestamp":"2026-12-30T08:16:05.413Z","type":"workflow_initialized","payload":{"template_path":"STORE/cache/9e7799e2697da9a68cb958c8c00cc007902046be221a52cfdea6a86e2e65f827.json","variables":{},"machine":"host"}}
{"seq":2,"timestamp":"2026-12-30T08:16:05.413Z","type":"transitioned","payload":{"from":null,"to":"write","condition_type":"auto"}}
{"seq":3,"timestamp":"2026-12-30T08:16:05.451Z","type":"intent_updated","payload":{"intent":"Write the draft."}}
`,
	"koto 0.65": `{"schema_version":1,"workflow":"s1","template_hash":"9e7799e2697da9a68cb958c8c00cc007902046be221a52cfdea6a86e2e65f827","created_at":"2026-12-30T08:16:05.506Z","template_source_dir":"/work","execution_dir":"/work","session_id":"00000000-0000-4000-8000-000000000002","template_name":"draft","template_source_file":"work.md","origin":{"anchor":"/work","store":{"kind":"local","base":"STORE/sessions"}},"dispatch_epoch":0}
{"seq":1,"timestamp":"2026-12-30T08:16:05.506Z","type":"workflow_initialized","payload":{"template_path":"STORE/cache/9e7799e2697da9a68cb958c8c00cc007902046be221a52cfdea6a86e2e65f827.json","variables":{},"machine":"host"},"home_id":"00000000000000000000000000000001","home_machine":"host"}
{"seq":2,"timestamp":"2026-12-30T08:16:05.506Z","type":"transitioned","payload":{"from":null,"to":"write","condition_type":"auto"},"home_id":"00000000000000000000000000000001","home_machine":"host"}
{"seq":3,"timestamp":"2026-12-30T08:16:05.561Z","type":"intent_updated","payload":{"intent":"Write the draft."}}
`,
}

// kotoAnchorLog is the log of an agent session's own koto session, whose
// template is in the session's folder and named without one.
const kotoAnchorLog = `{"schema_version":1,"workflow":"anchor-s1","template_hash":"11b2843f76eaf80bf2712c8eb86841daeb48147b8cad11ddf55287e819104c3b","created_at":"2026-12-30T08:18:16.502Z","execution_dir":"/work","session_id":"00000000-0000-4000-8000-000000000003","template_name":"koto-anchor","dispatch_epoch":0,"kind":"anchor","holds_recorded":true}
{"seq":1,"timestamp":"2026-12-30T08:18:16.502Z","type":"workflow_initialized","payload":{"template_path":"11b2843f76eaf80bf2712c8eb86841daeb48147b8cad11ddf55287e819104c3b.json","variables":{},"machine":"host"}}
{"seq":2,"timestamp":"2026-12-30T08:18:16.502Z","type":"transitioned","payload":{"from":null,"to":"open","condition_type":"auto"}}
`

// The template a copied workflow names is the copy's own, for a copy that is
// read where it was made and for one that is renamed after its checks. The
// rest of the log stays as koto wrote it.
func TestRewriteTemplatePaths(t *testing.T) {
	for version, log := range kotoLogs {
		for _, final := range []string{"copy", "decided"} {
			t.Run(version+", read at "+final, func(t *testing.T) {
				live := filepath.Join(t.TempDir(), "live")
				base := t.TempDir()
				cp, used := filepath.Join(base, "copy"), filepath.Join(base, final)
				state := filepath.Join(cp, "sessions", "s1", "koto-s1.state.jsonl")
				written := strings.ReplaceAll(log, "STORE", live)
				writeTestFile(t, state, written)
				if err := RewriteTemplatePaths(cp, live, used); err != nil {
					t.Fatalf("RewriteTemplatePaths: %v", err)
				}
				got, err := os.ReadFile(state)
				if err != nil {
					t.Fatal(err)
				}
				if want := strings.Replace(written, live+"/cache/", used+"/cache/", 1); string(got) != want {
					t.Errorf("rewritten state:\n%s\nwant:\n%s", got, want)
				}
			})
		}
	}
}

// A koto store's logs are found whatever its path holds.
func TestRewriteTemplatePathsFindsLogsWhateverThePathHolds(t *testing.T) {
	for _, name := range []string{"a[b]", "a[b"} {
		base := filepath.Join(t.TempDir(), name)
		live, cp := filepath.Join(base, "live"), filepath.Join(base, "copy")
		state := filepath.Join(cp, "sessions", "s1", "koto-s1.state.jsonl")
		written := strings.ReplaceAll(kotoLogs["koto 0.51"], "STORE", live)
		writeTestFile(t, state, written)
		if err := RewriteTemplatePaths(cp, live, cp); err != nil {
			t.Errorf("%s: RewriteTemplatePaths: %v", name, err)
			continue
		}
		got, err := os.ReadFile(state)
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.Replace(written, live+"/cache/", cp+"/cache/", 1); string(got) != want {
			t.Errorf("%s: rewritten state:\n%s\nwant:\n%s", name, got, want)
		}
	}
}

// A koto store's logs are recognised whatever the letter case of their names,
// and rewritten or refused by the same rules.
func TestRewriteTemplatePathsFindsLogsInAnyLetterCase(t *testing.T) {
	for _, name := range []string{"KOTO-s1.State.JSONL", "\u212aoto-s1.\u017ftate.j\u017fonl"} {
		live, cp := filepath.Join(t.TempDir(), "live"), t.TempDir()
		state := filepath.Join(cp, "sessions", "s1", name)
		written := strings.ReplaceAll(kotoLogs["koto 0.51"], "STORE", live)
		writeTestFile(t, state, written)
		if err := RewriteTemplatePaths(cp, "/another/live", cp); !errors.Is(err, ErrTampered) {
			t.Errorf("%s, a template outside the cache: err = %v, want ErrTampered", name, err)
		}
		if err := RewriteTemplatePaths(cp, live, cp); err != nil {
			t.Errorf("%s: RewriteTemplatePaths: %v", name, err)
		}
		got, err := os.ReadFile(state)
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.Replace(written, live+"/cache/", cp+"/cache/", 1); string(got) != want {
			t.Errorf("%s: rewritten state:\n%s\nwant:\n%s", name, got, want)
		}
	}
}

// Two logs whose names differ only in letter case are two files on a disk that
// tells them apart. Each is rewritten or refused, whatever the other holds.
func TestRewriteTemplatePathsTakesEachOfTwoLogsThatDifferInCase(t *testing.T) {
	names := []string{"koto-s1.state.jsonl", "KOTO-s1.state.jsonl"}
	live := filepath.Join(t.TempDir(), "live")
	good := strings.ReplaceAll(kotoLogs["koto 0.51"], "STORE", live)
	outside := strings.ReplaceAll(kotoLogs["koto 0.51"], "STORE", "/another/live")
	store := func(first, second string) (cp, dir string) {
		cp = t.TempDir()
		dir = filepath.Join(cp, "sessions", "s1")
		writeTestFile(t, filepath.Join(dir, names[0]), first)
		writeTestFile(t, filepath.Join(dir, names[1]), second)
		if entries, err := os.ReadDir(dir); err != nil {
			t.Fatal(err)
		} else if len(entries) != 2 {
			t.Skip("this disk ignores letter case")
		}
		return cp, dir
	}

	cp, dir := store(good, good)
	if err := RewriteTemplatePaths(cp, live, cp); err != nil {
		t.Fatalf("RewriteTemplatePaths: %v", err)
	}
	for _, name := range names {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.Replace(good, live+"/cache/", cp+"/cache/", 1); string(got) != want {
			t.Errorf("%s: rewritten state:\n%s\nwant:\n%s", name, got, want)
		}
	}

	for i, logs := range [][2]string{{outside, good}, {good, outside}} {
		cp, _ := store(logs[0], logs[1])
		if err := RewriteTemplatePaths(cp, live, cp); !errors.Is(err, ErrTampered) {
			t.Errorf("%s names a template outside the cache: err = %v, want ErrTampered", names[i], err)
		}
	}
}

func TestRewriteTemplatePathsRefusesAFolderItCantRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any folder")
	}
	for _, folder := range []string{"sessions", "sessions/s1"} {
		cp := t.TempDir()
		writeTestFile(t, filepath.Join(cp, "sessions", "s1", "koto-s1.state.jsonl"), kotoAnchorLog)
		locked := filepath.Join(cp, folder)
		if err := os.Chmod(locked, 0o100); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(locked, 0o700) })
		if err := RewriteTemplatePaths(cp, "/live", cp); !errors.Is(err, ErrTampered) {
			t.Errorf("%s: err = %v, want ErrTampered", folder, err)
		}
	}
	if err := RewriteTemplatePaths(t.TempDir(), "/live", "/used"); err != nil {
		t.Errorf("a store with no sessions: %v", err)
	}
}

func TestRewriteTemplatePathsLeavesOrRefuses(t *testing.T) {
	const header = `{"schema_version":1,"workflow":"s1"}` + "\n"
	event := func(path string) string {
		return `{"seq":1,"type":"workflow_initialized","payload":{"template_path":"` + path + `","variables":{}}}` + "\n"
	}
	const moved = `{"seq":2,"type":"transitioned","payload":{"from":null,"to":"write"}}` + "\n"
	for _, tc := range []struct {
		name, log string
		refused   bool
	}{
		{"a template in the session's own folder", kotoAnchorLog, false},
		{"no template", header + event("") + moved, false},
		{"a header alone", header, false},
		{"a final line that broke off", header + moved + `{"seq":2,"type":"workf`, false},
		{"a template elsewhere", header + event("/etc/x.json"), true},
		{"a path that climbs out of the cache", header + event("LIVE/cache/../../x.json"), true},
		{"a relative path into another folder", header + event("../s2/x.json"), true},
		{"a relative path to the folder above", header + event(".."), true},
		{"a second start with a template elsewhere", header + event("LIVE/cache/a.json") + event("/etc/x.json"), true},
		{"a key koto doesn't read", header + `{"seq":1,"type":"workflow_initialized","payload":{"template_path":"/etc/x.json","TEMPLATE_PATH":"LIVE/cache/a.json"}}` + "\n", true},
		{"a template path that isn't text", header + `{"seq":1,"type":"workflow_initialized","payload":{"template_path":["/etc/x.json"]}}` + "\n" + moved, true},
		{"a final event whose template path isn't text", header + `{"seq":1,"type":"workflow_initialized","payload":{"template_path":["/etc/x.json"]}}` + "\n", true},
		{"an event without a template path", header + `{"seq":1,"type":"workflow_initialized","payload":{"variables":{}}}` + "\n" + moved, true},
		{"a final line with two events", header + strings.TrimSpace(event("/etc/x.json")) + moved, true},
		{"a final line with an event and a broken one", header + strings.TrimSpace(event("/etc/x.json")) + `{"seq":2,"type":"tr`, true},
		{"a final event after a vertical tab", header + moved + "\v" + event("/etc/x.json"), true},
		{"a final event after a no-break space", header + moved + "\u00a0" + event("/etc/x.json"), true},
		{"a final line that isn't an event", header + moved + "not an event\n", true},
		{"the path twice in one event", header + `{"seq":1,"type":"workflow_initialized","payload":{"template_path":"LIVE/cache/a.json","variables":{"x":"LIVE/cache/a.json"}}}` + "\n", true},
		{"a line that isn't an event before the end", header + "not an event\n" + moved, true},
		{"no header", "not a header\n" + moved, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := filepath.Join(t.TempDir(), "live")
			cp := filepath.Join(t.TempDir(), "decided")
			state := filepath.Join(cp, "sessions", "s1", "koto-s1.state.jsonl")
			written := strings.ReplaceAll(tc.log, "LIVE", live)
			writeTestFile(t, state, written)
			err := RewriteTemplatePaths(cp, live, cp)
			if tc.refused != errors.Is(err, ErrTampered) || (!tc.refused && err != nil) {
				t.Errorf("err = %v, want a refusal: %v", err, tc.refused)
			}
			if got, _ := os.ReadFile(state); string(got) != written {
				t.Errorf("the log changed:\n%s\nwant:\n%s", got, written)
			}
		})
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
