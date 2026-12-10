//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func copyFileOwner(f *os.File, info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("could_not_resolve_attestation_owner")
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
