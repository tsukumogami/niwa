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

// settings is what the stand-in reads of a Claude Code settings file.
type settings struct {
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

// startHooks runs the hooks of a session's first start as Claude Code does:
// those in the person's settings, in the settings of the folder it starts in and
// in the file --settings names, the ones whose matcher has the source, with the
// event on standard input. It runs none when a settings file, CLAUDE_CODE_SIMPLE or
// CLAUDE_CODE_SAFE_MODE turns them off. What they print is the session's context,
// which goes to the file context beside the program, as one line for each start.
func startHooks(args []string, beside, dir, session string) error {
	files := []string{
		filepath.Join(os.Getenv("HOME"), ".claude", "settings.json"),
		filepath.Join(dir, ".claude", "settings.json"),
		filepath.Join(dir, ".claude", "settings.local.json"),
	}
	if i := slices.Index(args, "--settings"); i >= 0 && i+1 < len(args) {
		files = append(files, args[i+1])
	}
	const source = "startup"
	off := os.Getenv("CLAUDE_CODE_SIMPLE") != "" || os.Getenv("CLAUDE_CODE_SAFE_MODE") != ""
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
		off = off || s.DisableAllHooks
		for _, entry := range s.Hooks.SessionStart {
			if entry.Matcher != "" && !slices.Contains(strings.Split(entry.Matcher, "|"), source) {
				continue
			}
			for _, h := range entry.Hooks {
				commands = append(commands, h.Command)
			}
		}
	}
	if off {
		commands = nil
	}
	event, err := json.Marshal(map[string]string{"session_id": session, "cwd": dir, "hook_event_name": "SessionStart", "source": source})
	if err != nil {
		return err
	}
	context := ""
	for _, command := range commands {
		cmd := exec.Command("/bin/sh", "-c", command)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "CLAUDE_PROJECT_DIR="+dir)
		cmd.Stdin = strings.NewReader(string(event))
		// A hook that fails stops no session.
		said, _ := cmd.Output()
		context += string(said)
	}
	return appendLine(filepath.Join(beside, "context"), context)
}
