package authority

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const goldenPolicy = `{
  "schema": "niwa.authority.policy/v1",
  "workspace": {
    "level": "supervised",
    "ceiling": [
      "merge-pr",
      "close-issue"
    ]
  },
  "overlay": {
    "level": null,
    "ceiling": null
  },
  "machine": {
    "level": null,
    "ceiling": []
  },
  "level_ceiling": "supervised",
  "level_ceiling_source": "workspace",
  "grant_ceiling": [],
  "grant_ceiling_source": "machine",
  "roles": [
    {
      "name": "coordinator",
      "layer": "base",
      "authorities": [
        "merge-pr",
        "close-issue",
        "cut-release"
      ],
      "outside_ceiling": [
        "merge-pr",
        "close-issue",
        "cut-release"
      ],
      "commands": []
    }
  ],
  "role_diagnostics": [],
  "no_flag_dispatch": {
    "level": "supervised",
    "level_source": "workspace",
    "grant": []
  },
  "root_share": {
    "level": "supervised",
    "grant": [],
    "source": "default"
  },
  "watch_root_share": {
    "level": "strict",
    "grant": [],
    "source": "watch-default"
  },
  "warnings": [
    "a warning"
  ]
}`

func TestPolicyReport_GoldenJSON(t *testing.T) {
	p := Policy{
		BaseLevel:      lvl(Supervised),
		BaseCeiling:    ceil(MergePR, CloseIssue),
		MachineCeiling: ceil(),
		Roles:          map[string][]Authority{"coordinator": all},
	}
	b, err := BuildPolicyReport(p, []string{"a warning"}).MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != goldenPolicy {
		t.Errorf("document =\n%s\nwant\n%s", b, goldenPolicy)
	}
}

func TestPolicyReport_OutsideCeiling(t *testing.T) {
	t.Run("base ceiling lacks cut-release", func(t *testing.T) {
		r := BuildPolicyReport(Policy{
			BaseCeiling: ceil(MergePR, CloseIssue),
			Roles:       map[string][]Authority{"coordinator": all},
		}, nil)
		if !reflect.DeepEqual(r.Roles[0].OutsideCeiling, []Authority{CutRelease}) {
			t.Errorf("outside = %v", r.Roles[0].OutsideCeiling)
		}
		if !strings.Contains(r.Text(), "coordinator: merge-pr, close-issue, cut-release (outside ceiling)") {
			t.Errorf("text:\n%s", r.Text())
		}
	})
	t.Run("machine narrows to merge-pr", func(t *testing.T) {
		r := BuildPolicyReport(Policy{
			BaseCeiling:    ceil(all...),
			MachineCeiling: ceil(MergePR),
			Roles:          map[string][]Authority{"coordinator": all},
		}, nil)
		if !reflect.DeepEqual(r.Roles[0].OutsideCeiling, []Authority{CloseIssue, CutRelease}) {
			t.Errorf("outside = %v", r.Roles[0].OutsideCeiling)
		}
		if r.Effective.GrantCeilingSource != LayerMachine {
			t.Errorf("source %s", r.Effective.GrantCeilingSource)
		}
	})
}

func TestPolicyReport_Text(t *testing.T) {
	r := BuildPolicyReport(Policy{OverlayLevel: lvl(Strict), BaseLevel: lvl(Supervised)}, nil)
	want := `workspace: level supervised; ceiling not set
overlay:   level strict; ceiling not set
machine:   level not set; ceiling not set
level ceiling: strict from overlay
grant ceiling: (empty) from none
roles: none
no-flag dispatch: level strict from overlay; grant none
root share: level strict; grant none; the ceilings default (no [authority.root])
watch root share: level strict; grant none; the watch default (no [authority.root])
`
	if got := r.Text(); got != want {
		t.Errorf("text =\n%s\nwant\n%s", got, want)
	}
	if got := BuildPolicyReport(Policy{}, nil); got.NoFlagLevelSource != LayerBuiltIn || got.NoFlagLevel != Autonomous {
		t.Errorf("no level anywhere: %s from %s", got.NoFlagLevel, got.NoFlagLevelSource)
	}
}

// The report shows both root shares: the ceilings default a parentless
// dispatch starts from and the watch default, or the declared share for both.
func TestPolicyReport_RootShares(t *testing.T) {
	r := BuildPolicyReport(Policy{BaseLevel: lvl(Autonomous), BaseCeiling: ceil(all...)}, nil)
	text := r.Text()
	for _, line := range []string{
		"root share: level autonomous; grant merge-pr, close-issue, cut-release; the ceilings default (no [authority.root])\n",
		"watch root share: level strict; grant none; the watch default (no [authority.root])\n",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("text lacks %q:\n%s", line, text)
		}
	}
	declared := BuildPolicyReport(Policy{BaseLevel: lvl(Autonomous), BaseCeiling: ceil(all...), RootDeclared: true, RootLevel: lvl(Supervised), RootGrant: ceil(CloseIssue)}, nil)
	text = declared.Text()
	for _, line := range []string{
		"root share: level supervised; grant close-issue; declared in [authority.root]\n",
		"watch root share: level supervised; grant close-issue; declared in [authority.root]\n",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("declared text lacks %q:\n%s", line, text)
		}
	}
	b, err := declared.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		RootShare      policyRootShareDoc `json:"root_share"`
		WatchRootShare policyRootShareDoc `json:"watch_root_share"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := policyRootShareDoc{Level: "supervised", Grant: []string{"close-issue"}, Source: "workspace"}
	if !reflect.DeepEqual(got.RootShare, want) || !reflect.DeepEqual(got.WatchRootShare, want) {
		t.Errorf("json root shares %+v %+v, want %+v", got.RootShare, got.WatchRootShare, want)
	}
}
