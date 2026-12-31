package cli

import "syscall"

// changeTimeNS is the inode change time of st in nanoseconds.
func changeTimeNS(st *syscall.Stat_t) int64 { return st.Ctimespec.Nano() }
