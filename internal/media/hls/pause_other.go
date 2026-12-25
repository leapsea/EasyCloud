//go:build !unix

package hls

import "os"

// pause 在不支持进程挂起的系统上不做任何事，转码会一直跑到结束。
func pause(*os.Process, bool) {}
