//go:build unix

package transcode

import "syscall"

const niceness = 15

func lowerPriority(pid int) { _ = syscall.Setpriority(syscall.PRIO_PROCESS, pid, niceness) }
