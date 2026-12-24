package removal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// keepAt is a valid keep record for the fixture's instance written at at,
// with the extra members given.
func keepAt(at time.Time, extra map[string]any) map[string]any {
	r := map[string]any{
		"schema":     KeepSchema,
		"instance":   "ws-1",
		"owner":      "dana",
		"reason":     "benchmark results",
		"written":    at.UTC().Format(time.DateOnly),
		"written_at": at.UTC().Format(time.RFC3339Nano),
	}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

// writeKeep writes r as the instance's .niwa/keep.json.
func writeKeep(t *testing.T, instance string, r map[string]any) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(instance, ".niwa", "keep.json"), string(b))
}

// keepHoldCheck is the hold check's keep for the keep record, if any.
func keepHoldCheck(v Verdict) (Check, bool) {
	for _, c := range checksNamed(v, CheckHold) {
		if strings.HasPrefix(c.Evidence, EvidenceKeepHold) {
			return c, true
		}
	}
	return Check{}, false
}

func wantKeepUnreadable(t *testing.T, v Verdict, why string) {
	t.Helper()
	if v.Kind == Reap {
		t.Fatalf("a unit whose keep record doesn't count was reaped")
	}
	for _, c := range checksNamed(v, CheckRecords) {
		if len(c.Paths) == 1 && c.Paths[0] == KeepRecordPath && strings.Contains(c.Evidence, "keep record could not be read") {
			if !strings.Contains(c.Evidence, why) {
				t.Fatalf("records keep %q, want it to say %q", c.Evidence, why)
			}
			if _, held := keepHoldCheck(v); held {
				t.Fatalf("a keep record that doesn't count still holds: %+v", v.Checks)
			}
			return
		}
	}
	t.Fatalf("no records keep names the keep record; checks %+v", v.Checks)
}

// Each way a keep record can fail to read keeps the unit under the records
// check, with the record and the reason named, and holds nothing.
func TestKeepRecordReaderFailuresKeep(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name  string
		write func(t *testing.T, instance string)
		why   string
	}{
		{"symlink", func(t *testing.T, instance string) {
			target := filepath.Join(t.TempDir(), "keep.json")
			b, _ := json.Marshal(keepAt(now, nil))
			writeFile(t, target, string(b))
			if err := os.MkdirAll(filepath.Join(instance, ".niwa"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(instance, ".niwa", "keep.json")); err != nil {
				t.Fatal(err)
			}
		}, "is a symlink"},
		{"fifo", func(t *testing.T, instance string) {
			if err := os.MkdirAll(filepath.Join(instance, ".niwa"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := unix.Mkfifo(filepath.Join(instance, ".niwa", "keep.json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "not a regular file"},
		{"oversize", func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(now, map[string]any{"reason": strings.Repeat("x", maxKeepBytes)}))
		}, "larger than"},
		{"malformed", func(t *testing.T, instance string) {
			writeFile(t, filepath.Join(instance, ".niwa", "keep.json"), "{not json")
		}, "does not parse"},
		{"another schema", func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(now, map[string]any{"schema": "niwa.keep/v2"}))
		}, "unknown schema name"},
		{"unknown field", func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(now, map[string]any{"extra": true}))
		}, "does not parse"},
		{"an in_brief file", func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(now, map[string]any{"files": []any{
				map[string]any{"path": "notes.md", "sha256": "00", "bytes": 1, "in_brief": true},
			}}))
		}, "does not parse"},
		{"another instance", func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(now, map[string]any{"instance": "ws-2"}))
		}, "another instance"},
		{"no written_at", func(t *testing.T, instance string) {
			r := keepAt(now, nil)
			delete(r, "written_at")
			writeKeep(t, instance, r)
		}, "no written_at"},
		{"a bad review date", func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(now, map[string]any{"review": "next week"}))
		}, "not a YYYY-MM-DD date"},
		{"an unknown protects value", func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(now, map[string]any{"protects": []string{"everything"}}))
		}, "unknown protects value"},
		{"a brief with no time", func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(now, map[string]any{"brief": map[string]any{}}))
		}, "brief carries no written_at"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.write(t, f.instance)
			v := Evaluate(context.Background(), f.unit(), f.policy(t))
			wantKeepUnreadable(t, v, tc.why)
			if v.Keep.Err == nil || v.Keep.Record != nil {
				t.Fatalf("verdict's keep read %+v, want an error and no record", v.Keep)
			}
		})
	}
}

