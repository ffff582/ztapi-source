package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

func safePermissions(info os.FileInfo) bool {
	return runtime.GOOS == "windows" || info.Mode().Perm() == 0o600
}

func atomicWrite0600PreserveOwner(path string, payload []byte) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !safePermissions(info) {
		return errors.New("cost_attestation_target_changed")
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".stability-attestation-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if err := copyFileOwner(f, info); err != nil {
		return err
	}
	if _, err := f.Write(payload); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		return errors.New("cost_attestation_target_changed")
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(dir)
}
