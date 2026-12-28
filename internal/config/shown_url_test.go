package config

import (
	"strings"
	"testing"
)

func TestOverlayDirRefusesAURLWithoutShowingItsLogin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://made-up-user:made-up-pw@host.invalid":  `cannot parse overlay URL "https://host.invalid"`,
		"https://made-up-user:made-up-pw@host.invalid:": `cannot parse overlay URL "https://host.invalid:"`,
	} {
		if _, err := OverlayDir(raw); err == nil || err.Error() != want {
			t.Errorf("the error is %v, want %q", err, want)
		}
	}
}

func TestAMarketplaceSourceIsShownWithoutItsLogin(t *testing.T) {
	_, err := Parse([]byte("[workspace]\nname = \"ws\"\n\n[claude]\nmarketplaces = [{ source = \"repo:https://app:made-up-pw@host.invalid/o/r\", track = \"release\" }]\n"))
	if err == nil {
		t.Fatal("the marketplace was taken")
	}
	if text := err.Error(); !strings.Contains(text, "claude.marketplaces[0] (repo:https://host.invalid/o/r): track") || strings.Contains(text, "made-up") {
		t.Errorf("the error is %q, want the source in it and nothing of the login", text)
	}
}

func TestAVaultReferenceInARepoURLIsShownWithoutItsLogin(t *testing.T) {
	_, err := Parse([]byte("[workspace]\nname = \"ws\"\n\n[repos.app]\nurl = \"vault://made-up-user:made-up-pw@team/KEY\"\n"))
	if err == nil {
		t.Fatal("the reference was taken")
	}
	if text := err.Error(); !strings.Contains(text, "repos.app.url must not be a vault:// reference: ") || strings.Contains(text, "made-up") {
		t.Errorf("the error is %q, want the key in it and nothing of the login", text)
	}
}

func TestAnOverlaySourcesOrgIsShownWithoutItsLogin(t *testing.T) {
	err := validateOverlay(&WorkspaceOverlay{Sources: []OverlaySourceConfig{{Org: "https://made-up-user:made-up-pw@host.invalid/org"}}})
	if err == nil {
		t.Fatal("the source was taken")
	}
	if text := err.Error(); !strings.Contains(text, `overlay sources[0] (org "https://host.invalid/org"): repos list is required`) || strings.Contains(text, "made-up") {
		t.Errorf("the error is %q, want the org in it and nothing of the login", text)
	}
}

func TestAVaultReferenceAsAnOrgIsShownWithoutItsLogin(t *testing.T) {
	_, err := Parse([]byte("[workspace]\nname = \"ws\"\n\n[[sources]]\norg = \"vault://made-up-user:made-up-pw@team/KEY\"\n"))
	if err == nil {
		t.Fatal("the reference was taken as an org")
	}
	if text := err.Error(); !strings.Contains(text, "sources[0].org must not be a vault:// reference: ") || strings.Contains(text, "made-up") {
		t.Errorf("the message is %q", text)
	}
}
