package removal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const livenessSession = "aaaaaaaa-1111-4111-8111-111111111111"

// livenessFixture is a home with no agent record store, a jobs directory and
// an instance directory.
func livenessFixture(t *testing.T) (env LivenessEnv, instance string) {
	t.Helper()
	root := t.TempDir()
	env = LivenessEnv{
		JobsDir:   filepath.Join(root, "jobs"),
		Home:      filepath.Join(root, "home"),
		LookupEnv: func(string) string { return "" },
		IdleGrace: time.Hour,
		Now:       time.Now(),
	}
	instance = filepath.Join(root, "instance")
	for _, d := range []string{env.JobsDir, env.Home, instance} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The jobs root's mode is set, not left to the runner's umask.
	if err := os.Chmod(env.JobsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return env, instance
}

func writeJob(t *testing.T, jobsDir, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(jobsDir, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobsDir, dir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadLivenessVerdict(t *testing.T) {
	ctx := context.Background()

	t.Run("listed session is live", func(t *testing.T) {
		env, instance := livenessFixture(t)
		writeJob(t, env.JobsDir, livenessSession[:8], `{"sessionId":"`+livenessSession+`","cwd":"`+instance+`"}`)
		r := ReadLiveness(ctx, env, LivenessUnit{Agent: "claude", SessionID: livenessSession, InstancePath: instance}, nil)
		if r.Liveness != LivenessLive || r.Reason != "" {
			t.Fatalf("reading = %+v, want live", r)
		}
	})

	t.Run("gone session is gone", func(t *testing.T) {
		env, instance := livenessFixture(t)
		r := ReadLiveness(ctx, env, LivenessUnit{Agent: "claude", SessionID: livenessSession, InstancePath: instance}, nil)
		if r.Liveness != LivenessGone || r.Reason != "" {
			t.Fatalf("reading = %+v, want gone", r)
		}
	})

	t.Run("gone session with another job rooted in the instance is live", func(t *testing.T) {
		env, instance := livenessFixture(t)
		writeJob(t, env.JobsDir, "bbbbbbbb", `{"sessionId":"bbbbbbbb-2222-4222-8222-222222222222","cwd":"`+filepath.Join(instance, "sub")+`"}`)
		r := ReadLiveness(ctx, env, LivenessUnit{Agent: "claude", SessionID: livenessSession, InstancePath: instance}, nil)
		if r.Liveness != LivenessLive || r.Reason != "a worker is still rooted in the instance" {
			t.Fatalf("reading = %+v, want live with the rooted reason", r)
		}
	})

	// Another session's entry under the prefix isn't this one, and it doesn't
	// show this one was deleted either: the reading can't tell, so it keeps
	// the instance (#1409).
	t.Run("an entry for another session under the prefix is unreadable", func(t *testing.T) {
		env, instance := livenessFixture(t)
		writeJob(t, env.JobsDir, livenessSession[:8], `{"sessionId":"aaaaaaaa-9999-4999-8999-999999999999"}`)
		r := ReadLiveness(ctx, env, LivenessUnit{Agent: "claude", SessionID: livenessSession, InstancePath: instance}, nil)
		if r.Liveness != LivenessUnreadable || !strings.Contains(r.Reason, "another session") {
			t.Fatalf("reading = %+v, want unreadable naming another session", r)
		}
	})

	t.Run("an unknown agent is unreadable", func(t *testing.T) {
		env, instance := livenessFixture(t)
		r := ReadLiveness(ctx, env, LivenessUnit{Agent: "nobody", SessionID: livenessSession, InstancePath: instance}, nil)
		if r.Liveness != LivenessUnreadable || r.Reason == "" {
			t.Fatalf("reading = %+v, want unreadable with a reason", r)
		}
	})

	t.Run("no jobs directory is unreadable, as the reap reads it", func(t *testing.T) {
		env, instance := livenessFixture(t)
		env.JobsDir = ""
		r := ReadLiveness(ctx, env, LivenessUnit{Agent: "claude", SessionID: livenessSession, InstancePath: instance}, nil)
		if r.Liveness != LivenessUnreadable || !strings.Contains(r.Reason, "niwa destroy <name>") {
			t.Fatalf("reading = %+v, want unreadable with the way out", r)
		}
	})
}

// TestReadLivenessTree holds the tree reading apart from the verdict: a
// session its runner still lists reads live and can have a quiet tree, and
// the busy evidence is the removal rule's own.
func TestReadLivenessTree(t *testing.T) {
	ctx := context.Background()
	env, instance := livenessFixture(t)
	writeJob(t, env.JobsDir, livenessSession[:8], `{"sessionId":"`+livenessSession+`","cwd":"`+instance+`"}`)
	u := LivenessUnit{Agent: "claude", SessionID: livenessSession, InstancePath: instance}
	outside := t.TempDir()

	for name, tc := range map[string]struct {
		procs *Listing
		want  Tree
	}{
		"no listing":        {nil, TreeUnread},
		"failed listing":    {&Listing{Err: errors.New("lsof went away")}, TreeUnreadable},
		"empty listing":     {&Listing{}, TreeQuiet},
		"a process outside": {&Listing{Procs: []Process{{PID: 7, Cwd: outside}}}, TreeQuiet},
		"a process inside":  {&Listing{Procs: []Process{{PID: 7, Cwd: outside}, {PID: 8, Cwd: filepath.Join(instance, "repo")}}}, TreeBusy},
		"the instance root": {&Listing{Procs: []Process{{PID: 9, Cwd: instance}}}, TreeBusy},
	} {
		t.Run(name, func(t *testing.T) {
			r := ReadLiveness(ctx, env, u, tc.procs)
			if r.Liveness != LivenessLive {
				t.Fatalf("liveness = %v, want live whatever the tree", r.Liveness)
			}
			if r.Tree != tc.want {
				t.Fatalf("tree = %v, want %v", r.Tree, tc.want)
			}
			if (r.Tree == TreeQuiet || r.Tree == TreeUnread) != (len(r.TreeEvidence) == 0) {
				t.Fatalf("tree %v with evidence %+v", r.Tree, r.TreeEvidence)
			}
			// The rule keeps a gone unit on exactly the evidence the
			// reading gives for a tree that isn't quiet.
			if tc.procs != nil {
				v := Evaluate(ctx, Unit{InstancePath: instance, Liveness: LivenessGone}, Policy{Processes: tc.procs, ConfigError: os.ErrNotExist})
				var liveness []Check
				for _, c := range v.Checks {
					if c.Name == CheckLiveness {
						c.Name = ""
						liveness = append(liveness, c)
					}
				}
				if !reflect.DeepEqual(liveness, r.TreeEvidence) {
					t.Fatalf("rule's liveness checks %+v, reading's evidence %+v", liveness, r.TreeEvidence)
				}
			}
		})
	}
}

func TestInstanceHasJobBesides(t *testing.T) {
	const other = "bbbbbbbb-2222-4222-8222-222222222222"
	t.Run("only the stopped session's own job", func(t *testing.T) {
		env, instance := livenessFixture(t)
		writeJob(t, env.JobsDir, livenessSession[:8], `{"sessionId":"`+livenessSession+`","cwd":"`+instance+`"}`)
		if InstanceHasJobBesides(env.JobsDir, instance, []string{livenessSession}) {
			t.Fatal("the stopped session's own job counted as another")
		}
	})
	t.Run("its job with no recorded id, matched by directory", func(t *testing.T) {
		env, instance := livenessFixture(t)
		writeJob(t, env.JobsDir, livenessSession[:8], `{"cwd":"`+instance+`"}`)
		if InstanceHasJobBesides(env.JobsDir, instance, []string{livenessSession}) {
			t.Fatal("the stopped session's own job counted as another")
		}
	})
	t.Run("another job rooted below the instance", func(t *testing.T) {
		env, instance := livenessFixture(t)
		writeJob(t, env.JobsDir, livenessSession[:8], `{"sessionId":"`+livenessSession+`","cwd":"`+instance+`"}`)
		writeJob(t, env.JobsDir, other[:8], `{"sessionId":"`+other+`","cwd":"`+filepath.Join(instance, "sub")+`"}`)
		if !InstanceHasJobBesides(env.JobsDir, instance, []string{livenessSession}) {
			t.Fatal("another job rooted in the instance was not found")
		}
	})
	t.Run("another job rooted elsewhere", func(t *testing.T) {
		env, instance := livenessFixture(t)
		writeJob(t, env.JobsDir, other[:8], `{"sessionId":"`+other+`","cwd":"`+instance+`-2"}`)
		if InstanceHasJobBesides(env.JobsDir, instance, []string{livenessSession}) {
			t.Fatal("a job in a sibling directory counted")
		}
	})
}

func TestInstanceHasRecordedSessionBesides(t *testing.T) {
	env, instance := livenessFixture(t)
	jobs := filepath.Join(env.Home, ".claude", "jobs")
	writeJob(t, jobs, livenessSession[:8], `{"sessionId":"`+livenessSession+`","cwd":"`+instance+`"}`)
	lookup := func(string) string { return "" }
	if _, found := InstanceHasRecordedSession(env.Home, lookup, time.Hour, instance, time.Now()); !found {
		t.Fatal("the session's record wasn't found")
	}
	if _, found := InstanceHasRecordedSessionBesides(env.Home, lookup, time.Hour, instance, time.Now(), []string{livenessSession}); found {
		t.Fatal("the session's own record counted as another")
	}
	const other = "bbbbbbbb-2222-4222-8222-222222222222"
	writeJob(t, jobs, other[:8], `{"sessionId":"`+other+`","cwd":"`+instance+`"}`)
	if _, found := InstanceHasRecordedSessionBesides(env.Home, lookup, time.Hour, instance, time.Now(), []string{livenessSession}); !found {
		t.Fatal("another session's record wasn't found")
	}
}

func TestNewProcessEnvResolvesOnlyTheListing(t *testing.T) {
	e := NewProcessEnv(os.Getenv("PATH"), t.TempDir())
	if e.Git != "" || e.Claude != "" || e.Gh != "" || e.Scratch != nil || e.Home != "" {
		t.Fatalf("process env resolved more than the listing needs: %+v", e)
	}
}
