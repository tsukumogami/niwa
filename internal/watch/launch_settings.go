package watch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// maxLaunchSettings caps what a check reads of a settings file.
const maxLaunchSettings = 1 << 20

// WriteLaunchSettings writes doc, the settings a session is launched with, to
// the file the list names and keeps its hash in the list, which the staged
// record holds. The file is the user's alone (0600, in a 0700 directory), and
// the launch passes its path, so no value of its env is on a command line.
func (p *ReadPlaces) WriteLaunchSettings(doc map[string]any) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return errors.New("the session's settings can't be encoded") // err can quote a value
	}
	dir := filepath.Dir(p.Settings)
	keyDir := filepath.Dir(dir)
	if err := os.MkdirAll(filepath.Dir(keyDir), 0o700); err != nil {
		return fmt.Errorf("writing the session's settings file: %w", err)
	}
	for _, d := range []string{keyDir, dir} {
		if err := hostdir.EnsurePrivateDir(d); err != nil {
			return fmt.Errorf("writing the session's settings file: %w", err)
		}
	}
	if err := writeFileAtomic(p.Settings, data); err != nil {
		return fmt.Errorf("writing the session's settings file: %w", err)
	}
	p.SettingsSum = settingsSum(data)
	return nil
}

// RenewLaunchSettings gives the settings file of a review about to be woken
// this niwa's hooks when it holds others, and keeps its env: the niwa that
// wrote it may be gone, and a hook that can't run refuses every call.
// KeepReviewSettings puts the file back.
func (p *ReadPlaces) RenewLaunchSettings(instancePath string) error {
	data, err := p.readLaunchSettings()
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return errors.New("its file isn't a JSON object")
	}
	held := maps.Clone(doc)
	maps.Copy(doc, ReviewLaunchSettings(instancePath, nil, p))
	if sameJSON(doc, held) {
		return nil
	}
	if err := p.WriteLaunchSettings(doc); err != nil {
		return err
	}
	p.Guard = guardBinPath()
	return nil
}

func settingsSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CheckLaunchFile refuses a launch whose settings file isn't the one just
// written: Claude Code would start on whatever the file holds.
func (p *ReadPlaces) CheckLaunchFile() error {
	if _, err := p.readLaunchSettings(); err != nil {
		return fmt.Errorf("the session's settings file can't be used: %w", err)
	}
	return nil
}

// readLaunchSettings returns the bytes of the settings file when they are the
// ones niwa wrote, in a regular file only the user can read, never followed
// through a link. An error says what is wrong and gives no value.
func (p *ReadPlaces) readLaunchSettings() ([]byte, error) {
	fd, err := syscall.Open(p.Settings, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("its file %s is gone", p.Settings)
	}
	if err != nil {
		return nil, fmt.Errorf("its file %s can't be opened: %w", p.Settings, err)
	}
	f := os.NewFile(uintptr(fd), p.Settings)
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !hostdir.OwnedByUser(info) {
		return nil, fmt.Errorf("its file %s isn't a file only you can read", p.Settings)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLaunchSettings+1))
	if err != nil || len(data) > maxLaunchSettings || settingsSum(data) != p.SettingsSum {
		return nil, fmt.Errorf("its file %s isn't as niwa wrote it", p.Settings)
	}
	return data, nil
}

// launchTempAge is how old a temporary file has to be before a sweep takes it
// for one a stopped write left.
const launchTempAge = time.Hour

// SweepLaunchSettings removes the settings files of instances that are gone,
// and temporary files a stopped write left. A stage writes its file only once
// its instance's directory is there, and the files are listed before the
// directories are looked for, so the file of a stage running now stays. An
// instance that can't be looked up counts as there, and one the workspace's list
// of protected instances keeps, or may, keeps its file. It goes on after a file
// it can't remove; the error names each one.
func SweepLaunchSettings(home, root string, now time.Time) error {
	dir := hostdir.WatchSettingsDir(home, root)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			if info, err := e.Info(); err != nil || now.Sub(info.ModTime()) < launchTempAge {
				continue
			}
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		instance, ok := strings.CutSuffix(e.Name(), ".json")
		if _, err := os.Lstat(filepath.Join(root, instance)); !ok || !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if workspace.CheckProtected(root, filepath.Join(root, instance)) != nil {
			continue
		}
		if err := hostdir.RemoveWatchSettings(home, root, instance); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
