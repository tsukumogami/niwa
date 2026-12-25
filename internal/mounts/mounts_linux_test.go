package mounts

import (
	"slices"
	"testing"
)

const rootLine = "22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw\n"

func TestParseMountInfo(t *testing.T) {
	got, err := parseMountInfo(rootLine +
		`99 22 8:2 /elsewhere /a\040b\011c\012d\134e rw,relatime shared:1 - ext4 /dev/sda2 rw` + "\n")
	if want := []string{"/", "/a b\tc\nd\\e"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestParseMountInfoRefusesWhatItCantReadWhole(t *testing.T) {
	for name, data := range map[string]string{
		"empty":               "",
		"blank line":          "\n",
		"cut before the path": rootLine + "99 22 8:2",
		"cut in the path":     rootLine + "99 22 8:2 / /home/a",
		"cut after the path":  rootLine + "99 22 8:2 / /home/a/b rw,relatime",
		"no path":             rootLine + "99 22 8:2 / nowhere rw - ext4 x rw\n",
		"broken escape":       rootLine + `99 22 8:2 / /a\04 rw - ext4 x rw` + "\n",
		"escape not octal":    rootLine + `99 22 8:2 / /a\0x9 rw - ext4 x rw` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseMountInfo(data); err == nil {
				t.Fatalf("got %q; want an error", got)
			}
		})
	}
}

// /proc is a mount of its own on every Linux system that has the list.
func TestUnderFindsARealMount(t *testing.T) {
	wantMounted(t, Under("/proc"), "/proc")
}
