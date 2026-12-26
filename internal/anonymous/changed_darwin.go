package anonymous

import (
	"io/fs"
	"syscall"
	"time"
)

// changedAt returns the inode change time (updated by rename, copy and write).
func changedAt(fi fs.FileInfo) time.Time {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return time.Unix(int64(st.Ctimespec.Sec), int64(st.Ctimespec.Nsec)) //nolint:unconvert // int32 on 32-bit platforms
	}
	return fi.ModTime()
}
