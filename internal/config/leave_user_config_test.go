package config

import (
	"errors"
	"strings"
	"testing"
)

// TestParseLeaveUserConfig covers [claude] leave_user_config in the workspace
// config: absent is nil, so the overlay can still decide, and a boolean is
// kept as given. LeavesUserConfig answers true only for true.
func TestParseLeaveUserConfig(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		want   *bool
		leaves bool
	}{
		{name: "absent", body: ""},
		{name: "true", body: "\n[claude]\nleave_user_config = true\n", want: boolPtr(true), leaves: true},
		{name: "false", body: "\n[claude]\nleave_user_config = false\n", want: boolPtr(false)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := Parse([]byte("[workspace]\nname = \"ws\"\n" + tt.body))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got := result.Config.Claude.LeaveUserConfig
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("LeaveUserConfig = %v, want %v", fmtBoolPtr(got), fmtBoolPtr(tt.want))
			}
			if l := result.Config.LeavesUserConfig(); l != tt.leaves {
				t.Errorf("LeavesUserConfig() = %v, want %v", l, tt.leaves)
			}
			for _, w := range result.Warnings {
				if strings.Contains(w, "leave_user_config") {
					t.Errorf("unexpected warning about the key: %s", w)
				}
			}
		})
	}
}

// TestLeavesUserConfigNil checks a nil config answers false rather than
// panicking.
func TestLeavesUserConfigNil(t *testing.T) {
	var cfg *WorkspaceConfig
	if cfg.LeavesUserConfig() {
		t.Error("nil config: LeavesUserConfig() = true, want false")
	}
}

// TestParseLeaveUserConfigConflict checks a workspace config turning on both
// leave_user_config and trust_instances is refused with the typed error,
// whose message names both settings and whose reason is config-invalid, and
// that either one alone, or one on and the other off, parses.
func TestParseLeaveUserConfigConflict(t *testing.T) {
	_, err := Parse([]byte("[workspace]\nname = \"ws\"\n\n[claude]\nleave_user_config = true\ntrust_instances = true\n"))
	if err == nil {
		t.Fatal("Parse accepted leave_user_config and trust_instances both on")
	}
	var conflict *UserConfigConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error %v (%T) is not a *UserConfigConflictError", err, err)
	}
	for _, key := range []string{"leave_user_config", "trust_instances"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not name %s", err, key)
		}
	}
	if r := conflict.RefusalReason(); r != "config-invalid" {
		t.Errorf("RefusalReason() = %q, want config-invalid", r)
	}

	for _, body := range []string{
		"leave_user_config = true\n",
		"trust_instances = true\n",
		"leave_user_config = true\ntrust_instances = false\n",
		"leave_user_config = false\ntrust_instances = true\n",
	} {
		if _, err := Parse([]byte("[workspace]\nname = \"ws\"\n\n[claude]\n" + body)); err != nil {
			t.Errorf("Parse(%q): %v", body, err)
		}
	}
}

// TestParseLeaveUserConfigRejectsNonBoolean holds the key to a TOML boolean
// in both files that can set it.
func TestParseLeaveUserConfigRejectsNonBoolean(t *testing.T) {
	for _, value := range []string{`"yes"`, `1`} {
		t.Run("base "+value, func(t *testing.T) {
			_, err := Parse([]byte("[workspace]\nname = \"ws\"\n\n[claude]\nleave_user_config = " + value + "\n"))
			if err == nil || !strings.Contains(err.Error(), "leave_user_config") {
				t.Errorf("Parse = %v, want an error naming leave_user_config", err)
			}
		})
		t.Run("overlay "+value, func(t *testing.T) {
			_, err := ParseOverlay(writeOverlayFile(t, "[claude]\nleave_user_config = "+value+"\n"))
			if err == nil || !strings.Contains(err.Error(), "leave_user_config") {
				t.Errorf("ParseOverlay = %v, want an error naming leave_user_config", err)
			}
		})
	}
}

// TestParseOverlayLeaveUserConfig checks the overlay decodes the key, and
// leaves it nil when absent.
func TestParseOverlayLeaveUserConfig(t *testing.T) {
	o, err := ParseOverlay(writeOverlayFile(t, "[claude]\nleave_user_config = true\n"))
	if err != nil {
		t.Fatalf("ParseOverlay: %v", err)
	}
	if o.Claude.LeaveUserConfig == nil || !*o.Claude.LeaveUserConfig {
		t.Errorf("overlay LeaveUserConfig = %v, want true", fmtBoolPtr(o.Claude.LeaveUserConfig))
	}

	o, err = ParseOverlay(writeOverlayFile(t, "[claude]\nplugins = [\"p\"]\n"))
	if err != nil {
		t.Fatalf("ParseOverlay: %v", err)
	}
	if o.Claude.LeaveUserConfig != nil {
		t.Errorf("overlay without the key: LeaveUserConfig = %v, want nil", *o.Claude.LeaveUserConfig)
	}
}
