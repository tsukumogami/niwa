package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
)

// openReviewForReal opens f's review through the real settings check.
func openReviewForReal(t *testing.T, f *watchContinueFixture) (attached []string, err error) {
	t.Helper()
	o := newWatchOpenFixture(t)
	watchOpenContainedFunc = checkOpenContained
	o.root, o.rec = f.root, f.loadRecord(t)
	_, err = o.open(t, &fakeWatchOpenClient{
		requested:           []github.PRRef{{Owner: o.rec.Owner, Repo: o.rec.Repo, Number: o.rec.Number}},
		fakeFreshnessClient: fakeFreshnessClient{headByNum: map[int]github.PullHead{o.rec.Number: {SHA: o.rec.DispatchedSHA}}},
	})
	return o.attached, err
}

// assertInOrder checks that err holds every part, each after the one before.
func assertInOrder(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("open went on, want a refusal")
	}
	rest := err.Error()
	for _, p := range parts {
		i := strings.Index(rest, p)
		if i < 0 {
			t.Fatalf("%q is missing or out of order in: %v", p, err)
		}
		rest = rest[i+len(p):]
	}
}

// Open sends a review whose niwa is gone to retask first, and retask does
// repair it, also when that niwa wrote other settings than this one: another
// mode, another guard command, one hook fewer, another sandbox block.
func TestWatchOpen_RecordedNiwaGoneRetaskRepairs(t *testing.T) {
	for name, sandbox := range map[string]bool{"off": false, "sandboxed": true} {
		t.Run(name, func(t *testing.T) {
			old := installedNiwa(t)
			t.Cleanup(watch.SetGuardBinPath(old))
			f := newFollowupFixture(t, sandbox, nil)
			editReviewSettings(t, f.inst, func(s map[string]any) {
				s["permissions"].(map[string]any)["defaultMode"] = "default"
				if sandbox {
					s["sandbox"].(map[string]any)["filesystem"] = map[string]any{}
				}
				hooks := s["hooks"].(map[string]any)
				pre := hooks["PreToolUse"].([]any)
				h := pre[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
				cmd := h["command"].(string)
				h["command"] = strings.Replace(cmd, "; ec=", " --older-flag; ec=", 1)
				if h["command"] == cmd {
					t.Fatal("the guard command wasn't changed")
				}
				hooks["PreToolUse"] = pre[:len(pre)-1]
			})
			rec := f.loadRecord(t)
			var err error
			if rec.SettingsDigest, err = watch.ReviewSettingsDigest(f.inst); err != nil {
				t.Fatal(err)
			}
			if err := watch.SaveStagedRecord(f.root, rec); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(old); err != nil {
				t.Fatal(err)
			}
			watch.SetGuardBinPath("/new/niwa")

			attached, err := openReviewForReal(t, f)
			assertInOrder(t, err, "is gone or can't be run",
				`First try niwa retask `+rec.Handle+` "<text>"`, "sends it the text as its next turn",
				"If retask refuses", "wait until a review at work is idle", "fix what it names", "try again",
				"Only if that doesn't help: Read its draft in", dismissReviewHint(rec))
			if len(attached) != 0 {
				t.Errorf("attached %v, want nothing", attached)
			}
			if _, _, err := f.followup(t, false, false); err != nil {
				t.Fatalf("retask refused: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(f.inst, ".claude", "settings.json"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), old) || strings.Contains(string(data), "older-flag") {
				t.Error("a hook of the earlier niwa is left")
			}
			if attached, err := openReviewForReal(t, f); err != nil || len(attached) != 1 {
				t.Errorf("open after retask: attached %v, err %v", attached, err)
			}
		})
	}
}

// Retask refuses a review with an older list, so open never sends one there:
// the message goes from the refusal to the discard.
func TestWatchOpen_OlderListIsNotSentToRetask(t *testing.T) {
	for name, c := range map[string]struct {
		put  func(t *testing.T, inst, old string)
		says string
		want error
	}{
		"recorded niwa gone": {func(t *testing.T, _, old string) {
			if err := os.Remove(old); err != nil {
				t.Fatal(err)
			}
			watch.SetGuardBinPath("/new/niwa")
		}, "is gone or can't be run", errRecordedNiwaGone},
		"other settings": {func(t *testing.T, inst, _ string) {
			editReviewSettings(t, inst, func(s map[string]any) { s["permissions"].(map[string]any)["defaultMode"] = "default" })
		}, "aren't the ones this niwa gives a session", errOtherSettings},
	} {
		for list, older := range map[string]bool{"older list": true, "this niwa's list": false} {
			t.Run(name+", "+list, func(t *testing.T) {
				old := installedNiwa(t)
				t.Cleanup(watch.SetGuardBinPath(old))
				f := newFollowupFixture(t, true, nil)
				rec := f.loadRecord(t)
				if older {
					rec = stagedByAnOlderNiwa(t, f)
				}
				c.put(t, f.inst, old)
				attached, err := openReviewForReal(t, f)
				if !errors.Is(err, c.want) || len(attached) != 0 {
					t.Fatalf("attached %v, err %v, want %v", attached, err, c.want)
				}
				if !older {
					assertInOrder(t, err, c.says, "First try niwa retask "+rec.Handle, "Only if that doesn't help: Read its draft in")
					return
				}
				assertInOrder(t, err, c.says, ". An older niwa staged this review without CLAUDE_CODE_MESSAGING_TOKEN",
					"Have a person run niwa watch discard "+rec.Handle, "stages the pull request again at its current commit")
				if strings.Contains(err.Error(), "retask") {
					t.Errorf("open names retask, which refuses this review: %v", err)
				}
				if _, _, err := f.followup(t, false, false); err == nil || !strings.Contains(err.Error(), "an older niwa staged this review") {
					t.Errorf("retask: %v, want its refusal of an older list", err)
				}
			})
		}
	}
}

// A .claude/settings.local.json added after staging is looked at and taken
// out, and open then goes on. Discard would keep the review for it.
func TestWatchOpen_AddedLocalSettings(t *testing.T) {
	f := newFollowupFixture(t, false, nil)
	path := filepath.Join(f.inst, ".claude", "settings.local.json")
	for _, doc := range []string{`{"disableAllHooks":true}`, `{"env":{"DEPLOY_KEY":"value-other-2"}}`, `{"env":{"DEPLOY_KEY":"value-other-2"`} {
		writeTestFile(t, path, doc)
		_, err := openReviewForReal(t, f)
		assertInOrder(t, err, "settings.local.json", "added or replaced since the session was staged",
			"Look at the file first", "moved out of the instance or deleted", "run niwa watch open")
		if strings.Contains(err.Error(), "niwa watch discard") || strings.Contains(err.Error(), "value-") {
			t.Errorf("%s: the refusal names a value, or discard, which keeps the review: %v", doc, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if attached, err := openReviewForReal(t, f); err != nil || len(attached) != 1 {
		t.Errorf("open without the file: attached %v, err %v", attached, err)
	}
}

// A change to what Claude Code loads from the instance's root refuses open of
// both kinds and names the path, and so does a link there in any letter case.
// Once it's taken back, open goes on. The empty files a sandbox leaves don't
// refuse it.
func TestWatchOpen_ChangedRoot(t *testing.T) {
	put := func(rel, body string) func(*testing.T, string) {
		return func(t *testing.T, inst string) {
			writeTestFile(t, filepath.Join(inst, filepath.FromSlash(rel)), body)
		}
	}
	check := func(t *testing.T, inst string, open func() ([]string, error)) {
		t.Helper()
		for _, rel := range []string{"AGENTS.md", ".git", ".claude/empty"} {
			put(rel, "")(t, inst)
		}
		if attached, err := open(); err != nil || len(attached) != 1 {
			t.Fatalf("with empty files: attached %v, err %v", attached, err)
		}
		for rel, change := range map[string]func(*testing.T, string){
			"CLAUDE.local.md":           put("CLAUDE.local.md", "text"),
			".claude/skills/x/SKILL.md": put(".claude/skills/x/SKILL.md", "text"),
		} {
			change(t, inst)
			attached, err := open()
			if err == nil || !strings.Contains(err.Error(), rel) || len(attached) != 0 {
				t.Errorf("%s: attached %v, err %v, want a refusal naming it", rel, attached, err)
			}
			top, _, _ := strings.Cut(strings.TrimPrefix(rel, ".claude/"), "/")
			if strings.HasPrefix(rel, ".claude/") {
				top = filepath.Join(".claude", top)
			}
			if err := os.RemoveAll(filepath.Join(inst, top)); err != nil {
				t.Fatal(err)
			}
		}
		for _, l := range rootLinks(t) {
			want := l.spelled + " at the instance's root is a link"
			if l.listed {
				want = `changed since the session was staged ("` + l.name + `"`
			}
			takeBack := l.put(t, inst)
			attached, err := open()
			if err == nil || !strings.Contains(err.Error(), want) || len(attached) != 0 {
				t.Errorf("%s as a link: attached %v, err %v, want a refusal saying %q", l.spelled, attached, err, want)
			}
			takeBack()
		}
		if attached, err := open(); err != nil || len(attached) != 1 {
			t.Errorf("with every change taken back: attached %v, err %v", attached, err)
		}
	}
	t.Run("a review", func(t *testing.T) {
		f := newFollowupFixture(t, true, nil)
		check(t, f.inst, func() ([]string, error) { return openReviewForReal(t, f) })
	})
	t.Run("a document session", func(t *testing.T) {
		f := setupDecide(t)
		prev := readSavedOptionsFunc
		t.Cleanup(func() { readSavedOptionsFunc = prev })
		readSavedOptionsFunc = func(string, string) ([]string, error) {
			return testDocumentLaunch(f.inst, decideTestHandle, "p", "", "/p", f.store, testDocumentPlaces(f.inst, f.store), launchplan.EnvShape{ReapKey: "k"}).Passthrough, nil
		}
		check(t, f.inst, func() ([]string, error) {
			_, attached, err := f.openDocument(t)
			return attached, err
		})
	})
}

// An env entry back in a repository's settings file refuses open of both kinds,
// also when the root's settings are off too, and the refusal names that file.
// With the entry gone, open goes on. An empty file at the root holds nothing.
func TestWatchOpen_RepositorySettingsEntry(t *testing.T) {
	const rel, doc = "public/app/.claude/settings.local.json", `{"env":{"NIWA_BIN":"/n","DEPLOY_KEY":"value-other-2"}}`
	for name, start := range map[string]func(t *testing.T) (string, func() ([]string, error)){
		"a review": func(t *testing.T) (string, func() ([]string, error)) {
			f := newFollowupFixture(t, true, nil)
			return f.inst, func() ([]string, error) { return openReviewForReal(t, f) }
		},
		"a document session": func(t *testing.T) (string, func() ([]string, error)) {
			f := setupDecide(t)
			prev := readSavedOptionsFunc
			t.Cleanup(func() { readSavedOptionsFunc = prev })
			readSavedOptionsFunc = func(string, string) ([]string, error) {
				return testDocumentLaunch(f.inst, decideTestHandle, "p", "", "/p", f.store, testDocumentPlaces(f.inst, f.store), launchplan.EnvShape{ReapKey: "k"}).Passthrough, nil
			}
			return f.inst, func() ([]string, error) { _, attached, err := f.openDocument(t); return attached, err }
		},
	} {
		t.Run(name, func(t *testing.T) {
			inst, open := start(t)
			path, root := filepath.Join(inst, filepath.FromSlash(rel)), filepath.Join(inst, ".claude", "settings.json")
			good, err := os.ReadFile(root)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(inst, ".claude", "settings.local.json"), "")
			writeTestFile(t, path, doc)
			refused := func(what string) {
				t.Helper()
				attached, err := open()
				assertInOrder(t, err, rel, "DEPLOY_KEY", "Take what it names out", "run niwa watch open", "discard")
				if len(attached) != 0 || strings.Contains(err.Error(), "value-") || strings.Contains(err.Error(), "retask") {
					t.Errorf("%s: attached %v, err %v", what, attached, err)
				}
			}
			refused("the entry alone")
			editReviewSettings(t, inst, func(s map[string]any) { s["disableAllHooks"] = true })
			refused("the root's settings changed too")
			writeTestFile(t, root, string(good))
			writeTestFile(t, path, `{"env":{"NIWA_BIN":"/n"}}`)
			if attached, err := open(); err != nil || len(attached) != 1 {
				t.Errorf("open without the entry: attached %v, err %v", attached, err)
			}
		})
	}
}

// One that was there at staging and only edited is no added file, so discard
// is the way on.
func TestWatchOpen_LocalSettingsFromStaging(t *testing.T) {
	f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		s.BeforeApply = func(t *testing.T, inst string) {
			writeTestFile(t, filepath.Join(inst, ".claude", "settings.local.json"), `{}`)
		}
	})
	path := filepath.Join(f.inst, ".claude", "settings.local.json")
	const bad = `{"disableAllHooks":true}`
	writeTestFile(t, path, bad)
	writeTestFile(t, filepath.Join(f.inst, ".claude", "notes.md"), "another file was added")
	_, err := openReviewForReal(t, f)
	assertInOrder(t, err, "settings.local.json", dismissReviewHint(f.loadRecord(t)))
	if strings.Contains(err.Error(), "added or replaced") {
		t.Errorf("the refusal calls the file added: %v", err)
	}

	// Turned into a link, it's what discard keeps the review for.
	target := filepath.Join(t.TempDir(), "local.json")
	writeTestFile(t, target, bad)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	_, err = openReviewForReal(t, f)
	assertInOrder(t, err, "added or replaced since", "Look at the file first")
}

// Settings that aren't this niwa's name retask first, and discard only for
// when that isn't the way on.
func TestWatchOpen_OtherSettingsAdvice(t *testing.T) {
	f := newFollowupFixture(t, false, nil)
	f.plan.sandbox = true
	_, err := openReviewForReal(t, f)
	assertInOrder(t, err, "aren't the ones", "First try niwa retask", "If retask refuses", "try again",
		"Only if that doesn't help: ", "niwa watch discard")
}

// A file that can't be read is tried again before anything about discarding.
func TestWatchOpen_UnreadableIsTriedAgain(t *testing.T) {
	want := func(t *testing.T, err error, what string) {
		t.Helper()
		assertInOrder(t, err, what+" can't be read", "Run niwa watch open "+watchContinueHandle+" again first",
			"If it still can't be read: ", "niwa watch discard")
	}
	t.Run("saved options", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		prev := readSavedOptionsFunc
		t.Cleanup(func() { readSavedOptionsFunc = prev })
		readSavedOptionsFunc = func(string, string) ([]string, error) { return nil, errors.New("torn") }
		_, err := openReviewForReal(t, f)
		want(t, err, "the options saved with its session")
	})
	t.Run("settings.json", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		writeTestFile(t, filepath.Join(f.inst, ".claude", "settings.json"), `{`)
		_, err := openReviewForReal(t, f)
		want(t, err, "its .claude/settings.json")
	})
}

