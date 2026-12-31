package removal

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/testutil/ownargs"
)

// pidStart is the start time the pid record tests give their records.
var pidStart = time.Date(2026, 11, 20, 13, 10, 4, 250000000, time.UTC)

func samplePidRecord(pid int) PidRecord {
	return PidRecord{PID: pid, Started: pidStart, Command: "koto", Purpose: "watch for review comments", WrittenAt: pidStart.Add(time.Second)}
}

// pidBytes is a record as WritePidRecord would encode it, for writing
// through the ledger by hand with another writer or another shape.
func pidBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

func TestWritePidRecordWritesThroughTheLedger(t *testing.T) {
	f := newMarkFixture(t)
	r := samplePidRecord(4242)
	if err := WritePidRecord(f.ledger, f.instance, r); err != nil {
		t.Fatalf("WritePidRecord: %v", err)
	}
	p := filepath.Join(f.instance, ".niwa", "pids", "4242.json")
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("record mode %v, want 0600", info.Mode().Perm())
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"schema", "pid", "started", "command", "purpose", "written_at"} {
		if _, ok := fields[k]; !ok {
			t.Errorf("record has no %q: %s", k, b)
		}
	}
	if fields["schema"] != PidSchema {
		t.Errorf("schema %v, want %s", fields["schema"], PidSchema)
	}
	l, err := f.ledger.Load(f.instance)
	if err != nil {
		t.Fatal(err)
	}
	e, err := l.Verify("pids/4242.json", b)
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	if e.Writer != WriterHelper || e.Bytes != int64(len(b)) || !e.WrittenAt.Equal(r.WrittenAt) {
		t.Errorf("ledger entry %+v", e)
	}
	got := ReadPidRecords(f.ledger, f.instance)
	if len(got) != 1 || got[0].PID != 4242 || !got[0].Started.Equal(pidStart) || got[0].Purpose != r.Purpose || got[0].Command != "koto" {
		t.Fatalf("ReadPidRecords = %+v", got)
	}
}

