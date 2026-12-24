package main

import (
	"errors"
	"fmt"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ledgerFile holds the declared breaks, one line for each broken name,
// relative to a tree's root:
//
//	<import path>.<Name>: <a sentence for the release notes>
//	<import path>.<Type>.<Member>: <a sentence for the release notes>
const ledgerFile = "compat/breaking.txt"

// declaration is one line of the ledger. Name is without the import path.
type declaration struct{ Name, Sentence string }

// covers reports whether d declares the break of name. A type's declaration
// covers its fields and methods.
func (d declaration) covers(name string) bool {
	return name == d.Name || strings.HasPrefix(name, d.Name+".")
}

// readLedger reads the declarations of the tree at root about the package
// pkg. A tree with no ledger declares nothing.
func readLedger(root, pkg string) ([]declaration, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ledgerFile)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []declaration
	at := map[string]int{}
	for i, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, sentence, _ := strings.Cut(line, ": ")
		name, ours := strings.CutPrefix(name, pkg+".")
		if !ours || !exportedName(name) || strings.TrimSpace(sentence) == "" {
			return nil, fmt.Errorf("%s:%d: %q isn't %s.<Name> or %[4]s.<Type>.<Member>, a colon and a sentence for the release notes", ledgerFile, i+1, line, pkg)
		}
		if first := at[name]; first != 0 {
			return nil, fmt.Errorf("%s:%d: line %d declares %s.%s too, and a name has one line", ledgerFile, i+1, first, pkg, name)
		}
		at[name] = i + 1
		all = append(all, declaration{name, sentence})
	}
	return all, nil
}

// exportedName reports whether name can be a package's exported name, or an
// exported member of an exported type.
func exportedName(name string) bool {
	top, member, isMember := strings.Cut(name, ".")
	exported := func(s string) bool { return token.IsIdentifier(s) && token.IsExported(s) }
	return exported(top) && (!isMember || exported(member))
}

// live is the declarations in now that still apply: a release that holds the
// same line, name and sentence, has shipped the break.
func live(now, shipped []declaration) []declaration {
	held := map[declaration]bool{}
	for _, d := range shipped {
		held[d] = true
	}
	var all []declaration
	for _, d := range now {
		if !held[d] {
			all = append(all, d)
		}
	}
	return all
}
