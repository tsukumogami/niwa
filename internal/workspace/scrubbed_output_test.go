package workspace

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/secret"
)

// These tests are about a context without childoutput.Apart's mark, as niwa's
// commands have. Every credential is made up, and no clone leaves the machine.

const (
	printedPassword = "made-up-password"
	refusingURL     = "https://user:" + printedPassword + "@127.0.0.1:1/x/y.git"
)

func holdsNo(t *testing.T, what, text, credential string) {
	t.Helper()
	if strings.Contains(text, credential) {
		t.Errorf("%s shows the credential: %q", what, text)
	}
}

// ownGitSettings keeps the developer's configuration and prompts out of git.
func ownGitSettings(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0",
		"GIT_ASKPASS": "", "SSH_ASKPASS": "", "http_proxy": "", "https_proxy": "", "HTTPS_PROXY": "", "ALL_PROXY": "", "all_proxy": "",
	} {
		t.Setenv(k, v)
	}
}

// echoingGit puts a git first on PATH that prints its arguments and fails.
func echoingGit(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"fatal: ran $*\" >&2\nexit 128\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestSetupScriptOutputHoldsNoInheritedToken(t *testing.T) {
	const token = "made-up-inherited-token"
	t.Setenv("MADE_UP_TOKEN", token)
	repo := t.TempDir()
	writeSetupScript(t, repo, "01.sh", "#!/bin/sh\necho \"got $MADE_UP_TOKEN\"\nexit 3\n")
	vaultValue := secret.NewRedactor()
	vaultValue.Register([]byte(token))
	for name, red := range map[string]*secret.Redactor{
		"no redactor": nil, "a redactor without it": secret.NewRedactor(), "a redactor with it": vaultValue,
	} {
		t.Run(name, func(t *testing.T) {
			out := &syncBuffer{}
			res := RunSetupScripts(repo, "scripts/setup", NewReporterWithTTY(out, false), red)
			if len(res.Scripts) != 1 || res.Scripts[0].Error == nil {
				t.Fatalf("scripts = %+v", res.Scripts)
			}
			if !strings.Contains(out.String(), "got ***\n") {
				t.Errorf("printed %q", out.String())
			}
			holdsNo(t, "the printed line", out.String(), token)
			holdsNo(t, "the error", res.Scripts[0].Error.Error(), token)
		})
	}
}

// A script's line is printed while the script still runs, and what the script
// says without a newline at its end is printed too.
func TestSetupScriptOutputStaysLive(t *testing.T) {
	t.Setenv("MADE_UP_TOKEN", "made-up-inherited-token")
	repo, sign := t.TempDir(), filepath.Join(t.TempDir(), "seen")
	writeSetupScript(t, repo, "01.sh", "#!/bin/sh\necho first\ni=0\nwhile [ ! -e '"+sign+"' ]; do i=$((i+1)); [ $i -gt 300 ] && exit 9; sleep 0.1; done\nprintf 'last made-up'\n")
	out := &syncBuffer{}
	done := make(chan *SetupResult, 1)
	go func() { done <- RunSetupScripts(repo, "scripts/setup", NewReporterWithTTY(out, false), nil) }()
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(out.String(), "first\n"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("the first line isn't printed while the script runs")
			break
		}
	}
	if err := os.WriteFile(sign, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if res := <-done; len(res.Scripts) != 1 || res.Scripts[0].Error != nil {
		t.Errorf("scripts = %+v", res.Scripts)
	}
	if !strings.Contains(out.String(), "last made-up\n") {
		t.Errorf("printed %q", out.String())
	}
}

// A line a setup script finished is printed while the script waits, though it ends
// as a credential starts.
func TestSetupScriptLineIsPrintedAtOnce(t *testing.T) {
	t.Setenv("MADE_UP_API_KEY", "sk-made-up-value")
	repo, sign := t.TempDir(), filepath.Join(t.TempDir(), "seen")
	writeSetupScript(t, repo, "01.sh", "#!/bin/sh\necho 'confirm the access'\ni=0\nwhile [ ! -e '"+sign+"' ]; do i=$((i+1)); [ $i -gt 300 ] && exit 9; sleep 0.1; done\n")
	out := &syncBuffer{}
	done := make(chan *SetupResult, 1)
	go func() { done <- RunSetupScripts(repo, "scripts/setup", NewReporterWithTTY(out, false), nil) }()
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(out.String(), "confirm the access\n"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("the line isn't printed while the script waits")
			break
		}
	}
	if err := os.WriteFile(sign, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-done
}

// The user name of a URL goes from what git printed with the URL, and a folder of
// the same name stays.
func TestCloneErrorKeepsAFolderNamedLikeTheUser(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"fatal: ran $*\" >&2\nexit 128\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for place, call := range cloneCalls(t, "https://made-up-team@host.invalid/made-up-team/app") {
		text, printed := call()
		if text += printed; !strings.Contains(text, "https://host.invalid/made-up-team/app") || strings.Contains(text, "team@") {
			t.Errorf("%s: %q", place, text)
		}
	}
}

// cloneCalls are the places that clone a URL. Each returns the error and what
// was printed.
func cloneCalls(t *testing.T, url string) map[string]func() (string, string) {
	ctx := context.Background()
	return map[string]func() (string, string){
		"repository": func() (string, string) {
			out := &syncBuffer{}
			_, err := (&Cloner{}).CloneWith(ctx, url, filepath.Join(t.TempDir(), "x"), CloneOptions{}, NewReporterWithTTY(out, false))
			if err == nil {
				t.Fatal("the clone succeeded")
			}
			return err.Error(), out.String()
		},
		"configuration": func() (string, string) {
			_, _, err := shallowCloneToTemp(ctx, url, "")
			if err == nil {
				t.Fatal("the clone succeeded")
			}
			return err.Error(), ""
		},
		"marketplace": func() (string, string) {
			w := syncManagedMarketplaces(ctx, t.TempDir(), []managedMarketplace{{repo: "tools", cloneURL: url}})
			return strings.Join(w, "\n"), ""
		},
	}
}

