//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func isSingleLink(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}

func copyFileOwner(f *os.File, info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("fulltiers_unknown_attestation_owner")
	}
	return f.Chown(int(stat.Uid), int(stat.Gid))
}

func syncDirectory(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
