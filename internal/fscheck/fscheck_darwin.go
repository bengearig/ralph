//go:build darwin

package fscheck

import "golang.org/x/sys/unix"

func detect(path string) (Info, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return Info{}, err
	}
	return darwinInfo(unix.ByteSliceToString(st.Fstypename[:])), nil
}
