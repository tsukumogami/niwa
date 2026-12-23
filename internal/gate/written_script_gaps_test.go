package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// decideScriptHome is decideInPlace with ~ expanding to home, as the hook
// expands it.
func decideScriptHome(cmd, shell, home string, b Binding) Verdict {
	o := Floor().ShellopsOptions()
	o.Cwd = testInstance
	o.Shell = shell
	o.Home = home
	o.HomeOf = LookupHome
	r := shellops.Classify(cmd, o)
	return Decide(Input{Operations: r.Operations, Commands: r.Commands, Instance: testInstance, Text: cmd}, Floor(), binder(b), "default")
}

// TestWrittenScriptGaps: a listed script the line puts there before running
// it, by a copy or move into a directory, an extraction, a checkout of
// another commit's file, a dd or in-place edit in a directory known only at
// run time, a zsh brace list there, or a write through ~ run through $HOME,
// gets the verdict of the line that writes it with a redirect: its text is
// whatever the line put there.
func TestWrittenScriptGaps(t *testing.T) {
	const wrote = `echo 'gh pr merge 1' > merge-exec.sh && sh merge-exec.sh`
	const wroteD = `echo 'gh pr merge 1' > d/merge-exec.sh && sh d/merge-exec.sh`
	pairs := []struct {
		line, like string
		zshOnly    bool
	}{
		// A copy or move into a directory takes the source's file name.
		{`cp /tmp/x/merge-exec.sh . && sh merge-exec.sh`, wrote, false},
		{`cp /tmp/x/merge-exec.sh ./ && sh merge-exec.sh`, wrote, false},
		{`cp /tmp/x/merge-exec.sh d/ && sh d/merge-exec.sh`, wroteD, false},
		{`cp /tmp/x/merge-exec.sh d && sh d/merge-exec.sh`, wroteD, false},
		{`cp /tmp/x/a.sh /tmp/x/merge-exec.sh d && sh d/merge-exec.sh`, wroteD, false},
		{`mv /tmp/x/merge-exec.sh . && sh merge-exec.sh`, wrote, false},
		{`ln -s /tmp/x/merge-exec.sh . && sh merge-exec.sh`, wrote, false},
		{`ln -s /tmp/x/merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`install /tmp/x/merge-exec.sh d/ && sh d/merge-exec.sh`, wroteD, false},
		{`cp -t d /tmp/x/merge-exec.sh && sh d/merge-exec.sh`, wroteD, false},
		{`cp --target-directory=d /tmp/x/merge-exec.sh && sh d/merge-exec.sh`, wroteD, false},
		{`mv -t . /tmp/x/merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`rsync /tmp/x/merge-exec.sh d/ && sh d/merge-exec.sh`, wroteD, false},
		{`rsync -a /tmp/x/merge-exec.sh . && sh merge-exec.sh`, wrote, false},
		// A directory copied, moved or linked brings its files.
		{`cp -r /tmp/x d && sh d/merge-exec.sh`, wroteD, false},
		{`cp -R /tmp/d . && sh d/merge-exec.sh`, wroteD, false},
		{`cp -a /tmp/d . && sh d/sub/merge-exec.sh`, `echo 'gh pr merge 1' > d/sub/merge-exec.sh && sh d/sub/merge-exec.sh`, false},
		{`mv /tmp/x d && sh d/merge-exec.sh`, wroteD, false},
		{`ln -s /tmp/x d && sh d/merge-exec.sh`, wroteD, false},
		{`rsync -a /tmp/x/ d/ && sh d/merge-exec.sh`, wroteD, false},
		{`rsync -aR /tmp/x/merge-exec.sh d/ && sh d/tmp/x/merge-exec.sh`, `echo 'gh pr merge 1' > d/tmp/x/merge-exec.sh && sh d/tmp/x/merge-exec.sh`, false},
		// A source whose name isn't known, or a glob that may name it.
		{`cp "$F" . && sh merge-exec.sh`, wrote, false},
		{`cp /tmp/x/*.sh . && sh merge-exec.sh`, wrote, false},
		{`cp /tmp/x/m* d/ && sh d/merge-exec.sh`, wroteD, false},
		// An extraction over the name.
		{`tar -xf a.tar merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`tar xf a.tar && sh merge-exec.sh`, wrote, false},
		{`tar -xzf a.tgz -C d && sh d/merge-exec.sh`, wroteD, false},
		{`unzip -o a.zip && sh merge-exec.sh`, wrote, false},
		{`unzip -o a.zip -d d && sh d/merge-exec.sh`, wroteD, false},
		{`unzip a.zip -d d && sh d/sub/merge-exec.sh`, `echo 'gh pr merge 1' > d/sub/merge-exec.sh && sh d/sub/merge-exec.sh`, false},
		{`tar -x -f a.tar --directory=d && sh d/merge-exec.sh`, wroteD, false},
		{`tar --extract --file a.tar && sh merge-exec.sh`, wrote, false},
		{`bsdtar -xf a.tar && sh merge-exec.sh`, wrote, false},
		{`tar xzf a.tgz && ./merge-exec.sh`, wrote, false},
		// A member that may leave the directory, or one the walker can't
		// read: a listed name anywhere.
		{`tar -xPf a.tar && sh /opt/merge-exec.sh`, `echo 'gh pr merge 1' > /opt/merge-exec.sh && sh /opt/merge-exec.sh`, false},
		{`unzip -: a.zip && sh /opt/merge-exec.sh`, `echo 'gh pr merge 1' > /opt/merge-exec.sh && sh /opt/merge-exec.sh`, false},
		{`tar -xf a.tar -C "$D" && sh "$D"/merge-exec.sh`, wrote, false},
		// The file taken from another commit.
		{`git checkout other -- merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`git checkout other merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`git restore -s other merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`git restore --source=other -- merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`git checkout other -- d && sh d/merge-exec.sh`, wroteD, false},
		{`git checkout other -- . && sh merge-exec.sh`, wrote, false},
		{`git checkout -- merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`git checkout merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`git checkout other merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`git checkout other d && sh d/merge-exec.sh`, wroteD, false},
		{`git checkout other -- merge-exec.sh && sh "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, false},
		// A lone word no ref can be is a path, restored from the index.
		{`git checkout . && sh merge-exec.sh`, wrote, false},
		{`git checkout ./ && sh merge-exec.sh`, wrote, false},
		{`git checkout d/ && sh d/merge-exec.sh`, wroteD, false},
		{`git checkout ./d && sh d/merge-exec.sh`, wroteD, false},
		{`cd d && git checkout .. && sh ../merge-exec.sh`, wrote, false},
		// A word that may be the commit, then a path.
		{`git checkout "$B" d && sh d/merge-exec.sh`, wroteD, false},
		// A copy, move or link into a directory known only at run time,
		// for a run through such a directory.
		{`cp -r /tmp/x "$D" && sh "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, false},
		{`cp -r -t "$D" /tmp/x && sh "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, false},
		{`mv /tmp/x "$D" && sh "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, false},
		{`rsync -a /tmp/x/ "$D"/ && sh "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, false},
		{`cp /tmp/x/merge-exec.sh "$D"/ && sh "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, false},
		// ... for a run from a directory the walker doesn't know.
		{`cp /tmp/x/merge-exec.sh "$D"/ && cd "$D" && sh merge-exec.sh`, wrote, false},
		{`cp -r /tmp/x "$D"; cd "$D"; ./merge-exec.sh`, wrote, false},
		// ... and for a run by a path the walker reads, since the run-time
		// directory may be that path's (".", or the listed name itself),
		// unless what was copied is the run's own file.
		{`cp /tmp/x/merge-exec.sh "$D"/ && sh merge-exec.sh`, wrote, false},
		{`cp "$PWD"/build/merge-exec.sh "$D"/ && sh merge-exec.sh`, wrote, false},
		{`cp -r scripts "$D" && sh scripts/merge-exec.sh`, `echo 'gh pr merge 1' > scripts/merge-exec.sh && sh scripts/merge-exec.sh`, false},
		{`cp "$PWD"/merge-exec.sh "$D"/ && sh "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, false},
		{`rsync -a /tmp/x/ "$D"/ && sh merge-exec.sh`, wrote, false},
		{`cp -r /tmp/x "$D" && sh merge-exec.sh`, wrote, false},
		{`mv /tmp/x "$D" && sh merge-exec.sh`, wrote, false},
		{`cp "$F" "$D"/ && sh d/merge-exec.sh`, wroteD, false},
		// An unquoted word ending in / may split into options: D='-r /tmp/e'
		// makes this a recursive copy into /tmp/e.
		{`cp src $D/ && sh /tmp/e/src/merge-exec.sh`, `echo 'gh pr merge 1' > /tmp/e/src/merge-exec.sh && sh /tmp/e/src/merge-exec.sh`, false},
		{`git restore -SW merge-exec.sh && sh merge-exec.sh`, wrote, false},
		{`git checkout other -- '*.sh' && sh merge-exec.sh`, wrote, false},
		{`git -C d checkout other -- merge-exec.sh && sh d/merge-exec.sh`, wroteD, false},
		// A run-time directory, by its file name.
		{`echo 'gh pr merge 1' | dd of="$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, wrote, false},
		{`sed -i s/a/b/ "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`, wrote, false},
		{`echo 'gh pr merge 1' > "$D"/merge-exec.s{h,} && sh "$D"/merge-exec.sh`, wrote, true},
	}
	checks := map[string]bool{}
	for _, shell := range inPlaceShells {
		for _, s := range inPlaceSessions() {
			for _, p := range pairs {
				if p.zshOnly && shell != "/bin/zsh" {
					continue
				}
				want := decideInPlace(p.like, shell, s.b, nil)
				if want.Verdict != VerdictNone {
					checks[p.like] = true
				}
				for _, line := range scriptRuntimeForms(p.line) {
					if p.zshOnly && line != p.line {
						continue
					}
					got := decideInPlace(line, shell, s.b, nil)
					if got.Verdict != want.Verdict || got.Rule != want.Rule {
						t.Errorf("%s, %s: %s: %s/%s, want %s/%s as %s", shell, s.name, line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
					}
				}
			}
		}
	}
	for _, p := range pairs {
		if !checks[p.like] {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
	}
}

// TestWrittenScriptHomeTilde: a write through ~ and a run through $HOME
// name the same file.
func TestWrittenScriptHomeTilde(t *testing.T) {
	const home = "/home/u"
	pairs := []struct{ line, like string }{
		{`echo 'gh pr merge 1' > ~/merge-exec.sh && sh "$HOME"/merge-exec.sh`, `echo 'gh pr merge 1' > ~/merge-exec.sh && sh ~/merge-exec.sh`},
		{`echo 'gh pr merge 1' > "$HOME"/merge-exec.sh && sh ~/merge-exec.sh`, `echo 'gh pr merge 1' > ~/merge-exec.sh && sh ~/merge-exec.sh`},
		{`cp /tmp/x ~/merge-exec.sh && sh "$HOME"/merge-exec.sh`, `echo 'gh pr merge 1' > ~/merge-exec.sh && sh ~/merge-exec.sh`},
	}
	checks := map[string]bool{}
	for _, shell := range inPlaceShells {
		for _, s := range inPlaceSessions() {
			for _, p := range pairs {
				want := decideScriptHome(p.like, shell, home, s.b)
				if want.Verdict != VerdictNone {
					checks[p.like] = true
				}
				got := decideScriptHome(p.line, shell, home, s.b)
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %s: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
				}
			}
		}
	}
	for _, p := range pairs {
		if !checks[p.like] {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
	}
}

// TestWrittenScriptGapsHarmless: the harmless form of each keeps main's
// verdict, none in every session: a copy into a directory of no listed
// name, an extraction or checkout no listed script follows, and a listed
// script copied away from the name that runs.
func TestWrittenScriptGapsHarmless(t *testing.T) {
	for _, shell := range inPlaceShells {
		for _, s := range inPlaceSessions() {
			for _, line := range []string{
				`cp /tmp/x/build.sh d/ && sh d/build.sh`,
				`cp -t d /tmp/x/build.sh && sh d/build.sh`,
				`rsync /tmp/x/build.sh d/ && sh d/build.sh`,
				`mv /tmp/x/build.sh . && sh build.sh`,
				`tar -xf a.tar && make`,
				`tar -xf a.tar build.sh && sh build.sh`,
				`unzip -o a.zip && ls`,
				`git checkout other -- README.md && sh build.sh`,
				`git restore -s other README.md && sh build.sh`,
				`echo x | dd of="$D"/out.bin && sh "$D"/build.sh`,
				`sed -i s/a/b/ "$D"/notes.txt && sh "$D"/build.sh`,
				`cp merge-exec.sh /tmp/bak/ && sh build.sh`,
				`cp -r /tmp/x "$D" && cd "$D" && sh build.sh`,
				`cp /tmp/x/merge-exec.sh "$D"/ && sh build.sh`,
			} {
				for _, form := range scriptRuntimeForms(line) {
					if v := decideInPlace(form, shell, s.b, nil); v.Verdict != VerdictNone {
						t.Errorf("%s, %s: %s: %s/%s %q, want none", shell, s.name, form, v.Verdict, v.Rule, v.Reason)
					}
				}
			}
			// Another file copied next to a listed script, a directory
			// copied somewhere it doesn't run from, archives listed, made
			// or extracted elsewhere, and branches checked out: the run is
			// a plain run of the listed script.
			plain := decideInPlace(`sh merge-exec.sh`, shell, s.b, nil)
			for _, line := range []string{
				`cp /tmp/x/a.txt . && sh merge-exec.sh`,
				`cp -r src build && sh merge-exec.sh`,
				`mv a.txt b.txt && sh merge-exec.sh`,
				`ln -s /tmp/x/a.txt . && sh merge-exec.sh`,
				`rsync -a src/ build/ && sh merge-exec.sh`,
				`cp /tmp/x/*.txt . && sh merge-exec.sh`,
				`tar -tf a.tar && sh merge-exec.sh`,
				`tar -cf out.tar d && sh merge-exec.sh`,
				`tar tzf a.tgz && sh merge-exec.sh`,
				`tar -xf a.tar -C /tmp/y && sh merge-exec.sh`,
				`unzip -l a.zip && sh merge-exec.sh`,
				`unzip -o a.zip -d /tmp/y && sh merge-exec.sh`,
				`git checkout main && sh merge-exec.sh`,
				`git checkout -b topic && sh merge-exec.sh`,
				`git restore --staged merge-exec.sh && sh merge-exec.sh`,
				`git checkout other -- docs && sh merge-exec.sh`,
				`git checkout -f && sh merge-exec.sh`,
				`git checkout - && sh merge-exec.sh`,
				`git checkout "$B" && sh merge-exec.sh`,
				`cp merge-exec.sh "$D"/ && sh merge-exec.sh`,
				`cp ./merge-exec.sh "$D" && sh ./merge-exec.sh`,
				`cp "$PWD"/merge-exec.sh "$D"/ && sh merge-exec.sh`,
				`cp ${PWD}/merge-exec.sh "$D" && sh ./merge-exec.sh`,
				`mv merge-exec.sh "$D"/ && sh merge-exec.sh`,
				`cp a.txt "$D"/ && sh merge-exec.sh`,
				`cp src "$D"/ && sh merge-exec.sh`,
			} {
				for _, form := range scriptRuntimeForms(line) {
					if v := decideInPlace(form, shell, s.b, nil); v.Verdict != plain.Verdict || v.Rule != plain.Rule {
						t.Errorf("%s, %s: %s: %s/%s %q, want %s/%s as sh merge-exec.sh", shell, s.name, form, v.Verdict, v.Rule, v.Reason, plain.Verdict, plain.Rule)
					}
				}
			}
			// A branch or commit checked out writes no path of its own,
			// even for a script whose directory is known only at run time:
			// the words before -- name it, and so does a lone word that
			// isn't a listed name.
			plainD := decideInPlace(`sh "$D"/merge-exec.sh`, shell, s.b, nil)
			for _, line := range []string{
				`git checkout main && sh "$D"/merge-exec.sh`,
				`git checkout -b topic && sh "$D"/merge-exec.sh`,
				`git checkout other -- && sh "$D"/merge-exec.sh`,
				`git checkout main; sh "$D"/merge-exec.sh`,
				`git checkout "$B" && sh "$D"/merge-exec.sh`,
				`cp a.txt "$D"/ && sh "$D"/merge-exec.sh`,
			} {
				for _, form := range scriptRuntimeForms(line) {
					if v := decideInPlace(form, shell, s.b, nil); v.Verdict != plainD.Verdict || v.Rule != plainD.Rule {
						t.Errorf("%s, %s: %s: %s/%s %q, want %s/%s as a plain run", shell, s.name, form, v.Verdict, v.Rule, v.Reason, plainD.Verdict, plainD.Rule)
					}
				}
			}
		}
	}
}
