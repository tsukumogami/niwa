// Command child is a scripted stand-in for `claude -p` with stream input and
// output. It speaks the part of the protocol the host uses, needs no login and
// answers every message the same way. The messages and modes it supports are
// listed in ../README.md; change the two together.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

const sessionID = "00000000-0000-4000-8000-000000000000"

func main() {
	ignoreClose := flag.Bool("ignore-close", false, "stay alive after standard input closes")
	ignoreTerm := flag.Bool("ignore-term", false, "ignore SIGTERM")
	silent := flag.Bool("silent", false, "read messages and never reply")
	leaveProcess := flag.Bool("leave-process", false, "start a second process in the same group that outlives this one")
	flag.Parse()

	if *ignoreTerm {
		signal.Ignore(syscall.SIGTERM)
	}
	if *leaveProcess {
		// It's given none of this child's standard streams, so the host sees
		// them close when the child exits while the process group stays.
		if err := exec.Command(os.Args[0], "--ignore-close").Start(); err != nil {
			fail(err)
		}
	}
	if err := converse(os.Stdin, os.Stdout, *silent); err != nil {
		fail(err)
	}
	for *ignoreClose {
		time.Sleep(time.Hour)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "child:", err)
	os.Exit(1)
}

// converse answers each user message on in until it ends.
func converse(in io.Reader, out io.Writer, silent bool) error {
	r := bufio.NewReader(in)
	enc := json.NewEncoder(out)
	for turns := 0; ; {
		line, err := r.ReadBytes('\n')
		if err == io.EOF && len(line) == 0 {
			return nil
		}
		if err != nil && err != io.EOF {
			return err
		}
		var msg struct {
			Type    string `json:"type"`
			Message struct {
				Role    string  `json:"role"`
				Content *string `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			return fmt.Errorf("unreadable line: %w", err)
		}
		if msg.Type != "user" || msg.Message.Role != "user" || msg.Message.Content == nil {
			return fmt.Errorf("not a user message with text content: %s", bytes.TrimSpace(line))
		}
		if silent {
			continue
		}
		turns++
		reply := "echo: " + *msg.Message.Content
		lines := []map[string]any{
			{"type": "assistant", "session_id": sessionID, "parent_tool_use_id": nil, "message": map[string]any{
				"role":    "assistant",
				"content": []map[string]any{{"type": "text", "text": reply}},
			}},
			{"type": "result", "subtype": "success", "is_error": false, "session_id": sessionID, "num_turns": turns, "result": reply},
		}
		if turns == 1 {
			init := map[string]any{"type": "system", "subtype": "init", "session_id": sessionID, "claude_code_version": "scripted"}
			lines = append([]map[string]any{init}, lines...)
		}
		for _, l := range lines {
			if err := enc.Encode(l); err != nil {
				return err
			}
		}
	}
}
