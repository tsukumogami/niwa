package removal

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// discardFixture is the rule fixture with a creation time in its state, so a
// ledger entry can be bound to it, and a job directory.
type discardFixture struct {
	fixture
	jobDir  string
	created time.Time
	ledger  LedgerStore
}

func newDiscardFixture(t *testing.T) discardFixture {
	t.Helper()
	f := discardFixture{fixture: newFixture(t), created: time.Date(2026, 11, 20, 9, 12, 40, 0, time.UTC)}
	// The bare remote's HEAD may name another branch, which leaves the clone
	// with no file checked out; the tests here change a tracked one.
	gitRun(t, f.clone, "checkout", "-q", "main")
	b, err := json.Marshal(map[string]any{"schema_version": 3, "instance_name": "ws-1", "created": f.created})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.instance, ".niwa", "instance.json"), string(b))
	f.jobDir = filepath.Join(f.root, "jobs", "s1")
	if err := os.MkdirAll(f.jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f.ledger = NewLedgerStore(f.home, f.root)
	return f
}

func (f discardFixture) base() Base {
	return Base{Instance: f.instance, JobDir: f.jobDir, SessionID: "s1"}
}

func (f discardFixture) unit() Unit {
	u := f.fixture.unit()
	u.JobDir, u.SessionID = f.jobDir, "s1"
	return u
}

// policy is the policy of a pass that moves what it releases.
func (f discardFixture) policy(t *testing.T) Policy {
	t.Helper()
	p := f.fixture.policy(t)
	p.JobScratchUnique = true
	p.Discards = &DiscardPolicy{Ledger: f.ledger}
	return p
}

// discard writes a record niwa vouches for, naming paths.
func (f discardFixture) discard(t *testing.T, patch *DiscardPatch, paths ...string) {
	t.Helper()
	now := time.Now()
	r := DiscardRecord{Paths: NewDiscardPaths(nil, paths, "s1", "dana", now), Patch: patch}
	if err := WriteDiscard(f.ledger, f.instance, r, now); err != nil {
		t.Fatal(err)
	}
}

// plant writes a discard record by hand, with no ledger entry.
func (f discardFixture) plant(t *testing.T, members map[string]any, paths ...string) {
	t.Helper()
	var list []any
	for _, p := range paths {
		list = append(list, map[string]any{"path": p, "owner": "dana", "written_at": time.Now().UTC()})
	}
	r := map[string]any{"schema": DiscardSchema, "instance": "ws-1", "paths": list}
	for k, v := range members {
		r[k] = v
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.instance, ".niwa", DiscardName), string(b))
}

func (f discardFixture) evaluate(t *testing.T) Verdict {
	t.Helper()
	return Evaluate(context.Background(), f.unit(), f.policy(t))
}

func wantReleased(t *testing.T, v Verdict, files ...string) {
	t.Helper()
	if v.Kind != Reap {
		t.Fatalf("verdict %s, checks %+v; want reap", v.Kind, v.Checks)
	}
	if !reflect.DeepEqual(v.Discard.Files, files) {
		t.Fatalf("released %q, want %q", v.Discard.Files, files)
	}
}

// keptPaths are every path a verdict's keeps name.
func keptPaths(v Verdict) []string {
	var out []string
	for _, c := range v.Checks {
		out = append(out, c.Paths...)
	}
	return out
}

func wantKeptNaming(t *testing.T, v Verdict, p string) {
	t.Helper()
	if v.Kind == Reap {
		t.Fatalf("the unit was released; want it kept naming %s", p)
	}
	for _, k := range keptPaths(v) {
		if k == p {
			return
		}
	}
	t.Fatalf("the keeps name %q, want %s among them: %+v", keptPaths(v), p, v.Checks)
}

