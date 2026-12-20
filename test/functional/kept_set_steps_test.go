package functional

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
)

// registerKeptSetSteps wires the steps the kept-set scenarios use: named
// files in a dispatch instance and the keep record naming them, the
// pre-removal command that changes one between the rule and the move, the
// kept set's entries, and a kept set on another volume.
func registerKeptSetSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a file "([^"]*)" holding "([^"]*)" is in the dispatch instance$`, aFileHoldingIsInTheDispatchInstance)
	ctx.Step(`^the file "([^"]*)" in the dispatch instance now holds "([^"]*)"$`, aFileHoldingIsInTheDispatchInstance)
	ctx.Step(`^the file "([^"]*)" is removed from the dispatch instance$`, theFileIsRemovedFromTheDispatchInstance)
	ctx.Step(`^the file "([^"]*)" in the dispatch instance holds "([^"]*)"$`, theFileInTheDispatchInstanceHolds)
	ctx.Step(`^the dispatch instance carries a keep record naming its files "([^"]*)"$`, theDispatchInstanceCarriesAKeepRecordNamingFiles)
	ctx.Step(`^the pre-removal command allows every removal$`, thePreRemovalCommandAllows)
	ctx.Step(`^the pre-removal command replaces "([^"]*)" with a link to "([^"]*)" under the home directory$`, thePreRemovalCommandSwapsALink)
	ctx.Step(`^the kept set holds "([^"]*)" from the dispatch instance with its recorded sha256$`, theKeptSetHolds)
	ctx.Step(`^the kept set holds no entry$`, theKeptSetHoldsNoEntry)
	ctx.Step(`^the kept set of the workspace is on another volume$`, func(ctx context.Context) (context.Context, error) {
		return theKeptSetIsOnAnotherVolume(ctx, false, false)
	})
	ctx.Step(`^the kept set of the workspace is on another volume attached read-only$`, func(ctx context.Context) (context.Context, error) {
		return theKeptSetIsOnAnotherVolume(ctx, true, false)
	})
	ctx.Step(`^the kept set of the workspace is on another volume smaller than the free-disk floor$`, func(ctx context.Context) (context.Context, error) {
		return theKeptSetIsOnAnotherVolume(ctx, false, true)
	})
}

// preRemovalScript is the pre-removal command the kept-set feature
// configures, under the home directory.
const preRemovalScript = "before-remove"

func aFileHoldingIsInTheDispatchInstance(ctx context.Context, rel, content string) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	p := filepath.Join(inst, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func theFileIsRemovedFromTheDispatchInstance(ctx context.Context, rel string) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	return os.Remove(filepath.Join(inst, filepath.FromSlash(rel)))
}

func theFileInTheDispatchInstanceHolds(ctx context.Context, rel, want string) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(inst, filepath.FromSlash(rel)))
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if string(b) != want {
		return fmt.Errorf("%s holds %q, want %q", rel, b, want)
	}
	return nil
}

// theDispatchInstanceCarriesAKeepRecordNamingFiles writes a keep record
// written an hour ago that protects files and names each of the
// comma-separated paths with its current sha256 and size.
func theDispatchInstanceCarriesAKeepRecordNamingFiles(ctx context.Context, paths string) error {
	return carryKeepRecordNamingFiles(ctx, paths, nil)
}

