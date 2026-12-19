package looplock

import "runtime"

// runtimeNoLock reports platforms where locking is a no-op.
func runtimeNoLock() bool {
	switch runtime.GOOS {
	case "windows", "linux", "darwin", "freebsd", "netbsd", "openbsd", "dragonfly", "solaris", "illumos", "aix":
		return false
	}
	return true
}