// The record is written 0600 with the person's name and time per path, and
// its ledger entry, by the discard writer, vouches for it.
func TestWriteDiscard(t *testing.T) {
	f := newDiscardFixture(t)
	at := time.Date(2026, 11, 21, 8, 0, 0, 0, time.UTC)
	later := at.Add(time.Hour)
	paths := NewDiscardPaths(nil, []string{"bench", "a.txt", "job:n.md"}, "s1", "dana", at)
	paths = NewDiscardPaths(paths, []string{"a.txt", "b.txt", "job:n.md"}, "s2", "lee", later)
	paths = NewDiscardPaths(paths, []string{"job:n.md"}, "s2", "dana", later)
	if err := WriteDiscard(f.ledger, f.instance, DiscardRecord{Paths: paths}, later); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.instance, ".niwa", DiscardName)
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("discard.json: %v %v, want mode 0600", info, err)
	}
	d := ReadDiscard(f.ledger, f.base())
	if d.Record == nil {
		t.Fatalf("the record doesn't count: %s", d.Reason)
	}
	// A path named again takes the newer name and time; a job: path named for
	// another session is an entry of its own.
	want := []DiscardPath{{"bench", "dana", at, ""}, {"a.txt", "lee", later, ""}, {"job:n.md", "dana", at, "s1"},
		{"b.txt", "lee", later, ""}, {"job:n.md", "dana", later, "s2"}}
	if d.Record.Schema != DiscardSchema || d.Record.Instance != "ws-1" || !reflect.DeepEqual(d.Record.Paths, want) {
		t.Fatalf("record %+v, want paths %+v", d.Record, want)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := f.ledger.Verify(f.instance, DiscardName, b)
	if err != nil || entry.Writer != WriterDiscard {
		t.Fatalf("ledger entry %+v, %v; want writer %s", entry, err, WriterDiscard)
	}
}

