package niwa

import (
	"context"
	"io/fs"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/envtext"
)

var realOwner = ownerOf

// StubOwner has the files at paths, and no other, belong to uid until restore
// is called.
func StubOwner(uid int, paths ...string) (restore func()) {
	ownerOf = func(path string, info fs.FileInfo) (int, bool) {
		for _, p := range paths {
			if p == path {
				return uid, true
			}
		}
		return realOwner(path, info)
	}
	return func() { ownerOf = realOwner }
}

// SetConfirmWithin has ConfirmHooks wait for d until restore is called.
func SetConfirmWithin(d time.Duration) (restore func()) {
	was := confirmWithin
	confirmWithin = d
	return func() { confirmWithin = was }
}

// ConfirmWithin is how long ConfirmHooks waits.
func ConfirmWithin() time.Duration { return confirmWithin }

// GuardOff has PrepareInstance take no variable's value out of what it returns
// until restore is called, so that a test sees what its sources say.
func GuardOff() (restore func()) {
	guardOf = func([]string, ...string) envtext.Guard { return envtext.Guard{} }
	return func() { guardOf = envtext.NewGuard }
}

// StubPrepare has PrepareInstance return what it would for an instance with
// these warnings and failed steps, or for err, until restore is called.
func StubPrepare(warnings []string, failures []*childoutput.Failure, err error) (restore func()) {
	create = func(context.Context, PrepareOptions) (*uncleaned, error) {
		if err != nil {
			return nil, err
		}
		return &uncleaned{warnings: warnings, failures: failures}, nil
	}
	return func() { create = prepareInstance }
}
