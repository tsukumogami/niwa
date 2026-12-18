package authority

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"time"
)

// RootSessionSchema is the schema of the root binding a person writes with
// niwa authority bind-root.
const RootSessionSchema = "niwa.root-session/v1"

// RootSessionFile is the root binding's file name under an instance's .niwa.
const RootSessionFile = "root-session.json"

// MaxRootSessionBytes is the largest root binding the reader accepts.
const MaxRootSessionBytes = 4 << 10

// currentUID is the user a root binding must be owned by. A variable so a
// test can make the file read as another user's.
var currentUID = os.Getuid

// RootSession is the root binding: the one session, by id, that a person at
// a terminal bound at an instance root, when, and on which host. Only that
// session can get roles from the machine config's [[instance_roles]].
type RootSession struct {
	Schema    string    `json:"schema"`
	SessionID string    `json:"session_id"`
	BoundAt   time.Time `json:"bound_at"`
	Host      string    `json:"host"`
}

// RootSessionPath is the root binding's path for an instance root.
func RootSessionPath(instanceRoot string) string {
	return filepath.Join(instanceRoot, ".niwa", RootSessionFile)
}

// niwaDir returns the instance's .niwa when it is a real directory, not a
// symlink: a binding or an instance.json reached through a link could be
// any file the link points at.
func niwaDir(instanceRoot string) (string, error) {
	dir := filepath.Join(instanceRoot, ".niwa")
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s is a symlink", dir)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return dir, nil
}

// readOwnedFile reads name in dir when it is a regular file, not a symlink,
// owned by the current user and at most limit bytes. It opens without
// following a link and without blocking on a fifo, then checks the open
// file, so what is checked is what is read.
func readOwnedFile(dir, name string, limit int64) ([]byte, error) {
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if uid, ok := fileOwner(fi); !ok || uid != currentUID() {
		return nil, fmt.Errorf("%s is not owned by the current user", path)
	}
	if fi.Size() > limit {
		return nil, fmt.Errorf("%s is over %d bytes", path, limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is over %d bytes", path, limit)
	}
	return data, nil
}

// fileOwner returns the owning user id the platform's stat result carries.
func fileOwner(fi os.FileInfo) (int, bool) {
	v := reflect.ValueOf(fi.Sys())
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return 0, false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return 0, false
	}
	f := v.FieldByName("Uid")
	if !f.IsValid() {
		return 0, false
	}
	switch f.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return int(f.Uint()), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return int(f.Int()), true
	}
	return 0, false
}

// ReadRootSession reads the instance root's binding. It refuses, giving no
// binding, when .niwa is a symlink or not a directory, when the file is a
// symlink, isn't a regular file, isn't owned by the current user or is over
// MaxRootSessionBytes, or when it isn't a v1 binding naming a valid session
// id and a host. Whether the host is this one is the caller's check.
func ReadRootSession(instanceRoot string) (RootSession, error) {
	dir, err := niwaDir(instanceRoot)
	if err != nil {
		return RootSession{}, err
	}
	data, err := readOwnedFile(dir, RootSessionFile, MaxRootSessionBytes)
	if err != nil {
		return RootSession{}, err
	}
	var rs RootSession
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rs); err != nil {
		return RootSession{}, fmt.Errorf("reading the root binding: %w", err)
	}
	switch {
	case rs.Schema != RootSessionSchema:
		return RootSession{}, fmt.Errorf("the root binding's schema is %q, not %s", rs.Schema, RootSessionSchema)
	case !ValidSessionID(rs.SessionID):
		return RootSession{}, errors.New("the root binding names no valid session id")
	case rs.Host == "":
		return RootSession{}, errors.New("the root binding names no host")
	}
	return rs, nil
}

// WriteRootSession writes the instance root's binding, replacing any, through
// a temporary file renamed into place, readable by its owner only. It never
// writes through a .niwa that is a symlink.
func WriteRootSession(instanceRoot string, rs RootSession) error {
	dir, err := niwaDir(instanceRoot)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(rs, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".root-session-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(dir, RootSessionFile))
}

// ClearRootSession removes the instance root's binding. No binding is not an
// error.
func ClearRootSession(instanceRoot string) error {
	dir, err := niwaDir(instanceRoot)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, RootSessionFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// maxInstanceStateBytes bounds the instance.json the created time is read
// from.
const maxInstanceStateBytes = 1 << 20

// ReadInstanceCreated reads the created time an instance root's
// .niwa/instance.json records, under the same checks as the binding: a real
// .niwa, a regular file the current user owns. An absent or zero time is an
// error, so an entry never matches an instance that records none.
func ReadInstanceCreated(instanceRoot string) (time.Time, error) {
	dir, err := niwaDir(instanceRoot)
	if err != nil {
		return time.Time{}, err
	}
	data, err := readOwnedFile(dir, "instance.json", maxInstanceStateBytes)
	if err != nil {
		return time.Time{}, err
	}
	var state struct {
		Created time.Time `json:"created"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return time.Time{}, fmt.Errorf("reading instance.json: %w", err)
	}
	if state.Created.IsZero() {
		return time.Time{}, errors.New("instance.json records no created time")
	}
	return state.Created, nil
}