// A record the reader wouldn't take is refused before anything is written.
func TestWriteDiscardRefusesWhatItCouldNotReadBack(t *testing.T) {
	f := newDiscardFixture(t)
	now := time.Now()
	var many []string
	for i := 0; i < 2000; i++ {
		many = append(many, strings.Repeat("x", 60)+time.Duration(i).String())
	}
	for name, r := range map[string]DiscardRecord{
		"no path":          {},
		"too large":        {Paths: NewDiscardPaths(nil, many, "s1", "dana", now)},
		"job, no session":  {Paths: NewDiscardPaths(nil, []string{"job:a"}, "", "dana", now)},
		"niwa's own":       {Paths: NewDiscardPaths(nil, []string{".niwa/instance.json"}, "s1", "dana", now)},
		"a git directory":  {Paths: NewDiscardPaths(nil, []string{"tools/app/.git/config"}, "s1", "dana", now)},
		"a patch in a job": {Paths: NewDiscardPaths(nil, []string{"a"}, "s1", "dana", now), Patch: &DiscardPatch{Path: "job:p", SHA256: sumOf("")}},
		"a patch unhashed": {Paths: NewDiscardPaths(nil, []string{"a"}, "s1", "dana", now), Patch: &DiscardPatch{Path: "p"}},
	} {
		if err := WriteDiscard(f.ledger, f.instance, r, now); err == nil {
			t.Errorf("%s: written", name)
		}
		if _, err := os.Lstat(filepath.Join(f.instance, ".niwa", DiscardName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: discard.json is there: %v", name, err)
		}
	}
}

func TestCheckDiscardPath(t *testing.T) {
	for p, ok := range map[string]bool{
		"bench/results.csv": true, "bench/": true, "job:notes.md": true, ".niwa/notes.txt": true, "job:sub/state.json": true,
		".git": false, "tools/app/.git": false, "tools/app/.GIT/x": false, "job:repo/.git/x": false,
		".niwa": false, ".niwa/": false, ".niwa/keep.json": false, ".niwa/discard.json": false,
		".niwa/instance.json": false, ".niwa/pids/1.json": false, "job:state.json": false,
	} {
		if err := CheckDiscardPath(p); (err == nil) != ok {
			t.Errorf("%s: %v, want allowed %v", p, err, ok)
		}
	}
}

// niwa's own files and Claude Code's are refused in any letter case, as .git
// is: on a disk that folds case each spelling is the file itself.
func TestCheckDiscardPathInAnotherCase(t *testing.T) {
	refused := []string{".NIWA", ".Niwa/", ".NIWA/instance.json", ".niwa/INSTANCE.JSON", ".niwa/Instance.json.TMP-1",
		".niwa/dispatch-claude.OUT", ".niwa/PIDS/1.json", ".niwa/Dispatch-Prompts/x",
		// The long s and the Kelvin sign, which fold to s and k.
		".niwa/in\u017ftance.json", ".niwa/\u212aeep.json"}
	for _, own := range []string{keepName, pidsDirName} {
		refused = append(refused, ".niwa/"+strings.ToUpper(own))
	}
	for own := range niwaGenerated {
		refused = append(refused, ".niwa/"+strings.ToUpper(own), ".NIWA/"+own)
	}
	for own := range jobGenerated {
		refused = append(refused, "job:"+strings.ToUpper(own))
	}
	for _, p := range refused {
		if err := CheckDiscardPath(p); err == nil {
			t.Errorf("%s was allowed", p)
		}
	}
	for _, p := range []string{".niwa/Notes.txt", ".NIWA/notes.txt", ".niwa2/instance.json", "sub/.NIWA/instance.json", "job:sub/STATE.JSON"} {
		if err := CheckDiscardPath(p); err != nil {
			t.Errorf("%s: %v, want allowed", p, err)
		}
	}
}

// A record niwa vouches for that names one of those files in another letter
// case, as an earlier niwa could write, doesn't count and releases nothing.
func TestDiscardRecordNamingNiwasOwnFileInAnotherCase(t *testing.T) {
	for _, p := range []string{".NIWA/instance.json", ".niwa/INSTANCE.JSON", "job:STATE.JSON"} {
		for _, as := range []string{"a path", "the patch"} {
			if as == "the patch" && strings.HasPrefix(p, jobPrefix) {
				continue
			}
			t.Run(p+" as "+as, func(t *testing.T) {
				f := newDiscardFixture(t)
				writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
				writeFile(t, filepath.Join(f.jobDir, "state.json"), "{}")
				now := time.Now()
				r := DiscardRecord{Schema: DiscardSchema, Instance: "ws-1", Paths: NewDiscardPaths(nil, []string{"bench"}, "s1", "dana", now)}
				if as == "the patch" {
					state, err := os.ReadFile(filepath.Join(f.instance, ".niwa", "instance.json"))
					if err != nil {
						t.Fatal(err)
					}
					r.Patch = &DiscardPatch{Path: p, SHA256: sumOf(string(state))}
				} else {
					r.Paths = NewDiscardPaths(r.Paths, []string{p}, "s1", "dana", now)
				}
				b, err := json.Marshal(r)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.ledger.WriteRecord(f.instance, DiscardName, b, WriterDiscard, now); err != nil {
					t.Fatal(err)
				}
				if d := ReadDiscard(f.ledger, f.base()); d.Record != nil || len(d.BadPaths) != 0 {
					t.Errorf("the record counts: %+v", d)
				}
				v := f.evaluate(t)
				if len(v.Discard.Files) != 0 {
					t.Errorf("released %q", v.Discard.Files)
				}
				wantKeptNaming(t, v, "bench/results.csv")
			})
		}
	}
}

// A path releases the file it names exactly, and everything under a
// directory it names, in the clone, outside the repositories and in the job
// directory. A longer name that only starts the same isn't covered.
func TestDiscardReleasesExactPathsAndPrefixes(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.clone, "untracked.txt"), "u\n")
	writeFile(t, filepath.Join(f.clone, "out", "a", "1.txt"), "1\n")
	writeFile(t, filepath.Join(f.clone, "out", "2.txt"), "2\n")
	writeFile(t, filepath.Join(f.clone, "README"), "changed\n")
	writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
	writeFile(t, filepath.Join(f.jobDir, "notes.md"), "n\n")

	if v := f.evaluate(t); v.Kind == Reap || v.Discard.Record != nil {
		t.Fatalf("with no record: %s %+v", v.Kind, v.Discard)
	}
	f.discard(t, nil, "tools/app/untracked.txt", "tools/app/out", "tools/app/README", "bench", "job:notes.md")
	v := f.evaluate(t)
	wantReleased(t, v, "bench/results.csv", "job:notes.md", "tools/app/README", "tools/app/out/2.txt", "tools/app/out/a/1.txt", "tools/app/untracked.txt")
	wantClass(t, v, "bench/results.csv", ClassDiscarded, "")
	wantClass(t, v, "job:notes.md", ClassDiscarded, "")
	wantClass(t, v, "tools/app/README", ClassDiscarded, "")

	writeFile(t, filepath.Join(f.instance, "bench2", "x.csv"), "x\n")
	wantKeptNaming(t, f.evaluate(t), "bench2/x.csv")
}

// Under a discarded directory only what would keep the unit moves: an ignored
// file and an unchanged tracked one are no reason to keep it, so they stay
// behind and are deleted with it.
func TestDiscardLeavesWhatWouldNotKeepTheUnit(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), "*.log\n")
	writeFile(t, filepath.Join(f.clone, "run.log"), "ignored\n")
	writeFile(t, filepath.Join(f.clone, "untracked.txt"), "u\n")
	f.discard(t, nil, "tools/app")
	wantReleased(t, f.evaluate(t), "tools/app/untracked.txt")

	listed, err := ListDiscard(f.base(), "tools/app")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range listed {
		names = append(names, l.Path)
	}
	if want := []string{"tools/app/README", "tools/app/run.log", "tools/app/untracked.txt"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("the prompt counts %q, want %q", names, want)
	}

	// Named one by one, the ignored file moves too.
	f.discard(t, nil, "tools/app", "tools/app/run.log")
	wantReleased(t, f.evaluate(t), "tools/app/run.log", "tools/app/untracked.txt")
}