func TestKeepRecordOfAnotherOwnerKeeps(t *testing.T) {
	f := newFixture(t)
	writeKeep(t, f.instance, keepAt(time.Now(), nil))
	prev := currentUID
	currentUID = func() int { return prev() + 1 }
	defer func() { currentUID = prev }()
	// .niwa itself is now another user's too, so the records check keeps
	// on the directory, before the record is ever opened.
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	if v.Kind == Reap {
		t.Fatal("a unit whose keep record isn't the user's was reaped")
	}
	if v.Keep.Err == nil {
		t.Fatalf("keep read %+v, want an error", v.Keep)
	}
}

// The hold forms: protects naming instance, and the earlier form with
// neither protects nor files. Each holds the unit whatever else is true of
// it, naming the record with its owner and reason, scrubbed.
func TestKeepRecordHoldForms(t *testing.T) {
	now := time.Now()
	for name, extra := range map[string]map[string]any{
		"protects instance":                {"protects": []string{ProtectsInstance}},
		"no protects and no files":         nil,
		"protects instance and build_tree": {"protects": []string{ProtectsBuildTree, ProtectsInstance}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			writeKeep(t, f.instance, keepAt(now, extra))
			v := Evaluate(context.Background(), f.unit(), f.policy(t))
			if v.Kind == Reap {
				t.Fatal("a held unit was reaped")
			}
			c, ok := keepHoldCheck(v)
			if !ok {
				t.Fatalf("no keep record hold; checks %+v", v.Checks)
			}
			if want := "held by keep record (owner dana): benchmark results"; c.Evidence != want {
				t.Fatalf("hold evidence %q, want %q", c.Evidence, want)
			}
			if c.Class != KeepHeld || c.Hold == nil || c.Hold.Owner != "dana" || c.Hold.Reason != "benchmark results" {
				t.Fatalf("hold keep %+v", c)
			}
			if len(c.Paths) != 1 || c.Paths[0] != KeepRecordPath {
				t.Fatalf("hold names %q, want the keep record", c.Paths)
			}
		})
	}
}

// A hold keeps the unit with nothing else to keep it, so it must be the
// verdict's only check. The record names a file, so neither of the two counts
// as loose, and the file's hash matches, so the named-files check passes too.
// A record that names no file is itself a loose file, which keeps the unit
// without the hold.
func TestKeepRecordHoldAloneKeeps(t *testing.T) {
	f := newFixture(t)
	writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{
		"protects": []string{ProtectsInstance, ProtectsFiles},
		"files":    []any{map[string]any{"path": "bench/results.csv", "sha256": sumOf("a,b\n"), "bytes": 4}},
	}))
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	if v.Kind != Keep {
		t.Fatalf("verdict %s, checks %+v; want keep", v.Kind, v.Checks)
	}
	if len(v.Checks) != 1 {
		t.Fatalf("checks %+v, want the hold alone", v.Checks)
	}
	if c := v.Checks[0]; c.Name != CheckHold || c.Evidence != "held by keep record (owner dana): benchmark results" {
		t.Fatalf("kept by %+v, want the keep record's hold", c)
	}
}

