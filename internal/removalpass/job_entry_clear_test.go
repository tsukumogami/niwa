package removalpass

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What clearing a job entry the guide's way does, for each kind niwa names: the pass
// that kept the instance because of it removes it then, as for a deleted session, and
// nothing else counts the entry any more. Putting the entry back brings nothing back.
// Whether the guide allows clearing such an entry isn't checked: that depends on what a
// person knows of its sessions. The entry that names another session shows why both
// count, since it is the folder's session whose instance goes.
func TestOpenPass_ClearingAJobEntryAsTheGuideSays(t *testing.T) {
	section := jobEntrySection(t)
	for _, says := range []string{
		"If neither id starts with the folder's name, the entry is about two sessions, the one in the file and the one the folder is named for.",
		"Clear the entry only when all of these hold, for both sessions if there are two:",
		"For a session you know only by the folder's name, look at every file whose name starts with it.",
		"niwa may take its session for deleted, and a later pass may then remove the folders it kept for it.",
		"Putting the entry back doesn't bring those back.",
		"move the folder that its `state.json` is in out of the `jobs` folder",
		"If that folder is a symbolic link, move the link itself",
	} {
		if !strings.Contains(section, says) {
			t.Errorf("the guide's section doesn't say %q", says)
		}
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	for kind, spoil := range map[string]func(t *testing.T, p *openPair, entry string){
		"it can't be read": func(t *testing.T, _ *openPair, entry string) {
			must(t, os.WriteFile(filepath.Join(entry, "state.json"), []byte("{"), 0o600))
		},
		"it names another session": func(t *testing.T, _ *openPair, entry string) {
			must(t, os.WriteFile(filepath.Join(entry, "state.json"), []byte(`{"sessionId":"`+thirdSession+`"}`), 0o600))
		},
		"it is a link": func(t *testing.T, _ *openPair, entry string) {
			must(t, os.Rename(entry, elsewhere))
			must(t, os.Symlink(elsewhere, entry))
		},
	} {
		t.Run(kind, func(t *testing.T) {
			p := newOpenPair(t, "held")
			p.holder.End()
			spoil(t, p, p.jobEntryPath(heldSession))

			if _, out := p.pass(t, PassActAll, time.Now()); !p.there(t, p.kept) || !p.there(t, p.mapping(heldSession)) {
				t.Fatalf("the instance went before the entry was cleared\n%s", out)
			}
			reason := OpenHold(p.ask(p.kept)).Reason
			_, advice, _ := strings.Cut(reason, "clear the job entry ")
			entry, _, named := strings.Cut(advice, " only once ")
			if !named || entry != p.jobEntryPath(heldSession) {
				t.Fatalf("niwa doesn't name the entry: %s", reason)
			}
			away := filepath.Join(t.TempDir(), "away")
			must(t, os.Rename(entry, away))
			if why := jobEntryWhy(p.jobsDir(), heldSession); why != "" {
				t.Errorf("the entry still counts for discard: %s", why)
			}
			if _, out := p.pass(t, PassActAll, time.Now()); p.there(t, p.kept) || p.there(t, p.mapping(heldSession)) {
				t.Errorf("the instance or its session record stayed after the entry was cleared\n%s", out)
			}
			must(t, os.Rename(away, entry))
			if _, out := p.pass(t, PassActAll, time.Now()); p.there(t, p.kept) {
				t.Errorf("the instance is back\n%s", out)
			}
			if _, err := os.Stat(filepath.Join(entry, "state.json")); err != nil {
				t.Errorf("what the entry held is gone: %v", err)
			}
		})
	}
}
