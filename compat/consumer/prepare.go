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
// ask for, and prints it. The environment in them is this program's own. With a
// program it registers the session there and prints the registration instead, and
// with o.start it starts the session, confirms niwa's hooks in it and prints that.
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
	if o.program == "" {
		return out.Encode(inst)
	}
	// The registration needs what PrepareInstance returned in this process.
	reg, err := niwa.RegisterSession(context.Background(), inst, niwa.RegisterOptions{SessionID: o.session, Holder: o.holds()})
	if err != nil {
		return err
	}
	if o.start {
		s, err := start(context.Background(), reg, o.ready)
		if err != nil {
			return err
		}
		return out.Encode(s)
	}
	return out.Encode(reg)
}

// holds is this program as the holder of a session.
func (o options) holds() niwa.Holder {
	return niwa.Holder{Program: o.program, CopyID: o.copyID}
}