func TestKeepRecordHoldEvidenceIsScrubbed(t *testing.T) {
	f := newFixture(t)
	owner, reason := "dana\x1b[31m", "token ghp_"+strings.Repeat("a", 36)+"\nsecond line"
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{"owner": owner, "reason": reason}))
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	c, ok := keepHoldCheck(v)
	if !ok {
		t.Fatalf("no keep record hold; checks %+v", v.Checks)
	}
	want := "held by keep record (owner " + ScrubEvidence(owner, keepEvidenceMax) + "): " + ScrubEvidence(reason, keepEvidenceMax)
	if c.Evidence != want {
		t.Fatalf("hold evidence %q, want %q", c.Evidence, want)
	}
	if strings.Contains(c.Evidence, "\x1b") || strings.Contains(c.Evidence, "\n") {
		t.Fatalf("hold evidence %q carries a control character", c.Evidence)
	}
}

// A record that protects only build trees, or only files, is no hold.
func TestKeepRecordWithoutInstanceIsNoHold(t *testing.T) {
	f := newFixture(t)
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{"protects": []string{ProtectsBuildTree}}))
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	if c, ok := keepHoldCheck(v); ok {
		t.Fatalf("a build_tree-only record holds: %+v", c)
	}
	// The record is still a file outside every repository: it keeps the
	// unit as it did before niwa read it.
	if v.Kind == Reap {
		t.Fatal("a unit with a keep record was reaped")
	}
}

// Past its review day a hold still keeps, shown due; before it, not due.
func TestKeepRecordReviewDate(t *testing.T) {
	now := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		review string
		due    bool
	}{
		{"2026-11-21", true},
		{"2026-11-23", false},
	} {
		t.Run(tc.review, func(t *testing.T) {
			f := newFixture(t)
			writeKeep(t, f.instance, keepAt(now.Add(-48*time.Hour), map[string]any{"review": tc.review}))
			p := f.policy(t)
			p.Now = now
			v := Evaluate(context.Background(), f.unit(), p)
			if v.Kind == Reap {
				t.Fatal("a held unit was reaped")
			}
			c, ok := keepHoldCheck(v)
			if !ok {
				t.Fatalf("no keep record hold; checks %+v", v.Checks)
			}
			want, _ := time.Parse(time.DateOnly, tc.review)
			if !c.Review.Equal(want) || c.Due != tc.due {
				t.Fatalf("hold review %v due %v, want %v due %v", c.Review, c.Due, want, tc.due)
			}
			if c.Hold == nil || !c.Hold.Review.Equal(want) {
				t.Fatalf("hold %+v, want review %v", c.Hold, want)
			}
		})
	}
}

// A session that worked after the record was written ends the hold; the
// files the record names still keep the unit.
func TestKeepRecordHoldEndedByLaterWork(t *testing.T) {
	f := newFixture(t)
	written := time.Now().Add(-time.Hour)
	writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
	writeKeep(t, f.instance, keepAt(written, map[string]any{
		"protects": []string{ProtectsInstance, ProtectsFiles},
		"files":    []any{map[string]any{"path": "bench/results.csv", "sha256": "00", "bytes": 4}},
	}))
	u := f.unit()

	u.Sessions = []SessionFacts{{ID: "s1", Activity: written.Add(-time.Minute)}}
	v := Evaluate(context.Background(), u, f.policy(t))
	if _, ok := keepHoldCheck(v); !ok {
		t.Fatalf("work before the record ended its hold; checks %+v", v.Checks)
	}

	for name, facts := range map[string]SessionFacts{
		"a person's turn":     {ID: "s1", Activity: written.Add(time.Minute)},
		"an unattributed one": {ID: "s1", UnattributedActivity: written.Add(time.Minute)},
	} {
		t.Run(name, func(t *testing.T) {
			u.Sessions = []SessionFacts{facts}
			v := Evaluate(context.Background(), u, f.policy(t))
			if c, ok := keepHoldCheck(v); ok {
				t.Fatalf("work after the record left its hold in place: %+v", c)
			}
			if _, _, held := KeepRecordHold(f.instance, "", u.Sessions); held {
				t.Fatal("KeepRecordHold still holds after later work")
			}
			named := checksNamed(v, CheckNamedFiles)
			if len(named) != 1 || len(named[0].Paths) != 1 || named[0].Paths[0] != "bench/results.csv" {
				t.Fatalf("named-files keeps %+v, want bench/results.csv", named)
			}
			if v.Kind == Reap {
				t.Fatal("a unit with a named file was reaped")
			}
		})
	}
}

