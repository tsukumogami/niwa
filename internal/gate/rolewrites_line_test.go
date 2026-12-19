package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	wantSameLine = "isn't lifted by a role; run it as a separate Bash call"
	wantUnlisted = "a command niwa can't list every path of"
	hooksRel     = "public/dot-niwa/.niwa/hooks"
)

// A write at or inside a path another write on the same line names is not
// lifted, however the two paths are spelled, and the reason says to run it
// as a separate call.
func TestRoleWritesSameLine(t *testing.T) {
	env, inst := roleWritesFixture(t)
	hooks := filepath.Join(inst, filepath.FromSlash(hooksRel))
	if err := os.Symlink(filepath.Join("..", "hooks"), filepath.Join(hooks, "alias")); err != nil {
		t.Fatal(err)
	}
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		// The same path written twice.
		"cp -R scratch/lf H/a && echo x > H/a",
		"cp -P scratch/lf H/a && echo x > H/a",
		"mv scratch/lf H/a && echo x > H/a",
		"cp -P scratch/lf H/a; cp x H/a",
		"cp -P scratch/lf H/a && echo x > H/A",
		"for f in scratch/lf x; do cp -P $f H/a; done",
		"printf '%s\\n' scratch/lf x | xargs -I{} cp -P {} H/a",
		"ls() { cp -P $1 " + hooks + "/a; }; ls scratch/lf; ls x",
		// The same directory under another name: an existing link, and the
		// instance root with its own links resolved.
		"cp -P scratch/lf H/alias/e && echo x > H/e",
		"cp -P scratch/lf H/e && echo x > H/alias/e",
		"cp -P scratch/lf H/new/e && echo x > H/alias/new/e",
		"cp -P scratch/lf " + resolvePath(hooks) + "/e && echo x > " + hooks + "/e",
		// A path inside another write's.
		"cp -R scratch H/d && echo x > H/d/li/authority.json",
		"cp -R tmpl H/new && chmod +x H/new/run.sh",
		// Names whose spelling the file system may fold together.
		"cp -P scratch/lf H/\u00e9 && echo x > H/e\u0301",
	} {
		cmd = strings.ReplaceAll(cmd, "H/", hooksRel+"/")
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, wantSameLine)
	}
}

// A write into the directory another write on the line names is refused the
// same way, where that directory is one a role lifts.
func TestRoleWritesSameLineDirectory(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		"mv a.sh H/ && chmod +x H/a.sh",
		"cp a.sh H/ && chmod +x H/a.sh",
		"cp a.sh H/ && cp b.sh H/",
	} {
		cmd = strings.ReplaceAll(cmd, "H/", hooksRel+"/")
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, wantSameLine)
	}
}

// On a line running a command whose writes the gate can't list, no write is
// lifted, whether or not its path exists.
func TestRoleWritesUnlistedWriters(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		"tar -xf a.tar -C H && echo x > H/a",
		"cd H && tar -xf " + inst + "/a.tar && echo x > a",
		"tar -xf a.tar -C H && echo x > H/pre.sh",
		"unzip a.zip -d H && echo x > H/a",
		"ditto scratch H && echo x > H/a",
		"git clone u H/c && echo x > H/c/a",
		"git -C H checkout other -- . && echo x > H/a",
		"cpio -idm < a.cpio && echo x > H/a",
		"rsync -a scratch/ H/ && echo x > H/a",
		"env tar -xf a.tar -C H && echo x > H/a",
		"if true; then unzip a.zip; fi; echo x > H/a",
		// A listed writer whose target the gate doesn't read from its words.
		"cp -RPt H scratch/lf && echo x > H/lf",
		"cp -RP --target-dir=H scratch/lf && echo x > H/lf",
		"cd H && ln -s ../../scratch/lf && echo x > lf",
		`cp -P scratch/lf "$D" && echo x > H/a`,
		`(cd "$D" && cp -P lf a); echo x > H/a`,
		"cp -RP s1/lf s2/lf H/",
	} {
		cmd = strings.ReplaceAll(cmd, "H", hooksRel)
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, wantUnlisted, "run it as a separate Bash call")
	}
}

// A path with a .. after a name is not lifted: what it names depends on
// whether that name is a link.
func TestRoleWritesDotDot(t *testing.T) {
	env, inst := roleWritesFixture(t)
	hooks := filepath.Join(inst, filepath.FromSlash(hooksRel))
	if err := os.MkdirAll(filepath.Join(inst, ".niwa", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst, ".niwa", "sub"), filepath.Join(hooks, "li")); err != nil {
		t.Fatal(err)
	}
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		"echo x > " + hooksRel + "/li/../authority.json",
		"echo x > " + hooks + "/li/../authority.json",
	} {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "no role lifts")
	}
}

// Each half of a refused line is lifted as a call of its own, and so are the
// ordinary lines that write one path once.
func TestRoleWritesLineLifts(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		"cp -R tmpl H/new",
		"chmod +x H/new/run.sh",
		"mv a.sh H/",
		"cp a.sh H/",
		"chmod +x H/a.sh",
		"cp a.sh H/a.sh && cp b.sh H/b.sh",
		"cp a.sh b.sh H/",
		"mkdir -p H/n && cp a.sh H/n/a.sh",
		"cd public/dot-niwa && cp ../../a.sh .niwa/hooks/a.sh && git add -A && git commit -m x",
		"git -C public/dot-niwa status && echo x > H/a.sh",
		`cp "$SRC" H/a.sh`,
		`mkdir -p H/n && cp "$SRC" H/n/a.sh && echo done`,
		"rm H/*.sh H/*.txt",
		"cp *.sh H/",
		"find H -name '*.bak' -delete",
		"echo x > H/a.sh && bash -n H/a.sh",
		"sed -i '' s/a/b/ H/pre.sh",
		"env A=b cp a.sh H/a.sh",
		"cd public/dot-niwa/src && echo x > ../.niwa/hooks/a.sh",
	} {
		cmd = strings.ReplaceAll(cmd, "H", hooksRel)
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Rule != "role:upkeep" {
			t.Errorf("%s: rule %q, want role:upkeep", cmd, v.Rule)
		}
	}
}
