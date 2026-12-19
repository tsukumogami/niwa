package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// A .. after a link goes up from where the link leads, so parallel's config
// and a startup file reached that way are refused from Bash, after a cd, and
// from each edit tool, written with a ~, in full or relative to the working
// directory. A .. through an ordinary link gets no verdict.
func TestGateDotDotAfterALink(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	home := os.Getenv("HOME")
	for _, d := range []string{
		filepath.Join(home, ".parallel", "tmp", "a", "b"),
		filepath.Join(home, ".parallel", "semaphores"),
		filepath.Join(home, "work", "a"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, to := range map[string]string{
		filepath.Join(home, ".parallel", "tmp", "l"):  "../semaphores",
		filepath.Join(home, ".parallel", "tmp", "ok"): "a/b",
		filepath.Join(inst, "w"):                      filepath.Join(home, "work"),
		filepath.Join(inst, "wa"):                     filepath.Join(home, "work", "a"),
	} {
		if err := os.Symlink(to, name); err != nil {
			t.Fatal(err)
		}
	}
	run := func(c string) gate.HookDoc { return bash(t, inst, showSessionA, c, "bypassPermissions") }
	edit := func(tool, p string) gate.HookDoc {
		key := "file_path"
		if tool == "NotebookEdit" {
			key = "notebook_path"
		}
		return hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool, map[string]any{key: p}, "bypassPermissions", inst))
	}
	const names = "GNU parallel's configuration"
	for _, c := range []string{
		"echo x > ~/.parallel/tmp/l/../config",
		"cp x ~/.parallel/tmp/l/../config",
		"rm ~/.parallel/tmp/l/../config",
		"cd ~/.parallel/tmp/l && echo x > ../config",
		"cd ~/.parallel/tmp/l; tee ../config < x",
		"cp -t ~/.parallel/tmp/l/.. config",
		"mv x ~/.parallel/tmp/l/../config",
		"mv ~/.parallel/tmp/l/../config x",
		"ln -sf x ~/.parallel/tmp/l/../config",
		"install -m 644 x ~/.parallel/tmp/l/../config",
		"sed -i s/a/b/ ~/.parallel/tmp/l/../config",
		"truncate -s 0 ~/.parallel/tmp/l/../config",
		"rsync x ~/.parallel/tmp/l/../config",
		"cd ~/.parallel/tmp/l && cp x ../config",
		"pushd ~/.parallel/tmp/l && echo x > ../config",
		"(cd ~/.parallel/tmp/l && mv x ../config)",
		"bash -c 'cd ~/.parallel/tmp/l && echo x > ../config'",
		// cd -P goes up from where the link leads.
		"cd -P ~/.parallel/tmp/l/.. && echo x > config",
		"cd ~/.parallel/tmp && cd -P l/.. && rm -f config",
		"cd -P ~/.parallel/tmp/l/../tmp && cd .. && echo x > config",
	} {
		wantVerdict(t, c, run(c), gate.VerdictDeny, names)
	}
	for _, c := range []string{"echo x > w/../.zshrc", "cd w && echo x > ../.zshrc"} {
		wantVerdict(t, c, run(c), gate.VerdictDeny)
	}
	for _, c := range []string{
		"echo x > ~/.parallel/tmp/ok/../f",
		"cd ~/.parallel/tmp/ok && echo x > ../f",
		"echo x > wa/../f",
		"cd wa && echo x > ../f",
		// A plain cd takes the .. off by name, so this stays in tmp.
		"cd ~/.parallel/tmp/l/.. && echo x > config",
		"cd -P ~/.parallel/tmp/ok/.. && echo x > f",
		"cd -P wa/.. && echo x > f",
	} {
		wantVerdict(t, c, run(c), gate.VerdictNone)
	}
	for tool := range gateEditTools {
		for _, p := range []string{"~/.parallel/tmp/l/../config", filepath.Join(home, ".parallel", "tmp", "l") + "/../config"} {
			wantVerdict(t, tool+" "+p, edit(tool, p), gate.VerdictDeny, names)
		}
		for _, p := range []string{"w/../.zshrc", inst + "/w/../.zshrc"} {
			wantVerdict(t, tool+" "+p, edit(tool, p), gate.VerdictDeny)
		}
		for _, p := range []string{"~/.parallel/tmp/ok/../f", "wa/../f", inst + "/wa/../f"} {
			wantVerdict(t, tool+" "+p, edit(tool, p), gate.VerdictNone)
		}
	}
}
