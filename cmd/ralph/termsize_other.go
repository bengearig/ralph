//go:build !unix

package main

import "os"

func stdoutSize() (width, height int, ok bool) {
	return fileSize(os.Stdout)
}

func fileSize(*os.File) (width, height int, ok bool) {
	return 0, 0, false
}
