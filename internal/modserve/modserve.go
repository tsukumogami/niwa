// Package modserve serves a module's files to another module as a published
// version, from a module proxy that is a directory. What the other module gets
// is what a release would publish: no replace directive and no Go workspace
// file is involved. Of a checkout, only what git tracks is served; of a
// release's files, taken out of its tag, all are.
package modserve

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Version is the version a served module has, a release's files included. No
// release has it.
const Version = "v0.0.0-checkout"

// serve writes a module proxy under dir that lists one version, Version, of
// the module at root: a zip of files, as they are there. It returns the
// module's path.
func serve(ctx context.Context, root string, files []string, dir string) (modPath string, err error) {
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	desc, err := readMod(ctx, root)
	if err != nil {
		return "", err
	}
	modPath = desc.Module.Path
	if modPath != strings.ToLower(modPath) {
		return "", fmt.Errorf("the module path %s has a capital letter, which this proxy doesn't escape", modPath)
	}
	v := filepath.Join(dir, filepath.FromSlash(modPath), "@v")
	if err := os.MkdirAll(v, 0o755); err != nil {
		return "", err
	}
	// The time is fixed: nothing reads it, and the version isn't a release.
	info, err := json.Marshal(map[string]string{"Version": Version, "Time": "2000-01-01T00:00:00Z"})
	if err != nil {
		return "", err
	}
	for name, body := range map[string][]byte{"list": []byte(Version + "\n"), Version + ".info": info, Version + ".mod": mod} {
		if err := os.WriteFile(filepath.Join(v, name), body, 0o644); err != nil {
			return "", err
		}
	}
	return modPath, writeZip(filepath.Join(v, Version+".zip"), root, modPath+"@"+Version+"/", ownFiles(files))
}

// trackedFiles lists what git tracks under root, each file once. While a merge
// isn't settled, git lists a file for each side of it, one after another.
func trackedFiles(ctx context.Context, root string) ([]string, error) {
	out, err := output(ctx, root, nil, "git", "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	return slices.Compact(strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")), nil
}

// everyFile lists the files under root.
func everyFile(root string) ([]string, error) {
	var files []string
	err := fs.WalkDir(os.DirFS(root), ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, name)
		}
		return err
	})
	return files, err
}

// ownFiles is all less the files of a module nested in the one they are of,
// which a module's zip never holds.
func ownFiles(all []string) []string {
	nested := map[string]bool{}
	for _, f := range all {
		if dir, base := path.Split(f); base == "go.mod" && dir != "" {
			nested[strings.TrimSuffix(dir, "/")] = true
		}
	}
	inNested := func(f string) bool {
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			if nested[d] {
				return true
			}
		}
		return false
	}
	var files []string
	for _, f := range all {
		if !inNested(f) {
			files = append(files, f)
		}
	}
	return files
}

func writeZip(name, root, prefix string, files []string) (err error) {
	out, err := os.Create(name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	z := zip.NewWriter(out)
	for _, f := range files {
		if err := addFile(z, filepath.Join(root, filepath.FromSlash(f)), prefix+f); err != nil {
			return err
		}
	}
	return z.Close()
}

// addFile adds one file to z. A module's zip holds regular files only, so a
// symbolic link is left out, and so is a file deleted in the working tree.
func addFile(z *zip.Writer, file, name string) error {
	info, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	w, err := z.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, in)
	return err
}

// Module is a module served as a published version. Its go command runs in an
// empty module that requires it.
type Module struct {
	Path string // the served module's import path
	Consumer
	goLine string
	sums   []byte
}

// Consumer is a module that requires the served one, ready to build.
type Consumer struct {
	Dir string
	env []string
}

// Publish serves the files git tracks at root, as they are in the working
// tree. What it writes and downloads is under work.
func Publish(ctx context.Context, root, work string) (*Module, error) {
	files, err := trackedFiles(ctx, root)
	if err != nil {
		return nil, err
	}
	return publish(ctx, root, files, work)
}

// PublishAll serves every file at root, which git needn't know: the tree of a
// release, taken out of its archive.
func PublishAll(ctx context.Context, root, work string) (*Module, error) {
	files, err := everyFile(root)
	if err != nil {
		return nil, err
	}
	return publish(ctx, root, files, work)
}

func publish(ctx context.Context, root string, files []string, work string) (*Module, error) {
	proxy := filepath.Join(work, "proxy")
	modPath, err := serve(ctx, root, files, proxy)
	if err != nil {
		return nil, fmt.Errorf("serving the module at %s: %w", root, err)
	}
	served, err := readMod(ctx, root)
	if err != nil {
		return nil, err
	}
	m := &Module{Path: modPath, goLine: served.Go}
	if m.env, err = environ(ctx, modPath, proxy, filepath.Join(work, "modcache")); err != nil {
		return nil, err
	}
	m.sums, err = os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	m.Dir = filepath.Join(work, "empty")
	if err := os.Mkdir(m.Dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(m.Dir, "go.mod"), []byte("module example.com/empty\n"), 0o644); err != nil {
		return nil, err
	}
	return m, m.require(ctx, m.Consumer)
}