// Only a caller that makes the move releases anything: with no
// Policy.Discards the unit keeps exactly as if there were no record.
func TestDiscardReleasesNothingWithoutAPolicy(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
	p := f.policy(t)
	p.Discards = nil
	before := Evaluate(context.Background(), f.unit(), p)
	f.discard(t, nil, "bench")
	after := Evaluate(context.Background(), f.unit(), p)
	if after.Kind == Reap || !reflect.DeepEqual(before.Checks, after.Checks) || len(after.Discard.Files) != 0 {
		t.Fatalf("checks %+v, want %+v", after.Checks, before.Checks)
	}
}

// A record that fails a reader check is read as absent: it releases nothing,
// and the unit keeps for the same reasons as with no record at all.
func TestDiscardRecordThatDoesNotCountReleasesNothing(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
	record := filepath.Join(f.instance, ".niwa", DiscardName)
	before := f.evaluate(t)
	wantKeptNaming(t, before, "bench/results.csv")

	for name, setup := range map[string]func(t *testing.T){
		"hand-written":  func(t *testing.T) { f.plant(t, nil, "bench") },
		"another field": func(t *testing.T) { f.plant(t, map[string]any{"extra": true}, "bench") },
		"another schema": func(t *testing.T) {
			f.plant(t, map[string]any{"schema": "niwa.discard/v2"}, "bench")
		},
		"not JSON":  func(t *testing.T) { writeFile(t, record, "bench\n") },
		"oversized": func(t *testing.T) { writeFile(t, record, strings.Repeat(" ", maxRecordBytes+1)) },
		"edited after niwa wrote it": func(t *testing.T) {
			f.discard(t, nil, "other.txt")
			b, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, record, strings.Replace(string(b), "other.txt", "bench", 1))
		},
		"from an instance since re-made": func(t *testing.T) {
			f.discard(t, nil, "bench")
			b, _ := json.Marshal(map[string]any{"schema_version": 3, "instance_name": "ws-1", "created": f.created.Add(time.Hour)})
			writeFile(t, filepath.Join(f.instance, ".niwa", "instance.json"), string(b))
		},
	} {
		t.Run(name, func(t *testing.T) {
			setup(t)
			defer os.Remove(record)
			v := f.evaluate(t)
			if v.Discard.Record != nil || len(v.Discard.Files) != 0 {
				t.Fatalf("released %+v", v.Discard)
			}
			if !reflect.DeepEqual(before.Checks, v.Checks) {
				t.Fatalf("checks %+v, want the same as with no record: %+v", v.Checks, before.Checks)
			}
		})
	}

	// A link where the record should be is neither a record nor niwa's file.
	if err := os.Symlink(filepath.Join(f.root, "elsewhere.json"), record); err != nil {
		t.Fatal(err)
	}
	v := f.evaluate(t)
	wantKeptNaming(t, v, ".niwa/"+DiscardName)
	wantKeptNaming(t, v, "bench/results.csv")
}

// A record naming a path through a link, or with "..", keeps the unit with
// that path named and releases nothing, even when niwa wrote it and whoever
// judges the unit.
func TestDiscardBadPathsKeepTheUnit(t *testing.T) {
	for name, bad := range map[string]string{"through a link": "linked/x.txt", "parent": "bench/../other.txt"} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardFixture(t)
			outside := t.TempDir()
			writeFile(t, filepath.Join(outside, "x.txt"), "x\n")
			if err := os.Symlink(outside, filepath.Join(f.instance, "linked")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
			f.discard(t, nil, "bench", bad)
			if d := ReadDiscard(f.ledger, f.base()); d.Record != nil || len(d.BadPaths) != 1 {
				t.Fatalf("read %+v", d)
			}
			p := f.policy(t)
			v := Evaluate(context.Background(), f.unit(), p)
			wantKeptNaming(t, v, bad)
			wantKeptNaming(t, v, "bench/results.csv")
			p.Discards = nil
			wantKeptNaming(t, Evaluate(context.Background(), f.unit(), p), bad)
		})
	}
}

