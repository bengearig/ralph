// Package testexec writes files that tests go on to execute. It is imported
// only by tests.
package testexec

import (
	"io/fs"
	"os"
	"syscall"
)

// WriteFile is os.WriteFile holding syscall.ForkLock, so no concurrent test
// forks a child that inherits the open descriptor, which would fail a later
// exec of the file with "text file busy".
func WriteFile(path string, data []byte, perm fs.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, data, perm)
}
