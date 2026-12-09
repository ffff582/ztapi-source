//go:build windows

package main

import "os"

func copyFileOwner(_ *os.File, _ os.FileInfo) error { return nil }
func syncDirectory(_ string) error                  { return nil }
