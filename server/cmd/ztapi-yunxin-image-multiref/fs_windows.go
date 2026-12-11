package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func isSingleLink(f *os.File, _ os.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil && info.NumberOfLinks == 1
}

func copyFileOwner(_ *os.File, _ os.FileInfo) error { return nil }
func syncDirectory(_ string) error                  { return nil }
