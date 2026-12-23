// Command child is a scripted stand-in for `claude -p` with stream input and
// output. It speaks the part of the protocol the host uses, needs no login and,
// unless a flag says otherwise, answers every message the same way. The messages
// and modes it supports are listed in ../README.md; change the two together.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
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
	longTurn := flag.Bool("long-turn", false, "run the first message's turn until it is interrupted")
	ignoreInterrupt := flag.Bool("ignore-interrupt", false, "read interrupts and do nothing about them")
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
	if err := converse(os.Stdin, os.Stdout, *silent, *longTurn, *ignoreInterrupt); err != nil {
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

// message is a line the child reads: a user message or a control request.
type message struct {
	Type    string `json:"type"`
	UUID    string `json:"uuid"`
	Message struct {
		Role    string  `json:"role"`
		Content *string `json:"content"`
	} `json:"message"`
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype string `json:"subtype"`
	} `json:"request"`
}

// converse answers each message on in until it ends.
func converse(in io.Reader, out io.Writer, silent, longTurn, ignoreInterrupt bool) error {
	r := bufio.NewReader(in)
	enc := json.NewEncoder(out)
	turns := 0
	var running *message // the message whose turn hasn't ended
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF && len(line) == 0 {
			return nil
		}
		if err != nil && err != io.EOF {
			return err
		}
		var msg message
		if err := json.Unmarshal(line, &msg); err != nil {
			return fmt.Errorf("unreadable line: %w", err)
		}
		interrupt := msg.Type == "control_request" && msg.Request.Subtype == "interrupt"
		if !interrupt && (msg.Type != "user" || msg.Message.Role != "user" || msg.Message.Content == nil) {
			return fmt.Errorf("not a user message with text content or an interrupt: %s", bytes.TrimSpace(line))
		}
		if silent || interrupt && ignoreInterrupt {
			continue
		}

		var lines []map[string]any
		switch {
		case interrupt:
			lines = append(lines, map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": msg.RequestID, "response": map[string]any{},
			}})
			if running != nil {
				res := result(turns, running.UUID)
				res["subtype"], res["is_error"], res["terminal_reason"] = "error_during_execution", true, "aborted_streaming"
				lines = append(lines, res)
				running = nil
			}
		case running != nil:
			return errors.New("a message came while a turn was running")
		default:
			turns++
			if turns == 1 {
				lines = append(lines, map[string]any{"type": "system", "subtype": "init", "session_id": sessionID, "claude_code_version": "scripted"})
			}
			if longTurn && turns == 1 {
				running = &msg
				break
			}
			reply := "echo: " + *msg.Message.Content
			res := result(turns, msg.UUID)
			res["subtype"], res["is_error"], res["result"] = "success", false, reply
			lines = append(lines, map[string]any{"type": "assistant", "session_id": sessionID, "parent_tool_use_id": nil, "message": map[string]any{
				"role":    "assistant",
				"content": []map[string]any{{"type": "text", "text": reply}},
			}}, res)
		}
		for _, l := range lines {
			if err := enc.Encode(l); err != nil {
				return err
			}
		}
	}
}

// result is the part every result line has. Its uuid is its own. The message
// it answers is named only when that message carried a uuid.
func result(turns int, messageUUID string) map[string]any {
	res := map[string]any{
		"type": "result", "session_id": sessionID, "num_turns": turns,
		"uuid": fmt.Sprintf("00000000-0000-4000-8000-%012d", turns),
	}
	if messageUUID != "" {
		res["user_message_uuid"], res["user_message_uuids"] = messageUUID, []string{messageUUID}
	}
	return res
}
