package onboard

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

func TestWriteLocalPointerShowsTheRepositoryWithoutItsLogin(t *testing.T) {
	for raw, wants := range map[string][2]string{
		"https://made-up-user:made-up-pw@host.invalid/o/r.git?token=made-up": {
			"registered personal-overlay repo https://host.invalid/o/r.git in ", " already points at https://host.invalid/o/r.git; no change"},
		"https:/made-up-token@host.invalid/o/r": {
			"registered personal-overlay repo as given in ", " already points at that repository; no change"},
	} {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		for _, want := range wants {
			res, err := WriteLocalPointer(raw)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(res.Message, want) || strings.Contains(res.Message, "made-up") {
				t.Errorf("the message is %q, want %q in it and nothing of the login", res.Message, want)
			}
		}
		cfg, err := config.LoadGlobalConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.GlobalConfig.Repo != raw {
			t.Errorf("the registered source is %q, want it as given", cfg.GlobalConfig.Repo)
		}
	}
}

func TestTheAddressPromptShowsNoLogin(t *testing.T) {
	var asked string
	confirm := func(prompt string, _ bool) (bool, error) { asked = prompt; return true, nil }
	if err := CheckAPIURL("https://made-up-user:made-up-pw@host.invalid/api?token=made-up", false, true, confirm); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "api_url is https://host.invalid/api -- ") || strings.Contains(asked, "made-up") {
		t.Errorf("the prompt is %q, want the address in it and nothing of its login", asked)
	}
}
