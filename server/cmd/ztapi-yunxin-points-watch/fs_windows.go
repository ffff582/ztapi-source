//go:build windows

package main

import "os"

func enforcePrivateFilePerm(_ os.FileInfo) bool { return true }
func syncDir(_ string)                          {}
