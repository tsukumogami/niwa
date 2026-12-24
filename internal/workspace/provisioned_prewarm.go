package workspace

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// Keys of a Claude Code settings document the plugin pre-warm writes. They
// are all niwa puts in the instance-root settings.local.json: hooks,
// permissions, env and the rest go to the settings.json beside it.
const (
	enabledPluginsKey         = "enabledPlugins"
	extraKnownMarketplacesKey = "extraKnownMarketplaces"
)

// prewarmWatch holds what an apply knew about the instance-root
// settings.local.json right before its plugin pre-warm ran, so that it can
// tell afterwards whether the file holds only what niwa put there.
//
// The pre-warm runs network clones and can take minutes, and a session can
// write to the file while it runs, so equal bytes before it aren't enough.
// The content after it has to be explained too, by what this run declares.
//
// It holds file contents. They stay in memory: only a hash leaves it.
type prewarmWatch struct {
	path string
	// before is the file's content when it held its recorded bytes, else nil.
	before map[string]any
	// declared is what the pre-warm writes for (prewarmDeclarations).
	declared map[string]any
}

// watchPrewarm reads settings.local.json right before the pre-warm. What the
// pre-warm should write comes from result.prewarmDeclared, which this run
// computed, never from a file in the instance. It returns nil when the
// pipeline itself produced the file.
func watchPrewarm(instanceRoot string, existing *InstanceState, result *pipelineResult) *prewarmWatch {
	root, err := filepath.Abs(instanceRoot)
	if err != nil || existing == nil {
		return nil
	}
	w := &prewarmWatch{
		path:     filepath.Join(root, filepath.FromSlash(ProvisionedLocalSettingsRel)),
		declared: result.prewarmDeclared,
	}
	if _, ok := managedEntryAt(result.managedFiles, w.path); ok {
		return nil
	}
	if record, ok := managedEntryAt(existing.ManagedFiles, w.path); ok {
		data, _, ok, err := readProvisionedFile(w.path)
		if err == nil && ok && HashBytes(data) == record.ContentHash {
			w.before, _ = decodeSettings(data)
		}
	}
	return w
}

// written reads the file again, right after the pre-warm, and returns a
// record of it when niwa accounts for all it holds. That is so in two cases:
//
//   - The file held its recorded bytes right before the pre-warm, and holds
//     those settings plus what the pre-warm writes (explainedByPrewarm).
//   - It holds exactly what the pre-warm generates and nothing else
//     (generatedByPrewarm), whatever was recorded. This frees an instance
//     whose record an earlier apply dropped.
//
// Otherwise it returns nil, as it does for a nil watch, a link and a file
// that doesn't parse. The hash is of the same read the content is judged on,
// so a write after that read leaves a record that doesn't match the file.
func (w *prewarmWatch) written() *ManagedFile {
	if w == nil {
		return nil
	}
	data, st, ok, err := readProvisionedFile(w.path)
	if err != nil || !ok {
		return nil
	}
	after, ok := decodeSettings(data)
	if !ok {
		return nil
	}
	explained := w.before != nil && explainedByPrewarm(w.before, after, w.declared)
	if !explained && !generatedByPrewarm(after, w.declared) {
		return nil
	}
	return &ManagedFile{Path: w.path, ContentHash: HashBytes(data), Generated: time.Now(), Provisioned: true, Stat: st}
}

// prewarmDeclarations returns the plugins and marketplaces of doc, the
// settings.json document this run built, as they read back from JSON. A
// marketplace in a directory inside the instance is left out: its name comes
// from a manifest there, which a session could have written.
func prewarmDeclarations(doc map[string]any, instanceRoot string) map[string]any {
	sections := map[string]any{}
	for _, key := range []string{enabledPluginsKey, extraKnownMarketplacesKey} {
		if v, ok := doc[key]; ok {
			sections[key] = v
		}
	}
	data, err := json.Marshal(sections)
	if err != nil {
		return nil
	}
	declared, ok := decodeSettings(data)
	if !ok {
		return nil
	}
	marketplaces, _ := section(declared, extraKnownMarketplacesKey)
	maps.DeleteFunc(marketplaces, func(_ string, entry any) bool {
		source := sourceOf(entry)
		if source["source"] != "directory" {
			return false
		}
		dir, _ := source["path"].(string)
		rel, err := filepath.Rel(instanceRoot, dir)
		return err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
	})
	return declared
}

// managedEntryAt returns the first of files recorded at path.
func managedEntryAt(files []ManagedFile, path string) (ManagedFile, bool) {
	for _, mf := range files {
		if filepath.Clean(mf.Path) == path {
			return mf, true
		}
	}
	return ManagedFile{}, false
}

// decodeSettings parses data as one JSON object. It refuses a document that
// names a key twice, where the parse would drop the first value unseen.
func decodeSettings(data []byte) (map[string]any, bool) {
	// Decode goes first: it limits how deep a document may nest, which
	// keysAreUnique, a recursive walk, doesn't.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	if !keysAreUnique(json.NewDecoder(bytes.NewReader(data))) {
		return nil, false
	}
	return doc, true
}