func TestCloneOutputHoldsNoLogin(t *testing.T) {
	for name, git := range map[string]func(*testing.T){"git": ownGitSettings, "a git that prints its arguments": echoingGit} {
		t.Run(name, func(t *testing.T) {
			git(t)
			for place, call := range cloneCalls(t, refusingURL) {
				t.Run(place, func(t *testing.T) {
					text, printed := call()
					if !strings.Contains(text, "fatal:") {
						t.Fatalf("no words of git's in %q", text)
					}
					holdsNo(t, "the error", text, printedPassword)
					holdsNo(t, "the warning", printed, printedPassword)
				})
			}
		})
	}
}

// A server on this machine that asks for a login makes git name the user, and
// so does a password it can't use.
func TestCloneOutputHoldsNoRefusedLogin(t *testing.T) {
	ownGitSettings(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	for name, c := range map[string]struct{ url, credential string }{
		"a token as the user name": {"http://made-up-token@" + host + "/x/y.git", "made-up-token"},
		"a refused password":       {"http://user:" + printedPassword + "@" + host + "/x/y.git", printedPassword},
		"a newline in it":          {"http://user:" + printedPassword + "%0a@" + host + "/x/y.git", printedPassword},
		"a NUL in it":              {"http://user:" + printedPassword + "%00@" + host + "/x/y.git", printedPassword},
	} {
		for place, call := range cloneCalls(t, c.url) {
			t.Run(name+"/"+place, func(t *testing.T) {
				text, printed := call()
				holdsNo(t, "the error", text, c.credential)
				holdsNo(t, "the warning", printed, c.credential)
			})
		}
	}
}

// A refresh of a configuration that came from a URL with a login.
func TestSnapshotRefreshOutputHoldsNoLogin(t *testing.T) {
	echoingGit(t)
	for _, raw := range []string{refusingURL, "https://user:" + printedPassword + "@github.com/org/repo.git"} {
		src, err := ParseSourceURL(raw)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "config")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		mustWriteMarker(t, dir, Provenance{
			SourceURL: raw, Host: src.Host, Owner: src.Owner, Repo: src.Repo,
			ResolvedCommit: "cached-oid", FetchedAt: time.Now(), FetchMechanism: FetchMechanismGitClone,
		})
		err = EnsureConfigSnapshot(context.Background(), dir, &fakeFetcher{}, NewReporterWithTTY(&syncBuffer{}, false))
		if err == nil {
			t.Fatal("the clone succeeded")
		}
		if !strings.Contains(err.Error(), "fatal: ran") {
			t.Fatalf("no words of git's in %q", err)
		}
		holdsNo(t, "the error", err.Error(), printedPassword)
	}
}

// git's lines and the error made of them hold no inherited token, however git
// wrote it.
func TestRunGitWithReporter_ScrubsAnInheritedToken(t *testing.T) {
	const token = "made-up-inherited-token"
	t.Setenv("MADE_UP_TOKEN", token)
	var out syncBuffer
	cmd := exec.Command("sh", "-c", "printf 'fatal: said made-up-'; sleep 0.1; printf 'inherited-token\\n'; echo \"fatal: $MADE_UP_TOKEN\" >&2; exit 1")
	err := runGitWithReporter(context.Background(), NewReporterWithTTY(&out, false), cmd)
	if err == nil || !strings.Contains(err.Error(), "fatal: ***") || strings.Contains(err.Error(), "inherited-token") {
		t.Errorf("the error is %v", err)
	}
	if !strings.Contains(out.String(), "fatal: said ***\n") || strings.Contains(out.String(), "inherited-token") {
		t.Errorf("printed %q", out.String())
	}
}

// What niwa does about a failed clone depends on what git printed, not on what
// niwa shows of it.
func TestCloneDecisionsReadWhatGitPrinted(t *testing.T) {
	for words, decides := range map[string]func(error) bool{
		"Authentication failed":                        isPermanentCloneError,
		"already exists and is not an empty directory": gitFoundTargetOccupied,
		"Could not resolve host": func(err error) bool {
			reason, detail := classifyCloneFailure(err)
			if strings.Contains(detail, "resolve") {
				t.Errorf("the detail is %q", detail)
			}
			return reason == clidoc.CloneReasonNetwork
		},
	} {
		t.Setenv("MADE_UP_TOKEN", words)
		for name, ctx := range map[string]context.Context{
			"a command": context.Background(), "a library's caller": childoutput.Apart(context.Background()),
		} {
			var out syncBuffer
			cmd := exec.Command("sh", "-c", `echo hint; printf '\033[1mfatal: x: %s' "$MADE_UP_TOKEN" >&2; exit 128`)
			err := runGit(ctx, childoutput.StepClone, NewReporterWithTTY(&out, false), cmd)
			if err == nil {
				t.Fatal("the command succeeded")
			}
			err = fmt.Errorf("cloning: %w", err)
			if !decides(err) {
				t.Errorf("%s: %q decides nothing", name, words)
			}
			holdsNo(t, "the error", err.Error(), words)
			holdsNo(t, "the warning", out.String(), words)
		}
	}
}