// require points the module c at the served one. Only c's go.mod and go.sum
// change.
func (m *Module) require(ctx context.Context, c Consumer) error {
	if err := os.WriteFile(filepath.Join(c.Dir, "go.sum"), m.sums, 0o644); err != nil {
		return err
	}
	_, err := c.Go(ctx, nil, "mod", "edit", "-require="+m.Path+"@"+Version, "-go="+m.goLine)
	return err
}

// Prepare is Publish and Use at once, for a caller with one consumer.
func Prepare(ctx context.Context, root, src, work string) (*Consumer, error) {
	m, err := Publish(ctx, root, work)
	if err != nil {
		return nil, err
	}
	return m.Use(ctx, src, filepath.Join(work, "consumer"))
}

// Use copies the consumer module at src, whose go.mod requires the served
// module at any version, to dir and points the copy at the served one. Only
// the copy's go.mod and go.sum change: the requirement, the go line, and what
// the go command completes from the served module's own. Every module but that
// one is checked against the checksum database or its go.sum.
func (m *Module) Use(ctx context.Context, src, dir string) (*Consumer, error) {
	c := &Consumer{Dir: dir, env: m.env}
	if err := os.CopyFS(c.Dir, os.DirFS(src)); err != nil {
		return nil, err
	}
	desc, err := readMod(ctx, c.Dir)
	if err != nil {
		return nil, err
	}
	if len(desc.Replace) > 0 {
		return nil, errors.New("the consumer's go.mod has a replace directive, so it wouldn't build what a release publishes")
	}
	if err := m.require(ctx, *c); err != nil {
		return nil, err
	}
	if _, err := c.Go(ctx, nil, "list", "-deps", "./..."); err != nil && !m.lacksItsPackage(ctx) {
		return nil, fmt.Errorf("the consumer's module couldn't be resolved: %w", err)
	}
	return c, nil
}

// lacksItsPackage reports whether no program can import the package at the
// served module's root here: it isn't there, or it is a command. A consumer
// that imports it then fails to build, and that is no fault of its modules.
func (m *Module) lacksItsPackage(ctx context.Context) bool {
	out, err := m.Go(ctx, nil, "list", "-e", "-f", "{{.Name}}", m.Path)
	name := strings.TrimSpace(string(out))
	return err == nil && (name == "" || name == "main")
}

// environ is the environment the consumer's go commands run in: this
// process's, with every setting that could bring in another copy of the
// served module replaced.
func environ(ctx context.Context, modPath, proxy, cache string) ([]string, error) {
	out, err := output(ctx, "", nil, "go", "env", "-json", "GOPROXY", "GOMODCACHE", "GOSUMDB", "GOCACHE")
	if err != nil {
		return nil, err
	}
	var host struct{ GOPROXY, GOMODCACHE, GOSUMDB, GOCACHE string }
	if err := json.Unmarshal(out, &host); err != nil {
		return nil, err
	}
	// The host's own download cache has the layout of a proxy, so a module
	// it already holds is read from there before the network is asked.
	proxies := []string{fileURL(proxy), fileURL(filepath.Join(host.GOMODCACHE, "cache", "download")), host.GOPROXY}
	return append(os.Environ(),
		"GOENV=off",
		"GOWORK=off",
		"GOFLAGS=-mod=mod -modcacherw",
		"GOTOOLCHAIN=local",
		"GOPROXY="+strings.Join(proxies, ","),
		"GOPRIVATE=",
		"GONOPROXY=none",
		"GONOSUMDB="+modPath,
		"GOSUMDB="+host.GOSUMDB,
		"GOMODCACHE="+cache,
		"GOCACHE="+host.GOCACHE,
		"CGO_ENABLED=0",
	), nil
}

func fileURL(p string) string { return "file://" + filepath.ToSlash(p) }

// Go runs the go command in the consumer with env added to its environment,
// and returns its standard output. The error holds its standard error.
func (c *Consumer) Go(ctx context.Context, env []string, args ...string) ([]byte, error) {
	return output(ctx, c.Dir, append(c.env[:len(c.env):len(c.env)], env...), "go", args...)
}

// modFile is the part of a go.mod this package reads.
type modFile struct {
	Module  struct{ Path string }
	Go      string
	Replace []json.RawMessage
}

// readMod reads the go.mod in dir. The go command that runs stays the one in
// use: a go.mod that names a newer Go would have it download that one.
func readMod(ctx context.Context, dir string) (*modFile, error) {
	out, err := output(ctx, dir, append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local"), "go", "mod", "edit", "-json", filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	m := &modFile{}
	return m, json.Unmarshal(out, m)
}

// ModulePath reads the import path of the module at root from its go.mod. It
// serves nothing.
func ModulePath(ctx context.Context, root string) (string, error) {
	m, err := readMod(ctx, root)
	if err != nil {
		return "", err
	}
	return m.Module.Path, nil
}

func output(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