// keysAreUnique reads one value from dec and reports whether it is whole and
// no object in it names a key twice.
func keysAreUnique(dec *json.Decoder) bool {
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	open, ok := tok.(json.Delim)
	if !ok {
		return true
	}
	seen := map[string]bool{}
	for dec.More() {
		if open == '{' {
			tok, err := dec.Token()
			key, ok := tok.(string)
			if err != nil || !ok || seen[key] {
				return false
			}
			seen[key] = true
		}
		if !keysAreUnique(dec) {
			return false
		}
	}
	_, err = dec.Token()
	return err == nil
}

// generatedByPrewarm reports whether after is exactly what the pre-warm
// generates for declared in a file that wasn't there: every declared plugin
// enabled, every declared GitHub marketplace's source, and nothing else. A
// directory marketplace may be missing, since the pre-warm skips one Claude
// Code already has registered.
//
// A GitHub marketplace is looked for under its repository's name, the name
// niwa's own settings.json gives it. If Claude Code files one under another
// name, the file isn't recognized and the instance is kept. The same names are
// used in explainedByPrewarm, with the same result.
func generatedByPrewarm(after, declared map[string]any) bool {
	if len(after) == 0 {
		return false
	}
	for key, v := range after {
		m, ok := v.(map[string]any)
		if !ok || len(m) == 0 || (key != enabledPluginsKey && key != extraKnownMarketplacesKey) {
			return false
		}
	}
	plugins, _ := section(after, enabledPluginsKey)
	wantPlugins, _ := section(declared, enabledPluginsKey)
	for name := range union(plugins, wantPlugins) {
		if plugins[name] != true || wantPlugins[name] != true {
			return false
		}
	}
	marketplaces, _ := section(after, extraKnownMarketplacesKey)
	wantMarketplaces, _ := section(declared, extraKnownMarketplacesKey)
	for name := range union(marketplaces, wantMarketplaces) {
		source := sourceOf(wantMarketplaces[name])
		entry, there := marketplaces[name]
		if !there && source["source"] == "directory" {
			continue
		}
		if source == nil || !reflect.DeepEqual(entry, map[string]any{"source": source}) {
			return false
		}
	}
	return true
}

// explainedByPrewarm reports whether after is before plus nothing but what
// the pre-warm writes for declared: a declared plugin enabled, and a
// declared marketplace's source. A part of those the pre-warm didn't get to
// (a clone that failed) may still be as it was. A setting that is new,
// changed or gone in any other way is somebody else's change.
func explainedByPrewarm(before, after, declared map[string]any) bool {
	for key := range union(before, after) {
		if key == enabledPluginsKey || key == extraKnownMarketplacesKey {
			continue
		}
		if !sameAt(before, after, key) {
			return false
		}
	}
	return sectionExplained(before, after, declared, enabledPluginsKey, func(_, now, want any) bool {
		return want == true && now == true
	}) && sectionExplained(before, after, declared, extraKnownMarketplacesKey, marketplaceExplained)
}

// sectionExplained compares one section entry by entry: each is unchanged,
// or is declared and explained says the change is the pre-warm's.
func sectionExplained(before, after, declared map[string]any, key string, explained func(was, now, want any) bool) bool {
	was, ok1 := section(before, key)
	now, ok2 := section(after, key)
	want, ok3 := section(declared, key)
	if !ok1 || !ok2 || !ok3 {
		return false
	}
	for name := range union(was, now) {
		if sameAt(was, now, name) {
			continue
		}
		wanted, isDeclared := want[name]
		current, isThere := now[name]
		if !isDeclared || !isThere || !explained(was[name], current, wanted) {
			return false
		}
	}
	return true
}

// marketplaceExplained reports whether now is a marketplace entry the
// pre-warm wrote over was: the declared source, put in the old source's place
// or merged into it, which keeps an old ref the declared source lacks. The
// entry's other keys have to be as they were.
func marketplaceExplained(was, now, want any) bool {
	source := sourceOf(want)
	if source == nil {
		return false
	}
	old, ok := was.(map[string]any)
	if was != nil && !ok {
		return false
	}
	merged := maps.Clone(source)
	for k, v := range sourceOf(was) {
		if _, declared := source[k]; !declared {
			merged[k] = v
		}
	}
	for _, s := range []map[string]any{source, merged} {
		entry := map[string]any{}
		maps.Copy(entry, old)
		entry["source"] = s
		if reflect.DeepEqual(now, entry) {
			return true
		}
	}
	return false
}

// sourceOf returns a marketplace entry's source object, or nil.
func sourceOf(entry any) map[string]any {
	m, _ := entry.(map[string]any)
	source, _ := m["source"].(map[string]any)
	return source
}

// section returns the object at key, empty when there is none. ok is false
// when something other than an object is there.
func section(doc map[string]any, key string) (map[string]any, bool) {
	v, there := doc[key]
	if !there {
		return nil, true
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// sameAt reports whether a and b hold equal values at key, or both hold none.
func sameAt(a, b map[string]any, key string) bool {
	x, inA := a[key]
	y, inB := b[key]
	return inA == inB && reflect.DeepEqual(x, y)
}

// union returns a map holding every key of a and b.
func union(a, b map[string]any) map[string]any {
	u := make(map[string]any, len(a)+len(b))
	maps.Copy(u, a)
	maps.Copy(u, b)
	return u
}