// Retask and watch_sandbox are for reviews, so a document session's refusals
// never name them, and the advice for an unreadable or added file holds for it
// too.
func TestWatchOpen_DocumentRefusalsNeverNameRetask(t *testing.T) {
	refused := func(t *testing.T, f *watchDecideFixture, cause string) {
		t.Helper()
		_, attached, err := f.openDocument(t)
		assertInOrder(t, err, cause, discardDocumentsCommand)
		if len(attached) != 0 {
			t.Errorf("attached %v, want nothing", attached)
		}
		if strings.Contains(err.Error(), "retask") || strings.Contains(err.Error(), "watch_sandbox") {
			t.Errorf("the refusal names what is only for a review: %v", err)
		}
	}
	t.Run("other settings", func(t *testing.T) {
		f := setupDecide(t)
		editReviewSettings(t, f.inst, func(s map[string]any) { s["disableAllHooks"] = true })
		refused(t, f, "aren't the ones")
	})
	t.Run("recorded niwa gone", func(t *testing.T) {
		old := installedNiwa(t)
		t.Cleanup(watch.SetGuardBinPath(old))
		f := setupDecide(t)
		f.rec.GuardPath = old
		if err := os.Remove(old); err != nil {
			t.Fatal(err)
		}
		watch.SetGuardBinPath("/new/niwa")
		refused(t, f, "is gone or can't be run")
	})
	t.Run("unreadable settings.json", func(t *testing.T) {
		f := setupDecide(t)
		writeTestFile(t, filepath.Join(f.inst, ".claude", "settings.json"), `{`)
		refused(t, f, "again first")
	})
	t.Run("added settings.local.json", func(t *testing.T) {
		f := setupDecide(t)
		writeTestFile(t, filepath.Join(f.inst, ".claude", "settings.local.json"), `{"disableAllHooks":true}`)
		_, attached, err := f.openDocument(t)
		assertInOrder(t, err, "Look at the file first", "run niwa watch open")
		if len(attached) != 0 || strings.Contains(err.Error(), "niwa watch discard") {
			t.Errorf("attached %v, err %v, want nothing attached and no discard", attached, err)
		}
	})
}
