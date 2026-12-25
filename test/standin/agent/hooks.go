package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// startsOver is what the stand-in prints once its start hooks are done and it
// waits for a message.
const startsOver = "waiting for a message"

// settings is what the stand-in reads of a Claude Code settings file.
type settings struct {
	Env   map[string]string `json:"env"`
	Hooks struct {
		SessionStart []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"SessionStart"`
	} `json:"hooks"`
	DisableAllHooks bool `json:"disableAllHooks"`
}

// startHooks runs the hooks for a session's start, as Claude Code does: those
// in the settings of the folder it starts in and those in the file --settings
// names, the ones whose matcher has the source, with the event on standard
// input. What they print is the session's context, which goes to the file
// context beside the program as one line for each start. With
// CLAUDE_CODE_SIMPLE set it runs none.
func startHooks(args []string, beside, dir, session, source string) error {
	files := []string{filepath.Join(dir, ".claude", "settings.json"), filepath.Join(dir, ".claude", "settings.local.json")}
	if i := slices.Index(args, "--settings"); i >= 0 && i+1 < len(args) {
		files = append(files, args[i+1])
	}
	env := append(os.Environ(), "CLAUDE_PROJECT_DIR="+dir)
	simple := os.Getenv("CLAUDE_CODE_SIMPLE") != ""
	var commands []string
	for _, path := range files {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var s settings
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		simple = simple || s.DisableAllHooks || s.Env["CLAUDE_CODE_SIMPLE"] != ""
		for name, value := range s.Env {
			env = append(env, name+"="+value)
		}
		for _, entry := range s.Hooks.SessionStart {
			if entry.Matcher != "" && !slices.Contains(strings.Split(entry.Matcher, "|"), source) {
				continue
			}
			for _, h := range entry.Hooks {
				commands = append(commands, h.Command)
			}
		}
	}
	context := ""
	if !simple {
		event, err := json.Marshal(map[string]string{"session_id": session, "cwd": dir, "hook_event_name": "SessionStart", "source": source})
		if err != nil {
			return err
		}
		for _, command := range commands {
			cmd := exec.Command("/bin/sh", "-c", command)
			cmd.Dir, cmd.Env, cmd.Stdin = dir, env, strings.NewReader(string(event))
			// A hook that fails stops no session.
			said, _ := cmd.Output()
			context += string(said)
		}
	}
	if err := appendLine(filepath.Join(beside, "context"), context); err != nil {
		return err
	}
	fmt.Println(startsOver)
	return nil
}
