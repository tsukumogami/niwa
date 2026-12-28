package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/tsukumogami/niwa"
)

// prepared creates the instance that the options in the JSON file o.prepare
// ask for, and prints it. The environment in them is this program's own.
func (o options) prepared() error {
	data, err := os.ReadFile(o.prepare)
	if err != nil {
		return err
	}
	var opts niwa.PrepareOptions
	if err := json.Unmarshal(data, &opts); err != nil {
		return err
	}
	opts.Env = os.Environ()
	inst, err := niwa.PrepareInstance(context.Background(), opts)
	var disk *niwa.LowDiskError
	var mode *niwa.PermissionModeError
	switch {
	case errors.As(err, &disk):
		return fmt.Errorf("%w (%d bytes short)", err, disk.NeededBytes-disk.AvailableBytes)
	case errors.As(err, &mode):
		return fmt.Errorf("%w (allowed: %q)", err, mode.Allowed)
	case err != nil:
		return err
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return out.Encode(inst)
}
