package sources

import (
	"bytes"
	"errors"
	"path/filepath"
)

// LastModelMaxBytes is the most of a transcript's end ReadLastModel reads.
// Its last reply is normally within the last TailBytes; one further back than
// this is treated as unknown rather than have a caller wait on a long read.
const LastModelMaxBytes = 4 << 20

// ReadLastModel returns the model of the last main-chain assistant reply in
// the transcript at path: the model the session last ran on. Lines Claude
// Code wrote itself (model "<synthetic>") and subagent lines are passed over.
//
// It reads the last TailBytes, and while those name no model reads again from
// twice as far back, up to LastModelMaxBytes. ErrNoModel is the answer when
// they name none. The file is opened as ReadTurnEnd opens it. The value is
// what the file says and isn't checked: a caller that prints it checks it
// first.
func ReadLastModel(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the transcript path is not absolute and clean")
	}
	f, info, err := openOwned(path, "the transcript")
	if err != nil {
		return "", err
	}
	defer f.Close()
	for n := int64(TailBytes); ; n *= 2 {
		tail, cut, err := tailAt(f, info.Size(), n, "the transcript")
		if err != nil {
			return "", err
		}
		lines := bytes.Split(tail, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			if m, ok := firstModelOf(lines[i]); ok {
				return m, nil
			}
		}
		if !cut || n >= LastModelMaxBytes {
			return "", ErrNoModel
		}
	}
}
