package niwa

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// A cancelled call's error is the context's, and names the folder when one
// couldn't be removed.
func TestACancelledCallNamesTheFolderItLeft(t *testing.T) {
	why := fmt.Errorf("cloning: %w", context.Canceled)
	for _, left := range []bool{true, false} {
		err := why
		if left {
			err = &workspace.LeftFolderError{Path: "/work/left", Err: why, Remove: errors.New("permission denied")}
		}
		got := newError(fmt.Errorf("creating the instance: %w", err))
		if !errors.Is(got, context.Canceled) || strings.Contains(got.Error(), "/work/left") != left {
			t.Errorf("with a folder left: %v, the error is %v", left, got)
		}
	}
}