// A ledger that can't be written leaves no record behind.
func TestWritePidRecordLedgerBlockedLeavesNoRecord(t *testing.T) {
	f := newMarkFixture(t)
	// The ledger directory's place is taken by a file.
	if err := os.MkdirAll(filepath.Dir(f.ledger.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.ledger.Dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WritePidRecord(f.ledger, f.instance, samplePidRecord(4242)); err == nil {
		t.Fatal("WritePidRecord succeeded with the ledger blocked")
	}
	entries, _ := os.ReadDir(filepath.Join(f.instance, ".niwa", "pids"))
	if len(entries) != 0 {
		t.Fatalf("pids holds %v after a blocked ledger write", entries)
	}
}

func TestWritePidRecordRefusesALinkOrAFileForItsDirectories(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, f markFixture){
		"pids is a symlink": func(t *testing.T, f markFixture) {
			if err := os.Symlink(t.TempDir(), filepath.Join(f.instance, ".niwa", "pids")); err != nil {
				t.Fatal(err)
			}
		},
		"pids is a file": func(t *testing.T, f markFixture) {
			if err := os.WriteFile(filepath.Join(f.instance, ".niwa", "pids"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		".niwa is a symlink": func(t *testing.T, f markFixture) {
			real := filepath.Join(t.TempDir(), "niwa")
			if err := os.Rename(filepath.Join(f.instance, ".niwa"), real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, filepath.Join(f.instance, ".niwa")); err != nil {
				t.Fatal(err)
			}
		},
		".niwa is a file": func(t *testing.T, f markFixture) {
			if err := os.RemoveAll(filepath.Join(f.instance, ".niwa")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.instance, ".niwa"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMarkFixture(t)
			// The ledger exists and is readable before the setup, so a
			// refusal is the directory's and not the instance's.
			setup(t, f)
			if err := WritePidRecord(f.ledger, f.instance, samplePidRecord(4242)); err == nil {
				t.Fatal("WritePidRecord succeeded")
			}
			if _, err := os.Stat(f.ledgerPath()); err == nil {
				b, _ := os.ReadFile(f.ledgerPath())
				if strings.Contains(string(b), "pids/4242.json") {
					t.Fatalf("a refused write left a ledger entry: %s", b)
				}
			}
		})
	}
}

// Every record that isn't one niwa helper wrote reads as absent.
func TestReadPidRecordsBadRecordsReadAsAbsent(t *testing.T) {
	writeVia := func(t *testing.T, f markFixture, name string, data []byte, w LedgerWriter) {
		t.Helper()
		if err := f.ledger.WriteRecord(f.instance, "pids/"+name, data, w, pidStart); err != nil {
			t.Fatal(err)
		}
	}
	good := func(t *testing.T) []byte {
		return pidBytes(t, map[string]any{"schema": PidSchema, "pid": 4242, "started": pidStart, "command": "koto", "purpose": "x", "written_at": pidStart})
	}
	for name, setup := range map[string]func(t *testing.T, f markFixture){
		"hand-written, no ledger entry": func(t *testing.T, f markFixture) {
			if err := os.MkdirAll(filepath.Join(f.instance, ".niwa", "pids"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.instance, ".niwa", "pids", "4242.json"), good(t), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"changed after its ledger entry": func(t *testing.T, f markFixture) {
			if err := WritePidRecord(f.ledger, f.instance, samplePidRecord(4242)); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(f.instance, ".niwa", "pids", "4242.json")
			b, _ := os.ReadFile(p)
			if err := os.WriteFile(p, []byte(strings.Replace(string(b), "koto", "kotO", 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"vouched for by another writer": func(t *testing.T, f markFixture) {
			writeVia(t, f, "4242.json", good(t), WriterPass)
		},
		"a symlink": func(t *testing.T, f markFixture) {
			writeVia(t, f, "real.json", good(t), WriterHelper)
			if err := os.Symlink("real.json", filepath.Join(f.instance, ".niwa", "pids", "4242.json")); err != nil {
				t.Fatal(err)
			}
		},
		"a FIFO": func(t *testing.T, f markFixture) {
			if err := os.MkdirAll(filepath.Join(f.instance, ".niwa", "pids"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(filepath.Join(f.instance, ".niwa", "pids", "4242.json"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"oversized": func(t *testing.T, f markFixture) {
			b := good(t)
			b = append(b[:len(b)-1], []byte(strings.Repeat(" ", maxRecordBytes))...)
			writeVia(t, f, "4242.json", b, WriterHelper)
		},
		"malformed": func(t *testing.T, f markFixture) {
			writeVia(t, f, "4242.json", []byte(`{"schema":"niwa.pid/v1","pid":`), WriterHelper)
		},
		"an unknown field": func(t *testing.T, f markFixture) {
			writeVia(t, f, "4242.json", pidBytes(t, map[string]any{"schema": PidSchema, "pid": 4242, "started": pidStart, "extra": 1}), WriterHelper)
		},
		"the wrong schema": func(t *testing.T, f markFixture) {
			writeVia(t, f, "4242.json", pidBytes(t, map[string]any{"schema": "niwa.pid/v2", "pid": 4242, "started": pidStart}), WriterHelper)
		},
		"named for another pid": func(t *testing.T, f markFixture) {
			writeVia(t, f, "4243.json", good(t), WriterHelper)
		},
		"no start time": func(t *testing.T, f markFixture) {
			writeVia(t, f, "4242.json", pidBytes(t, map[string]any{"schema": PidSchema, "pid": 4242}), WriterHelper)
		},
		"pids is a symlink": func(t *testing.T, f markFixture) {
			other := t.TempDir()
			if err := os.WriteFile(filepath.Join(other, "4242.json"), good(t), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, filepath.Join(f.instance, ".niwa", "pids")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMarkFixture(t)
			setup(t, f)
			if got := ReadPidRecords(f.ledger, f.instance); len(got) != 0 {
				t.Fatalf("ReadPidRecords = %+v, want none", got)
			}
		})
	}
}

// A bad record beside a good one doesn't take the good one with it.
func TestReadPidRecordsKeepsTheGoodBesideABadOne(t *testing.T) {
	f := newMarkFixture(t)
	if err := WritePidRecord(f.ledger, f.instance, samplePidRecord(100)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.instance, ".niwa", "pids", "200.json"), pidBytes(t, samplePidRecord(200)), 0o600); err != nil {
		t.Fatal(err)
	}
	got := ReadPidRecords(f.ledger, f.instance)
	if len(got) != 1 || got[0].PID != 100 {
		t.Fatalf("ReadPidRecords = %+v, want only pid 100", got)
	}
}

// A pid record is niwa's own and holds no work: it doesn't keep the unit
// as a file outside every repository. Anything else in pids does.
func TestEvaluateClassesThePidsDirectory(t *testing.T) {
	instance := t.TempDir()
	writeFile(t, filepath.Join(instance, ".niwa", "instance.json"), "{}")
	writeFile(t, filepath.Join(instance, ".niwa", "pids", "4242.json"), "{}")
	v := Evaluate(context.Background(), Unit{InstancePath: instance, Liveness: LivenessGone}, Policy{Processes: &Listing{}})
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want reap", v.Kind, v.Checks)
	}
	wantClass(t, v, ".niwa/pids/4242.json", ClassGenerated, "")

	for name, rel := range map[string]string{
		"a note":           ".niwa/pids/notes.txt",
		"a leftover temp":  ".niwa/pids/.4242.json.0a1b2c3d4e5f.tmp",
		"a nested record":  ".niwa/pids/sub/4242.json",
		"a top-level pids": "pids/4242.json",
	} {
		t.Run(name, func(t *testing.T) {
			instance := t.TempDir()
			writeFile(t, filepath.Join(instance, ".niwa", "instance.json"), "{}")
			writeFile(t, filepath.Join(instance, filepath.FromSlash(rel)), "work")
			v := Evaluate(context.Background(), Unit{InstancePath: instance, Liveness: LivenessGone}, Policy{Processes: &Listing{}})
			if v.Kind != Keep {
				t.Fatalf("verdict %s; want %s to keep the unit", v.Kind, rel)
			}
			found := false
			for _, c := range v.Checks {
				if c.Name == CheckOutside && strings.Contains(c.Evidence, "files outside every repository") {
					found = true
				}
			}
			if !found {
				t.Fatalf("checks %+v; want the outside check to keep %s", v.Checks, rel)
			}
		})
	}
}

// livenessChecks is the liveness check's keeps in v.
func livenessChecks(v Verdict) []Check {
	var out []Check
	for _, c := range v.Checks {
		if c.Name == CheckLiveness {
			out = append(out, c)
		}
	}
	return out
}

// A registered helper doesn't keep a stopped or gone unit; a reused pid, an
// unregistered process or a working session still keeps it.
func TestEvaluateLivenessLeavesOutRegisteredHelpers(t *testing.T) {
	ctx := context.Background()
	instance := t.TempDir()
	helper := Process{PID: 4242, Start: pidStart, Cwd: filepath.Join(instance, "tools")}
	reg := []PidRecord{samplePidRecord(4242)}
	reused := helper
	reused.Start = pidStart.Add(time.Hour)
	other := Process{PID: 4343, Start: pidStart, Cwd: instance}

	for name, tc := range map[string]struct {
		unit  Unit
		procs []Process
		keeps bool
	}{
		"stopped, marked, helper alone":   {Unit{Liveness: LivenessStopped, Marked: true, Helpers: reg}, []Process{helper}, false},
		"gone, helper alone":              {Unit{Liveness: LivenessGone, Helpers: reg}, []Process{helper}, false},
		"stopped, the pid reused":         {Unit{Liveness: LivenessStopped, Marked: true, Helpers: reg}, []Process{reused}, true},
		"stopped, no record":              {Unit{Liveness: LivenessStopped, Marked: true}, []Process{helper}, true},
		"stopped, helper and another one": {Unit{Liveness: LivenessStopped, Marked: true, Helpers: reg}, []Process{helper, other}, true},
		"working session":                 {Unit{Liveness: LivenessLive, Helpers: reg}, []Process{helper}, true},
	} {
		t.Run(name, func(t *testing.T) {
			u := tc.unit
			u.InstancePath = instance
			listing := &Listing{Procs: tc.procs}
			v := Evaluate(ctx, u, Policy{Processes: listing, ConfigError: os.ErrNotExist})
			got := livenessChecks(v)
			if (len(got) > 0) != tc.keeps {
				t.Fatalf("liveness keeps %+v; want keeps=%v", got, tc.keeps)
			}
			if len(listing.Procs) != len(tc.procs) {
				t.Fatal("the rule changed the pass's listing")
			}
		})
	}
	// A working session's verdict is the same with the records as without.
	listing := &Listing{Procs: []Process{helper}}
	with := livenessChecks(Evaluate(ctx, Unit{InstancePath: instance, Liveness: LivenessLive, Helpers: reg}, Policy{Processes: listing, ConfigError: os.ErrNotExist}))
	without := livenessChecks(Evaluate(ctx, Unit{InstancePath: instance, Liveness: LivenessLive}, Policy{Processes: listing, ConfigError: os.ErrNotExist}))
	if len(with) != len(without) || with[0].Evidence != without[0].Evidence {
		t.Fatalf("working session: with records %+v, without %+v", with, without)
	}
}

func TestListingWithoutHelpersKeepsAFailedOrMissingListing(t *testing.T) {
	reg := []PidRecord{samplePidRecord(4242)}
	var none *Listing
	if none.WithoutHelpers(reg) != nil {
		t.Error("a nil listing came back non-nil")
	}
	failed := &Listing{Err: os.ErrDeadlineExceeded}
	if got := failed.WithoutHelpers(reg); got.Err == nil {
		t.Error("a failed listing lost its error")
	}
}

// The process niwa helper reads and the pass's listing agree on a real
// process's start time to the nanosecond, so a record made from one matches
// the process in the other.
func TestReadProcessMatchesTheListing(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	// /proc gives a working directory resolved, and TMPDIR may be a link.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "30")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep: ", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	ownargs.Wait(t, cmd)
	env := NewProcessEnv(os.Getenv("PATH"), t.TempDir())
	info, err := env.ReadProcess(context.Background(), cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if info.PPID != os.Getpid() || info.Cwd != dir || filepath.Base(info.Command) != "sleep" {
		t.Fatalf("ReadProcess = %+v", info)
	}
	l := env.ListProcesses(context.Background())
	if l.Err != nil {
		t.Fatal(l.Err)
	}
	var found *Process
	for i := range l.Procs {
		if l.Procs[i].PID == cmd.Process.Pid {
			found = &l.Procs[i]
		}
	}
	if found == nil || !found.Start.Equal(info.Start) {
		t.Fatalf("listing has %+v; ReadProcess started %v", found, info.Start)
	}
	reg := []PidRecord{{PID: info.PID, Started: info.Start}}
	for _, p := range l.WithoutHelpers(reg).Procs {
		if p.PID == cmd.Process.Pid {
			t.Fatal("the registered process is still in the listing")
		}
	}
	if _, err := env.ReadProcess(context.Background(), 1<<22+7); err != ErrNoProcess {
		t.Errorf("a missing pid read %v, want ErrNoProcess", err)
	}
}
