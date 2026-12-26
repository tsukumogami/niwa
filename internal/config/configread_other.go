//go:build !unix

package config

import (
	"os"
	"time"
)

// readConfigDirAgain reads configDir again until it is in place or limit has
// passed. There is no snapshot lock to wait for on these platforms.
func readConfigDirAgain(configDir string, limit time.Duration, read func(dir *os.Root) error) error {
	deadline := time.Now().Add(limit)
	for {
		settled, err := readConfigDirOnce(configDir, read)
		if settled {
			return err
		}
		if time.Now().After(deadline) {
			return configDirUnread(configDir)
		}
		time.Sleep(snapshotLockPoll)
	}
}
