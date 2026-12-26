//go:build !linux && !darwin

package anonymous

import (
	"io/fs"
	"time"
)

func changedAt(fi fs.FileInfo) time.Time { return fi.ModTime() }
