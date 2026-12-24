package removal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// What a pass remembers of a clone's leftover commits (leftover.go), so the
// next pass doesn't compare the same commits again. Most kept units change
// nothing between passes.
//
// A judgment is remembered with a hash of everything it rests on, and counts
// only while a fresh read gives the same hash: a branch that moved or went, a
// commit no longer held or a new line in a log makes the whole clone be
// judged again. Only what the clone itself settles is remembered. What a
// remote holds and what a person discarded are asked every time.
//
// The re-read before a removal doesn't use it: it compares git's own state
// with what the rule read (reread.go).

// leftoverMemorySchema names the file's form and the rules' version. A
// change to a rule changes it, so no judgment outlives the rule it was made
// by.
const leftoverMemorySchema = "niwa.leftovers/v2"

// maxLeftoverMemoryBytes bounds the file.
const maxLeftoverMemoryBytes = 8 << 20

// leftoverMemory is one instance's remembered judgments. A nil one remembers
// nothing. The file is in niwa's host store, where the instance's own agent
// has no business writing.
type leftoverMemory struct {
	store LedgerStore
	mu    sync.Mutex
	doc   leftoverMemoryDoc
	dirty bool
}

type leftoverMemoryDoc struct {
	Schema   string `json:"schema"`
	Instance string `json:"instance"`
	// InstanceCreated tells an instance from a later one of the same name.
	InstanceCreated time.Time                `json:"instance_created"`
	Repos           map[string]rememberedOne `json:"repos"`
}

// rememberedOne is one clone's judgment: the hash of what it rests on, and
// the reason of each commit let go. A leftover with no reason was explained
// by nothing in the clone.
type rememberedOne struct {
	Basis string            `json:"basis"`
	LetGo map[string]string `json:"let_go"`
}

// openLeftoverMemory reads the memory of the instance at instancePath. One
// that is missing, can't be read or is another instance's is empty: the
// clones are judged in full.
func openLeftoverMemory(store *LedgerStore, instancePath string) *leftoverMemory {
	if store == nil {
		return nil
	}
	name := filepath.Base(instancePath)
	p, err := store.leftoversPath(name)
	if err != nil {
		return nil
	}
	created, err := InstanceCreated(instancePath)
	if err != nil {
		return nil
	}
	m := &leftoverMemory{store: *store}
	b, err := readCapped(p, maxLeftoverMemoryBytes)
	if err == nil {
		err = decodeRecord(b, leftoverMemorySchema, &m.doc)
	}
	if err != nil || m.doc.Instance != name || !m.doc.InstanceCreated.Equal(created) || m.doc.Repos == nil {
		m.doc = leftoverMemoryDoc{Schema: leftoverMemorySchema, Instance: name, InstanceCreated: created, Repos: map[string]rememberedOne{}}
	}
	return m
}

// recall is what was remembered of the clone at rel, when it rests on basis.
func (m *leftoverMemory) recall(rel, basis string) (map[string]string, bool) {
	if m == nil || basis == "" {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	one, ok := m.doc.Repos[rel]
	if !ok || one.Basis != basis {
		return nil, false
	}
	why := map[string]string{}
	maps.Copy(why, one.LetGo)
	return why, true
}

// remember keeps a finished judgment of the clone at rel in place of the one
// before it.
func (m *leftoverMemory) remember(rel, basis string, why map[string]string) {
	if m == nil || basis == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.doc.Repos[rel] = rememberedOne{Basis: basis, LetGo: maps.Clone(why)}
	m.dirty = true
}

// save writes what changed. A failure costs the next pass the comparison
// again and nothing else, so it isn't reported.
func (m *leftoverMemory) save() {
	if m == nil || !m.dirty {
		return
	}
	p, err := m.store.leftoversPath(m.doc.Instance)
	if err != nil {
		return
	}
	b, err := json.Marshal(m.doc)
	if err != nil || len(b) >= maxLeftoverMemoryBytes {
		return
	}
	_ = m.store.writeFile(p, append(b, '\n'))
}

// leftoverBasis hashes everything the clone's own judgment of its leftovers
// rests on: the logs' lines, every ref, HEAD and stash with the commit it
// names, where a shallow clone's history is cut, and the leftovers
// themselves. It is "" when one of them can't be read, and then nothing is
// remembered.
func leftoverBasis(common string, logs madeLogs, refs []ref, left []string) string {
	shallow, err := readCapped(filepath.Join(common, "shallow"), maxLeftoverMemoryBytes)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	lines := make([]string, 0, len(refs))
	for _, rf := range refs {
		lines = append(lines, rf.OID+" "+rf.Name)
	}
	sort.Strings(lines)
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%q\n%q\n%q\n%q\n", logs.digest, lines, logs.stashes, shallow, left)
	return hex.EncodeToString(h.Sum(nil))
}