// Every file the record names is resolved on the read: one that exists
// keeps the unit, named; a missing one keeps it too; a path through a link,
// or one with "..", keeps it as unreadable with the path named; a "job:"
// path resolves in the unit's own job directory.
func TestKeepRecordNamedFiles(t *testing.T) {
	f := newFixture(t)
	jobDir := filepath.Join(filepath.Dir(f.instance), "jobs", "s1")
	writeFile(t, filepath.Join(jobDir, "notes.md"), "notes\n")
	writeFile(t, filepath.Join(f.instance, "bench", "results.csv"), "a,b\n")
	outside := filepath.Join(t.TempDir(), "secret")
	writeFile(t, outside, "elsewhere\n")
	if err := os.Symlink(outside, filepath.Join(f.instance, "link")); err != nil {
		t.Fatal(err)
	}
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{
		"protects": []string{ProtectsFiles},
		"files": []any{
			map[string]any{"path": "bench/results.csv", "sha256": "aa", "bytes": 4},
			map[string]any{"path": "job:notes.md", "sha256": "bb", "bytes": 6},
			map[string]any{"path": "gone.txt", "sha256": "cc", "bytes": 1},
			map[string]any{"path": "link", "sha256": "dd", "bytes": 10},
			map[string]any{"path": "../escape", "sha256": "ee", "bytes": 1},
		},
	}))
	before := snapshot(t, filepath.Dir(outside))
	u := f.unit()
	u.JobDir = jobDir
	v := Evaluate(context.Background(), u, f.policy(t))
	if v.Kind == Reap {
		t.Fatal("a unit with named files was reaped")
	}
	if _, ok := keepHoldCheck(v); ok {
		t.Fatal("a files-only record holds")
	}
	var present, missing []string
	for _, c := range checksNamed(v, CheckNamedFiles) {
		if strings.Contains(c.Evidence, "missing") {
			missing = append(missing, c.Paths...)
		} else {
			present = append(present, c.Paths...)
		}
	}
	if strings.Join(present, ",") != "bench/results.csv,job:notes.md" || strings.Join(missing, ",") != "gone.txt" {
		t.Fatalf("named present %q missing %q", present, missing)
	}
	unreadable := map[string]string{}
	for _, c := range checksNamed(v, CheckRecords) {
		if c.Class != KeepCouldNotCheck {
			t.Errorf("unresolved path keep %+v isn't could-not-check", c)
		}
		for _, p := range c.Paths {
			unreadable[p] = c.Evidence
		}
	}
	if !strings.Contains(unreadable["link"], "is a symlink") || !strings.Contains(unreadable["../escape"], `".."`) {
		t.Fatalf("records keeps %v, want link and ../escape named", unreadable)
	}

	// The verdict carries the read for the kept-set move: each file's
	// resolved path, recorded hash and size.
	if len(v.Keep.Files) != 5 {
		t.Fatalf("verdict keep files %+v", v.Keep.Files)
	}
	first, job := v.Keep.Files[0], v.Keep.Files[1]
	if first.Resolved != filepath.Join(f.instance, "bench", "results.csv") || first.SHA256 != "aa" || first.Bytes != 4 {
		t.Fatalf("first file %+v", first)
	}
	if job.Resolved != filepath.Join(jobDir, "notes.md") {
		t.Fatalf("job file resolved to %q", job.Resolved)
	}
	if !v.Keep.Files[2].Missing() || v.Keep.Files[3].Err == nil || v.Keep.Files[3].Missing() {
		t.Fatalf("missing and link files %+v %+v", v.Keep.Files[2], v.Keep.Files[3])
	}
	if after := snapshot(t, filepath.Dir(outside)); after != before {
		t.Fatal("the file a link names was changed")
	}
}