// carryKeepRecordNamingFiles is that step with extra members in the record.
func carryKeepRecordNamingFiles(ctx context.Context, paths string, extra map[string]any) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	var files []map[string]any
	for _, rel := range strings.Split(paths, ",") {
		rel = strings.TrimSpace(rel)
		b, err := os.ReadFile(filepath.Join(inst, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		files = append(files, map[string]any{"path": rel, "sha256": hex.EncodeToString(sum[:]), "bytes": len(b)})
	}
	record := map[string]any{"owner": "dana", "reason": "results", "protects": []string{"files"}, "files": files}
	for k, v := range extra {
		record[k] = v
	}
	members, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writeKeepRecord(inst, "1h", &godog.DocString{Content: string(members)})
}

func writePreRemovalScript(s *testState, body string) error {
	return os.WriteFile(filepath.Join(s.homeDir, preRemovalScript), []byte("#!/bin/sh\n"+body+"exit 0\n"), 0o755)
}

func thePreRemovalCommandAllows(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	return writePreRemovalScript(s, "")
}

// thePreRemovalCommandSwapsALink makes the pre-removal command, which runs
// after the rule judged the unit and before the move, replace rel in the
// path about to be removed with a link to target under the home directory.
func thePreRemovalCommandSwapsALink(ctx context.Context, rel, target string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	body := fmt.Sprintf("rm -f \"$NIWA_REMOVE_PATH/%s\"\nln -s \"$HOME/%s\" \"$NIWA_REMOVE_PATH/%s\"\n", rel, target, rel)
	return writePreRemovalScript(s, body)
}

// keptSetDir is the kept set of the scenario's workspace.
func keptSetDir(s *testState) string {
	return hostdir.KeptFilesDir(s.homeDir, s.workspaceRoot)
}

// keptEntries lists the entry directories of inst in the kept set.
func keptEntries(s *testState, inst string) ([]string, error) {
	des, err := os.ReadDir(filepath.Join(keptSetDir(s), filepath.Base(inst)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, de := range des {
		if de.IsDir() {
			out = append(out, filepath.Join(keptSetDir(s), filepath.Base(inst), de.Name()))
		}
	}
	return out, nil
}

// theKeptSetHolds checks the dispatch instance has one kept-set entry, that
// its entry.json is a niwa.kept/v1 record naming rel, and that the moved
// file's sha256 is the one the record gives.
func theKeptSetHolds(ctx context.Context, rel string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	entries, err := keptEntries(s, inst)
	if err != nil {
		return err
	}
	if len(entries) != 1 {
		return fmt.Errorf("the kept set holds %d entries for %s, want 1\nstderr:\n%s", len(entries), filepath.Base(inst), s.stderr)
	}
	b, err := os.ReadFile(filepath.Join(entries[0], "entry.json"))
	if err != nil {
		return err
	}
	var rec struct {
		Schema string `json:"schema"`
		Files  []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		return fmt.Errorf("entry.json: %w", err)
	}
	if rec.Schema != removal.KeptEntrySchema {
		return fmt.Errorf("entry.json has schema %q, want %q", rec.Schema, removal.KeptEntrySchema)
	}
	for _, f := range rec.Files {
		if f.Path != rel {
			continue
		}
		moved, err := os.ReadFile(filepath.Join(entries[0], "files", filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("the moved file: %w", err)
		}
		sum := sha256.Sum256(moved)
		if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, f.SHA256) {
			return fmt.Errorf("the moved file's sha256 is %s, the entry records %s", got, f.SHA256)
		}
		return nil
	}
	return fmt.Errorf("entry.json names no %s:\n%s", rel, b)
}

func theKeptSetHoldsNoEntry(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	entries, err := keptEntries(s, inst)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("the kept set holds %d entries for %s, want none", len(entries), filepath.Base(inst))
	}
	return nil
}

// theKeptSetIsOnAnotherVolume attaches a small disk image the user can
// attach without root at the kept set's path, read-only when readOnly is
// set. Where that can't be done the scenario is skipped with a reason the
// skip record prints; the kept set's unit tests cover the copy across
// volumes through a seam either way. hdiutil's own output goes to stderr as
// a diagnostic, never into the reason.
// keptVolumeSize is the size of the volume a cross-volume scenario attaches:
// above the sandbox's 1 GiB launch floor, so the kept set's free-disk floor
// lets a move onto it go ahead. The image is sparse, so it takes only the
// blocks written to it on the runner's disk. keptSmallVolumeSize is under the
// floor, for the scenario that checks the floor refuses the move.
const (
	keptVolumeSize      = "3g"
	keptSmallVolumeSize = "4m"
)

func theKeptSetIsOnAnotherVolume(ctx context.Context, readOnly, small bool) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, errors.New("no test state")
	}
	hdiutil, err := exec.LookPath("hdiutil")
	if err != nil {
		return ctx, skipBecause("no hdiutil on this host, so no other filesystem can be attached without root")
	}
	img := filepath.Join(s.sandbox, "keptset.sparseimage")
	size := keptVolumeSize
	if small {
		size = keptSmallVolumeSize
	}
	if out, err := exec.Command(hdiutil, "create", "-quiet", "-type", "SPARSE", "-size", size, "-fs", "HFS+", "-volname", "niwakept", img).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "kept set: hdiutil create failed: %v %s\n", err, out)
		return ctx, skipBecause("hdiutil could not create a disk image")
	}
	dir := keptSetDir(s)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ctx, err
	}
	attach := func(extra ...string) error {
		args := append([]string{"attach", "-quiet", "-nobrowse", "-mountpoint", dir}, extra...)
		out, err := exec.Command(hdiutil, append(args, img)...).CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "kept set: hdiutil attach failed: %v %s\n", err, out)
		}
		return err
	}
	detach := func() { _ = exec.Command(hdiutil, "detach", "-quiet", "-force", dir).Run() }
	if err := attach(); err != nil {
		return ctx, skipBecause("hdiutil could not attach the disk image")
	}
	s.cleanups = append(s.cleanups, detach)
	// The volume's root is made the user's own 0700 directory while it is
	// writable; a read-only scenario then attaches it again read-only.
	if err := os.Chmod(dir, 0o700); err != nil {
		return ctx, err
	}
	if readOnly {
		detach()
		time.Sleep(200 * time.Millisecond)
		if err := attach("-readonly"); err != nil {
			return ctx, skipBecause("hdiutil could not attach the disk image read-only")
		}
	}
	var a, b syscall.Stat_t
	if err := syscall.Lstat(dir, &a); err != nil {
		return ctx, err
	}
	if err := syscall.Lstat(filepath.Dir(dir), &b); err != nil {
		return ctx, err
	}
	if a.Dev == b.Dev {
		return ctx, skipBecause("the attached image shares the kept set's parent device")
	}
	return ctx, nil
}
