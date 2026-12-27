package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestReadPersonalConfig(t *testing.T) {
	dir := t.TempDir()
	want := filepath.Join(dir, "niwa.toml")

	cfg, path, err := ReadPersonalConfig(dir)
	if cfg != nil || path != want || err != nil {
		t.Errorf("no file: got %v, %q, %v; want no config, %q and no error", cfg, path, err, want)
	}

	if err := os.WriteFile(want, []byte("[global]\nenv_output = \"made-up.env\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, path, err = ReadPersonalConfig(dir)
	if err != nil || path != want || cfg == nil {
		t.Fatalf("a valid file: got %v, %q, %v", cfg, path, err)
	}
	if out := cfg.Global.EnvOutput; len(out) != 1 || out[0].Path != "made-up.env" {
		t.Errorf("env_output = %v, want made-up.env", out)
	}
}

// The error is printed as it is, so only the system's own reason may come
// through from what the read gave.
func TestPersonalReadProblemPassesOnOnlyTheSystemsReason(t *testing.T) {
	const problem = "the personal config could not be read"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("made-up-value-5150"), problem},
		{&fs.PathError{Op: "open", Path: "made-up-value-5150", Err: syscall.EACCES}, problem + ": permission denied"},
	} {
		if got := personalReadProblem(tc.err); got.Error() != tc.want || errors.Is(got, tc.err) {
			t.Errorf("personalReadProblem(%v) = %q, want %q with nothing wrapped", tc.err, got, tc.want)
		}
	}
}
