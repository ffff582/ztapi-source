//go:build !windows

package main

import (
	"os"
	"runtime"
	"syscall"
)

func enforcePrivateFilePerm(info os.FileInfo) bool {
	return runtime.GOOS == "windows" || info.Mode().Perm()&0o077 == 0
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	_ = syscall.Getpid()
}
