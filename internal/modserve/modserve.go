// Package modserve serves a checkout of a module to another module as a
// published version, from a module proxy that is a directory. What the other
// module gets is what a release would publish: no replace directive and no Go
// workspace file is involved, and nothing the checkout doesn't track is seen.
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
	"strings"
)

// Version is the version a served checkout has. No release has it.
const Version = "v0.0.0-checkout"

// Serve writes a module proxy under dir that lists one version, Version, of
// the module at root: a zip of the files git tracks there, as they are in
// the working tree. It returns the module's path.
func Serve(ctx context.Context, root, dir string) (modPath string, err error) {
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
	files, err := trackedFiles(ctx, root)
	if err != nil {
		return "", err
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
	return modPath, writeZip(filepath.Join(v, Version+".zip"), root, modPath+"@"+Version+"/", files)
}

// trackedFiles lists what git tracks under root, less the files of a module
// nested in it, which a module's zip never holds.
func trackedFiles(ctx context.Context, root string) ([]string, error) {
	out, err := output(ctx, root, nil, "git", "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	all := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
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
	return files, nil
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

// Consumer is a copy of a module that uses the served one, ready to build.
type Consumer struct {
	Dir string // the copy
	env []string
}

// Prepare copies the consumer module at src, whose go.mod requires the module
// at root at any version, under work and points the copy at root as Serve
// publishes it. Only the copy's go.mod and go.sum change: the requirement, the
// go line, and what the go command completes from root's own. Every module
// but the served one is checked against the checksum database or root's
// go.sum, and the downloads go to a cache under work.
func Prepare(ctx context.Context, root, src, work string) (*Consumer, error) {
	proxy := filepath.Join(work, "proxy")
	modPath, err := Serve(ctx, root, proxy)
	if err != nil {
		return nil, fmt.Errorf("serving the checkout: %w", err)
	}
	c := &Consumer{Dir: filepath.Join(work, "consumer")}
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
	served, err := readMod(ctx, root)
	if err != nil {
		return nil, err
	}
	if c.env, err = environ(ctx, modPath, proxy, filepath.Join(work, "modcache")); err != nil {
		return nil, err
	}
	sums, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(c.Dir, "go.sum"), sums, 0o644); err != nil {
		return nil, err
	}
	if _, err := c.Go(ctx, nil, "mod", "edit", "-require="+modPath+"@"+Version, "-go="+served.Go); err != nil {
		return nil, err
	}
	if _, err := c.Go(ctx, nil, "list", "-deps", "./..."); err != nil {
		return nil, fmt.Errorf("the consumer's module couldn't be resolved: %w", err)
	}
	return c, nil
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

func readMod(ctx context.Context, dir string) (*modFile, error) {
	out, err := output(ctx, dir, append(os.Environ(), "GOWORK=off"), "go", "mod", "edit", "-json", filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	m := &modFile{}
	return m, json.Unmarshal(out, m)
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