// What the move can't take, or what isn't a file's content, still keeps the
// unit under a path the record covers.
func TestDiscardLeavesWhatItCannotMove(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, f discardFixture)
		paths []string
		named string
	}{
		"a link in a discarded directory": {func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.instance, "bench", "a.txt"), "a\n")
			if err := os.Symlink("a.txt", filepath.Join(f.instance, "bench", "l")); err != nil {
				t.Fatal(err)
			}
		}, []string{"bench"}, "bench/l"},
		"a second hard link": {func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.instance, "a.txt"), "a\n")
			if err := os.Link(filepath.Join(f.instance, "a.txt"), filepath.Join(f.root, "b.txt")); err != nil {
				t.Fatal(err)
			}
		}, []string{"a.txt"}, "a.txt"},
		"a staged change": {func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.clone, "README"), "staged\n")
			gitRun(t, f.clone, "add", "README")
		}, []string{"tools/app/README"}, "tools/app/README"},
		"a staged file": {func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.clone, "new.txt"), "new\n")
			gitRun(t, f.clone, "add", "new.txt")
		}, []string{"tools/app/new.txt"}, "tools/app/new.txt"},
		"an untracked directory holding a link": {func(t *testing.T, f discardFixture) {
			writeFile(t, filepath.Join(f.clone, "out", "a.txt"), "a\n")
			if err := os.Symlink("a.txt", filepath.Join(f.clone, "out", "l")); err != nil {
				t.Fatal(err)
			}
		}, []string{"tools/app/out"}, "tools/app/out/l"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardFixture(t)
			tc.setup(t, f)
			f.discard(t, nil, tc.paths...)
			v := f.evaluate(t)
			if v.Kind == Reap {
				t.Fatalf("released %+v", v.Discard)
			}
			found := false
			for _, p := range keptPaths(v) {
				found = found || strings.TrimSuffix(p, "/") == tc.named
			}
			if !found {
				t.Fatalf("the keeps name %q, want %s", keptPaths(v), tc.named)
			}
		})
	}

	t.Run("an unpushed commit", func(t *testing.T) {
		f := newDiscardFixture(t)
		writeFile(t, filepath.Join(f.clone, "new.txt"), "new\n")
		gitRun(t, f.clone, "add", "new.txt")
		gitRun(t, f.clone, "commit", "-q", "-m", "unpushed")
		f.discard(t, nil, "tools/app")
		if v := f.evaluate(t); v.Kind == Reap {
			t.Fatal("an unpushed commit was released by a discard")
		}
	})
}

// A deleted tracked file is released with nothing to move: the repository
// holds it.
func TestDiscardReleasesADeletedTrackedFile(t *testing.T) {
	f := newDiscardFixture(t)
	if err := os.Remove(filepath.Join(f.clone, "README")); err != nil {
		t.Fatal(err)
	}
	wantKeptNaming(t, f.evaluate(t), "tools/app/README")
	f.discard(t, nil, "tools/app/README")
	v := f.evaluate(t)
	wantReleased(t, v, []string{}...)
	if !reflect.DeepEqual(v.Discard.Deleted, []string{"tools/app/README"}) {
		t.Fatalf("deleted %q", v.Discard.Deleted)
	}
}

// A path whose job directory went with the session is gone, not unreadable;
// one with ".." still keeps the unit. That holds for a directory that went
// after the pass found it, and for one the pass looked for and didn't find.
func TestDiscardInAJobDirectoryThatIsGone(t *testing.T) {
	f := newDiscardFixture(t)
	f.discard(t, nil, "job:notes.md")
	if err := os.RemoveAll(f.jobDir); err != nil {
		t.Fatal(err)
	}
	wantReleased(t, f.evaluate(t), []string{}...)
	wantReleased(t, f.evaluateFound(t, "s1"), []string{}...)
	f.discard(t, nil, "job:../notes.md")
	wantKeptNaming(t, f.evaluate(t), "job:../notes.md")
	wantKeptNaming(t, f.evaluateFound(t, "s1"), "job:../notes.md")
}

// evaluateFound evaluates the unit with its job directory looked up under
// the jobs root by the session's id, as a pass does.
func (f discardFixture) evaluateFound(t *testing.T, id string) Verdict {
	t.Helper()
	u := f.unit()
	u.SessionID = id
	u.JobDir, u.JobDirGone = FindJobDir(filepath.Dir(f.jobDir), id)
	return Evaluate(context.Background(), u, f.policy(t))
}