// Each read resolves the paths again: a named file swapped for a link
// after one read is refused on the next.
func TestKeepRecordResolvesOnEveryRead(t *testing.T) {
	f := newFixture(t)
	p := filepath.Join(f.instance, "bench", "results.csv")
	writeFile(t, p, "a,b\n")
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{
		"files": []any{map[string]any{"path": "bench/results.csv", "sha256": "aa", "bytes": 4}},
	}))
	base := Base{Instance: f.instance}
	if k := ReadKeep(base); k.Err != nil || k.Files[0].Err != nil {
		t.Fatalf("first read %+v", k)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "x"), p); err != nil {
		t.Fatal(err)
	}
	if k := ReadKeep(base); k.Files[0].Err == nil || !strings.Contains(k.Files[0].Err.Error(), "symlink") {
		t.Fatalf("second read %+v, want the link refused", k.Files[0])
	}
}

// A named path no move may take is refused at the read, there or not, and
// keeps the unit as held; the record's other files still read.
func TestKeepRecordNamingOwnFiles(t *testing.T) {
	f := newFixture(t)
	writeFile(t, filepath.Join(f.instance, "results.csv"), "a,b\n")
	own := []string{".niwa/instance.json", ".niwa/keep.json", "tools/app/.git/config", "job:timeline.jsonl"}
	files := []any{map[string]any{"path": "results.csv", "sha256": "aa", "bytes": 4}}
	for _, p := range own {
		files = append(files, map[string]any{"path": p, "sha256": "aa", "bytes": 1})
	}
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{"files": files}))
	k := ReadKeep(Base{Instance: f.instance, JobDir: t.TempDir()})
	if k.Err != nil || k.Files[0].Err != nil {
		t.Fatalf("read %+v", k)
	}
	checks := keepRecordChecks(&k)
	if len(checks) != len(own) {
		t.Fatalf("checks %+v, want one for each of %q", checks, own)
	}
	for i, p := range own {
		if c := checks[i]; c.Class != KeepHeld || c.Paths[0] != p || !strings.Contains(c.Evidence, "the keep record names") {
			t.Errorf("%s: check %+v", p, c)
		}
	}
}

// A name the directory doesn't list gives the listed name of the same file.
// A hard link reached from beside the directory stands in, on any disk, for
// the second spelling only some file systems open.
func TestDirNamesListsAnotherSpelling(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "in", "state.json"), "{}")
	if err := os.Link(filepath.Join(dir, "in", "state.json"), filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	names := dirNames{}
	if got, err := names.listed(filepath.Join(dir, "in"), "../alias"); err != nil || got != "state.json" {
		t.Errorf("listed %q %v, want state.json", got, err)
	}
	if _, err := names.listed(filepath.Join(dir, "in"), "gone"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing name: %v", err)
	}
	if _, err := names.listed(filepath.Join(dir, "none"), "gone"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing directory: %v", err)
	}
}

// Thousands of names in one directory, some not there, list it once.
func TestKeepRecordNamingManyFiles(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 4000; i += 2 {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("f%d", i)), "")
	}
	names := dirNames{}
	for i := range 4000 {
		p := fmt.Sprintf("f%d", i)
		if err := names.checkMovable(Base{Instance: dir}, p); err != nil {
			t.Fatal(err)
		}
	}
	if len(names) != 1 {
		t.Fatalf("listed %d directories, want one", len(names))
	}
}

