//go:build unix

package hls

import (
	"os"
	"syscall"
)

// pause 挂起或恢复转码进程：挂起后不占 CPU，恢复时从原处继续，声画不会出现接缝。
func pause(p *os.Process, on bool) {
	sig := syscall.SIGCONT
	if on {
		sig = syscall.SIGSTOP
	}
	_ = p.Signal(sig)
}