// A job directory niwa can't look for isn't gone: the jobs root is missing or
// can't be listed, or the unit has no recorded session to look by. A discard
// naming a path there keeps the unit.
func TestDiscardInAJobDirectoryThatCannotBeLookedFor(t *testing.T) {
	for name, c := range map[string]struct {
		id    string
		spoil func(t *testing.T, jobsRoot string)
	}{
		"no recorded session": {"", func(*testing.T, string) {}},
		"the jobs root is missing": {"s1", func(t *testing.T, jobsRoot string) {
			if err := os.Remove(jobsRoot); err != nil {
				t.Fatal(err)
			}
		}},
		"the jobs root can't be listed": {"s1", func(t *testing.T, jobsRoot string) {
			if err := os.Remove(jobsRoot); err != nil {
				t.Fatal(err)
			}
			writeFile(t, jobsRoot, "not a directory\n")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardFixture(t)
			f.discard(t, nil, "job:notes.md")
			if err := os.RemoveAll(f.jobDir); err != nil {
				t.Fatal(err)
			}
			c.spoil(t, filepath.Dir(f.jobDir))
			wantKeptNaming(t, f.evaluateFound(t, c.id), "job:notes.md")
		})
	}
}

// A job: path counts only for the session it was confirmed for. For another
// one it releases nothing and keeps nothing, even where the new job directory
// has a link at that name; the record's other paths count. One with ".." keeps
// the unit whatever the session.
func TestDiscardJobPathBelongsToItsSession(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
	writeFile(t, filepath.Join(f.jobDir, "notes.md"), "n\n")
	f.discard(t, nil, "bench", "job:notes.md")
	wantReleased(t, f.evaluate(t), "bench/results.csv", "job:notes.md")

	later := func() Verdict {
		u := f.unit()
		u.SessionID = "s2"
		return Evaluate(context.Background(), u, f.policy(t))
	}
	v := later()
	wantKeptNaming(t, v, "job:notes.md")
	if got := keptPaths(v); len(got) != 1 || !reflect.DeepEqual(v.Discard.Files, []string{"bench/results.csv"}) {
		t.Fatalf("kept %q, released %q; want only job:notes.md kept and bench released", got, v.Discard.Files)
	}
	if err := os.Remove(filepath.Join(f.jobDir, "notes.md")); err != nil {
		t.Fatal(err)
	}
	wantReleased(t, later(), "bench/results.csv")

	if err := os.Symlink("elsewhere", filepath.Join(f.jobDir, "notes.md")); err != nil {
		t.Fatal(err)
	}
	for _, c := range later().Checks {
		if strings.Contains(c.Evidence, "discard record") {
			t.Errorf("the record keeps the unit by itself: %+v", c)
		}
	}
	if err := os.Remove(filepath.Join(f.jobDir, "notes.md")); err != nil {
		t.Fatal(err)
	}
	f.discard(t, nil, "bench", "job:../notes.md")
	wantKeptNaming(t, later(), "job:../notes.md")
}

// Destroy and cleanup never act on a discard, so a job: path in one doesn't
// keep a unit they judge with no job directory. One with ".." still does.
func TestDiscardDoesNotKeepAUnitFromAHandRemoval(t *testing.T) {
	f := newDiscardFixture(t)
	u, p := f.unit(), f.policy(t)
	u.JobDir, p.Discards = "", nil
	f.discard(t, nil, "job:notes.md")
	if v := EvaluateHand(context.Background(), u, p); v.Kind != Reap {
		t.Fatalf("verdict %s, checks %+v; want reap", v.Kind, v.Checks)
	}
	f.discard(t, nil, "job:../notes.md")
	wantKeptNaming(t, EvaluateHand(context.Background(), u, p), "job:../notes.md")
}

// FindJobDir says gone only when the jobs root was listed and holds no match.
func TestFindJobDir(t *testing.T) {
	const id = "abcdef12-3456-4789-8abc-def012345678"
	root := t.TempDir()
	want := func(step, jobsRoot, id, dir string, gone bool) {
		t.Helper()
		if d, g := FindJobDir(jobsRoot, id); d != dir || g != gone {
			t.Errorf("%s: FindJobDir = %q, %v; want %q, %v", step, d, g, dir, gone)
		}
	}
	want("no match", root, id, "", true)
	for _, bad := range []string{"", ".", "..", "a/b"} {
		want("id "+bad, root, bad, "", false)
	}
	want("no root", "", id, "", false)
	want("missing root", filepath.Join(root, "missing"), id, "", false)

	short := filepath.Join(root, id[:8])
	if err := os.Mkdir(short, 0o700); err != nil {
		t.Fatal(err)
	}
	want("one match", root, id, short, false)
	full := filepath.Join(root, id)
	if err := os.Mkdir(full, 0o700); err != nil {
		t.Fatal(err)
	}
	want("two matches", root, id, full, false)
}