// protects build_tree keeps the trim out of every build tree of the unit,
// and so does a keep record that doesn't count.
func TestKeepRecordProtectsBuildTrees(t *testing.T) {
	for name, tc := range map[string]struct {
		write  func(t *testing.T, instance string)
		reason string
	}{
		"build_tree": {func(t *testing.T, instance string) {
			writeKeep(t, instance, keepAt(time.Now(), map[string]any{"protects": []string{ProtectsBuildTree}}))
		}, TrimKeptProtected},
		"unreadable": {func(t *testing.T, instance string) {
			writeFile(t, filepath.Join(instance, ".niwa", "keep.json"), "{")
		}, TrimKeptKeepUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			f := trimFixture(t)
			tc.write(t, f.instance)
			v := Evaluate(context.Background(), f.stoppedUnit(), f.trimPolicy(t))
			wantTrim(t, v)
			wantTrimKept(t, v, "tools/app/dist/", tc.reason)
			wantTrimKept(t, v, "tools/app/target/", tc.reason)
		})
	}

	// A record that doesn't protect build trees leaves the trim alone.
	f := trimFixture(t)
	writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{"protects": []string{ProtectsInstance}}))
	v := Evaluate(context.Background(), f.stoppedUnit(), f.trimPolicy(t))
	wantTrim(t, v, "tools/app/dist/", "tools/app/target/")
}

// The freshness test compares the later of a file's modification and inode
// change times with the brief's time: equal is not newer, a nanosecond
// before is.
func TestBriefFreshnessBoundary(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "scratch.txt"), "x")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "scratch.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Join(dir, "scratch.txt"), &st); err != nil {
		t.Fatal(err)
	}
	last := lastChange(&st)
	if last.Before(old.Add(time.Minute)) {
		t.Fatalf("last change %v follows the modification time set back to %v, not the inode change", last, old)
	}
	base := Base{Instance: dir}
	if newerThanBrief(base, "scratch.txt", last) {
		t.Error("a file changed exactly at the brief's time counts as newer")
	}
	if !newerThanBrief(base, "scratch.txt", last.Add(-time.Nanosecond)) {
		t.Error("a file changed a nanosecond after the brief doesn't count as newer")
	}
	if newerThanBrief(base, "missing.txt", time.Time{}) {
		t.Error("a missing file counts as newer")
	}
}

// With a readable brief, job scratch and loose files older than it still
// keep the unit as unique, as they did before the brief was read; ones
// newer than it are named as newer than the brief.
func TestBriefReleasesNothingOlder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		brief time.Duration
		newer bool
	}{
		{"older than the brief", time.Hour, false},
		{"newer than the brief", -time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			jobDir := filepath.Join(filepath.Dir(f.instance), "jobs", "s1")
			writeFile(t, filepath.Join(jobDir, "scratch.txt"), "x")
			writeFile(t, filepath.Join(f.instance, "loose.txt"), "y")
			writeKeep(t, f.instance, keepAt(time.Now().Add(-2*time.Hour), map[string]any{
				"protects": []string{ProtectsFiles},
				"brief":    map[string]any{"written_at": time.Now().Add(tc.brief).UTC().Format(time.RFC3339Nano)},
			}))
			u := f.unit()
			u.JobDir = jobDir
			p := f.policy(t)
			p.JobScratchUnique = false
			v := Evaluate(context.Background(), u, p)
			if v.Kind == Reap {
				t.Fatal("a unit with scratch and a brief was reaped")
			}
			classOf := map[string]Class{}
			for _, pc := range v.Paths {
				classOf[pc.Path] = pc.Class
			}
			for _, path := range []string{"job:scratch.txt", "loose.txt"} {
				if classOf[path] != ClassUnique {
					t.Errorf("%s classed %v with a brief, want unique", path, classOf[path])
				}
			}
			var newer []string
			for _, c := range checksNamed(v, CheckOutside) {
				if strings.HasPrefix(c.Evidence, EvidenceNewerThanBrief) {
					newer = append(newer, c.Paths...)
				}
			}
			switch {
			case tc.newer && strings.Join(newer, ",") != "loose.txt,job:scratch.txt":
				t.Fatalf("named newer than the brief %q, want loose.txt and job:scratch.txt", newer)
			case !tc.newer && len(newer) > 0:
				t.Fatalf("files older than the brief named newer: %q", newer)
			}
		})
	}
}
