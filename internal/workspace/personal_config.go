package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/tomlread"
)

// ReadPersonalConfig reads the personal config in dir for a caller that prints
// what is wrong with it and carries on. It returns the file's path with the
// config, or a nil config and a nil error when there is no such file.
//
// The error is for printing: it says what kind of problem it is and holds
// nothing from the file, which can have secrets in it. The cause isn't wrapped
// and the path is left for the caller to name, except for a file past one of
// niwa's limits: that error wraps the tomlread.LimitError, whose text is the
// path and the limit.
//
// readHookLayers reads the same file for a removal, where a problem is a reason
// to stop: it wraps the cause for its caller, so it keeps its own read.
func ReadPersonalConfig(dir string) (*config.GlobalConfigOverride, string, error) {
	path := filepath.Join(dir, GlobalConfigOverrideFile)
	data, err := tomlread.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, path, nil
	}
	if err != nil && !errors.As(err, new(*tomlread.LimitError)) {
		return nil, path, personalReadProblem(err)
	}
	var parsed *config.GlobalConfigOverride
	if err == nil {
		parsed, err = config.ParseGlobalConfigOverrideFrom(path, data)
	}
	if err != nil {
		return nil, path, personalParseProblem(err)
	}
	return parsed, path, nil
}

// personalReadProblem reports a personal config that couldn't be read, with
// the system's own words for the reason and nothing else of err.
func personalReadProblem(err error) error {
	const problem = "the personal config could not be read"
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errors.New(problem + ": " + errno.Error())
	}
	return errors.New(problem)
}