// The patch goes with the discarded files. A changed or missing one keeps
// the unit, unless the kept set already holds it.
func TestDiscardPatchFile(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.instance, "a.txt"), "a\n")
	patch := filepath.Join(f.instance, "work.patch")
	writeFile(t, patch, "diff\n")
	sum, size, err := HashDiscardPatch(f.instance, "work.patch")
	if err != nil || sum != sumOf("diff\n") || size != 5 {
		t.Fatalf("hash %s %d %v", sum, size, err)
	}
	f.discard(t, &DiscardPatch{Path: "work.patch", SHA256: sum}, "a.txt")
	wantReleased(t, f.evaluate(t), "a.txt", "work.patch")

	writeFile(t, patch, "other\n")
	v := f.evaluate(t)
	wantKeptNaming(t, v, "work.patch")
	if cs := checksNamed(v, CheckNamedFiles); len(cs) != 1 || !strings.Contains(cs[0].Evidence, "as its patch and changed since it was recorded") {
		t.Fatalf("named-files keeps %+v", cs)
	}

	if err := os.Remove(patch); err != nil {
		t.Fatal(err)
	}
	wantKeptNaming(t, f.evaluate(t), "work.patch")
	p := f.policy(t)
	p.Discards.PatchHeld = func(_ Unit, got DiscardPatch) bool { return got.Path == "work.patch" && got.SHA256 == sum }
	wantReleased(t, Evaluate(context.Background(), f.unit(), p), "a.txt")

	if _, _, err := HashDiscardPatch(f.instance, "job:p"); err == nil {
		t.Error("a patch in the job directory was taken")
	}
	if _, _, err := HashDiscardPatch(f.instance, "tools"); err == nil {
		t.Error("a directory was taken as a patch")
	}
}

// A file added to a released directory after the rule's read keeps the unit
// at the re-read, so nothing nobody saw goes with the instance.
func TestDiscardRereadSeesAFileAddedToAReleasedDirectory(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.clone, "out", "a.txt"), "a\n")
	f.discard(t, nil, "tools/app/out")
	p := f.policy(t)
	v := Evaluate(context.Background(), f.unit(), p)
	wantReleased(t, v, "tools/app/out/a.txt")
	reread := func() []string {
		return p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil).RuleDifferences(v)
	}
	if d := reread(); len(d) != 0 {
		t.Fatalf("an unchanged unit: %q", d)
	}
	writeFile(t, filepath.Join(f.clone, "out", "b.txt"), "b\n")
	if d := reread(); len(d) == 0 {
		t.Fatal("the re-read saw no change")
	}
}

// Staging a released change after the rule's read is a difference, since a
// discard releases only what is in the work tree.
func TestDiscardRereadSeesAChangeStagedSince(t *testing.T) {
	f := newDiscardFixture(t)
	writeFile(t, filepath.Join(f.clone, "README"), "changed\n")
	f.discard(t, nil, "tools/app/README")
	p := f.policy(t)
	v := Evaluate(context.Background(), f.unit(), p)
	wantReleased(t, v, "tools/app/README")
	gitRun(t, f.clone, "add", "README")
	if d := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil).RuleDifferences(v); len(d) == 0 {
		t.Fatal("the re-read saw no change")
	}
}

// undiscarded leaves out only the status entries the rule released, and only
// while each is still what the rule released.
func TestDiscardReleaseUndiscarded(t *testing.T) {
	inst := t.TempDir()
	writeFile(t, filepath.Join(inst, "w", "a b.txt"), "a\n")
	writeFile(t, filepath.Join(inst, "w", "out", "x"), "x\n")
	status := []string{"untracked a b.txt", "untracked out/", "changed gone.txt", "changed kept.txt"}
	if got := (DiscardRelease{}).undiscarded(inst, "w", status); !reflect.DeepEqual(got, status) {
		t.Fatalf("with no record %q", got)
	}
	d := DiscardRelease{Record: &DiscardRecord{}, Files: []string{"w/a b.txt", "w/out/x"}, Deleted: []string{"w/gone.txt"}, dirs: []string{"w/out"}}
	if got := d.undiscarded(inst, "w", status); !reflect.DeepEqual(got, []string{"changed kept.txt"}) {
		t.Fatalf("left %q", got)
	}
	if got := d.undiscarded(inst, "other", status); !reflect.DeepEqual(got, status) {
		t.Fatalf("in another worktree %q", got)
	}

	// Staged, renamed or unmerged since the rule's read: the move would take
	// the work tree's file and lose the index's.
	since := []string{"staged a b.txt", "renamed a b.txt", "unmerged a b.txt"}
	if got := d.undiscarded(inst, "w", since); !reflect.DeepEqual(got, since) {
		t.Fatalf("staged since: left %q", got)
	}
	// A file added to a released directory, and a deleted file written again,
	// aren't among the files the move takes.
	writeFile(t, filepath.Join(inst, "w", "out", "new"), "new\n")
	writeFile(t, filepath.Join(inst, "w", "gone.txt"), "back\n")
	if got, want := d.undiscarded(inst, "w", status), []string{"untracked out/", "changed gone.txt", "changed kept.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("added since: left %q, want %q", got, want)
	}
}

