package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// A watcher logs each kind of listing failure once in its lifetime, so one
// line in watcher.log can stand for days in which it classified nothing. The
// unreadable file makes that visible to the commands a person runs: the
// watcher writes it once its session listing has failed
// ListingUnreadablePasses passes in a row, and removes it with the first pass
// that reads one, when it starts and when it ends. A command that finds the
// file while a watcher holds the lifetime lock says so in one line.

// ListingUnreadableSchema is the schema the unreadable file carries.
const ListingUnreadableSchema = "niwa.observe.listing-unreadable/v1"

// ListingUnreadablePasses is how many passes in a row must fail to read the
// session listing before the unreadable file is written: about six minutes
// at the default interval, past a runner that is just restarting.
const ListingUnreadablePasses = 3

// unreadableMax bounds a read of the unreadable file.
const unreadableMax = 4 << 10

// unreadableErrorMax bounds the error the file quotes.
const unreadableErrorMax = 512

// ListingUnreadable is what the unreadable file holds: the pid of the watcher
// that wrote it, the first pass of the run of failures, how many passes it
// has lasted, and the last pass's error on one line.
type ListingUnreadable struct {
	Schema string    `json:"schema"`
	PID    int       `json:"pid"`
	Since  time.Time `json:"since"`
	Passes int       `json:"passes"`
	Error  string    `json:"error"`
}

// noteListing counts a pass that read the listing, or failed to, and keeps
// the unreadable file in step. A failure to write or remove the file is
// logged once and changes nothing else.
func (w *Watcher) noteListing(now time.Time, listErr error) {
	path := hostdir.ObserverListingUnreadablePath(w.cfg.Home)
	if listErr == nil {
		had := w.unreadablePasses >= ListingUnreadablePasses
		w.unreadablePasses, w.unreadableSince = 0, time.Time{}
		if had {
			if err := removeIfPresent(path); err != nil {
				w.reportFault("unreadable-file", "remove", err.Error())
			}
		}
		return
	}
	if w.unreadablePasses == 0 {
		w.unreadableSince = now
	}
	w.unreadablePasses++
	if w.unreadablePasses < ListingUnreadablePasses {
		return
	}
	data, err := json.Marshal(ListingUnreadable{
		Schema: ListingUnreadableSchema,
		PID:    w.cfg.PID,
		Since:  w.unreadableSince.UTC(),
		Passes: w.unreadablePasses,
		Error:  oneLine(listErr.Error(), unreadableErrorMax),
	})
	if err == nil {
		err = writePrivateFile(hostdir.ObserverDir(w.cfg.Home), path, data)
	}
	if err != nil {
		w.reportFault("unreadable-file", "write", fmt.Sprintf("the listing-unreadable file couldn't be written: %v", err))
	}
}

// ReadListingUnreadable reads the unreadable file. ok is false when there is
// none. A file that isn't a private regular file of the user's, is too large,
// doesn't parse or carries another schema is an error.
func ReadListingUnreadable(home string) (ListingUnreadable, bool, error) {
	path := hostdir.ObserverListingUnreadablePath(home)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return ListingUnreadable{}, false, nil
	}
	data, err := readPrivateFile(path, unreadableMax)
	if err != nil {
		return ListingUnreadable{}, false, fmt.Errorf("the listing-unreadable file %s: %w", path, err)
	}
	var u ListingUnreadable
	if err := json.Unmarshal(data, &u); err != nil || u.Schema != ListingUnreadableSchema {
		return ListingUnreadable{}, false, fmt.Errorf("the listing-unreadable file %s doesn't parse", path)
	}
	u.Error = oneLine(u.Error, unreadableErrorMax)
	return u, true, nil
}

// oneLine is s with its whitespace runs folded to one space and control and
// format characters dropped, capped at max bytes, so a value read from a file
// prints as one line.
func oneLine(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "")
	}
	return s
}
