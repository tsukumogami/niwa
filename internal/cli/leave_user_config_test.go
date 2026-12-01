package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestUserConfigConflictReason checks the conflict between [claude]
// leave_user_config and trust_instances reaches a refusal document as
// config-invalid, wrapped as the overlay merge wraps it, with a detail naming
// both settings. The config package spells the word itself, so this is what
// keeps it in step with clidoc.
func TestUserConfigConflictReason(t *testing.T) {
	err := fmt.Errorf("merging workspace overlay: %w", &config.UserConfigConflictError{})
	reason, detail := refusalReasonAndDetail(err)
	if reason != clidoc.ReasonConfigInvalid {
		t.Errorf("reason = %q, want %q", reason, clidoc.ReasonConfigInvalid)
	}
	for _, key := range []string{"leave_user_config", "trust_instances"} {
		if !strings.Contains(detail, key) {
			t.Errorf("detail %q does not name %s", detail, key)
		}
	}
}

// setLeaveUserConfig records [claude] leave_user_config in inst's state, as
// an apply with the setting on does.
func setLeaveUserConfig(t *testing.T, inst string) {
	t.Helper()
	state, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	state.LeaveUserConfig = true
	if err := workspace.SaveState(inst, state); err != nil {
		t.Fatal(err)
	}
}

// TestResolveAskPosture_LeaveUserConfig checks a sandboxed review in an
// instance applied with the setting on writes no trust, falls back to the
// hard-deny posture, and says why.
func TestResolveAskPosture_LeaveUserConfig(t *testing.T) {
	_, file := stubReviewHome(t)
	inst := makeReviewInstance(t)
	setLeaveUserConfig(t, inst)

	var stderr bytes.Buffer
	if resolveAskPosture(&stderr, inst, true) {
		t.Fatal("resolveAskPosture = true, want the hard-deny fallback")
	}
	if !strings.Contains(stderr.String(), "leave_user_config") {
		t.Errorf("stderr %q does not name leave_user_config", stderr.String())
	}
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s exists (err %v), want no Claude config written", file, err)
	}
	if g := recordedGrant(t, inst); g != nil {
		t.Errorf("recorded grant = %+v, want none", g)
	}
}

// TestMarkReviewInstance_LeaveUserConfig checks marking a review instance
// applied with the setting on withdraws nothing from the user config. With
// no repository grant recorded the mark succeeds; with one carried from an
// earlier apply the stage still fails, since that directory may be trusted.
func TestMarkReviewInstance_LeaveUserConfig(t *testing.T) {
	t.Run("no repository grant", func(t *testing.T) {
		stubReviewHome(t)
		inst := makeReviewInstance(t)
		setLeaveUserConfig(t, inst)

		if err := markReviewInstance(&bytes.Buffer{}, inst); err != nil {
			t.Fatalf("markReviewInstance: %v", err)
		}
		state, err := workspace.LoadState(inst)
		if err != nil || !state.ReviewInstance || !state.LeaveUserConfig {
			t.Errorf("state = %+v (err %v), want review_instance and leave_user_config recorded", state, err)
		}
	})

	t.Run("carried repository grants", func(t *testing.T) {
		home, file := stubReviewHome(t)
		inst := makeReviewInstance(t)
		reviewRepoGrants(t, home, file, inst)
		setLeaveUserConfig(t, inst)
		before, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		if err := markReviewInstance(&bytes.Buffer{}, inst); err == nil {
			t.Error("markReviewInstance = nil, want the stage refused while repository grants stand")
		}
		after, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Errorf("%s changed:\nbefore: %s\nafter:  %s", file, before, after)
		}
		state, err := workspace.LoadState(inst)
		if err != nil {
			t.Fatal(err)
		}
		if len(state.ClaudeTrustRepos) != 2 {
			t.Errorf("repository records = %+v, want both kept", state.ClaudeTrustRepos)
		}
	})
}