// Discarded files move under discarded/ with their own due date, whatever
// the keep record's review day says, and one both records name goes to
// files/ alone.
func TestKeptMoveDiscarded(t *testing.T) {
	inst := keptInstance(t, map[string]string{"keep.csv": "k\n", "gone/a.txt": "a\n", "work.patch": "diff\n"})
	job := keptInstance(t, map[string]string{"notes.md": "n\n"})
	k := testKeptSet(t)
	now := time.Date(2026, 11, 21, 8, 0, 0, 0, time.UTC)
	created := now.Add(-time.Hour)
	files := []KeepFile{{Path: "keep.csv", SHA256: sumOf("k\n")}}
	m := KeptMove{
		Base: Base{Instance: inst, JobDir: job}, Instance: "ws-1", Created: created,
		Keep: &KeepRecord{Schema: KeepSchema, Files: files}, Files: files, Review: now.Add(24 * time.Hour),
		Discarded: []string{"gone/a.txt", "job:notes.md", "keep.csv", "work.patch"},
		Patch:     &DiscardPatch{Path: "work.patch", SHA256: sumOf("diff\n")},
		Now:       now, Window: 30 * 24 * time.Hour,
	}

	bad := m
	bad.Patch = &DiscardPatch{Path: "work.patch", SHA256: sumOf("other\n")}
	var refusal *KeptRefusal
	if _, err := k.Move(context.Background(), bad); !errors.As(err, &refusal) || !strings.Contains(refusal.Evidence, "changed since it was recorded") {
		t.Fatalf("a changed patch: %v", err)
	}
	small := k
	small.MaxBytes = 3
	only := m
	only.Files, only.Keep = nil, nil
	if _, err := small.Move(context.Background(), only); !errors.As(err, &refusal) || !strings.Contains(refusal.Evidence, "the discard record names would pass it") {
		t.Fatalf("over the limit: %v", err)
	}
	if got := storeFiles(t, k.Dir); len(got) != 0 {
		t.Fatalf("refused moves left %q", got)
	}

	dir, err := k.Move(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{
		"files/keep.csv": "k\n", "discarded/gone/a.txt": "a\n", "discarded/job:/notes.md": "n\n", "discarded/work.patch": "diff\n",
	} {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil || string(b) != body {
			t.Errorf("%s: %q %v", p, b, err)
		}
	}
	rec := readEntry(t, dir)
	if len(rec.Files) != 1 || len(rec.Discarded) != 3 || !rec.Due.Equal(now.Add(24*time.Hour)) || !rec.DiscardedDue.Equal(now.Add(30*24*time.Hour)) {
		t.Fatalf("entry %+v", rec)
	}

	// A later pass finds what an earlier one moved, for the same instance
	// only, and only while the copy is intact.
	any := func(KeptEntryFile) bool { return true }
	if got, err := k.HeldDiscard("ws-1", created, any); err != nil || got != dir {
		t.Fatalf("held %q %v, want %s", got, err, dir)
	}
	if got, _ := k.HeldDiscard("ws-1", created.Add(time.Second), any); got != "" {
		t.Fatalf("a re-made instance's discard is held by %q", got)
	}
	if got, _ := k.HeldDiscard("ws-1", time.Time{}, any); got != "" {
		t.Fatalf("an instance with no creation time matched %q", got)
	}
	if got, _ := k.HeldDiscard("ws-1", created, func(f KeptEntryFile) bool { return f.Path == "other" }); got != "" {
		t.Fatalf("an unmatched file is held by %q", got)
	}
}
