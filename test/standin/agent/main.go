// Command agent is a stand-in for the coding agents niwa launches. It writes
// down how it was started and leaves the job entry niwa reads afterwards. Under
// the name codex it answers as Codex does, and under any other as Claude Code
// does. It talks to no model and needs no login.
//
// Each start is one JSON line in the file runs.jsonl beside the program: its
// arguments, its environment and its working directory. The first message of a
// session its caller holds is in the file first-message there, and what its start
// hooks printed in the file context.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// start is one line of runs.jsonl.
type start struct {
	Program string   `json:"program"`
	Args    []string `json:"args"`
	Env     []string `json:"env"`
	Dir     string   `json:"dir"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "stand-in agent:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	name, beside := filepath.Base(os.Args[0]), filepath.Dir(self)
	if err := appendLine(filepath.Join(beside, "runs.jsonl"), start{name, args, os.Environ(), dir}); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("no arguments")
	}
	if name == "codex" {
		return codex(args, beside, dir)
	}
	return claude(args, beside, dir)
}

// appendLine adds v to the file at path as one line of JSON, in one write.
func appendLine(path string, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// newSession is the id of the next session: the same ones, in the same order,
// in every fixture.
func newSession(beside string) (string, error) {
	path := filepath.Join(beside, "sessions")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	n := len(data) + 1
	if err := os.WriteFile(path, append(data, '.'), 0o600); err != nil {
		return "", err
	}
	return fmt.Sprintf("%08d-0000-4000-8000-000000000000", n), nil
}

func claude(args []string, beside, dir string) error {
	jobs := filepath.Join(os.Getenv("HOME"), ".claude", "jobs")
	// A session its caller holds runs its start hooks, says so, gets its first
	// message on standard input, as a line of JSON, and leaves no job.
	if i := slices.Index(args, "--session-id"); i >= 0 && i+1 < len(args) {
		if err := startHooks(args, beside, dir, args[i+1]); err != nil {
			return err
		}
		fmt.Println("waiting for a message")
		if j := slices.Index(args, "--input-format"); j < 0 || j+1 >= len(args) || args[j+1] != "stream-json" {
			return fmt.Errorf("no streamed input: %q", args)
		}
		var line struct {
			Type    string `json:"type"`
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
		}
		input, err := io.ReadAll(os.Stdin) // the caller has to close it
		if err != nil {
			return err
		}
		if len(input) > 0 {
			if strings.Index(string(input), "\n") != len(input)-1 {
				return fmt.Errorf("the input is not one line: %q", input)
			}
			if err := json.Unmarshal(input, &line); err != nil {
				return err
			}
			if line.Type != "user" || line.Message.Role != "user" {
				return fmt.Errorf("the input is no user message: %q", input)
			}
			if err := os.WriteFile(filepath.Join(beside, "first-message"), []byte(line.Message.Content), 0o600); err != nil {
				return err
			}
		}
		fmt.Println("started " + args[i+1])
		return nil
	}
	switch args[0] {
	case "--version":
		fmt.Println("2.1.332 (Claude Code)")
	case "--bg":
		id := ""
		for i, a := range args {
			if a == "--resume" && i+1 < len(args) {
				id = args[i+1]
			}
		}
		if id == "" {
			var err error
			if id, err = newSession(beside); err != nil {
				return err
			}
		}
		job := filepath.Join(jobs, id[:8])
		if err := os.MkdirAll(job, 0o700); err != nil {
			return err
		}
		state, err := json.Marshal(map[string]string{"sessionId": id, "template": "bg", "state": "running", "cwd": dir})
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(job, "state.json"), state, 0o600); err != nil {
			return err
		}
		fmt.Println("backgrounded · " + id[:8])
	case "agents":
		// Every job there is, none with a live process.
		rows := []map[string]any{}
		entries, err := os.ReadDir(jobs)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		for _, e := range entries {
			data, err := os.ReadFile(filepath.Join(jobs, e.Name(), "state.json"))
			if err != nil {
				return err
			}
			var state map[string]string
			if err := json.Unmarshal(data, &state); err != nil {
				return err
			}
			rows = append(rows, map[string]any{"id": e.Name(), "sessionId": state["sessionId"], "kind": "background", "state": "done", "cwd": state["cwd"]})
		}
		return json.NewEncoder(os.Stdout).Encode(rows)
	case "rm":
		return os.RemoveAll(filepath.Join(jobs, filepath.Base(args[1])))
	case "plugin", "attach", "logs", "stop":
	default:
		return fmt.Errorf("unsupported arguments %q", args)
	}
	return nil
}

func codex(args []string, beside, dir string) error {
	line := strings.Join(args, " ")
	switch {
	case strings.Contains(line, "mcp list"):
		fmt.Println("[]")
	case args[0] == "exec":
		id, err := newSession(beside)
		if err != nil {
			return err
		}
		day := filepath.Join(os.Getenv("HOME"), ".codex", "sessions", "2026", "03", "04")
		if err := os.MkdirAll(day, 0o700); err != nil {
			return err
		}
		return appendLine(filepath.Join(day, "rollout-2026-03-04T05-06-07-"+id+".jsonl"), map[string]any{
			"type":    "session_meta",
			"payload": map[string]string{"id": id, "session_id": id, "cwd": dir},
		})
	default:
		return fmt.Errorf("unsupported arguments %q", args)
	}
	return nil
}
