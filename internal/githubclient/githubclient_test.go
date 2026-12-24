package githubclient

import (
	"os"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
)

// The address the client uses is the one that was checked. Reading the
// variable a second time would let a program that changes it meanwhile send
// the token to a server nobody checked.
func TestNew_UsesTheAddressItChecked(t *testing.T) {
	for name, address := range map[string]string{"set": "https://checked.example/api", "unset": ""} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(apiURLEnv, address)
			c, err := New(func() string {
				os.Setenv(apiURLEnv, "http://unchecked.example")
				return "planted-token"
			})
			if err != nil {
				t.Fatal(err)
			}
			want := address
			if want == "" {
				want = github.DefaultAPIURL
			}
			if c.BaseURL != want || c.Token != "planted-token" {
				t.Errorf("the client goes to %s with the token %q, want %s", c.BaseURL, c.Token, want)
			}
		})
	}
}

func TestNew_AsksForNoTokenWhenItRefuses(t *testing.T) {
	t.Setenv(apiURLEnv, "http://unchecked.example")
	c, err := New(func() string {
		t.Error("it asked for the token")
		return ""
	})
	if c != nil || err == nil {
		t.Errorf("New gave %v and %v, want a refusal", c, err)
	}
}
