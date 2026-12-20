package livegate

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// TailShape describes the last n lines of the transcript at path for a test's
// log, when a probe gives up on a session: the file's size, then each line's
// type and size in bytes, oldest first. It never holds any of the
// transcript's content. A type that isn't a short lowercase word reads
// "other", and a line that isn't JSON reads "unparsed".
func TailShape(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Sprintf("transcript not read (%v)", err)
	}
	defer f.Close()
	var last []string
	var total, lines int64
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		raw, err := r.ReadBytes('\n')
		total += int64(len(raw))
		if len(raw) > 0 {
			lines++
			last = append(last, fmt.Sprintf("%s %d", lineType(raw), len(raw)))
			if len(last) > n {
				last = last[1:]
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Sprintf("transcript not read past byte %d (%v)", total, err)
		}
	}
	return fmt.Sprintf("transcript of %d bytes in %d lines, the last %d by type and bytes: %s",
		total, lines, len(last), strings.Join(last, ", "))
}

func lineType(raw []byte) string {
	var l struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &l) != nil {
		return "unparsed"
	}
	if l.Type == "" || len(l.Type) > 40 || strings.Trim(l.Type, "abcdefghijklmnopqrstuvwxyz-_") != "" {
		return "other"
	}
	return l.Type
}
